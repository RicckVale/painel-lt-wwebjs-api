package messages

import (
	"net/http"

	"floume/wwebjs-whatsmeow/internal/httpapi"
)

type deleteBody struct {
	messageRef
	// Everyone apaga para todos. Sem ele, a mensagem só sai do armazenamento do serviço.
	Everyone bool `json:"everyone"`
}

// POST /message/delete/{sessionId}: apaga a mensagem (para todos com everyone=true).
func (h *handler) deleteRoute() httpapi.Route {
	return post("/message/delete/{sessionId}", func(w http.ResponseWriter, r *http.Request) {
		var body deleteBody
		if !h.decode(w, r, &body) {
			return
		}
		ctx, cancel := h.context(r, 0)
		defer cancel()
		if err := h.svc.Delete(ctx, httpapi.SessionID(r), body.ChatID, body.MessageID, body.Everyone); err != nil {
			h.fail(w, r, err)
			return
		}
		writeResult(w, true)
	})
}
