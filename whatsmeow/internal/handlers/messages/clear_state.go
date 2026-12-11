package messages

import (
	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/messaging"
)

// POST /chat/clearState/{sessionId}: tira o "digitando…" ou "gravando áudio…" na hora.
func (h *handler) clearStateRoute() httpapi.Route {
	return post("/chat/clearState/{sessionId}", h.chatState(messaging.StateClear))
}
