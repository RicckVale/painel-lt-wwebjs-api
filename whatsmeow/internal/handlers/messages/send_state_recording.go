package messages

import (
	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/messaging"
)

// POST /chat/sendStateRecording/{sessionId}: mostra "gravando áudio…" ao contato.
func (h *handler) sendStateRecordingRoute() httpapi.Route {
	return post("/chat/sendStateRecording/{sessionId}", h.chatState(messaging.StateRecording))
}
