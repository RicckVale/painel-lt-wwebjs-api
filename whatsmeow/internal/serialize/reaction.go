package serialize

import (
	"go.mau.fi/whatsmeow/proto/waCommon"

	"floume/wwebjs-whatsmeow/internal/events"
)

// Reaction é o payload de `message_reaction` (contrato, seção 2.3).
type Reaction struct {
	ID        events.MessageID `json:"id"`
	Orphan    int              `json:"orphan"`
	Reaction  string           `json:"reaction"`
	Timestamp int64            `json:"timestamp"`
	Read      bool             `json:"read"`
	MsgID     events.MessageID `json:"msgId"`
	SenderID  string           `json:"senderId"`
	FromMe    bool             `json:"fromMe"`
	Ack       int              `json:"ack"`
}

// SerializeReaction monta a reação a partir da mensagem que a carrega. targetFromMe diz se a mensagem
// reagida é nossa (veja TargetFromMe). ok=false quando a mensagem não é uma reação válida.
func SerializeReaction(src Source, ctx Context, targetFromMe bool) (*Reaction, bool) {
	reaction := Unwrap(src.Message).GetReactionMessage()
	targetID := reaction.GetKey().GetID()
	if reaction == nil || targetID == "" {
		return nil, false
	}
	remote := src.Remote(ctx)
	timestamp := reaction.GetSenderTimestampMS() / 1000
	if timestamp <= 0 {
		timestamp = src.Timestamp
	}
	return &Reaction{
		ID:        events.MessageID{FromMe: src.FromMe, Remote: remote, ID: src.ID, Serialized: events.SerializeMessageID(src.FromMe, remote, src.ID, "")},
		Reaction:  reaction.GetText(),
		Timestamp: timestamp,
		MsgID:     events.MessageID{FromMe: targetFromMe, Remote: remote, ID: targetID, Serialized: events.SerializeMessageID(targetFromMe, remote, targetID, "")},
		SenderID:  src.Author(ctx),
		FromMe:    src.FromMe,
		Ack:       events.AckServer,
	}, true
}

// TargetFromMe diz se a mensagem apontada por uma chave (reação, revogação, edição) é nossa.
//
// A chave vem do ponto de vista de quem a enviou: numa reação de terceiro, `fromMe:true` quer dizer
// "mensagem do terceiro". Quando a chave não é nossa, a mensagem alvo só é nossa se a chave disser que
// não é do remetente e apontar para a nossa conta (mesma normalização do Baileys).
func TargetFromMe(src Source, ctx Context, key *waCommon.MessageKey) bool {
	if src.FromMe {
		return key.GetFromMe()
	}
	if key.GetFromMe() {
		return false
	}
	owner := key.GetParticipant()
	if owner == "" {
		if src.IsGroup() {
			return false
		}
		// Conversa 1:1: se a mensagem alvo não é de quem reagiu, só pode ser nossa.
		return true
	}
	parsed, ok := parseJID(owner)
	return ok && ctx.IsMe(parsed.ToNonAD())
}
