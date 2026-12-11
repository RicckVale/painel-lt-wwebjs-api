package chatstore

import (
	"context"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	waEvents "go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"floume/wwebjs-whatsmeow/internal/events"
)

// Event reconstrói o evento do whatsmeow a partir da mensagem guardada, para passar pelo mesmo
// serializador das mensagens ao vivo.
//
// O ack guardado viaja em SourceWebMsg.Status (escala do WhatsApp = ack do whatsapp-web.js + 1): é de
// onde o serializador completo deve ler o ack de uma mensagem que veio do store.
func (m *StoredMessage) Event() *waEvents.Message {
	evt := &waEvents.Message{Info: m.Info, RawMessage: m.Raw}
	evt.UnwrapRaw()
	status := waWeb.WebMessageInfo_Status(m.Ack + 1)
	evt.SourceWebMsg = &waWeb.WebMessageInfo{Status: &status}
	return evt
}

// Key devolve a chave da mensagem no formato do protocolo (usada nos patches de app-state).
func (m *StoredMessage) Key() *waCommon.MessageKey {
	key := &waCommon.MessageKey{
		RemoteJID: proto.String(m.Info.Chat.ToNonAD().String()),
		FromMe:    proto.Bool(m.FromMe),
		ID:        proto.String(m.ID),
	}
	if IsGroupJID(m.Info.Chat) && !m.FromMe && !m.Info.Sender.IsEmpty() {
		key.Participant = proto.String(m.Info.Sender.ToNonAD().String())
	}
	return key
}

// serialize devolve a mensagem no JSON do whatsapp-web.js; ok=false quando o serializador a descarta.
//
// O telefone alternativo é completado de novo na leitura: mensagem guardada quando só se conhecia o LID
// passa a sair pelo telefone assim que o mapa aparece, junto com a conversa.
func (s *Service) serialize(ctx context.Context, sc SessionContext, m *StoredMessage) (any, bool) {
	evt := m.Event()
	fillAlternates(ctx, sc, evt, canonicalJID(ctx, sc, evt.Info.Chat, messageAlt(evt.Info)))
	msg, ok := s.currentSerializer().Message(sc.Me(), evt)
	if !ok {
		return nil, false
	}
	// O serializador básico não conhece o ack guardado: fromMe sai sempre como 1.
	if basic, isBasic := msg.(events.BasicMessage); isBasic {
		basic.Ack = m.Ack
		basic.Data.Ack = m.Ack
		return basic, true
	}
	return msg, true
}

func (s *Service) serializeAll(ctx context.Context, sc SessionContext, list []*StoredMessage) []any {
	out := make([]any, 0, len(list))
	for _, m := range list {
		if msg, ok := s.serialize(ctx, sc, m); ok {
			out = append(out, msg)
		}
	}
	return out
}

// ParseMessageID extrai o id da mensagem de um id serializado do whatsapp-web.js
// (`<fromMe>_<remote>_<id>[_<participant>]`). Id simples volta como veio.
func ParseMessageID(serialized string) string {
	raw := strings.TrimSpace(serialized)
	parts := strings.Split(raw, "_")
	if len(parts) >= 3 && (parts[0] == "true" || parts[0] == "false") {
		return parts[2]
	}
	return raw
}

// FetchOptions são os searchOptions de POST /chat/fetchMessages.
type FetchOptions struct {
	// Limit > 0 devolve só as mais novas.
	Limit     int
	FromMe    *bool
	Since     *int64
	MessageID string
}

// FetchMessages devolve as mensagens guardadas da conversa, da mais antiga para a mais nova.
// Com limit maior que o que há guardado, pede o histórico ao celular, espera até o timeout e responde
// com o que tiver. Falha ou demora do pedido não é erro: devolve o que já está guardado.
func (s *Service) FetchMessages(ctx context.Context, sessionID, chatID string, opts FetchOptions) ([]any, error) {
	sc, err := s.session(sessionID)
	if err != nil {
		return nil, err
	}
	parsed, ok := ParseChatID(chatID)
	if !ok || !isStoredChat(parsed) {
		return nil, ErrChatNotFound
	}
	_, canonical := s.canonicalChat(ctx, sc, parsed, types.EmptyJID)
	limit := opts.Limit
	if limit > s.cfg.StoreMaxMessagesPerChat {
		limit = s.cfg.StoreMaxMessagesPerChat
	}
	filter := messageFilter{FromMe: opts.FromMe, Since: opts.Since, MsgID: ParseMessageID(opts.MessageID), Limit: max(limit, 0)}
	read := func() ([]any, error) {
		list, err := listMessages(ctx, s.db, sessionID, canonical, filter)
		if err != nil {
			return nil, err
		}
		return s.serializeAll(ctx, sc, list), nil
	}
	out, err := read()
	if err != nil {
		return nil, err
	}
	if filter.MsgID == "" && limit > 0 && len(out) < limit && sc.Connected() {
		if _, err := s.SyncHistory(ctx, sessionID, chatID, SyncOptions{Count: limit}); err != nil {
			s.log.Warn().Err(err).Str("sessionId", sessionID).Msg("fetchMessages sem histórico extra")
		}
		return read()
	}
	return out, nil
}

// SearchOptions são as opções de POST /client/searchMessages.
type SearchOptions struct {
	ChatID string
	Limit  int
	Page   int
}

const (
	defaultSearchLimit = 50
	maxSearchLimit     = 500
)

// SearchMessages procura texto nas mensagens guardadas (da mais nova para a mais antiga).
func (s *Service) SearchMessages(ctx context.Context, sessionID, query string, opts SearchOptions) ([]any, error) {
	sc, err := s.session(sessionID)
	if err != nil {
		return nil, err
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	limit = min(limit, maxSearchLimit)
	page := max(opts.Page, 1)
	chatID := ""
	if opts.ChatID != "" {
		parsed, ok := ParseChatID(opts.ChatID)
		if !ok {
			return []any{}, nil
		}
		_, chatID = s.canonicalChat(ctx, sc, parsed, types.EmptyJID)
	}
	list, err := searchMessages(ctx, s.db, sessionID, chatID, query, limit, (page-1)*limit)
	if err != nil {
		return nil, err
	}
	return s.serializeAll(ctx, sc, list), nil
}

// Message devolve a mensagem guardada (para reply, forward e download da fatia de mensagens).
// chatID vazio procura o id em todas as conversas da sessão.
func (s *Service) Message(ctx context.Context, sessionID, chatID, messageID string) (*StoredMessage, error) {
	sc, err := s.session(sessionID)
	if err != nil {
		return nil, err
	}
	id := ParseMessageID(messageID)
	if id == "" {
		return nil, nil
	}
	if parsed, ok := ParseChatID(chatID); ok {
		_, canonical := s.canonicalChat(ctx, sc, parsed, types.EmptyJID)
		if m, err := getMessage(ctx, s.db, sessionID, canonical, id); err != nil || m != nil {
			return m, err
		}
	}
	return findMessageByID(ctx, s.db, sessionID, id)
}

// LastMessageKey devolve o horário e a chave da última mensagem guardada da conversa (zero e nil se
// não houver). Os patches de arquivar, marcar como não lida, limpar e apagar pedem essa referência.
func (s *Service) LastMessageKey(ctx context.Context, sessionID, chatID string) (time.Time, *waCommon.MessageKey) {
	last, err := lastMessage(ctx, s.db, sessionID, chatID)
	if err != nil || last == nil {
		return time.Time{}, nil
	}
	return time.Unix(last.Timestamp, 0), last.Key()
}

// ReadBatch é um grupo de mensagens não lidas do mesmo remetente (o MarkRead do whatsmeow exige isso).
type ReadBatch struct {
	Chat   types.JID
	Sender types.JID
	IDs    []types.MessageID
	// Timestamp é o horário da mensagem mais nova do grupo.
	Timestamp time.Time
}

// PendingReads devolve as últimas 20 mensagens recebidas e ainda não marcadas como lidas, por remetente.
func (s *Service) PendingReads(ctx context.Context, sessionID, chatID string) ([]ReadBatch, error) {
	list, err := unreadMessages(ctx, s.db, sessionID, chatID, 20)
	if err != nil {
		return nil, err
	}
	var out []ReadBatch
	index := map[string]int{}
	for _, m := range list {
		sender := types.EmptyJID
		if IsGroupJID(m.Info.Chat) {
			sender = m.Info.Sender.ToNonAD()
		}
		key := sender.String()
		i, ok := index[key]
		if !ok {
			i = len(out)
			index[key] = i
			out = append(out, ReadBatch{Chat: m.Info.Chat.ToNonAD(), Sender: sender})
		}
		out[i].IDs = append(out[i].IDs, types.MessageID(m.ID))
		if ts := time.Unix(m.Timestamp, 0); ts.After(out[i].Timestamp) {
			out[i].Timestamp = ts
		}
	}
	return out, nil
}

// MarkChatRead marca as mensagens da conversa como lidas e zera o contador.
func (s *Service) MarkChatRead(ctx context.Context, sessionID, chatID string) error {
	if err := markMessagesRead(ctx, s.db, sessionID, chatID); err != nil {
		return err
	}
	zero := 0
	return upsertChat(ctx, s.db, sessionID, chatID, ChatPatch{UnreadCount: &zero})
}

// MarkChatUnread marca a conversa como não lida (contador no mínimo 1).
func (s *Service) MarkChatUnread(ctx context.Context, sessionID, chatID string) error {
	prev, _, err := getChat(ctx, s.db, sessionID, chatID)
	if err != nil {
		return err
	}
	unread := max(prev.UnreadCount, 1)
	return upsertChat(ctx, s.db, sessionID, chatID, ChatPatch{UnreadCount: &unread})
}
