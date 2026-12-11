package messages

import (
	"net/http"
	"net/url"
	"strconv"

	"floume/wwebjs-whatsmeow/internal/httpapi"
)

// POST /message/downloadMediaAsData/{sessionId}: baixa o anexo da mensagem como corpo binário, com
// Content-Type, Content-Length e, quando a mídia tem nome, Content-Disposition.
func (h *handler) downloadMediaAsDataRoute() httpapi.Route {
	return post("/message/downloadMediaAsData/{sessionId}", func(w http.ResponseWriter, r *http.Request) {
		var body messageRef
		if !h.decode(w, r, &body) {
			return
		}
		ctx, cancel := h.context(r, uploadExtra)
		defer cancel()
		media, err := h.svc.DownloadMedia(ctx, httpapi.SessionID(r), body.ChatID, body.MessageID)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		header := w.Header()
		if media.Mimetype != "" {
			header.Set("Content-Type", media.Mimetype)
		}
		header.Set("Content-Length", strconv.Itoa(len(media.Data)))
		if media.Filename != "" {
			// O nome vem do remetente: vai codificado para não abrir outro parâmetro no header.
			header.Set("Content-Disposition", "attachment; filename="+url.PathEscape(media.Filename))
		}
		// O conteúdo vem de terceiros: o navegador não deve adivinhar o tipo.
		header.Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(media.Data)
	})
}
