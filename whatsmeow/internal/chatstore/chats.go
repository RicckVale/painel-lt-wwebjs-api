package chatstore

import (
	"context"
	"time"

	"go.mau.fi/whatsmeow/types"

	"floume/wwebjs-whatsmeow/internal/jid"
)

const groupCacheTTL = 5 * time.Minute

// ChatJSON é a conversa no formato do whatsapp-web.js (serializeChat + BaileysChat do Node).
type ChatJSON struct {
	ID             *jid.WID `json:"id"`
	Name           string   `json:"name"`
	IsGroup        bool     `json:"isGroup"`
	IsReadOnly     bool     `json:"isReadOnly"`
	UnreadCount    int      `json:"unreadCount"`
	Timestamp      int64    `json:"timestamp"`
	Archived       bool     `json:"archived"`
	Pinned         bool     `json:"pinned"`
	IsMuted        bool     `json:"isMuted"`
	MuteExpiration int64    `json:"muteExpiration"`
	LastMessage    any      `json:"lastMessage,omitempty"`
	IsChannel      bool     `json:"isChannel"`

	// Só em grupo com metadados conhecidos.
	GroupMetadata *GroupMetadataJSON     `json:"groupMetadata,omitempty"`
	Participants  []GroupParticipantJSON `json:"participants,omitempty"`
	Owner         *jid.WID               `json:"owner,omitempty"`
	Description   string                 `json:"description,omitempty"`
	CreatedAt     int64                  `json:"createdAt,omitempty"`
}

// GroupParticipantJSON é um participante do grupo.
type GroupParticipantJSON struct {
	ID           *jid.WID `json:"id"`
	IsAdmin      bool     `json:"isAdmin"`
	IsSuperAdmin bool     `json:"isSuperAdmin"`
}

// GroupMetadataJSON é o serializeGroupMetadata do Node.
type GroupMetadataJSON struct {
	ID           *jid.WID               `json:"id"`
	Subject      string                 `json:"subject"`
	Desc         string                 `json:"desc,omitempty"`
	Owner        *jid.WID               `json:"owner,omitempty"`
	Creation     int64                  `json:"creation"`
	Announce     bool                   `json:"announce"`
	Restrict     bool                   `json:"restrict"`
	Size         int                    `json:"size"`
	Participants []GroupParticipantJSON `json:"participants"`
}

// SerializeGroup converte os metadados do whatsmeow. Participante e dono saem pelo telefone quando conhecido.
func SerializeGroup(ctx context.Context, dir Directory, info *types.GroupInfo) *GroupMetadataJSON {
	if info == nil {
		return nil
	}
	participants := make([]GroupParticipantJSON, 0, len(info.Participants))
	for _, p := range info.Participants {
		id := canonicalJID(ctx, dir, p.JID, p.PhoneNumber)
		participants = append(participants, GroupParticipantJSON{
			ID: jid.ToWID(id), IsAdmin: p.IsAdmin || p.IsSuperAdmin, IsSuperAdmin: p.IsSuperAdmin,
		})
	}
	meta := &GroupMetadataJSON{
		ID:           jid.ToWID(info.JID),
		Subject:      info.Name,
		Desc:         info.Topic,
		Announce:     info.IsAnnounce,
		Restrict:     info.IsLocked,
		Size:         max(info.ParticipantCount, len(participants)),
		Participants: participants,
	}
	if !info.GroupCreated.IsZero() {
		meta.Creation = info.GroupCreated.Unix()
	}
	if !info.OwnerJID.IsEmpty() {
		meta.Owner = jid.ToWID(canonicalJID(ctx, dir, info.OwnerJID, info.OwnerPN))
	}
	return meta
}

func (s *Service) cacheGroup(sessionID string, info *types.GroupInfo) {
	if info == nil || info.JID.IsEmpty() {
		return
	}
	st := s.state(sessionID)
	st.mu.Lock()
	defer st.mu.Unlock()
	st.groups[chatIDOf(info.JID)] = groupCacheEntry{info: info, at: s.now()}
}

func (s *Service) cachedGroup(sessionID, chatID string) *types.GroupInfo {
	st := s.state(sessionID)
	st.mu.Lock()
	defer st.mu.Unlock()
	entry, ok := st.groups[chatID]
	if !ok || s.now().Sub(entry.at) >= groupCacheTTL {
		return nil
	}
	return entry.info
}

// InvalidateGroup descarta os metadados em cache do grupo (depois de mudar participantes, assunto…).
func (s *Service) InvalidateGroup(sessionID, chatID string) {
	st := s.state(sessionID)
	st.mu.Lock()
	defer st.mu.Unlock()
	delete(st.groups, chatID)
}

// GroupInfo devolve os metadados do grupo, com cache de 5 minutos, e aproveita para guardar o nome.
func (s *Service) GroupInfo(ctx context.Context, sessionID string, group types.JID) (*types.GroupInfo, error) {
	sc, err := s.session(sessionID)
	if err != nil {
		return nil, err
	}
	chatID := chatIDOf(group)
	if cached := s.cachedGroup(sessionID, chatID); cached != nil {
		return cached, nil
	}
	info, err := sc.GetGroupInfo(ctx, group)
	if err != nil {
		return nil, err
	}
	s.cacheGroup(sessionID, info)
	if info.Name != "" {
		if exists, _ := chatExists(ctx, s.db, sessionID, chatID); exists {
			_ = upsertChat(ctx, s.db, sessionID, chatID, ChatPatch{Name: &info.Name})
		}
	}
	return info, nil
}

func contactDisplayName(info types.ContactInfo) string {
	switch {
	case info.FullName != "":
		return info.FullName
	case info.PushName != "":
		return info.PushName
	default:
		return info.BusinessName
	}
}

func (s *Service) chatJSON(ctx context.Context, sc SessionContext, chat Chat, last *StoredMessage, group *types.GroupInfo, contactName func(types.JID) string) ChatJSON {
	chatJID, _ := ParseChatID(chat.ID)
	out := ChatJSON{
		ID:             jid.ToWID(chatJID),
		Name:           chat.Name,
		IsGroup:        IsGroupJID(chatJID),
		UnreadCount:    chat.UnreadCount,
		Timestamp:      chat.Timestamp,
		Archived:       chat.Archived,
		Pinned:         chat.Pinned != 0,
		IsMuted:        isMutedAt(chat.MuteEnd, s.now()),
		MuteExpiration: chat.MuteEnd,
	}
	if out.Name == "" && !out.IsGroup {
		out.Name = contactName(chatJID)
	}
	if last != nil {
		if msg, ok := s.serialize(ctx, sc, last); ok {
			out.LastMessage = msg
		}
	}
	if out.IsGroup && group != nil {
		meta := SerializeGroup(ctx, sc, group)
		out.GroupMetadata = meta
		out.Participants = meta.Participants
		out.Owner = meta.Owner
		out.Description = meta.Desc
		out.CreatedAt = meta.Creation
		if out.Name == "" {
			out.Name = meta.Subject
		}
	}
	if out.Name == "" {
		out.Name = chatJID.User
	}
	return out
}

// ChatListOptions são os searchOptions de POST /client/getChats.
type ChatListOptions struct {
	Unread *bool
	Since  *int64
	Limit  int
}

// Chats devolve as conversas da sessão, da mais recente para a mais antiga. Não vai à rede: grupo só
// leva metadados quando eles estão em cache.
func (s *Service) Chats(ctx context.Context, sessionID string, opts ChatListOptions) ([]ChatJSON, error) {
	sc, err := s.session(sessionID)
	if err != nil {
		return nil, err
	}
	chats, err := listChats(ctx, s.db, sessionID)
	if err != nil {
		return nil, err
	}
	last, err := lastMessages(ctx, s.db, sessionID)
	if err != nil {
		return nil, err
	}
	// Uma leitura só dos contatos, em vez de uma por conversa.
	contacts := sc.AllContacts(ctx)
	contactName := func(user types.JID) string {
		if name := contactDisplayName(contacts[user]); name != "" {
			return name
		}
		if lid, ok := sc.LIDForPN(ctx, user); ok {
			return contactDisplayName(contacts[lid.ToNonAD()])
		}
		return ""
	}
	out := make([]ChatJSON, 0, len(chats))
	for _, chat := range chats {
		if opts.Unread != nil && *opts.Unread && chat.UnreadCount <= 0 {
			continue
		}
		if opts.Since != nil && chat.Timestamp < *opts.Since {
			continue
		}
		if opts.Limit > 0 && len(out) >= opts.Limit {
			break
		}
		out = append(out, s.chatJSON(ctx, sc, chat, last[chat.ID], s.cachedGroup(sessionID, chat.ID), contactName))
	}
	return out, nil
}

// ChatByID devolve a conversa. Qualquer id com forma de pessoa ou grupo vale: conversa que ainda não
// está no store volta zerada (como no Node). Grupo consulta os metadados no WhatsApp; grupo que não
// existe para esta conta e não está no store é ErrChatNotFound. Canal é ErrNotSupported.
func (s *Service) ChatByID(ctx context.Context, sessionID, id string) (*ChatJSON, error) {
	sc, err := s.session(sessionID)
	if err != nil {
		return nil, err
	}
	parsed, ok := ParseChatID(id)
	if !ok {
		return nil, ErrChatNotFound
	}
	if IsNewsletterJID(parsed) {
		return nil, ErrNotSupported
	}
	if !IsGroupJID(parsed) && !IsUserJID(parsed) && parsed.Server != types.HiddenUserServer {
		return nil, ErrChatNotFound
	}
	_, chatID := s.canonicalChat(ctx, sc, parsed, types.EmptyJID)
	chat, existing, err := getChat(ctx, s.db, sessionID, chatID)
	if err != nil {
		return nil, err
	}
	if !existing {
		chat = Chat{ID: chatID}
	}
	var group *types.GroupInfo
	if IsGroupJID(parsed) {
		group, err = s.GroupInfo(ctx, sessionID, parsed)
		if err != nil {
			if !existing {
				return nil, ErrChatNotFound
			}
			s.log.Debug().Err(err).Str("sessionId", sessionID).Msg("Metadados do grupo indisponíveis; devolvendo a conversa guardada")
			group = nil
		} else if chat.Name == "" {
			chat.Name = group.Name
		}
	}
	last, err := lastMessage(ctx, s.db, sessionID, chatID)
	if err != nil {
		return nil, err
	}
	contactName := func(user types.JID) string {
		if name := contactDisplayName(sc.Contact(ctx, user)); name != "" {
			return name
		}
		if lid, ok := sc.LIDForPN(ctx, user); ok {
			return contactDisplayName(sc.Contact(ctx, lid))
		}
		return ""
	}
	out := s.chatJSON(ctx, sc, chat, last, group, contactName)
	return &out, nil
}

// PatchChat aplica o patch na conversa guardada (criando a linha se faltar).
func (s *Service) PatchChat(ctx context.Context, sessionID, chatID string, patch ChatPatch) error {
	return upsertChat(ctx, s.db, sessionID, chatID, patch)
}

// DeleteChat apaga a conversa e as mensagens guardadas.
func (s *Service) DeleteChat(ctx context.Context, sessionID, chatID string) error {
	return deleteChat(ctx, s.db, sessionID, chatID)
}

// ClearMessages apaga as mensagens guardadas da conversa, mantendo a conversa.
func (s *Service) ClearMessages(ctx context.Context, sessionID, chatID string) error {
	return clearChatMessages(ctx, s.db, sessionID, chatID)
}

// Now é o relógio do serviço (fixado nos testes).
func (s *Service) Now() time.Time { return s.now() }
