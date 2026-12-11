// Package contact espelha src/controllers/contactController.js (rotas /contact/*) e as rotas de contato
// do clientController.js (/client/getContacts, getContactById, getProfilePicUrl, isRegisteredUser,
// getNumberId, getBlockedContacts, getContactLidAndPhone). Nomes e o mapa LID ↔ telefone vêm do store do
// whatsmeow (pelo chatstore); foto, recado, bloqueio e "número tem WhatsApp?" são consultas ao WhatsApp.
package contact

import (
	"context"
	"net/http"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	waEvents "go.mau.fi/whatsmeow/types/events"

	"floume/wwebjs-whatsmeow/internal/chatstore"
	"floume/wwebjs-whatsmeow/internal/handlers/common"
	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/jid"
	"floume/wwebjs-whatsmeow/internal/session"
)

// WA é a parte do *whatsmeow.Client que as rotas de contato usam.
type WA interface {
	IsOnWhatsApp(ctx context.Context, phones []string) ([]types.IsOnWhatsAppResponse, error)
	GetUserInfo(ctx context.Context, jids []types.JID) (map[types.JID]types.UserInfo, error)
	GetProfilePictureInfo(ctx context.Context, jid types.JID, params *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error)
	GetBlocklist(ctx context.Context, dhash string) (*types.Blocklist, error)
	UpdateBlocklist(ctx context.Context, jid types.JID, action waEvents.BlocklistChangeAction, dhash string) (*types.Blocklist, error)
}

// Backend devolve o cliente WhatsApp da sessão.
type Backend interface {
	WA(sessionID string) (WA, bool)
}

type liveBackend struct{ sessions *session.Manager }

func (b liveBackend) WA(sessionID string) (WA, bool) {
	client, ok := b.sessions.Client(sessionID)
	if !ok || client == nil {
		return nil, false
	}
	return client, true
}

// contactNotFound é o texto do Node para contato inválido (500).
const contactNotFound = "Contact not found"

type handlers struct {
	backend Backend
	store   *chatstore.Service
	opts    common.Options
}

// Routes devolve as rotas de contato usando as sessões e o store do serviço.
func Routes(deps httpapi.Deps) []httpapi.Route {
	return RoutesFor(liveBackend{deps.Sessions}, chatstore.For(deps), common.OptionsFrom(deps.Config, deps.Log))
}

// RoutesFor monta as rotas sobre qualquer Backend (usado nos testes).
func RoutesFor(backend Backend, store *chatstore.Service, opts common.Options) []httpapi.Route {
	h := &handlers{backend: backend, store: store, opts: opts}
	route := func(method, path string, handler http.HandlerFunc) httpapi.Route {
		return httpapi.Route{Method: method, Path: path + "/{sessionId}", Handler: handler, Session: httpapi.SessionConnected}
	}
	get, post := http.MethodGet, http.MethodPost
	return []httpapi.Route{
		// Contatos no clientController.js
		route(get, "/client/getContacts", h.getContacts),
		route(post, "/client/getContactById", h.onContact(h.classInfo)),
		route(post, "/client/getProfilePicUrl", h.onContact(h.profilePicURL)),
		route(post, "/client/isRegisteredUser", h.numberID(true)),
		route(post, "/client/getNumberId", h.numberID(false)),
		route(post, "/client/getBlockedContacts", h.getBlockedContacts),
		route(post, "/client/getContactLidAndPhone", h.getContactLidAndPhone),
		// Sem equivalente no whatsmeow (já eram 501 no Baileys).
		route(post, "/client/getCommonGroups", common.NotSupported),
		route(post, "/client/getContactDeviceCount", common.NotSupported),
		route(post, "/client/getCountryCode", common.NotSupported),
		route(post, "/client/getFormattedNumber", common.NotSupported),

		// contactController.js
		route(post, "/contact/getClassInfo", h.onContact(h.classInfo)),
		route(post, "/contact/getProfilePicUrl", h.onContact(h.profilePicURL)),
		route(post, "/contact/getAbout", h.onContact(h.about)),
		route(post, "/contact/getChat", h.onContact(h.chat)),
		route(post, "/contact/getFormattedNumber", h.onContact(h.formattedNumber)),
		route(post, "/contact/block", h.onContact(h.block(waEvents.BlocklistChangeActionBlock, "contact_block_failed"))),
		route(post, "/contact/unblock", h.onContact(h.block(waEvents.BlocklistChangeActionUnblock, "contact_unblock_failed"))),
		route(post, "/contact/getCountryCode", common.NotSupported),
		route(post, "/contact/getCommonGroups", common.NotSupported),
	}
}

// target é o contato de uma operação, já validado.
type target struct {
	sessionID string
	rawID     string
	wa        WA
	// jid é o endereço canônico: o telefone quando conhecido, senão o LID.
	jid  types.JID
	json chatstore.ContactJSON
}

type action func(ctx context.Context, w http.ResponseWriter, t target) (code string, err error)

func (h *handlers) onContact(run action) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ContactID common.Text `json:"contactId"`
		}
		if !h.opts.Decode(w, r, &body) {
			return
		}
		ctx, cancel := h.opts.Context(r)
		defer cancel()
		sessionID := httpapi.SessionID(r)
		contactJID, _, _, err := h.store.ResolveContact(ctx, sessionID, string(body.ContactID))
		if err == nil && (chatstore.IsNewsletterJID(contactJID) || contactJID.Server == types.BroadcastServer) {
			// Canal e lista de transmissão não são contato. Grupo passa: o CRM pede a foto do grupo por aqui.
			err = chatstore.ErrChatNotFound
		}
		var contact chatstore.ContactJSON
		if err == nil {
			contact, err = h.store.ContactByID(ctx, sessionID, string(body.ContactID))
		}
		if err != nil {
			if !common.StoreError(w, err, http.StatusInternalServerError, contactNotFound) {
				h.opts.Fail(w, r, "contact_lookup_failed", err)
			}
			return
		}
		wa, ok := h.backend.WA(sessionID)
		if !ok {
			httpapi.SendError(w, http.StatusNotFound, chatstore.ErrSessionNotFound.Error())
			return
		}
		t := target{sessionID: sessionID, rawID: string(body.ContactID), wa: wa, jid: contactJID, json: contact}
		if code, err := run(ctx, w, t); err != nil {
			h.opts.Fail(w, r, code, err)
		}
	}
}

func (h *handlers) getContacts(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := h.opts.Context(r)
	defer cancel()
	contacts, err := h.store.Contacts(ctx, httpapi.SessionID(r))
	if err != nil {
		if !common.StoreError(w, err, http.StatusInternalServerError, contactNotFound) {
			h.opts.Fail(w, r, "contacts_list_failed", err)
		}
		return
	}
	common.OK(w, "contacts", contacts)
}

func (h *handlers) classInfo(_ context.Context, w http.ResponseWriter, t target) (string, error) {
	common.OK(w, "contact", t.json)
	return "", nil
}

// profilePicURL devolve a URL da foto ou null. Como no Node, foto oculta, inexistente ou qualquer
// falha da consulta vira null: o CRM trata "sem foto" e não um erro.
func (h *handlers) profilePicURL(ctx context.Context, w http.ResponseWriter, t target) (string, error) {
	info, err := t.wa.GetProfilePictureInfo(ctx, t.jid, &whatsmeow.GetProfilePictureParams{})
	if err != nil || info == nil || info.URL == "" {
		if err != nil {
			h.opts.Log.Debug().Err(err).Str("sessionId", t.sessionID).Msg("Foto de perfil indisponível")
		}
		common.OK(w, "result", nil)
		return "", nil
	}
	common.OK(w, "result", info.URL)
	return "", nil
}

func (h *handlers) about(ctx context.Context, w http.ResponseWriter, t target) (string, error) {
	infos, err := t.wa.GetUserInfo(ctx, []types.JID{t.jid})
	if err != nil {
		return "contact_about_failed", err
	}
	info, ok := infos[t.jid]
	if !ok {
		for _, first := range infos {
			info, ok = first, true
			break
		}
	}
	if !ok || info.Status == "" {
		common.OK(w, "result", nil)
		return "", nil
	}
	common.OK(w, "result", info.Status)
	return "", nil
}

func (h *handlers) chat(ctx context.Context, w http.ResponseWriter, t target) (string, error) {
	// A própria conta não tem conversa consigo mesma neste formato (o Node devolvia null).
	if t.json.IsMe {
		common.OK(w, "result", nil)
		return "", nil
	}
	chat, err := h.store.ChatByID(ctx, t.sessionID, t.rawID)
	if err != nil {
		return "contact_chat_failed", err
	}
	common.OK(w, "result", chat)
	return "", nil
}

func (h *handlers) formattedNumber(_ context.Context, w http.ResponseWriter, t target) (string, error) {
	if t.json.Number == nil {
		common.OK(w, "result", nil)
		return "", nil
	}
	common.OK(w, "result", "+"+*t.json.Number)
	return "", nil
}

func (h *handlers) block(change waEvents.BlocklistChangeAction, failCode string) action {
	return func(ctx context.Context, w http.ResponseWriter, t target) (string, error) {
		if _, err := t.wa.UpdateBlocklist(ctx, t.jid, change, ""); err != nil {
			return failCode, err
		}
		common.OK(w, "result", true)
		return "", nil
	}
}

// numberID atende getNumberId (devolve o id registrado ou null) e isRegisteredUser (devolve booleano).
func (h *handlers) numberID(asBool bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Number common.Text `json:"number"`
		}
		if !h.opts.Decode(w, r, &body) {
			return
		}
		ctx, cancel := h.opts.Context(r)
		defer cancel()
		sessionID := httpapi.SessionID(r)
		registered, found, err := h.lookupNumber(ctx, sessionID, string(body.Number))
		if err != nil {
			if !common.StoreError(w, err, http.StatusInternalServerError, contactNotFound) {
				h.opts.Fail(w, r, "number_lookup_failed", err)
			}
			return
		}
		switch {
		case asBool:
			common.OK(w, "result", found)
		case found:
			common.OK(w, "result", jid.ToWID(registered))
		default:
			common.OK(w, "result", nil)
		}
	}
}

// lookupNumber diz se o número tem WhatsApp e qual é o id registrado. Guarda o resultado por alguns
// minutos (10 se existe, 1 se não), como o Node, para o CRM não repetir a consulta a cada envio.
func (h *handlers) lookupNumber(ctx context.Context, sessionID, number string) (types.JID, bool, error) {
	digits := chatstore.OnlyDigits(number)
	if digits == "" || len(digits) > 20 {
		return types.EmptyJID, false, nil
	}
	// "Número" que na verdade é um LID já mapeado: devolve o telefone (forma que o Floume conhece).
	if pn, ok := h.store.PNForLID(ctx, sessionID, types.NewJID(digits, types.HiddenUserServer)); ok {
		return pn.ToNonAD(), true, nil
	}
	if cached, found, ok := h.store.CachedNumberID(sessionID, digits); ok {
		return cached, found, nil
	}
	wa, ok := h.backend.WA(sessionID)
	if !ok {
		return types.EmptyJID, false, chatstore.ErrSessionNotFound
	}
	responses, err := wa.IsOnWhatsApp(ctx, []string{"+" + digits})
	if err != nil {
		return types.EmptyJID, false, err
	}
	for _, resp := range responses {
		if resp.IsIn && !resp.JID.IsEmpty() {
			registered := resp.JID.ToNonAD()
			h.store.RememberNumberID(sessionID, digits, registered, true)
			return registered, true, nil
		}
	}
	h.store.RememberNumberID(sessionID, digits, types.EmptyJID, false)
	return types.EmptyJID, false, nil
}

func (h *handlers) getBlockedContacts(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := h.opts.Context(r)
	defer cancel()
	sessionID := httpapi.SessionID(r)
	wa, ok := h.backend.WA(sessionID)
	if !ok {
		httpapi.SendError(w, http.StatusNotFound, chatstore.ErrSessionNotFound.Error())
		return
	}
	list, err := wa.GetBlocklist(ctx, "")
	if err != nil {
		h.opts.Fail(w, r, "blocklist_fetch_failed", err)
		return
	}
	blocked := []chatstore.ContactJSON{}
	if list != nil {
		for _, item := range list.Items {
			if item.PN.IsEmpty() && item.LID.IsEmpty() {
				continue
			}
			contact, err := h.store.BlockedContact(ctx, sessionID, item.PN, item.LID)
			if err != nil {
				if !common.StoreError(w, err, http.StatusInternalServerError, contactNotFound) {
					h.opts.Fail(w, r, "blocklist_fetch_failed", err)
				}
				return
			}
			blocked = append(blocked, contact)
		}
	}
	common.OK(w, "blockedContacts", blocked)
}

// maxLidLookups limita quantos ids uma chamada de getContactLidAndPhone resolve.
const maxLidLookups = 500

func (h *handlers) getContactLidAndPhone(w http.ResponseWriter, r *http.Request) {
	var body struct {
		UserIDs common.Texts `json:"userIds"`
	}
	if !h.opts.Decode(w, r, &body) {
		return
	}
	if len(body.UserIDs) > maxLidLookups {
		httpapi.SendError(w, http.StatusBadRequest, "too many userIds")
		return
	}
	ctx, cancel := h.opts.Context(r)
	defer cancel()
	result, err := h.store.LidAndPhone(ctx, httpapi.SessionID(r), body.UserIDs)
	if err != nil {
		if !common.StoreError(w, err, http.StatusInternalServerError, contactNotFound) {
			h.opts.Fail(w, r, "lid_lookup_failed", err)
		}
		return
	}
	// O Node responde no campo `data` (o adapter do CRM lê data ou result).
	common.OK(w, "data", result)
}
