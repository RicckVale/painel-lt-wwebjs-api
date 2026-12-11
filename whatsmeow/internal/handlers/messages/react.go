package messages

import (
	"net/http"

	"floume/wwebjs-whatsmeow/internal/httpapi"
)

type reactBody struct {
	messageRef
	Reaction string `json:"reaction"`
}

// POST /message/react/{sessionId}: reage com um emoji; reaction vazio remove a reação.
func (h *handler) reactRoute() httpapi.Route {
	return post("/message/react/{sessionId}", func(w http.ResponseWriter, r *http.Request) {
		var body reactBody
		if !h.decode(w, r, &body) {
			return
		}
		ctx, cancel := h.context(r, 0)
		defer cancel()
		if err := h.svc.React(ctx, httpapi.SessionID(r), body.ChatID, body.MessageID, body.Reaction); err != nil {
			h.fail(w, r, err)
			return
		}
		writeResult(w, true)
	})
}
