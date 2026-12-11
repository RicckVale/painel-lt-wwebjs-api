package messages

import (
	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/messaging"
)

// POST /chat/sendStateTyping/{sessionId}: mostra "digitando…" ao contato.
func (h *handler) sendStateTypingRoute() httpapi.Route {
	return post("/chat/sendStateTyping/{sessionId}", h.chatState(messaging.StateTyping))
}
