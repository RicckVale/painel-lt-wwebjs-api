package messages

import (
	"net/http"

	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/messaging"
)

type contactResponse struct {
	Success bool               `json:"success"`
	Contact *messaging.Contact `json:"contact"`
}

// POST /message/getContact/{sessionId}: devolve o contato de quem escreveu a mensagem.
// Resposta: { success, contact }.
func (h *handler) getContactRoute() httpapi.Route {
	return post("/message/getContact/{sessionId}", func(w http.ResponseWriter, r *http.Request) {
		var body messageRef
		if !h.decode(w, r, &body) {
			return
		}
		ctx, cancel := h.context(r, 0)
		defer cancel()
		contact, err := h.svc.Author(ctx, httpapi.SessionID(r), body.ChatID, body.MessageID)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, contactResponse{Success: true, Contact: contact})
	})
}
