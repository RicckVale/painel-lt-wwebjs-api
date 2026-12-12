package chatstore

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"time"

	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	waEvents "go.mau.fi/whatsmeow/types/events"

	"floume/wwebjs-whatsmeow/internal/events"
)

const (
	historyTimeout = 5 * time.Minute
	// Teto de mensagens por pedido de histórico sob demanda (o recomendado pelo whatsmeow é 50).
	maxHistoryCount     = 500
	defaultHistoryCount = 50
)

type historyBatch struct {
	syncType string
	chats    int
	messages int
}

type onDemandResult struct {
	syncType string
	progress *uint32
	received int
}

type onDemandWaiter struct {
	chatID    string
	requestID string
	ch        chan *onDemandResult
	done      bool
}

// resolve entrega o resultado uma vez. Chamar com sessionState.mu travado.
func (w *onDemandWaiter) resolve(r *onDemandResult) {
	if w.done {
		return
	}
	w.done = true
	w.ch <- r
}

func (s *Service) onConnected(sc SessionContext) {
	// Cada conexão aberta abre um lote: os blocos de histórico que chegarem viram um history_ready só.
	st := s.state(sc.SessionID())
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.batch == nil {
		st.batch = &historyBatch{}
	}
}

type historyMessage struct {
	evt *waEvents.Message
	ack int
}

type historyChat struct {
	chatID   string
	patch    ChatPatch
	messages []historyMessage
}

func parseOptionalJID(raw string) types.JID {
	if raw == "" {
		return types.EmptyJID
	}
	parsed, err := types.ParseJID(raw)
	if err != nil {
		return types.EmptyJID
	}
	return parsed
}

func conversationPatch(conv *waHistorySync.Conversation) ChatPatch {
	var p ChatPatch
	if name := conv.GetName(); name != "" {
		p.Name = &name
	}
	if conv.UnreadCount != nil {
		unread := int(conv.GetUnreadCount())
		p.UnreadCount = &unread
	}
	if conv.GetMarkedAsUnread() && (p.UnreadCount == nil || *p.UnreadCount == 0) {
		one := 1
		p.UnreadCount = &one
	}
	if conv.ConversationTimestamp != nil {
		ts := int64(conv.GetConversationTimestamp())
		p.Timestamp = &ts
	} else if conv.LastMsgTimestamp != nil {
		ts := int64(conv.GetLastMsgTimestamp())
		p.Timestamp = &ts
	}
	if conv.Archived != nil {
		archived := conv.GetArchived()
		p.Archived = &archived
	}
	if conv.Pinned != nil {
		pinned := int64(conv.GetPinned())
		p.Pinned = &pinned
	}
	if conv.MuteEndTime != nil {
		end := int64(conv.GetMuteEndTime())
		end = muteEndSeconds(end != 0, end)
		p.MuteEnd = &end
	}
	return p
}

// onHistorySync grava um bloco de histórico que o celular mandou (pareamento, reconexão ou pedido sob demanda).
func (s *Service) onHistorySync(sc SessionContext, evt *waEvents.HistorySync) {
	data := evt.Data
	if data == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), historyTimeout)
	defer cancel()
	sessionID := sc.SessionID()
	typeName := data.GetSyncType().String()

	// 1. Tudo que depende do whatsmeow (parse e mapa LID) fica fora da transação de escrita.
	var chats []historyChat
	totalMessages := 0
	for _, conv := range data.GetConversations() {
		chatJID, err := types.ParseJID(conv.GetID())
		if err != nil || !isStoredChat(chatJID) {
			continue
		}
		alt := parseOptionalJID(conv.GetPnJID())
		if alt.IsEmpty() {
			alt = parseOptionalJID(conv.GetLidJID())
		}
		canonical, chatID := s.canonicalChat(ctx, sc, chatJID, alt)
		entry := historyChat{chatID: chatID, patch: conversationPatch(conv)}
		totalMessages += len(conv.GetMessages())
		for _, item := range conv.GetMessages() {
			web := item.GetMessage()
			if web.GetKey().GetID() == "" {
				continue
			}
			parsed, err := sc.ParseWebMessage(chatJID, web)
			if err != nil || parsed == nil || parsed.Message == nil {
				continue
			}
			if parsed.Message.GetProtocolMessage() != nil || !hasContent(parsed.Message) {
				continue
			}
			fillAlternates(ctx, sc, parsed, canonical)
			ack := events.AckPending
			if web.Status != nil {
				// Escala do WhatsApp (ERROR 0 … PLAYED 5) = ack do whatsapp-web.js + 1.
				ack = int(web.GetStatus()) - 1
			} else if parsed.Info.IsFromMe {
				ack = events.AckServer
			}
			entry.messages = append(entry.messages, historyMessage{evt: parsed, ack: ack})
		}
		chats = append(chats, entry)
	}

	// 2. Uma transação por bloco.
	var fresh []*waEvents.Message
	chatIDs := make(map[string]struct{}, len(chats))
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		fresh = fresh[:0]
		for _, chat := range chats {
			chatIDs[chat.chatID] = struct{}{}
			if err := upsertChat(ctx, tx, sessionID, chat.chatID, chat.patch); err != nil {
				return err
			}
			var newest int64
			added := false
			for _, m := range chat.messages {
				known, err := putMessage(ctx, tx, sessionID, chat.chatID, m.evt, m.ack, bodyOf(m.evt.Message))
				if err != nil {
					return err
				}
				newest = max(newest, m.evt.Info.Timestamp.Unix())
				if !known {
					added = true
					fresh = append(fresh, m.evt)
				}
			}
			if len(chat.messages) > 0 {
				if err := touchChat(ctx, tx, sessionID, chat.chatID, newest); err != nil {
					return err
				}
			}
			if added {
				if err := pruneMessages(ctx, tx, sessionID, chat.chatID, s.cfg.StoreMaxMessagesPerChat); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		s.log.Error().Err(err).Str("sessionId", sessionID).Str("syncType", typeName).Msg("Falha ao gravar bloco de histórico")
		return
	}
	s.log.Debug().Str("sessionId", sessionID).Str("syncType", typeName).Int("chats", len(chats)).
		Int("messages", totalMessages).Int("fresh", len(fresh)).Msg("Bloco de histórico gravado")

	switch data.GetSyncType() {
	case waHistorySync.HistorySync_ON_DEMAND:
		s.resolveOnDemand(sessionID, evt.Notification.GetPeerDataRequestSessionID(), chatIDs, &onDemandResult{
			syncType: typeName, progress: data.Progress, received: len(fresh),
		})
	case waHistorySync.HistorySync_INITIAL_BOOTSTRAP, waHistorySync.HistorySync_RECENT, waHistorySync.HistorySync_FULL:
		s.collectHistoryReady(sc, typeName, len(chats), totalMessages)
	}
	s.publishHistoryMessages(sc, fresh)
}

// collectHistoryReady junta os blocos de uma conexão em um history_ready só (mesma regra do Node):
// o primeiro bloco depois do pareamento sai na hora com isLatest=true; nos demais casos o evento sai
// depois de BAILEYS_HISTORY_READY_DEBOUNCE_MS sem bloco novo. Bloco fora de lote não gera evento.
func (s *Service) collectHistoryReady(sc SessionContext, syncType string, chats, messages int) {
	st := s.state(sc.SessionID())
	st.mu.Lock()
	isLatest := st.firstHistory
	st.firstHistory = false
	batch := st.batch
	if batch == nil {
		st.mu.Unlock()
		if isLatest {
			sc.Publish(events.HistoryReady, events.HistoryReadyData{SyncType: syncType, IsLatest: true, Chats: chats, Messages: messages})
		}
		return
	}
	batch.syncType = syncType
	batch.chats += chats
	batch.messages += messages
	if st.batchTimer != nil {
		st.batchTimer.Stop()
		st.batchTimer = nil
	}
	if !isLatest {
		st.batchTimer = time.AfterFunc(s.cfg.HistoryReadyDebounce, func() { s.flushHistoryBatch(sc, st, false) })
		st.mu.Unlock()
		return
	}
	st.mu.Unlock()
	s.flushHistoryBatch(sc, st, true)
}

func (s *Service) flushHistoryBatch(sc SessionContext, st *sessionState, isLatest bool) {
	st.mu.Lock()
	batch := st.batch
	st.batch = nil
	if st.batchTimer != nil {
		st.batchTimer.Stop()
		st.batchTimer = nil
	}
	st.mu.Unlock()
	if batch == nil || batch.syncType == "" {
		return
	}
	// chats e messages são contagens, nunca listas (contrato, seção 2.2).
	sc.Publish(events.HistoryReady, events.HistoryReadyData{
		SyncType: batch.syncType, IsLatest: isLatest, Chats: batch.chats, Messages: batch.messages,
	})
}

// withinWebhookWindow aplica BAILEYS_HISTORY_WEBHOOK_MAX_AGE_SECONDS (0 = nunca; negativo = sem limite).
func withinWebhookWindow(maxAgeSeconds int, ts, now time.Time) bool {
	switch {
	case maxAgeSeconds == 0:
		return false
	case maxAgeSeconds < 0:
		return true
	default:
		return ts.Unix() > 0 && now.Sub(ts) <= time.Duration(maxAgeSeconds)*time.Second
	}
}

// publishHistoryMessages publica como `message` / `message_create` só as mensagens de id novo e dentro
// da janela de idade. O ingest do CRM trata esses webhooks como mensagem ao vivo (chatbot, notificação,
// lead scoring); o restante do histórico chega ao CRM pelo fetchMessages.
func (s *Service) publishHistoryMessages(sc SessionContext, fresh []*waEvents.Message) {
	maxAge := s.cfg.HistoryWebhookMaxAgeSeconds
	if maxAge == 0 || len(fresh) == 0 || s.historyMessagesOff.Load() {
		return
	}
	now := s.now()
	sort.SliceStable(fresh, func(i, j int) bool { return fresh[i].Info.Timestamp.Before(fresh[j].Info.Timestamp) })
	serializer := s.currentSerializer()
	me := sc.Me()
	for _, evt := range fresh {
		if !withinWebhookWindow(maxAge, evt.Info.Timestamp, now) {
			continue
		}
		msg, ok := serializer.Message(me, evt)
		if !ok {
			continue
		}
		if evt.Info.IsFromMe {
			sc.Publish(events.MessageCreate, events.MessageData{Message: msg})
		} else {
			sc.Publish(events.Message, events.MessageData{Message: msg})
		}
	}
}

func (s *Service) resolveOnDemand(sessionID, requestID string, chatIDs map[string]struct{}, result *onDemandResult) {
	st := s.state(sessionID)
	st.mu.Lock()
	defer st.mu.Unlock()
	var match *onDemandWaiter
	for _, w := range st.waiters {
		if !w.done && requestID != "" && w.requestID == requestID {
			match = w
			break
		}
	}
	if match == nil {
		for _, w := range st.waiters {
			if _, same := chatIDs[w.chatID]; same && !w.done {
				match = w
				break
			}
		}
	}
	if match == nil && len(chatIDs) == 0 {
		for _, w := range st.waiters {
			if !w.done {
				match = w
				break
			}
		}
	}
	if match != nil {
		match.resolve(result)
	}
}

// SyncOptions são as opções do pedido de histórico sob demanda.
type SyncOptions struct {
	// Count é quantas mensagens pedir (padrão 50, teto 500).
	Count int
	// Latest pede a página mais recente da conversa em vez das mensagens anteriores à mais antiga guardada.
	Latest bool
	// Timeout é quanto esperar pela resposta do celular; nil usa BAILEYS_HISTORY_ON_DEMAND_TIMEOUT_MS.
	Timeout *time.Duration
}

// reserveHistoryRequest registra um pedido de histórico ao celular na janela da sessão, ou recusa quando o
// intervalo mínimo ou o teto por hora estouram. O chamador segura st.mu.
func (st *sessionState) reserveHistoryRequest(now time.Time, minGap time.Duration, hourlyMax int) bool {
	cutoff := now.Add(-time.Hour)
	kept := st.peerRequests[:0]
	for _, at := range st.peerRequests {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	st.peerRequests = kept
	if n := len(kept); n > 0 {
		if minGap > 0 && now.Sub(kept[n-1]) < minGap {
			return false
		}
		if hourlyMax > 0 && n >= hourlyMax {
			return false
		}
	}
	st.peerRequests = append(st.peerRequests, now)
	return true
}

// releaseHistoryRequest desfaz a reserva de um pedido que não chegou a sair. O chamador segura st.mu.
func (st *sessionState) releaseHistoryRequest(at time.Time) {
	for i := len(st.peerRequests) - 1; i >= 0; i-- {
		if st.peerRequests[i].Equal(at) {
			st.peerRequests = append(st.peerRequests[:i], st.peerRequests[i+1:]...)
			return
		}
	}
}

// SyncHistory pede ao celular mensagens da conversa (HISTORY_SYNC_ON_DEMAND) e espera a resposta até o
// timeout. A resposta chega como HistorySync ON_DEMAND e é gravada por onHistorySync; o fetchMessages
// seguinte já enxerga as mensagens. O mapa devolvido é o corpo da rota syncHistory, igual ao do Node.
func (s *Service) SyncHistory(ctx context.Context, sessionID, chatID string, opts SyncOptions) (map[string]any, error) {
	sc, err := s.session(sessionID)
	if err != nil {
		return nil, err
	}
	if !sc.Connected() {
		return nil, ErrHistoryNotConnected
	}
	parsed, ok := ParseChatID(chatID)
	if !ok || !isStoredChat(parsed) {
		return nil, ErrChatNotFound
	}
	count := opts.Count
	if count <= 0 {
		count = defaultHistoryCount
	}
	count = min(count, maxHistoryCount)
	_, canonical := s.canonicalChat(ctx, sc, parsed, types.EmptyJID)

	var anchor types.MessageInfo
	if !opts.Latest {
		oldest, err := oldestMessage(ctx, s.db, sessionID, canonical)
		if err != nil {
			return nil, err
		}
		if oldest == nil {
			// Sem mensagem guardada não há âncora: o histórico inicial ainda não chegou.
			return map[string]any{"success": true, "message": "history_sync_waiting_initial"}, nil
		}
		anchor = oldest.Info
	}

	st := s.state(sessionID)
	now := s.now()
	st.mu.Lock()
	cooldowns := st.cooldownOlder
	if opts.Latest {
		cooldowns = st.cooldownLatest
	}
	last, hadLast := cooldowns[canonical]
	if s.historyCooldown > 0 && hadLast && now.Sub(last) < s.historyCooldown {
		st.mu.Unlock()
		return map[string]any{"success": true, "pending": false, "reason": "history_sync_cooldown", "message": "history_sync_cooldown"}, nil
	}
	if !st.reserveHistoryRequest(now, s.historyMinGap, s.historyHourlyMax) {
		st.mu.Unlock()
		s.log.Warn().Str("sessionId", sessionID).Msg("pedido de histórico ao celular barrado pelo teto da sessão")
		return map[string]any{"success": true, "pending": false, "reason": "history_sync_cooldown", "message": "history_sync_cooldown", "scope": "session"}, nil
	}
	if opts.Latest {
		// Âncora que não existe, com o horário de agora: o celular devolve a página mais recente.
		anchor = types.MessageInfo{
			MessageSource: types.MessageSource{Chat: parsed, IsGroup: IsGroupJID(parsed)},
			ID:            types.MessageID(fmt.Sprintf("FLOUME_LATEST_%d", now.UnixNano())),
			Timestamp:     now,
		}
	}
	waiter := &onDemandWaiter{chatID: canonical, ch: make(chan *onDemandResult, 1)}
	st.waiters = append(st.waiters, waiter)
	cooldowns[canonical] = now
	st.mu.Unlock()

	removeWaiter := func() {
		st.mu.Lock()
		defer st.mu.Unlock()
		waiter.done = true
		for i, w := range st.waiters {
			if w == waiter {
				st.waiters = append(st.waiters[:i], st.waiters[i+1:]...)
				break
			}
		}
	}

	resp, err := sc.SendPeerMessage(ctx, sc.BuildHistorySyncRequest(&anchor, count))
	if err != nil {
		removeWaiter()
		st.mu.Lock()
		if hadLast {
			cooldowns[canonical] = last
		} else {
			delete(cooldowns, canonical)
		}
		st.releaseHistoryRequest(now)
		st.mu.Unlock()
		return nil, err
	}
	requestID := string(resp.ID)
	st.mu.Lock()
	waiter.requestID = requestID
	st.mu.Unlock()

	timeout := s.cfg.HistoryOnDemandTimeout
	if opts.Timeout != nil {
		timeout = *opts.Timeout
	}
	var result *onDemandResult
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case result = <-waiter.ch:
		case <-timer.C:
		case <-ctx.Done():
		}
	} else {
		select {
		case result = <-waiter.ch:
		default:
		}
	}
	removeWaiter()

	var requestIDValue any
	if requestID != "" {
		requestIDValue = requestID
	}
	if result == nil {
		// Pedido aceito; a resposta do celular ainda não chegou (o store recebe quando chegar).
		return map[string]any{
			"success": true, "syncType": "ON_DEMAND", "progress": nil, "isLatest": false,
			"pending": true, "requestId": requestIDValue, "count": count,
		}, nil
	}
	var progress any
	if result.progress != nil {
		progress = *result.progress
	}
	return map[string]any{
		"success": true, "syncType": result.syncType, "progress": progress, "isLatest": nil,
		"received": result.received, "requestId": requestIDValue, "count": count,
	}, nil
}
