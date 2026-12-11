package messages

import "floume/wwebjs-whatsmeow/internal/httpapi"

// POST /message/unstar/{sessionId}: tira a marca de favorita da mensagem.
func (h *handler) unstarRoute() httpapi.Route {
	return post("/message/unstar/{sessionId}", h.setStarred(false))
}
