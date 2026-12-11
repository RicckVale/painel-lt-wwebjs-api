package messages

import (
	"net/http"

	"floume/wwebjs-whatsmeow/internal/httpapi"
)

type chatBody struct {
	ChatID string `json:"chatId"`
}

// POST /chat/sendSeen/{sessionId} e POST /client/sendSeen/{sessionId}: confirma a leitura das últimas
// mensagens recebidas da conversa. As duas rotas existem no wwebjs e fazem a mesma coisa.
func (h *handler) sendSeenRoutes() []httpapi.Route {
	fn := func(w http.ResponseWriter, r *http.Request) {
		var body chatBody
		if !h.decode(w, r, &body) {
			return
		}
		ctx, cancel := h.context(r, 0)
		defer cancel()
		if err := h.svc.MarkSeen(ctx, httpapi.SessionID(r), body.ChatID); err != nil {
			h.fail(w, r, err)
			return
		}
		writeResult(w, true)
	}
	return []httpapi.Route{post("/chat/sendSeen/{sessionId}", fn), post("/client/sendSeen/{sessionId}", fn)}
}
