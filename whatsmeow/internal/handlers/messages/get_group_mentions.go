package messages

import (
	"net/http"

	"floume/wwebjs-whatsmeow/internal/httpapi"
)

// POST /message/getGroupMentions/{sessionId}: grupos mencionados na mensagem. Como no Node, a lista
// é sempre vazia (o serviço não resolve menção de grupo), mas a mensagem precisa existir.
func (h *handler) getGroupMentionsRoute() httpapi.Route {
	return post("/message/getGroupMentions/{sessionId}", func(w http.ResponseWriter, r *http.Request) {
		var body messageRef
		if !h.decode(w, r, &body) {
			return
		}
		ctx, cancel := h.context(r, 0)
		defer cancel()
		if _, err := h.svc.Get(ctx, httpapi.SessionID(r), body.ChatID, body.MessageID); err != nil {
			h.fail(w, r, err)
			return
		}
		writeResult(w, []any{})
	})
}
