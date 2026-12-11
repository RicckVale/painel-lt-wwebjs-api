package messages

import (
	"net/http"

	"floume/wwebjs-whatsmeow/internal/httpapi"
)

// POST /message/getClassInfo/{sessionId}: devolve a mensagem guardada. Resposta: { success, message }.
func (h *handler) getClassInfoRoute() httpapi.Route {
	return post("/message/getClassInfo/{sessionId}", func(w http.ResponseWriter, r *http.Request) {
		var body messageRef
		if !h.decode(w, r, &body) {
			return
		}
		ctx, cancel := h.context(r, 0)
		defer cancel()
		message, err := h.svc.Get(ctx, httpapi.SessionID(r), body.ChatID, body.MessageID)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, sendMessageResponse{Success: true, Message: message})
	})
}
