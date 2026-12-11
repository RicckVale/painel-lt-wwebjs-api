package messaging

import (
	"context"
	"sync"
	"time"

	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"

	"floume/wwebjs-whatsmeow/internal/events"
	"floume/wwebjs-whatsmeow/internal/msgstore"
	"floume/wwebjs-whatsmeow/internal/serialize"
)

// Um lote de histórico pode trazer milhares de mensagens numa transação só.
const historyStoreTimeout = 2 * time.Minute

type historyBatch struct {
	syncType string
	chats    int
	messages int
	isLatest bool
	timer    *time.Timer
}

// isConversation diz se o JID é uma conversa de pessoa ou de grupo (status, canais e o resto ficam de fora).
func isConversation(chat types.JID) bool {
	switch chat.Server {
	case types.DefaultUserServer, types.LegacyUserServer, types.HiddenUserServer, types.GroupServer:
		return chat.User != ""
	default:
		return false
	}
}

// withinHistoryWindow aplica BAILEYS_HISTORY_WEBHOOK_MAX_AGE_SECONDS (0 = nunca; negativo = sem limite).
func withinHistoryWindow(maxAgeSeconds int, timestamp int64, now time.Time) bool {
	if maxAgeSeconds < 0 {
		return true
	}
	if maxAgeSeconds == 0 || timestamp <= 0 {
		return false
	}
	return now.Unix()-timestamp <= int64(maxAgeSeconds)
}

// ProcessHistory guarda as mensagens de um lote de histórico e aplica a regra gravada do projeto:
// só vira webhook a mensagem de id novo e dentro da idade máxima. O ingest do CRM trata webhook
// `message` como mensagem ao vivo (chatbot, notificação, lead scoring); o resto do histórico chega
// ao CRM pelo fetchMessages.
func (s *Service) ProcessHistory(sess *Session, data *waHistorySync.HistorySync) {
	if data == nil {
		return
	}
	syncType := data.GetSyncType()
	switch syncType {
	case waHistorySync.HistorySync_INITIAL_BOOTSTRAP, waHistorySync.HistorySync_RECENT,
		waHistorySync.HistorySync_FULL, waHistorySync.HistorySync_ON_DEMAND:
	default:
		// PUSH_NAME, NON_BLOCKING_DATA e INITIAL_STATUS_V3 não trazem mensagens de conversa.
		return
	}

	// Um lote por vez por sessão: lotes grandes não podem intercalar a gravação.
	lock := s.historyLock(sess.ID)
	lock.Lock()
	defer lock.Unlock()

	var recs []msgstore.Record
	chats, total := 0, 0
	for _, conv := range data.GetConversations() {
		chatJID, err := types.ParseJID(conv.GetID())
		if err != nil || !isConversation(chatJID) {
			continue
		}
		chats++
		for _, item := range conv.GetMessages() {
			web := item.GetMessage()
			if web == nil {
				continue
			}
			total++
			evt, err := sess.Client.ParseWebMessage(chatJID, web)
			if err != nil || evt == nil {
				continue
			}
			d := classify(evt)
			if d.kind != inboundContent {
				continue
			}
			ack := serialize.DefaultAck(d.src.FromMe)
			if d.src.FromMe && web.Status != nil {
				// WebMessageInfo: ERROR=0 PENDING=1 SERVER_ACK=2 DELIVERY_ACK=3 READ=4 PLAYED=5.
				ack = int(web.GetStatus()) - 1
			}
			// Um registro inválido derrubaria a transação do lote inteiro.
			if rec := record(sess, d.src, ack); rec.ChatID != "" {
				recs = append(recs, rec)
			}
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), historyStoreTimeout)
	fresh, err := s.store.InsertMany(ctx, recs)
	cancel()
	if err != nil {
		// Sem saber quais ids são novos, nada vira webhook: repetir histórico como "ao vivo" é pior.
		s.log.Error().Err(err).Str("sessionId", sess.ID).Msg("Falha ao guardar o histórico")
	} else {
		s.publishFreshHistory(sess, recs, fresh)
	}

	if syncType != waHistorySync.HistorySync_ON_DEMAND && !s.historyReadyOff.Load() {
		s.collectHistoryReady(sess, syncType.String(), chats, total, data.GetProgress() >= 100)
	}
}

func (s *Service) publishFreshHistory(sess *Session, recs []msgstore.Record, fresh []bool) {
	maxAge := s.cfg.HistoryWebhookMaxAgeSeconds
	if maxAge == 0 {
		return
	}
	now := s.now()
	for i := range recs {
		rec := recs[i]
		if !fresh[i] || !withinHistoryWindow(maxAge, rec.Source.Timestamp, now) {
			continue
		}
		msg := serialize.Serialize(rec.Source, sess.Context(), rec.Ack)
		if rec.Source.FromMe {
			sess.Publish(events.MessageCreate, events.MessageData{Message: msg})
			continue
		}
		sess.Publish(events.Message, events.MessageData{Message: msg})
		s.publishMedia(sess, rec, msg)
	}
}

func (s *Service) historyLock(sessionID string) *sync.Mutex {
	s.historyMu.Lock()
	defer s.historyMu.Unlock()
	lock, ok := s.historyLocks[sessionID]
	if !ok {
		lock = &sync.Mutex{}
		s.historyLocks[sessionID] = lock
	}
	return lock
}

// collectHistoryReady soma os lotes e publica um `history_ready` (com contagens) depois de
// HistoryReadyDebounce sem lote novo. O CRM usa o evento só como gatilho para buscar chats e mensagens.
func (s *Service) collectHistoryReady(sess *Session, syncType string, chats, messages int, isLatest bool) {
	s.historyMu.Lock()
	batch, ok := s.historyBatches[sess.ID]
	if !ok {
		batch = &historyBatch{}
		s.historyBatches[sess.ID] = batch
	}
	batch.syncType, batch.isLatest = syncType, isLatest
	batch.chats += chats
	batch.messages += messages
	if batch.timer != nil {
		batch.timer.Stop()
		batch.timer = nil
	}
	if s.cfg.HistoryReadyDebounce <= 0 {
		delete(s.historyBatches, sess.ID)
		s.historyMu.Unlock()
		publishHistoryReady(sess, batch)
		return
	}
	batch.timer = time.AfterFunc(s.cfg.HistoryReadyDebounce, func() {
		s.historyMu.Lock()
		current, ok := s.historyBatches[sess.ID]
		if !ok || current != batch {
			s.historyMu.Unlock()
			return
		}
		delete(s.historyBatches, sess.ID)
		s.historyMu.Unlock()
		publishHistoryReady(sess, batch)
	})
	s.historyMu.Unlock()
}

func publishHistoryReady(sess *Session, batch *historyBatch) {
	sess.Publish(events.HistoryReady, events.HistoryReadyData{
		SyncType: batch.syncType, IsLatest: batch.isLatest, Chats: batch.chats, Messages: batch.messages,
	})
}

func (s *Service) dropHistoryBatch(sessionID string) {
	s.historyMu.Lock()
	defer s.historyMu.Unlock()
	if batch, ok := s.historyBatches[sessionID]; ok {
		if batch.timer != nil {
			batch.timer.Stop()
		}
		delete(s.historyBatches, sessionID)
	}
}
