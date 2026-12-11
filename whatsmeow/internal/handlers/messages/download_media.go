package messages

import (
	"encoding/base64"
	"net/http"

	"floume/wwebjs-whatsmeow/internal/httpapi"
)

// messageMedia é o MessageMedia do whatsapp-web.js. filename sai null quando a mídia não tem nome.
type messageMedia struct {
	Mimetype string  `json:"mimetype"`
	Data     string  `json:"data"`
	Filename *string `json:"filename"`
	Filesize int     `json:"filesize"`
}

type downloadMediaResponse struct {
	Success      bool         `json:"success"`
	MessageMedia messageMedia `json:"messageMedia"`
}

// POST /message/downloadMedia/{sessionId}: baixa o anexo da mensagem em base64.
// Resposta: { success, messageMedia: { mimetype, data, filename, filesize } }.
func (h *handler) downloadMediaRoute() httpapi.Route {
	return post("/message/downloadMedia/{sessionId}", func(w http.ResponseWriter, r *http.Request) {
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
		out := messageMedia{Mimetype: media.Mimetype, Data: base64.StdEncoding.EncodeToString(media.Data), Filesize: len(media.Data)}
		if media.Filename != "" {
			out.Filename = &media.Filename
		}
		httpapi.WriteJSON(w, http.StatusOK, downloadMediaResponse{Success: true, MessageMedia: out})
	})
}
