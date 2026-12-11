package messages

import (
	"encoding/json"
	"net/http"

	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/messaging"
)

type editBody struct {
	messageRef
	Content json.RawMessage `json:"content"`
}

// POST /message/edit/{sessionId}: troca o texto (ou a legenda) de uma mensagem nossa.
// Resposta: { success, message } com a mensagem já editada.
func (h *handler) editRoute() httpapi.Route {
	return post("/message/edit/{sessionId}", func(w http.ResponseWriter, r *http.Request) {
		var body editBody
		if !h.decode(w, r, &body) {
			return
		}
		var text string
		if err := json.Unmarshal(body.Content, &text); err != nil {
			h.fail(w, r, messaging.ErrInvalidContent)
			return
		}
		ctx, cancel := h.context(r, 0)
		defer cancel()
		message, err := h.svc.Edit(ctx, httpapi.SessionID(r), body.ChatID, body.MessageID, text)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, sendMessageResponse{Success: true, Message: message})
	})
}
