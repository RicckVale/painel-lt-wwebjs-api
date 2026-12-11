package chatstore

import (
	"context"

	waEvents "go.mau.fi/whatsmeow/types/events"

	"floume/wwebjs-whatsmeow/internal/events"
)

// MessageEngine é a parte do motor de mensagens (internal/messaging) que o chatstore usa.
// O *messaging.Service implementa.
type MessageEngine interface {
	// StoredSerializer serializa mensagem guardada no formato do webhook, sem gravar nada.
	StoredSerializer() events.MessageSerializer
	// OnOwnMessage avisa o que a própria API enviou, editou ou apagou.
	OnOwnMessage(hook func(sessionID string, evt *waEvents.Message))
	// DisableHistoryReady deixa o history_ready com o chatstore.
	DisableHistoryReady()
}

// Link liga o chatstore ao motor de mensagens, com um publicador por webhook:
//   - `message`/`message_create` do histórico e `media`: o motor (ele já deduplica pelo armazenamento dele);
//   - `history_ready`: o chatstore (segue a regra do Node: imediato com isLatest depois do pareamento,
//     com debounce nas reconexões, e nunca para pedido sob demanda);
//   - fetchMessages, lastMessage e searchMessages saem com o serializador completo do motor;
//   - envio, edição e exclusão feitos pela API entram aqui pelo hook.
//
// Sem isso, os dois processam o mesmo histórico e o CRM recebe history_ready e `message` em dobro
// (e o ingest trata `message` como mensagem ao vivo: chatbot e notificação repetidos).
func Link(s *Service, engine MessageEngine) {
	s.SetSerializer(engine.StoredSerializer())
	s.DisableHistoryMessages()
	engine.DisableHistoryReady()
	engine.OnOwnMessage(func(sessionID string, evt *waEvents.Message) {
		ctx, cancel := context.WithTimeout(context.Background(), eventTimeout)
		defer cancel()
		if err := s.StoreMessage(ctx, sessionID, evt); err != nil {
			s.log.Warn().Err(err).Str("sessionId", sessionID).Msg("Mensagem enviada pela API não entrou na lista de conversas")
		}
	})
}
