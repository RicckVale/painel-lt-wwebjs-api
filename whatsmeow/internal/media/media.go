// Package media prepara anexos para envio (classificação, upload e proto), baixa mídia por URL com teto
// de tamanho e localiza o anexo de uma mensagem recebida para download.
// Espelha o _buildMediaContent e o MessageMedia.fromUrl do Node (src/baileys/client.js, structures.js).
package media

import (
	"encoding/base64"
	"errors"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

// Input é o anexo como a API recebe (MessageMedia do whatsapp-web.js), já em bytes.
type Input struct {
	Data     []byte
	Mimetype string
	Filename string
}

// Options são as opções de envio que mudam o tipo da mensagem.
type Options struct {
	Caption    string
	AsVoice    bool // sendAudioAsVoice: áudio vira mensagem de voz (PTT)
	AsGif      bool // sendVideoAsGif
	AsDocument bool // sendMediaAsDocument
	AsSticker  bool // sendMediaAsSticker
}

// Kind é o tipo de mensagem de mídia.
type Kind string

const (
	KindImage    Kind = "image"
	KindVideo    Kind = "video"
	KindAudio    Kind = "audio"
	KindDocument Kind = "document"
	KindSticker  Kind = "sticker"
)

const (
	defaultMimetype = "application/octet-stream"
	voiceMimetype   = "audio/ogg; codecs=opus"
	webpMimetype    = "image/webp"
)

var (
	// ErrEmptyMedia: anexo sem bytes.
	ErrEmptyMedia = errors.New("invalid media data")
	// ErrStickerNeedsWebp: o serviço não converte imagem para webp; a figurinha precisa chegar pronta.
	ErrStickerNeedsWebp = errors.New("sticker media must be image/webp")
)

// Plan é a decisão de como o anexo será enviado.
type Plan struct {
	Kind       Kind
	UploadType whatsmeow.MediaType
	// Mimetype é o que vai no proto (o de voz é fixo; imagem e vídeo perdem os parâmetros).
	Mimetype string
}

// Classify decide o tipo de mensagem pelo mimetype e pelas opções, na mesma ordem do Node:
// figurinha, documento forçado, imagem, vídeo, áudio e, por fim, documento.
func Classify(in Input, opts Options) (Plan, error) {
	if len(in.Data) == 0 {
		return Plan{}, ErrEmptyMedia
	}
	mimetype := strings.TrimSpace(in.Mimetype)
	if mimetype == "" {
		mimetype = defaultMimetype
	}
	base := strings.ToLower(strings.TrimSpace(strings.SplitN(mimetype, ";", 2)[0]))
	switch {
	case opts.AsSticker:
		if base != webpMimetype {
			return Plan{}, ErrStickerNeedsWebp
		}
		return Plan{Kind: KindSticker, UploadType: whatsmeow.MediaImage, Mimetype: webpMimetype}, nil
	case opts.AsDocument:
		return Plan{Kind: KindDocument, UploadType: whatsmeow.MediaDocument, Mimetype: mimetype}, nil
	case strings.HasPrefix(base, "image/"):
		return Plan{Kind: KindImage, UploadType: whatsmeow.MediaImage, Mimetype: base}, nil
	case strings.HasPrefix(base, "video/"):
		return Plan{Kind: KindVideo, UploadType: whatsmeow.MediaVideo, Mimetype: base}, nil
	case strings.HasPrefix(base, "audio/"):
		if opts.AsVoice {
			mimetype = voiceMimetype
		}
		return Plan{Kind: KindAudio, UploadType: whatsmeow.MediaAudio, Mimetype: mimetype}, nil
	default:
		return Plan{Kind: KindDocument, UploadType: whatsmeow.MediaDocument, Mimetype: mimetype}, nil
	}
}

// Build monta a mensagem de mídia com os dados do upload.
func Build(plan Plan, in Input, opts Options, up whatsmeow.UploadResponse) *waE2E.Message {
	var caption *string
	if opts.Caption != "" {
		caption = proto.String(opts.Caption)
	}
	url, directPath, length := proto.String(up.URL), proto.String(up.DirectPath), proto.Uint64(up.FileLength)
	mimetype := proto.String(plan.Mimetype)

	switch plan.Kind {
	case KindSticker:
		return &waE2E.Message{StickerMessage: &waE2E.StickerMessage{
			URL: url, DirectPath: directPath, MediaKey: up.MediaKey, FileEncSHA256: up.FileEncSHA256,
			FileSHA256: up.FileSHA256, FileLength: length, Mimetype: mimetype,
		}}
	case KindImage:
		image := &waE2E.ImageMessage{
			URL: url, DirectPath: directPath, MediaKey: up.MediaKey, FileEncSHA256: up.FileEncSHA256,
			FileSHA256: up.FileSHA256, FileLength: length, Mimetype: mimetype, Caption: caption,
		}
		if meta, ok := describeImage(in.Data); ok {
			image.Width, image.Height, image.JPEGThumbnail = proto.Uint32(meta.width), proto.Uint32(meta.height), meta.thumbnail
		}
		return &waE2E.Message{ImageMessage: image}
	case KindVideo:
		video := &waE2E.VideoMessage{
			URL: url, DirectPath: directPath, MediaKey: up.MediaKey, FileEncSHA256: up.FileEncSHA256,
			FileSHA256: up.FileSHA256, FileLength: length, Mimetype: mimetype, Caption: caption,
		}
		if opts.AsGif {
			video.GifPlayback = proto.Bool(true)
		}
		return &waE2E.Message{VideoMessage: video}
	case KindAudio:
		audio := &waE2E.AudioMessage{
			URL: url, DirectPath: directPath, MediaKey: up.MediaKey, FileEncSHA256: up.FileEncSHA256,
			FileSHA256: up.FileSHA256, FileLength: length, Mimetype: mimetype, PTT: proto.Bool(opts.AsVoice),
		}
		if seconds, ok := OggOpusDuration(in.Data); ok {
			audio.Seconds = proto.Uint32(seconds)
		}
		return &waE2E.Message{AudioMessage: audio}
	default:
		filename := in.Filename
		if filename == "" {
			filename = "file"
		}
		return &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{
			URL: url, DirectPath: directPath, MediaKey: up.MediaKey, FileEncSHA256: up.FileEncSHA256,
			FileSHA256: up.FileSHA256, FileLength: length, Mimetype: mimetype, Caption: caption,
			FileName: proto.String(filename), Title: proto.String(filename),
		}}
	}
}

// DecodeBase64 decodifica o `data` do MessageMedia. Aceita prefixo de data URL, quebras de linha,
// alfabeto padrão ou URL-safe, com ou sem preenchimento.
func DecodeBase64(data string) ([]byte, error) {
	if strings.HasPrefix(data, "data:") {
		if comma := strings.IndexByte(data, ','); comma >= 0 {
			data = data[comma+1:]
		}
	}
	data = strings.Map(func(r rune) rune {
		switch r {
		case '\n', '\r', '\t', ' ':
			return -1
		case '-':
			return '+'
		case '_':
			return '/'
		}
		return r
	}, data)
	data = strings.TrimRight(data, "=")
	if data == "" {
		return nil, ErrEmptyMedia
	}
	decoded, err := base64.RawStdEncoding.DecodeString(data)
	if err != nil {
		return nil, ErrEmptyMedia
	}
	return decoded, nil
}
