package messages

import (
	"encoding/json"
	"net/http"

	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/messaging"
	"floume/wwebjs-whatsmeow/internal/serialize"
)

type sendMessageBody struct {
	ChatID      string                `json:"chatId"`
	ContentType string                `json:"contentType"`
	Content     json.RawMessage       `json:"content"`
	Options     messaging.SendOptions `json:"options"`
}

type sendMessageResponse struct {
	Success bool               `json:"success"`
	Message *serialize.Message `json:"message"`
}

// POST /client/sendMessage/{sessionId}: envia texto, mídia (base64 ou URL), localização, contato ou enquete.
// Resposta: { success, message }. O api/ lê message.id._serialized e message.id.id.
func (h *handler) sendMessageRoute() httpapi.Route {
	return post("/client/sendMessage/{sessionId}", func(w http.ResponseWriter, r *http.Request) {
		var body sendMessageBody
		if !h.decode(w, r, &body) {
			return
		}
		ctx, cancel := h.context(r, uploadExtra)
		defer cancel()
		message, err := h.svc.Send(ctx, httpapi.SessionID(r), messaging.SendRequest{
			ChatID: body.ChatID, ContentType: body.ContentType, Content: body.Content, Options: body.Options,
		})
		if err != nil {
			h.fail(w, r, err)
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, sendMessageResponse{Success: true, Message: message})
	})
}
