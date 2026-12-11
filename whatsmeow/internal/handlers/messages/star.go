package messages

import (
	"net/http"

	"floume/wwebjs-whatsmeow/internal/httpapi"
)

// setStarred é o corpo comum de /message/star e /message/unstar.
func (h *handler) setStarred(starred bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body messageRef
		if !h.decode(w, r, &body) {
			return
		}
		ctx, cancel := h.context(r, 0)
		defer cancel()
		if err := h.svc.Star(ctx, httpapi.SessionID(r), body.ChatID, body.MessageID, starred); err != nil {
			h.fail(w, r, err)
			return
		}
		writeResult(w, true)
	}
}

// POST /message/star/{sessionId}: marca a mensagem como favorita.
func (h *handler) starRoute() httpapi.Route {
	return post("/message/star/{sessionId}", h.setStarred(true))
}
