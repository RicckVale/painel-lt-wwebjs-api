package chatstore

import (
	"context"
	"sort"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/types"

	"floume/wwebjs-whatsmeow/internal/jid"
)

const (
	numberIDHitTTL  = 10 * time.Minute
	numberIDMissTTL = time.Minute
)

// ContactJSON é o contato no formato do whatsapp-web.js (serializeContact do Node).
type ContactJSON struct {
	ID           *jid.WID `json:"id"`
	Number       *string  `json:"number"`
	IsBusiness   bool     `json:"isBusiness"`
	IsEnterprise bool     `json:"isEnterprise"`
	Name         string   `json:"name,omitempty"`
	Pushname     string   `json:"pushname,omitempty"`
	ShortName    string   `json:"shortName,omitempty"`
	VerifiedName string   `json:"verifiedName,omitempty"`
	IsMe         bool     `json:"isMe"`
	IsUser       bool     `json:"isUser"`
	IsGroup      bool     `json:"isGroup"`
	IsWAContact  bool     `json:"isWAContact"`
	IsMyContact  bool     `json:"isMyContact"`
	IsBlocked    bool     `json:"isBlocked"`
	LID          string   `json:"lid,omitempty"`
}

func contactJSON(id types.JID, info types.ContactInfo, lid types.JID, me types.JID, blocked bool) ContactJSON {
	id = id.ToNonAD()
	isGroup := IsGroupJID(id)
	isUser := !isGroup && id.Server != types.BroadcastServer && id.Server != types.NewsletterServer
	out := ContactJSON{
		ID:           jid.ToWID(id),
		IsBusiness:   info.BusinessName != "",
		Name:         info.FullName,
		Pushname:     info.PushName,
		VerifiedName: info.BusinessName,
		IsMe:         !me.IsEmpty() && id == me.ToNonAD(),
		IsUser:       isUser,
		IsGroup:      isGroup,
		IsWAContact:  isUser,
		IsMyContact:  info.FullName != "",
		IsBlocked:    blocked,
	}
	if isUser && !jid.IsLID(id) {
		number := id.User
		out.Number = &number
	}
	if info.FirstName != "" {
		out.ShortName = info.FirstName
	} else if info.FullName != "" {
		out.ShortName, _, _ = strings.Cut(info.FullName, " ")
	}
	if !lid.IsEmpty() {
		out.LID = chatIDOf(lid)
	} else if jid.IsLID(id) {
		out.LID = chatIDOf(id)
	}
	return out
}

// mergeContactInfo completa os nomes que faltam em a com os de b (o mesmo contato visto como LID e como telefone).
func mergeContactInfo(a, b types.ContactInfo) types.ContactInfo {
	if a.FullName == "" {
		a.FullName = b.FullName
	}
	if a.FirstName == "" {
		a.FirstName = b.FirstName
	}
	if a.PushName == "" {
		a.PushName = b.PushName
	}
	if a.BusinessName == "" {
		a.BusinessName = b.BusinessName
	}
	return a
}

// Contacts devolve os contatos conhecidos da sessão (agenda sincronizada e nomes vistos em mensagens).
// O mesmo contato visto como LID e como telefone sai uma vez só, pelo telefone.
func (s *Service) Contacts(ctx context.Context, sessionID string) ([]ContactJSON, error) {
	sc, err := s.session(sessionID)
	if err != nil {
		return nil, err
	}
	all := sc.AllContacts(ctx)
	type entry struct {
		id   types.JID
		lid  types.JID
		info types.ContactInfo
	}
	merged := make(map[types.JID]*entry, len(all))
	for raw, info := range all {
		raw = raw.ToNonAD()
		id := canonicalJID(ctx, sc, raw, types.EmptyJID)
		e, ok := merged[id]
		if !ok {
			e = &entry{id: id}
			merged[id] = e
		}
		if jid.IsLID(raw) {
			if id != raw {
				e.lid = raw
			}
			e.info = mergeContactInfo(e.info, info)
		} else {
			// O registro pelo telefone tem preferência sobre o registro pelo LID.
			e.info = mergeContactInfo(info, e.info)
		}
	}
	me := sc.Me()
	out := make([]ContactJSON, 0, len(merged))
	for _, e := range merged {
		out = append(out, contactJSON(e.id, e.info, e.lid, me, false))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID.Serialized < out[j].ID.Serialized })
	return out, nil
}

// ResolveContact devolve o JID canônico do contato, os nomes conhecidos e o LID (quando há).
func (s *Service) ResolveContact(ctx context.Context, sessionID, contactID string) (types.JID, types.ContactInfo, types.JID, error) {
	sc, err := s.session(sessionID)
	if err != nil {
		return types.EmptyJID, types.ContactInfo{}, types.EmptyJID, err
	}
	parsed, ok := ParseChatID(contactID)
	if !ok {
		return types.EmptyJID, types.ContactInfo{}, types.EmptyJID, ErrChatNotFound
	}
	id := canonicalJID(ctx, sc, parsed, types.EmptyJID)
	info := sc.Contact(ctx, id)
	lid := types.EmptyJID
	switch {
	case jid.IsLID(parsed) && id != parsed:
		lid = parsed
	case IsUserJID(id):
		if found, ok := sc.LIDForPN(ctx, id); ok {
			lid = found.ToNonAD()
		}
	}
	if !lid.IsEmpty() {
		info = mergeContactInfo(info, sc.Contact(ctx, lid))
	}
	return id, info, lid, nil
}

// ContactByID devolve o contato. Contato desconhecido volta só com o id (como no Node).
func (s *Service) ContactByID(ctx context.Context, sessionID, contactID string) (ContactJSON, error) {
	sc, err := s.session(sessionID)
	if err != nil {
		return ContactJSON{}, err
	}
	id, info, lid, err := s.ResolveContact(ctx, sessionID, contactID)
	if err != nil {
		return ContactJSON{}, err
	}
	return contactJSON(id, info, lid, sc.Me(), false), nil
}

// BlockedContact monta o contato de uma entrada da lista de bloqueio.
func (s *Service) BlockedContact(ctx context.Context, sessionID string, pn, lid types.JID) (ContactJSON, error) {
	sc, err := s.session(sessionID)
	if err != nil {
		return ContactJSON{}, err
	}
	id := pn.ToNonAD()
	if id.IsEmpty() {
		id = canonicalJID(ctx, sc, lid, types.EmptyJID)
	}
	info := sc.Contact(ctx, id)
	if !lid.IsEmpty() {
		info = mergeContactInfo(info, sc.Contact(ctx, lid))
		if id == lid.ToNonAD() {
			lid = types.EmptyJID
		}
	}
	return contactJSON(id, info, lid.ToNonAD(), sc.Me(), true), nil
}

// LidAndPhone é um item de POST /client/getContactLidAndPhone.
type LidAndPhone struct {
	LID *string `json:"lid"`
	PN  *string `json:"pn"`
}

// LidAndPhone resolve, para cada id, o LID e o telefone conhecidos (null quando não há mapeamento).
func (s *Service) LidAndPhone(ctx context.Context, sessionID string, userIDs []string) ([]LidAndPhone, error) {
	sc, err := s.session(sessionID)
	if err != nil {
		return nil, err
	}
	out := make([]LidAndPhone, 0, len(userIDs))
	for _, raw := range userIDs {
		var item LidAndPhone
		parsed, ok := ParseChatID(raw)
		switch {
		case !ok:
		case jid.IsLID(parsed):
			item.LID = ptr(chatIDOf(parsed))
			if pn, found := sc.PNForLID(ctx, parsed); found {
				item.PN = ptr(chatIDOf(pn))
			}
		case IsUserJID(parsed):
			item.PN = ptr(chatIDOf(parsed))
			if lid, found := sc.LIDForPN(ctx, parsed); found {
				item.LID = ptr(chatIDOf(lid))
			}
		}
		out = append(out, item)
	}
	return out, nil
}

func ptr[T any](v T) *T { return &v }

// CachedNumberID devolve o resultado guardado de uma consulta "este número tem WhatsApp?".
func (s *Service) CachedNumberID(sessionID, digits string) (id types.JID, found, cached bool) {
	st := s.state(sessionID)
	st.mu.Lock()
	defer st.mu.Unlock()
	entry, ok := st.numberID[digits]
	if !ok || !s.now().Before(entry.expiresAt) {
		return types.EmptyJID, false, false
	}
	return entry.jid, entry.found, true
}

// RememberNumberID guarda o resultado da consulta: 10 minutos quando o número existe, 1 minuto quando não.
func (s *Service) RememberNumberID(sessionID, digits string, id types.JID, found bool) {
	ttl := numberIDMissTTL
	if found {
		ttl = numberIDHitTTL
	}
	st := s.state(sessionID)
	st.mu.Lock()
	defer st.mu.Unlock()
	// O cache é por sessão e só de números consultados; o teto evita crescer sem limite.
	if len(st.numberID) >= 5000 {
		clear(st.numberID)
	}
	st.numberID[digits] = numberIDEntry{jid: id, found: found, expiresAt: s.now().Add(ttl)}
}

// PNForLID expõe o mapa LID → telefone da sessão.
func (s *Service) PNForLID(ctx context.Context, sessionID string, lid types.JID) (types.JID, bool) {
	sc, err := s.session(sessionID)
	if err != nil {
		return types.EmptyJID, false
	}
	return sc.PNForLID(ctx, lid)
}

// Me devolve o JID da conta pareada da sessão.
func (s *Service) Me(sessionID string) types.JID {
	sc, err := s.session(sessionID)
	if err != nil {
		return types.EmptyJID
	}
	return sc.Me()
}

// OnlyDigits devolve só os dígitos do número ou JID informado ("5511999999999").
func OnlyDigits(value string) string {
	user := value
	if at := strings.LastIndex(value, "@"); at >= 0 {
		user = stripDevice(value[:at])
	}
	return onlyDigits(user)
}
