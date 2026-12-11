package messages

import (
	"net/http"

	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/serialize"
)

// quotedResponse omite quotedMessage quando a mensagem não cita nada (o Node devolvia undefined).
type quotedResponse struct {
	Success       bool               `json:"success"`
	QuotedMessage *serialize.Message `json:"quotedMessage,omitempty"`
}

// POST /message/getQuotedMessage/{sessionId}: devolve a mensagem citada. Resposta: { success, quotedMessage }.
func (h *handler) getQuotedMessageRoute() httpapi.Route {
	return post("/message/getQuotedMessage/{sessionId}", func(w http.ResponseWriter, r *http.Request) {
		var body messageRef
		if !h.decode(w, r, &body) {
			return
		}
		ctx, cancel := h.context(r, 0)
		defer cancel()
		quoted, err := h.svc.Quoted(ctx, httpapi.SessionID(r), body.ChatID, body.MessageID)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, quotedResponse{Success: true, QuotedMessage: quoted})
	})
}
