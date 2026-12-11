package chatstore

import (
	"context"
	"database/sql"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	waEvents "go.mau.fi/whatsmeow/types/events"

	"floume/wwebjs-whatsmeow/internal/events"
	"floume/wwebjs-whatsmeow/internal/jid"
)

const eventTimeout = 30 * time.Second

// ChatEventData é o payload dos eventos de conversa (unread_count, chat_archived, chat_muted, chat_pinned…).
// O ingest do CRM lê data.id._serialized (ou data.chatId).
type ChatEventData struct {
	ID             *jid.WID `json:"id"`
	ChatID         string   `json:"chatId"`
	UnreadCount    *int     `json:"unreadCount,omitempty"`
	Archived       *bool    `json:"archived,omitempty"`
	CurrState      *bool    `json:"currState,omitempty"`
	PrevState      *bool    `json:"prevState,omitempty"`
	IsMuted        *bool    `json:"isMuted,omitempty"`
	MuteExpiration *int64   `json:"muteExpiration,omitempty"`
	Pinned         *bool    `json:"pinned,omitempty"`
}

// GroupNotification é o payload de group_join, group_leave e group_admin_changed.
type GroupNotification struct {
	ID           GroupNotificationID `json:"id"`
	ChatID       string              `json:"chatId"`
	Author       string              `json:"author,omitempty"`
	Type         string              `json:"type"`
	RecipientIDs []string            `json:"recipientIds"`
	Timestamp    int64               `json:"timestamp"`
}

type GroupNotificationID struct {
	Remote     string `json:"remote"`
	Serialized string `json:"_serialized"`
}

func chatEvent(chatJID types.JID, chatID string) ChatEventData {
	return ChatEventData{ID: jid.ToWID(chatJID), ChatID: chatID}
}

// HandleEvent recebe os eventos do whatsmeow de uma sessão (hook registrado em For) e mantém o store.
// Roda dentro da fila de eventos do cliente: só faz gravação local e publicação assíncrona.
func (s *Service) HandleEvent(sc SessionContext, raw any) {
	if history, ok := raw.(*waEvents.HistorySync); ok {
		s.onHistorySync(sc, history)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), eventTimeout)
	defer cancel()
	var err error
	switch evt := raw.(type) {
	case *waEvents.Message:
		err = s.onMessage(ctx, sc, evt)
	case *waEvents.Receipt:
		err = s.onReceipt(ctx, sc, evt)
	case *waEvents.Connected:
		s.onConnected(sc)
	case *waEvents.PairSuccess:
		// Credencial nova: o que estava guardado para este sessionId era de outro pareamento.
		err = s.PurgeSession(ctx, sc.SessionID())
		st := s.state(sc.SessionID())
		st.mu.Lock()
		st.firstHistory = true
		st.mu.Unlock()
	case *waEvents.LoggedOut:
		err = s.PurgeSession(ctx, sc.SessionID())
	case *waEvents.Archive:
		err = s.onArchive(ctx, sc, evt)
	case *waEvents.Pin:
		err = s.onPin(ctx, sc, evt)
	case *waEvents.Mute:
		err = s.onMute(ctx, sc, evt)
	case *waEvents.MarkChatAsRead:
		err = s.onMarkChatAsRead(ctx, sc, evt)
	case *waEvents.DeleteChat:
		_, chatID := s.canonicalChat(ctx, sc, evt.JID, types.EmptyJID)
		err = deleteChat(ctx, s.db, sc.SessionID(), chatID)
	case *waEvents.ClearChat:
		_, chatID := s.canonicalChat(ctx, sc, evt.JID, types.EmptyJID)
		err = clearChatMessages(ctx, s.db, sc.SessionID(), chatID)
	case *waEvents.JoinedGroup:
		err = s.onJoinedGroup(ctx, sc, evt)
	case *waEvents.GroupInfo:
		err = s.onGroupInfo(ctx, sc, evt)
	}
	if err != nil {
		s.log.Error().Err(err).Str("sessionId", sc.SessionID()).Msgf("Falha ao gravar evento %T no store", raw)
	}
}

func isStoredChat(chat types.JID) bool {
	return chat.Server != types.BroadcastServer && chat.Server != types.NewsletterServer && !chat.IsEmpty()
}

// fillAlternates completa o endereço alternativo (telefone) quando a mensagem só traz o LID e o telefone
// é conhecido. Assim o serializador devolve a mensagem guardada com o mesmo id de conversa (@c.us).
func fillAlternates(ctx context.Context, dir Directory, evt *waEvents.Message, canonical types.JID) {
	info := &evt.Info
	if info.Chat.Server == types.HiddenUserServer && IsUserJID(canonical) {
		if info.IsFromMe && info.RecipientAlt.IsEmpty() {
			info.RecipientAlt = canonical
		}
		if !info.IsFromMe && info.SenderAlt.IsEmpty() {
			info.SenderAlt = canonical
		}
	}
	if IsGroupJID(info.Chat) && info.Sender.Server == types.HiddenUserServer && info.SenderAlt.IsEmpty() {
		if pn, ok := dir.PNForLID(ctx, info.Sender.ToNonAD()); ok {
			info.SenderAlt = pn.ToNonAD()
		}
	}
}

// messageAlt é o endereço alternativo da conversa de uma mensagem 1:1.
func messageAlt(info types.MessageInfo) types.JID {
	if IsGroupJID(info.Chat) {
		return types.EmptyJID
	}
	if info.IsFromMe {
		return info.RecipientAlt
	}
	return info.SenderAlt
}

func (s *Service) onMessage(ctx context.Context, sc SessionContext, evt *waEvents.Message) error {
	if evt.Message == nil || evt.Info.ID == "" || !isStoredChat(evt.Info.Chat) {
		return nil
	}
	sessionID := sc.SessionID()
	canonical, chatID := s.canonicalChat(ctx, sc, evt.Info.Chat, messageAlt(evt.Info))

	if pm := evt.Message.GetProtocolMessage(); pm != nil {
		target := pm.GetKey().GetID()
		if target == "" {
			return nil
		}
		switch pm.GetType() {
		case waE2E.ProtocolMessage_REVOKE:
			return deleteMessage(ctx, s.db, sessionID, chatID, target)
		case waE2E.ProtocolMessage_MESSAGE_EDIT:
			if edited := pm.GetEditedMessage(); edited != nil {
				return replaceMessageContent(ctx, s.db, sessionID, chatID, target, edited, bodyOf(edited))
			}
		}
		return nil
	}
	if !hasContent(evt.Message) {
		return nil
	}

	stored := *evt
	fillAlternates(ctx, sc, &stored, canonical)
	ack := events.AckPending
	if stored.Info.IsFromMe {
		ack = events.AckServer
	}
	known, err := s.saveMessage(ctx, s.db, sessionID, chatID, &stored, ack)
	if err != nil {
		return err
	}
	// Só mensagem nova, recebida ao vivo, conta como não lida. O que veio de pedido de reenvio ou de
	// histórico (SourceWebMsg) não mexe no contador.
	if known || stored.Info.IsFromMe || evt.SourceWebMsg != nil {
		return nil
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE floume_chats SET unread_count = unread_count + 1 WHERE session_id = ? AND chat_id = ?`,
		sessionID, chatID); err != nil {
		return err
	}
	chat, _, err := getChat(ctx, s.db, sessionID, chatID)
	if err != nil {
		return err
	}
	data := chatEvent(canonical, chatID)
	data.UnreadCount = &chat.UnreadCount
	sc.Publish(events.UnreadCount, data)
	return nil
}

// saveMessage grava a mensagem, avança o horário da conversa e aplica o teto de mensagens por conversa.
func (s *Service) saveMessage(ctx context.Context, q querier, sessionID, chatID string, evt *waEvents.Message, ack int) (known bool, err error) {
	known, err = putMessage(ctx, q, sessionID, chatID, evt, ack, bodyOf(evt.Message))
	if err != nil {
		return false, err
	}
	if err := touchChat(ctx, q, sessionID, chatID, evt.Info.Timestamp.Unix()); err != nil {
		return known, err
	}
	if !known {
		err = pruneMessages(ctx, q, sessionID, chatID, s.cfg.StoreMaxMessagesPerChat)
	}
	return known, err
}

// StoreMessage guarda uma mensagem que não passa pelos eventos do whatsmeow: a que a própria API enviou
// (SendMessage não gera events.Message). A fatia de mensagens chama isto depois de cada envio, para a
// mensagem aparecer no fetchMessages e servir de alvo para reply, forward e download.
func (s *Service) StoreMessage(ctx context.Context, sessionID string, evt *waEvents.Message) error {
	sc, err := s.session(sessionID)
	if err != nil {
		return err
	}
	if evt == nil || evt.Info.ID == "" || !isStoredChat(evt.Info.Chat) {
		return nil
	}
	stored := *evt
	if stored.Message == nil && stored.RawMessage != nil {
		stored.UnwrapRaw()
	}
	if !hasContent(stored.Message) {
		return nil
	}
	canonical, chatID := s.canonicalChat(ctx, sc, stored.Info.Chat, messageAlt(stored.Info))
	fillAlternates(ctx, sc, &stored, canonical)
	ack := events.AckPending
	if stored.Info.IsFromMe {
		ack = events.AckServer
	}
	_, err = s.saveMessage(ctx, s.db, sessionID, chatID, &stored, ack)
	return err
}

func (s *Service) onReceipt(ctx context.Context, sc SessionContext, evt *waEvents.Receipt) error {
	sessionID := sc.SessionID()
	if evt.Type == types.ReceiptTypeReadSelf {
		// Lida em outro aparelho da mesma conta: zera o contador da conversa.
		canonical, chatID := s.canonicalChat(ctx, sc, evt.Chat, types.EmptyJID)
		return s.setRead(ctx, sc, canonical, chatID, true)
	}
	ack, ok := events.AckFromReceipt(evt.Type)
	// Em grupo o recibo é por participante; como no núcleo, só a conversa 1:1 muda o ack.
	if !ok || evt.IsFromMe || evt.IsGroup || ack < 0 {
		return nil
	}
	_, chatID := s.canonicalChat(ctx, sc, evt.Chat, evt.SenderAlt)
	for _, id := range evt.MessageIDs {
		if err := raiseAck(ctx, s.db, sessionID, chatID, string(id), ack); err != nil {
			return err
		}
	}
	return nil
}

// setRead marca a conversa como lida (zera o contador) ou como não lida (contador ≥ 1) e publica
// unread_count quando o número muda.
func (s *Service) setRead(ctx context.Context, sc SessionContext, canonical types.JID, chatID string, read bool) error {
	sessionID := sc.SessionID()
	prev, _, err := getChat(ctx, s.db, sessionID, chatID)
	if err != nil {
		return err
	}
	unread := 0
	if read {
		if err := markMessagesRead(ctx, s.db, sessionID, chatID); err != nil {
			return err
		}
	} else {
		unread = max(prev.UnreadCount, 1)
	}
	if err := upsertChat(ctx, s.db, sessionID, chatID, ChatPatch{UnreadCount: &unread}); err != nil {
		return err
	}
	if unread != prev.UnreadCount {
		data := chatEvent(canonical, chatID)
		data.UnreadCount = &unread
		sc.Publish(events.UnreadCount, data)
	}
	return nil
}

func (s *Service) onArchive(ctx context.Context, sc SessionContext, evt *waEvents.Archive) error {
	canonical, chatID := s.canonicalChat(ctx, sc, evt.JID, types.EmptyJID)
	prev, _, err := getChat(ctx, s.db, sc.SessionID(), chatID)
	if err != nil {
		return err
	}
	archived := evt.Action.GetArchived()
	patch := ChatPatch{Archived: &archived}
	if archived {
		// Arquivar desafixa a conversa (regra do WhatsApp).
		patch.Pinned = new(int64)
	}
	if err := upsertChat(ctx, s.db, sc.SessionID(), chatID, patch); err != nil {
		return err
	}
	// A sincronização completa do app-state repete o estado de todas as conversas: não é novidade para o CRM.
	if evt.FromFullSync || archived == prev.Archived {
		return nil
	}
	data := chatEvent(canonical, chatID)
	data.Archived, data.CurrState, data.PrevState = &archived, &archived, &prev.Archived
	sc.Publish(events.ChatArchived, data)
	return nil
}

func (s *Service) onPin(ctx context.Context, sc SessionContext, evt *waEvents.Pin) error {
	canonical, chatID := s.canonicalChat(ctx, sc, evt.JID, types.EmptyJID)
	prev, _, err := getChat(ctx, s.db, sc.SessionID(), chatID)
	if err != nil {
		return err
	}
	pinned := evt.Action.GetPinned()
	var at int64
	if pinned {
		at = evt.Timestamp.Unix()
		if at <= 0 {
			at = s.now().Unix()
		}
	}
	if err := upsertChat(ctx, s.db, sc.SessionID(), chatID, ChatPatch{Pinned: &at}); err != nil {
		return err
	}
	if evt.FromFullSync || pinned == (prev.Pinned != 0) {
		return nil
	}
	data := chatEvent(canonical, chatID)
	data.Pinned = &pinned
	if pinned {
		sc.Publish(events.ChatPinned, data)
	} else {
		sc.Publish(events.ChatUnpinned, data)
	}
	return nil
}

// muteEndSeconds normaliza o fim do silêncio: -1 = para sempre; milissegundos viram segundos.
func muteEndSeconds(muted bool, end int64) int64 {
	switch {
	case !muted:
		return 0
	case end <= 0:
		return -1
	case end > 1e12:
		return end / 1000
	default:
		return end
	}
}

func isMutedAt(muteEnd int64, now time.Time) bool {
	return muteEnd == -1 || muteEnd > now.Unix()
}

func (s *Service) onMute(ctx context.Context, sc SessionContext, evt *waEvents.Mute) error {
	canonical, chatID := s.canonicalChat(ctx, sc, evt.JID, types.EmptyJID)
	prev, _, err := getChat(ctx, s.db, sc.SessionID(), chatID)
	if err != nil {
		return err
	}
	end := muteEndSeconds(evt.Action.GetMuted(), evt.Action.GetMuteEndTimestamp())
	if err := upsertChat(ctx, s.db, sc.SessionID(), chatID, ChatPatch{MuteEnd: &end}); err != nil {
		return err
	}
	now := s.now()
	muted := isMutedAt(end, now)
	if evt.FromFullSync || muted == isMutedAt(prev.MuteEnd, now) {
		return nil
	}
	data := chatEvent(canonical, chatID)
	data.IsMuted, data.MuteExpiration = &muted, &end
	if muted {
		sc.Publish(events.ChatMuted, data)
	} else {
		sc.Publish(events.ChatUnmuted, data)
	}
	return nil
}

func (s *Service) onMarkChatAsRead(ctx context.Context, sc SessionContext, evt *waEvents.MarkChatAsRead) error {
	canonical, chatID := s.canonicalChat(ctx, sc, evt.JID, types.EmptyJID)
	if evt.FromFullSync {
		// Estado antigo: só guarda "não lida" sem avisar o CRM.
		if !evt.Action.GetRead() {
			return s.withTx(ctx, func(tx *sql.Tx) error {
				prev, _, err := getChat(ctx, tx, sc.SessionID(), chatID)
				if err != nil {
					return err
				}
				unread := max(prev.UnreadCount, 1)
				return upsertChat(ctx, tx, sc.SessionID(), chatID, ChatPatch{UnreadCount: &unread})
			})
		}
		return nil
	}
	return s.setRead(ctx, sc, canonical, chatID, evt.Action.GetRead())
}

// ---- grupos ----

func (s *Service) onJoinedGroup(ctx context.Context, sc SessionContext, evt *waEvents.JoinedGroup) error {
	chatID := chatIDOf(evt.JID)
	s.cacheGroup(sc.SessionID(), &evt.GroupInfo)
	patch := ChatPatch{}
	if evt.Name != "" {
		patch.Name = &evt.Name
	}
	if err := upsertChat(ctx, s.db, sc.SessionID(), chatID, patch); err != nil {
		return err
	}
	author := types.EmptyJID
	if evt.Sender != nil {
		alt := types.EmptyJID
		if evt.SenderPN != nil {
			alt = *evt.SenderPN
		}
		author = canonicalJID(ctx, sc, *evt.Sender, alt)
	}
	s.publishGroupNotification(sc, events.GroupJoin, chatID, author, "add", []types.JID{sc.Me().ToNonAD()})
	return nil
}

func (s *Service) onGroupInfo(ctx context.Context, sc SessionContext, evt *waEvents.GroupInfo) error {
	chatID := chatIDOf(evt.JID)
	s.InvalidateGroup(sc.SessionID(), chatID)
	if evt.Name != nil && evt.Name.Name != "" {
		if err := upsertChat(ctx, s.db, sc.SessionID(), chatID, ChatPatch{Name: &evt.Name.Name}); err != nil {
			return err
		}
	}
	author := types.EmptyJID
	if evt.Sender != nil {
		alt := types.EmptyJID
		if evt.SenderPN != nil {
			alt = *evt.SenderPN
		}
		author = canonicalJID(ctx, sc, *evt.Sender, alt)
	}
	for _, change := range []struct {
		dataType, action string
		users            []types.JID
	}{
		{events.GroupJoin, "add", evt.Join},
		{events.GroupLeave, "remove", evt.Leave},
		{events.GroupAdminChanged, "promote", evt.Promote},
		{events.GroupAdminChanged, "demote", evt.Demote},
	} {
		if len(change.users) == 0 {
			continue
		}
		recipients := make([]types.JID, 0, len(change.users))
		for _, user := range change.users {
			recipients = append(recipients, canonicalJID(ctx, sc, user, types.EmptyJID))
		}
		s.publishGroupNotification(sc, change.dataType, chatID, author, change.action, recipients)
	}
	return nil
}

func (s *Service) publishGroupNotification(sc SessionContext, dataType, chatID string, author types.JID, action string, recipients []types.JID) {
	ids := make([]string, 0, len(recipients))
	for _, r := range recipients {
		if id := chatIDOf(r); id != "" {
			ids = append(ids, id)
		}
	}
	sc.Publish(dataType, events.GroupNotificationData{Notification: GroupNotification{
		ID:           GroupNotificationID{Remote: chatID, Serialized: chatID},
		ChatID:       chatID,
		Author:       chatIDOf(author),
		Type:         action,
		RecipientIDs: ids,
		Timestamp:    s.now().Unix(),
	}})
}
