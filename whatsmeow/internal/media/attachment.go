package media

import (
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"

	"floume/wwebjs-whatsmeow/internal/serialize"
)

// Attachment é o anexo de uma mensagem recebida, pronto para o Download do whatsmeow.
type Attachment struct {
	Message  whatsmeow.DownloadableMessage
	Mimetype string
	Filename string
	Size     uint64
}

// FindAttachment localiza o anexo (imagem, vídeo, áudio, documento ou figurinha) da mensagem.
func FindAttachment(raw *waE2E.Message) (Attachment, bool) {
	m := serialize.Unwrap(raw)
	switch {
	case m.GetImageMessage() != nil:
		msg := m.GetImageMessage()
		return newAttachment(msg, msg.GetMimetype(), "", msg.GetFileLength()), true
	case m.GetVideoMessage() != nil:
		msg := m.GetVideoMessage()
		return newAttachment(msg, msg.GetMimetype(), "", msg.GetFileLength()), true
	case m.GetPtvMessage() != nil:
		msg := m.GetPtvMessage()
		return newAttachment(msg, msg.GetMimetype(), "", msg.GetFileLength()), true
	case m.GetAudioMessage() != nil:
		msg := m.GetAudioMessage()
		return newAttachment(msg, msg.GetMimetype(), "", msg.GetFileLength()), true
	case m.GetDocumentMessage() != nil:
		msg := m.GetDocumentMessage()
		return newAttachment(msg, msg.GetMimetype(), msg.GetFileName(), msg.GetFileLength()), true
	case m.GetStickerMessage() != nil:
		msg := m.GetStickerMessage()
		return newAttachment(msg, msg.GetMimetype(), "", msg.GetFileLength()), true
	default:
		return Attachment{}, false
	}
}

func newAttachment(msg whatsmeow.DownloadableMessage, mimetype, filename string, size uint64) Attachment {
	if mimetype == "" {
		mimetype = defaultMimetype
	}
	return Attachment{Message: msg, Mimetype: mimetype, Filename: filename, Size: size}
}

var extensions = map[string]string{
	"image/jpeg": "jpg", "image/png": "png", "image/webp": "webp", "image/gif": "gif",
	"video/mp4": "mp4", "video/3gpp": "3gp", "video/quicktime": "mov", "video/webm": "webm",
	"audio/ogg": "ogg", "audio/mpeg": "mp3", "audio/mp4": "m4a", "audio/aac": "aac", "audio/wav": "wav", "audio/amr": "amr",
	"application/pdf": "pdf", "application/zip": "zip", "text/plain": "txt", "text/csv": "csv",
}

// FilenameFor devolve o nome do arquivo para o webhook `media`: o nome do documento, quando existe,
// ou `<id>.<extensão>` pelo mimetype (só o id quando a extensão não é conhecida).
func FilenameFor(att Attachment, messageID string) string {
	if att.Filename != "" {
		return att.Filename
	}
	base := strings.ToLower(strings.TrimSpace(strings.SplitN(att.Mimetype, ";", 2)[0]))
	if ext, ok := extensions[base]; ok {
		return messageID + "." + ext
	}
	return messageID
}
