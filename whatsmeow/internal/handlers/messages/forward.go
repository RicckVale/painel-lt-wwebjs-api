package messages

import (
	"net/http"

	"floume/wwebjs-whatsmeow/internal/httpapi"
)

type forwardBody struct {
	messageRef
	DestinationChatID string `json:"destinationChatId"`
}

// POST /message/forward/{sessionId}: encaminha a mensagem para destinationChatId.
// Resposta: { success, result } com a mensagem enviada.
func (h *handler) forwardRoute() httpapi.Route {
	return post("/message/forward/{sessionId}", func(w http.ResponseWriter, r *http.Request) {
		var body forwardBody
		if !h.decode(w, r, &body) {
			return
		}
		ctx, cancel := h.context(r, 0)
		defer cancel()
		message, err := h.svc.Forward(ctx, httpapi.SessionID(r), body.ChatID, body.MessageID, body.DestinationChatID)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		writeResult(w, message)
	})
}
