package messaging

import (
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	waEvents "go.mau.fi/whatsmeow/types/events"

	"floume/wwebjs-whatsmeow/internal/events"
	"floume/wwebjs-whatsmeow/internal/serialize"
)

// Pontos de integração com o chatstore (internal/chatstore), que guarda a lista de conversas e a cópia
// das mensagens que o fetchMessages lê. Regra: cada webhook tem um publicador só.
//   - `message`/`message_create` (inclusive do histórico) e `media`: este motor.
//   - `history_ready`: o chatstore (DisableHistoryReady aqui).
//   - O chatstore lê mensagens guardadas pelo StoredSerializer, com o mesmo formato do webhook.
//   - O que a API envia, edita ou apaga chega ao chatstore pelo OnOwnMessage (o whatsmeow não devolve
//     como evento o que este aparelho manda).

// OnOwnMessage registra o hook de mensagem própria: recebe a mensagem que a própria API mandou, no
// formato de evento do whatsmeow. Chamar na montagem, antes de as sessões subirem.
func (s *Service) OnOwnMessage(hook func(sessionID string, evt *waEvents.Message)) {
	s.hooksMu.Lock()
	defer s.hooksMu.Unlock()
	s.ownHooks = append(s.ownHooks, hook)
}

// DisableHistoryReady deixa o `history_ready` para outro publicador (o chatstore). O histórico continua
// guardado aqui e as mensagens novas dentro da janela continuam virando webhook.
func (s *Service) DisableHistoryReady() {
	s.historyReadyOff.Store(true)
}

// notifyOwn avisa os hooks sobre uma mensagem que a API mandou para `chat`.
func (s *Service) notifyOwn(sess *Session, chat types.JID, id string, timestamp time.Time, message *waE2E.Message) {
	s.hooksMu.Lock()
	hooks := append([](func(string, *waEvents.Message)){}, s.ownHooks...)
	s.hooksMu.Unlock()
	if len(hooks) == 0 || message == nil {
		return
	}
	evt := &waEvents.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat: chat, Sender: sess.Me.ToNonAD(), IsFromMe: true, IsGroup: chat.Server == types.GroupServer,
			},
			ID: types.MessageID(id), Timestamp: timestamp,
		},
		Message:    message,
		RawMessage: message,
	}
	for _, hook := range hooks {
		hook(sess.ID, evt)
	}
}

// StoredSerializer devolve o serializador de leitura: monta o JSON do whatsapp-web.js de uma mensagem já
// guardada em outro lugar, sem gravar nada e sem deduplicar. O ack vem de SourceWebMsg.Status (escala do
// WhatsApp = ack do whatsapp-web.js + 1), que é onde o chatstore o põe.
func (s *Service) StoredSerializer() events.MessageSerializer {
	return storedSerializer{s: s}
}

type storedSerializer struct{ s *Service }

func (p storedSerializer) Message(me types.JID, evt *waEvents.Message) (any, bool) {
	if evt == nil {
		return nil, false
	}
	d := classify(evt)
	if d.kind != inboundContent {
		return nil, false
	}
	sctx := serialize.Context{Me: me.ToNonAD()}
	if sess, ok := p.s.sessions.SessionByAccount(me); ok {
		sctx = sess.Context()
	}
	ack := serialize.DefaultAck(d.src.FromMe)
	if web := evt.SourceWebMsg; web != nil && web.Status != nil {
		ack = int(web.GetStatus()) - 1
	}
	return serialize.Serialize(d.src, sctx, ack), true
}

func (p storedSerializer) AckTarget(me types.JID, receipt *waEvents.Receipt, id types.MessageID, ack int) any {
	return events.BasicSerializer{}.AckTarget(me, receipt, id, ack)
}
