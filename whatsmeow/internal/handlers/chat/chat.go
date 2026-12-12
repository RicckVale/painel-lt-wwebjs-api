// Package chat espelha src/controllers/chatController.js (rotas /chat/*) e as rotas de conversa do
// clientController.js (/client/getChats, getChatById, archiveChat, pinChat, muteChat, markChatUnread,
// sendSeen, syncHistory, searchMessages). Lista e mensagens vêm do chatstore; arquivar, fixar, silenciar,
// marcar como não lida, limpar e apagar são patches de app-state do whatsmeow.
//
// Digitando, gravando e clearState ficam no módulo de mensagens (internal/handlers/messages): cada rota
// é registrada por um módulo só, senão o servidor não sobe. O sendSeen fica aqui porque, além do recibo,
// zera o contador de não lidas da lista de conversas.
package chat

import (
	"context"
	"errors"
	"net/http"
	"time"

	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"

	"floume/wwebjs-whatsmeow/internal/chatstore"
	"floume/wwebjs-whatsmeow/internal/handlers/common"
	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/session"
)

// WA é a parte do *whatsmeow.Client que as rotas de conversa usam.
type WA interface {
	SendAppState(ctx context.Context, patch appstate.PatchInfo) error
	MarkRead(ctx context.Context, ids []types.MessageID, timestamp time.Time, chat, sender types.JID, receiptTypeExtra ...types.ReceiptType) error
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

const (
	chatNotFound       = "Chat not Found"
	chatNotFoundClient = "Chat not found" // texto do /client/getChatById do Node
)

type handlers struct {
	backend Backend
	store   *chatstore.Service
	opts    common.Options
}

// Routes devolve as rotas de conversa usando as sessões e o store do serviço.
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
		// Conversas no clientController.js
		route(get, "/client/getChats", h.getChats),
		route(post, "/client/getChats", h.getChats),
		route(post, "/client/getChatById", h.getChatByID),
		route(post, "/client/archiveChat", h.onClient(h.archive(true))),
		route(post, "/client/unarchiveChat", h.onClient(h.archive(false))),
		route(post, "/client/pinChat", h.onClient(h.pin(true))),
		route(post, "/client/unpinChat", h.onClient(h.pin(false))),
		route(post, "/client/muteChat", h.onClient(h.mute)),
		route(post, "/client/unmuteChat", h.onClient(h.unmute)),
		route(post, "/client/markChatUnread", h.onClient(h.markUnread(false))),
		route(post, "/client/sendSeen", h.onClient(h.sendSeen)),
		route(post, "/client/syncHistory", h.syncHistory),
		route(post, "/client/searchMessages", h.searchMessages),

		// chatController.js
		route(post, "/chat/getClassInfo", h.getClassInfo),
		route(post, "/chat/getContact", h.getContact),
		route(post, "/chat/fetchMessages", h.fetchMessages),
		route(post, "/chat/syncHistory", h.syncHistory),
		route(post, "/chat/sendSeen", h.onChat(h.sendSeen)),
		route(post, "/chat/markUnread", h.onChat(h.markUnread(true))),
		route(post, "/chat/clearMessages", h.onChat(h.clearMessages)),
		route(post, "/chat/delete", h.onChat(h.deleteChat)),
		// Etiquetas (WhatsApp Business) e runMethod seguem sem suporte, como no Baileys (o api/ já trata o 501).
		route(post, "/client/getLabels", common.NotSupported),
		route(post, "/client/getLabelById", common.NotSupported),
		route(post, "/client/getChatLabels", common.NotSupported),
		route(post, "/client/getChatsByLabelId", common.NotSupported),
		route(post, "/client/addOrRemoveLabels", common.NotSupported),
		route(post, "/chat/getLabels", common.NotSupported),
		route(post, "/chat/changeLabels", common.NotSupported),
		route(post, "/chat/runMethod", common.NotSupported),
	}
}

// target é a conversa de uma operação, já validada.
type target struct {
	sessionID string
	wa        WA
	jid       types.JID
	chatID    string
	// unmuteDate só vem em /client/muteChat.
	unmuteDate common.Int
}

type chatBody struct {
	ChatID     common.Text `json:"chatId"`
	UnmuteDate common.Int  `json:"unmuteDate"`
}

// action executa a operação e responde em caso de sucesso; devolve o erro interno (se houver) e o
// código curto que vai na resposta.
type action func(ctx context.Context, w http.ResponseWriter, t target) (code string, err error)

// onChat aplica a regra das rotas /chat/*: conversa inválida responde 404 "Chat not Found".
func (h *handlers) onChat(run action) http.HandlerFunc { return h.withTarget(http.StatusNotFound, run) }

// onClient aplica a regra das rotas /client/*: conversa inválida responde 500 "Chat not Found" (o Node lançava).
func (h *handlers) onClient(run action) http.HandlerFunc {
	return h.withTarget(http.StatusInternalServerError, run)
}

func (h *handlers) withTarget(notFoundStatus int, run action) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body chatBody
		if !h.opts.Decode(w, r, &body) {
			return
		}
		ctx, cancel := h.opts.Context(r)
		defer cancel()
		sessionID := httpapi.SessionID(r)
		jid, chatID, err := h.store.ResolveChatID(ctx, sessionID, string(body.ChatID))
		if err != nil {
			if !common.StoreError(w, err, notFoundStatus, chatNotFound) {
				h.opts.Fail(w, r, "chat_lookup_failed", err)
			}
			return
		}
		wa, ok := h.backend.WA(sessionID)
		if !ok {
			httpapi.SendError(w, http.StatusNotFound, chatstore.ErrSessionNotFound.Error())
			return
		}
		if code, err := run(ctx, w, target{sessionID: sessionID, wa: wa, jid: jid, chatID: chatID, unmuteDate: body.UnmuteDate}); err != nil {
			h.opts.Fail(w, r, code, err)
		}
	}
}

// ---- lista e consulta ----

type searchOptionsBody struct {
	Unread    *bool       `json:"unread"`
	Since     common.Int  `json:"since"`
	Limit     common.Int  `json:"limit"`
	FromMe    *bool       `json:"fromMe"`
	MessageID common.Text `json:"messageId"`
}

func (h *handlers) getChats(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SearchOptions searchOptionsBody `json:"searchOptions"`
	}
	if r.Method == http.MethodPost && !h.opts.Decode(w, r, &body) {
		return
	}
	ctx, cancel := h.opts.Context(r)
	defer cancel()
	chats, err := h.store.Chats(ctx, httpapi.SessionID(r), chatstore.ChatListOptions{
		Unread: body.SearchOptions.Unread,
		Since:  body.SearchOptions.Since.Ptr(),
		Limit:  int(max(body.SearchOptions.Limit.Value, 0)),
	})
	if err != nil {
		if !common.StoreError(w, err, http.StatusInternalServerError, chatNotFound) {
			h.opts.Fail(w, r, "chats_list_failed", err)
		}
		return
	}
	common.OK(w, "chats", chats)
}

func (h *handlers) chatByID(w http.ResponseWriter, r *http.Request, notFoundStatus int, notFoundMessage string) (*chatstore.ChatJSON, bool) {
	var body chatBody
	if !h.opts.Decode(w, r, &body) {
		return nil, false
	}
	ctx, cancel := h.opts.Context(r)
	defer cancel()
	chat, err := h.store.ChatByID(ctx, httpapi.SessionID(r), string(body.ChatID))
	if err != nil {
		if !common.StoreError(w, err, notFoundStatus, notFoundMessage) {
			h.opts.Fail(w, r, "chat_lookup_failed", err)
		}
		return nil, false
	}
	return chat, true
}

func (h *handlers) getChatByID(w http.ResponseWriter, r *http.Request) {
	if chat, ok := h.chatByID(w, r, http.StatusInternalServerError, chatNotFoundClient); ok {
		common.OK(w, "chat", chat)
	}
}

func (h *handlers) getClassInfo(w http.ResponseWriter, r *http.Request) {
	if chat, ok := h.chatByID(w, r, http.StatusNotFound, chatNotFound); ok {
		common.OK(w, "chat", chat)
	}
}

func (h *handlers) getContact(w http.ResponseWriter, r *http.Request) {
	var body chatBody
	if !h.opts.Decode(w, r, &body) {
		return
	}
	ctx, cancel := h.opts.Context(r)
	defer cancel()
	sessionID := httpapi.SessionID(r)
	if _, _, err := h.store.ResolveChatID(ctx, sessionID, string(body.ChatID)); err != nil {
		if !common.StoreError(w, err, http.StatusNotFound, chatNotFound) {
			h.opts.Fail(w, r, "chat_lookup_failed", err)
		}
		return
	}
	contact, err := h.store.ContactByID(ctx, sessionID, string(body.ChatID))
	if err != nil {
		if !common.StoreError(w, err, http.StatusNotFound, chatNotFound) {
			h.opts.Fail(w, r, "contact_lookup_failed", err)
		}
		return
	}
	common.OK(w, "contact", contact)
}

func (h *handlers) fetchMessages(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ChatID        common.Text       `json:"chatId"`
		SearchOptions searchOptionsBody `json:"searchOptions"`
	}
	if !h.opts.Decode(w, r, &body) {
		return
	}
	sessionID := httpapi.SessionID(r)
	// O pedido de histórico ao celular pode esperar BAILEYS_HISTORY_ON_DEMAND_TIMEOUT_MS: vale o
	// contexto da requisição, não o teto das consultas curtas.
	ctx := r.Context()
	if _, _, err := h.store.ResolveChatID(ctx, sessionID, string(body.ChatID)); err != nil {
		if !common.StoreError(w, err, http.StatusNotFound, chatNotFound) {
			h.opts.Fail(w, r, "chat_lookup_failed", err)
		}
		return
	}
	messages, err := h.store.FetchMessages(ctx, sessionID, string(body.ChatID), chatstore.FetchOptions{
		Limit:     int(max(body.SearchOptions.Limit.Value, 0)),
		FromMe:    body.SearchOptions.FromMe,
		Since:     body.SearchOptions.Since.Ptr(),
		MessageID: string(body.SearchOptions.MessageID),
	})
	if err != nil {
		if !common.StoreError(w, err, http.StatusNotFound, chatNotFound) {
			h.opts.Fail(w, r, "messages_fetch_failed", err)
		}
		return
	}
	common.OK(w, "messages", messages)
}

func (h *handlers) searchMessages(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Query   common.Text `json:"query"`
		Options struct {
			ChatID common.Text `json:"chatId"`
			Limit  common.Int  `json:"limit"`
			Page   common.Int  `json:"page"`
		} `json:"options"`
	}
	if !h.opts.Decode(w, r, &body) {
		return
	}
	ctx, cancel := h.opts.Context(r)
	defer cancel()
	messages, err := h.store.SearchMessages(ctx, httpapi.SessionID(r), string(body.Query), chatstore.SearchOptions{
		ChatID: string(body.Options.ChatID),
		Limit:  int(max(body.Options.Limit.Value, 0)),
		Page:   int(max(body.Options.Page.Value, 0)),
	})
	if err != nil {
		if !common.StoreError(w, err, http.StatusInternalServerError, chatNotFound) {
			h.opts.Fail(w, r, "messages_search_failed", err)
		}
		return
	}
	common.OK(w, "messages", messages)
}

func (h *handlers) syncHistory(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ChatID common.Text `json:"chatId"`
		Count  common.Int  `json:"count"`
		Latest any         `json:"latest"`
		// UserInitiated marca a ação explícita do usuário (rolar a conversa para cima). Só o booleano
		// true libera o pedido ao celular; ausente ou qualquer outro valor é tratado como automático.
		UserInitiated any `json:"userInitiated"`
	}
	if !h.opts.Decode(w, r, &body) {
		return
	}
	if body.ChatID == "" {
		httpapi.SendError(w, http.StatusBadRequest, "chatId is required")
		return
	}
	// Cada pedido de histórico acorda o celular (push high_force): chamada automática do CRM não envia nada.
	if userInitiated, _ := body.UserInitiated.(bool); !userInitiated {
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{
			"success": true, "pending": false, "reason": "history_sync_skipped_not_user", "message": "history_sync_skipped_not_user",
		})
		return
	}
	// Como no Node, só o booleano true pede a página mais recente.
	latest, _ := body.Latest.(bool)
	result, err := h.store.SyncHistory(r.Context(), httpapi.SessionID(r), string(body.ChatID), chatstore.SyncOptions{
		Count: int(max(body.Count.Value, 0)), Latest: latest,
	})
	switch {
	case err == nil:
		httpapi.WriteJSON(w, http.StatusOK, result)
	case errors.Is(err, chatstore.ErrHistoryNotConnected):
		httpapi.WriteJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"success": false, "error": chatstore.ErrHistoryNotConnected.Error(), "message": chatstore.ErrHistoryNotConnected.Error(),
		})
	case common.StoreError(w, err, http.StatusNotFound, chatNotFound):
	default:
		h.opts.Fail(w, r, "history_sync_failed", err)
	}
}

// ---- operações de app-state ----

func (h *handlers) archive(archived bool) action {
	return func(ctx context.Context, w http.ResponseWriter, t target) (string, error) {
		ts, key := h.store.LastMessageKey(ctx, t.sessionID, t.chatID)
		if err := t.wa.SendAppState(ctx, appstate.BuildArchive(t.jid, archived, ts, key)); err != nil {
			return "chat_archive_failed", err
		}
		patch := chatstore.ChatPatch{Archived: &archived}
		if archived {
			// Arquivar desafixa (o patch do whatsmeow já leva o unpin junto).
			patch.Pinned = new(int64)
		}
		if err := h.store.PatchChat(ctx, t.sessionID, t.chatID, patch); err != nil {
			return "chat_archive_failed", err
		}
		common.OK(w, "result", true)
		return "", nil
	}
}

func (h *handlers) pin(pinned bool) action {
	return func(ctx context.Context, w http.ResponseWriter, t target) (string, error) {
		if err := t.wa.SendAppState(ctx, appstate.BuildPin(t.jid, pinned)); err != nil {
			return "chat_pin_failed", err
		}
		var at int64
		if pinned {
			at = h.store.Now().Unix()
		}
		if err := h.store.PatchChat(ctx, t.sessionID, t.chatID, chatstore.ChatPatch{Pinned: &at}); err != nil {
			return "chat_pin_failed", err
		}
		// Mesmo retorno do Node: true ao fixar, false ao desafixar.
		common.OK(w, "result", pinned)
		return "", nil
	}
}

func (h *handlers) mute(ctx context.Context, w http.ResponseWriter, t target) (string, error) {
	// unmuteDate em segundos; ausente = silenciar para sempre.
	end := int64(-1)
	var endMillis *int64
	if t.unmuteDate.Set && t.unmuteDate.Value > 0 {
		end = t.unmuteDate.Value
		endMillis = proto.Int64(end * 1000)
	}
	if err := t.wa.SendAppState(ctx, appstate.BuildMuteAbs(t.jid, true, endMillis)); err != nil {
		return "chat_mute_failed", err
	}
	if err := h.store.PatchChat(ctx, t.sessionID, t.chatID, chatstore.ChatPatch{MuteEnd: &end}); err != nil {
		return "chat_mute_failed", err
	}
	common.Success(w)
	return "", nil
}

func (h *handlers) unmute(ctx context.Context, w http.ResponseWriter, t target) (string, error) {
	if err := t.wa.SendAppState(ctx, appstate.BuildMuteAbs(t.jid, false, nil)); err != nil {
		return "chat_unmute_failed", err
	}
	if err := h.store.PatchChat(ctx, t.sessionID, t.chatID, chatstore.ChatPatch{MuteEnd: new(int64)}); err != nil {
		return "chat_unmute_failed", err
	}
	common.OK(w, "result", map[string]any{"isMuted": false, "muteExpiration": 0})
	return "", nil
}

// markUnread: /chat/markUnread devolve result:true; /client/markChatUnread devolve só success.
func (h *handlers) markUnread(withResult bool) action {
	return func(ctx context.Context, w http.ResponseWriter, t target) (string, error) {
		ts, key := h.store.LastMessageKey(ctx, t.sessionID, t.chatID)
		if err := t.wa.SendAppState(ctx, appstate.BuildMarkChatAsRead(t.jid, false, ts, key)); err != nil {
			return "chat_mark_unread_failed", err
		}
		if err := h.store.MarkChatUnread(ctx, t.sessionID, t.chatID); err != nil {
			return "chat_mark_unread_failed", err
		}
		if withResult {
			common.OK(w, "result", true)
		} else {
			common.Success(w)
		}
		return "", nil
	}
}

func (h *handlers) deleteChat(ctx context.Context, w http.ResponseWriter, t target) (string, error) {
	ts, key := h.store.LastMessageKey(ctx, t.sessionID, t.chatID)
	if err := t.wa.SendAppState(ctx, appstate.BuildDeleteChat(t.jid, ts, key, true)); err != nil {
		return "chat_delete_failed", err
	}
	if err := h.store.DeleteChat(ctx, t.sessionID, t.chatID); err != nil {
		return "chat_delete_failed", err
	}
	common.OK(w, "result", true)
	return "", nil
}

// buildClearChat monta o patch de "limpar conversa". O whatsmeow ainda não tem builder para ele; o
// formato é o do chatModify({ clear: true }) do Baileys: índice [clearChat, jid, "1" (apaga também
// as favoritas), "0"], versão 6, coleção regular_high.
func buildClearChat(chat types.JID, lastMessageTimestamp time.Time, lastMessageKey *waCommon.MessageKey) appstate.PatchInfo {
	if lastMessageTimestamp.IsZero() {
		lastMessageTimestamp = time.Now()
	}
	messageRange := &waSyncAction.SyncActionMessageRange{LastMessageTimestamp: proto.Int64(lastMessageTimestamp.Unix())}
	if lastMessageKey != nil {
		messageRange.Messages = []*waSyncAction.SyncActionMessage{{Key: lastMessageKey, Timestamp: proto.Int64(lastMessageTimestamp.Unix())}}
	}
	return appstate.PatchInfo{
		Type: appstate.WAPatchRegularHigh,
		Mutations: []appstate.MutationInfo{{
			Index:   []string{appstate.IndexClearChat, chat.String(), "1", "0"},
			Version: 6,
			Value:   &waSyncAction.SyncActionValue{ClearChatAction: &waSyncAction.ClearChatAction{MessageRange: messageRange}},
		}},
	}
}

func (h *handlers) clearMessages(ctx context.Context, w http.ResponseWriter, t target) (string, error) {
	ts, key := h.store.LastMessageKey(ctx, t.sessionID, t.chatID)
	if err := t.wa.SendAppState(ctx, buildClearChat(t.jid, ts, key)); err != nil {
		return "chat_clear_failed", err
	}
	if err := h.store.ClearMessages(ctx, t.sessionID, t.chatID); err != nil {
		return "chat_clear_failed", err
	}
	common.OK(w, "result", true)
	return "", nil
}

// ---- visto e presença ----

func (h *handlers) sendSeen(ctx context.Context, w http.ResponseWriter, t target) (string, error) {
	batches, err := h.store.PendingReads(ctx, t.sessionID, t.chatID)
	if err != nil {
		return "chat_send_seen_failed", err
	}
	now := h.store.Now()
	for _, batch := range batches {
		// Um recibo por remetente: é a regra do MarkRead em grupo.
		if err := t.wa.MarkRead(ctx, batch.IDs, now, batch.Chat, batch.Sender); err != nil {
			return "chat_send_seen_failed", err
		}
	}
	if err := h.store.MarkChatRead(ctx, t.sessionID, t.chatID); err != nil {
		return "chat_send_seen_failed", err
	}
	common.OK(w, "result", true)
	return "", nil
}
