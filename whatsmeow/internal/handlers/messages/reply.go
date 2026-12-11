package messages

import (
	"encoding/json"
	"net/http"

	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/messaging"
	"floume/wwebjs-whatsmeow/internal/serialize"
)

type replyBody struct {
	ChatID      string                `json:"chatId"`
	MessageID   string                `json:"messageId"`
	ContentType string                `json:"contentType"`
	Content     json.RawMessage       `json:"content"`
	Options     messaging.SendOptions `json:"options"`
}

type replyResponse struct {
	Success        bool               `json:"success"`
	RepliedMessage *serialize.Message `json:"repliedMessage"`
}

// POST /message/reply/{sessionId}: envia a mensagem citando messageId. Resposta: { success, repliedMessage }.
func (h *handler) replyRoute() httpapi.Route {
	return post("/message/reply/{sessionId}", func(w http.ResponseWriter, r *http.Request) {
		var body replyBody
		if !h.decode(w, r, &body) {
			return
		}
		ctx, cancel := h.context(r, uploadExtra)
		defer cancel()
		message, err := h.svc.Reply(ctx, httpapi.SessionID(r), body.MessageID, messaging.SendRequest{
			ChatID: body.ChatID, ContentType: body.ContentType, Content: body.Content, Options: body.Options,
		})
		if err != nil {
			h.fail(w, r, err)
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, replyResponse{Success: true, RepliedMessage: message})
	})
}
