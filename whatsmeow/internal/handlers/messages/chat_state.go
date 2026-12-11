package messages

import (
	"net/http"

	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/messaging"
)

type chatBody struct {
	ChatID string `json:"chatId"`
}

// chatState é o corpo comum das três rotas de estado da conversa (digitando, gravando, limpar).
func (h *handler) chatState(state messaging.ChatState) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body chatBody
		if !h.decode(w, r, &body) {
			return
		}
		ctx, cancel := h.context(r, 0)
		defer cancel()
		if err := h.svc.SetChatState(ctx, httpapi.SessionID(r), body.ChatID, state); err != nil {
			h.fail(w, r, err)
			return
		}
		writeResult(w, true)
	}
}
