package media

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

func TestClassify(t *testing.T) {
	data := []byte("x")
	tests := []struct {
		name     string
		in       Input
		opts     Options
		kind     Kind
		upload   whatsmeow.MediaType
		mimetype string
		err      error
	}{
		{"imagem perde os parâmetros do mimetype", Input{Data: data, Mimetype: "Image/JPEG; charset=binary"}, Options{}, KindImage, whatsmeow.MediaImage, "image/jpeg", nil},
		{"gif segue como imagem", Input{Data: data, Mimetype: "image/gif"}, Options{}, KindImage, whatsmeow.MediaImage, "image/gif", nil},
		{"vídeo", Input{Data: data, Mimetype: "video/mp4"}, Options{AsGif: true}, KindVideo, whatsmeow.MediaVideo, "video/mp4", nil},
		{"áudio comum mantém o mimetype", Input{Data: data, Mimetype: "audio/mpeg"}, Options{}, KindAudio, whatsmeow.MediaAudio, "audio/mpeg", nil},
		{"áudio de voz usa ogg opus", Input{Data: data, Mimetype: "audio/mpeg"}, Options{AsVoice: true}, KindAudio, whatsmeow.MediaAudio, "audio/ogg; codecs=opus", nil},
		{"pdf é documento", Input{Data: data, Mimetype: "application/pdf"}, Options{}, KindDocument, whatsmeow.MediaDocument, "application/pdf", nil},
		{"sem mimetype é documento genérico", Input{Data: data}, Options{}, KindDocument, whatsmeow.MediaDocument, "application/octet-stream", nil},
		{"imagem forçada como documento", Input{Data: data, Mimetype: "image/png"}, Options{AsDocument: true}, KindDocument, whatsmeow.MediaDocument, "image/png", nil},
		{"figurinha webp", Input{Data: data, Mimetype: "image/webp"}, Options{AsSticker: true}, KindSticker, whatsmeow.MediaImage, "image/webp", nil},
		{"figurinha que não é webp é recusada", Input{Data: data, Mimetype: "image/png"}, Options{AsSticker: true}, "", "", "", ErrStickerNeedsWebp},
		{"anexo vazio é recusado", Input{Mimetype: "image/png"}, Options{}, "", "", "", ErrEmptyMedia},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Classify(tt.in, tt.opts)
			if !errors.Is(err, tt.err) {
				t.Fatalf("erro = %v, quero %v", err, tt.err)
			}
			if got.Kind != tt.kind || got.UploadType != tt.upload || got.Mimetype != tt.mimetype {
				t.Errorf("plano = %+v", got)
			}
		})
	}
}

func upload() whatsmeow.UploadResponse {
	return whatsmeow.UploadResponse{URL: "https://mmg/x", DirectPath: "/v/x", MediaKey: []byte{1}, FileEncSHA256: []byte{2}, FileSHA256: []byte{3}, FileLength: 42}
}

func TestBuild(t *testing.T) {
	t.Run("áudio de voz", func(t *testing.T) {
		in := Input{Data: oggOpus(48000*3+312, 312), Mimetype: "audio/ogg"}
		opts := Options{AsVoice: true}
		plan, _ := Classify(in, opts)
		audio := Build(plan, in, opts, upload()).GetAudioMessage()
		if !audio.GetPTT() || audio.GetMimetype() != "audio/ogg; codecs=opus" || audio.GetSeconds() != 3 ||
			audio.GetURL() != "https://mmg/x" || audio.GetDirectPath() != "/v/x" || audio.GetFileLength() != 42 || !bytes.Equal(audio.GetMediaKey(), []byte{1}) {
			t.Errorf("audio = %v", audio)
		}
	})
	t.Run("imagem com legenda, dimensões e miniatura", func(t *testing.T) {
		in := Input{Data: pngImage(200, 100), Mimetype: "image/png"}
		opts := Options{Caption: "olha"}
		plan, _ := Classify(in, opts)
		img := Build(plan, in, opts, upload()).GetImageMessage()
		if img.GetCaption() != "olha" || img.GetWidth() != 200 || img.GetHeight() != 100 || len(img.GetJPEGThumbnail()) == 0 {
			t.Errorf("image = caption %q %dx%d thumb %d", img.GetCaption(), img.GetWidth(), img.GetHeight(), len(img.GetJPEGThumbnail()))
		}
		thumb, _, err := image.Decode(bytes.NewReader(img.GetJPEGThumbnail()))
		if err != nil || thumb.Bounds().Dx() != 72 || thumb.Bounds().Dy() != 36 {
			t.Errorf("miniatura inválida: %v %v", err, thumb)
		}
	})
	t.Run("imagem ilegível segue sem miniatura", func(t *testing.T) {
		in := Input{Data: []byte("não é imagem"), Mimetype: "image/jpeg"}
		plan, _ := Classify(in, Options{})
		img := Build(plan, in, Options{}, upload()).GetImageMessage()
		if img == nil || img.Width != nil || img.JPEGThumbnail != nil || img.Caption != nil {
			t.Errorf("image = %v", img)
		}
	})
	t.Run("vídeo como gif", func(t *testing.T) {
		in := Input{Data: []byte("v"), Mimetype: "video/mp4"}
		opts := Options{AsGif: true, Caption: "gif"}
		plan, _ := Classify(in, opts)
		video := Build(plan, in, opts, upload()).GetVideoMessage()
		if !video.GetGifPlayback() || video.GetCaption() != "gif" {
			t.Errorf("video = %v", video)
		}
	})
	t.Run("documento com e sem nome", func(t *testing.T) {
		in := Input{Data: []byte("d"), Mimetype: "application/pdf", Filename: "nota.pdf"}
		plan, _ := Classify(in, Options{})
		doc := Build(plan, in, Options{Caption: "segue"}, upload()).GetDocumentMessage()
		if doc.GetFileName() != "nota.pdf" || doc.GetCaption() != "segue" || doc.GetMimetype() != "application/pdf" {
			t.Errorf("document = %v", doc)
		}
		in.Filename = ""
		if got := Build(plan, in, Options{}, upload()).GetDocumentMessage().GetFileName(); got != "file" {
			t.Errorf("nome padrão = %q", got)
		}
	})
	t.Run("figurinha", func(t *testing.T) {
		in := Input{Data: []byte("w"), Mimetype: "image/webp"}
		plan, _ := Classify(in, Options{AsSticker: true})
		if Build(plan, in, Options{AsSticker: true}, upload()).GetStickerMessage().GetMimetype() != "image/webp" {
			t.Error("figurinha sem mimetype")
		}
	})
}

func TestDecodeBase64(t *testing.T) {
	want := []byte("olá, mundo?>")
	std := base64.StdEncoding.EncodeToString(want)
	tests := []struct {
		name string
		in   string
		ok   bool
	}{
		{"padrão", std, true},
		{"sem preenchimento", strings.TrimRight(std, "="), true},
		{"url-safe", base64.URLEncoding.EncodeToString(want), true},
		{"data url", "data:text/plain;base64," + std, true},
		{"com quebras de linha", std[:4] + "\r\n" + std[4:], true},
		{"vazio", "", false},
		{"só o prefixo", "data:image/png;base64,", false},
		{"lixo", "@@@@", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := DecodeBase64(tt.in)
			if tt.ok != (err == nil) {
				t.Fatalf("erro = %v", err)
			}
			if tt.ok && !bytes.Equal(got, want) {
				t.Errorf("bytes = %q", got)
			}
		})
	}
}

func TestOggOpusDuration(t *testing.T) {
	tests := []struct {
		name    string
		data    []byte
		seconds uint32
		ok      bool
	}{
		{"exatos 3 segundos", oggOpus(48000*3+312, 312), 3, true},
		{"fração de segundo arredonda para cima", oggOpus(48000*3+313, 312), 4, true},
		{"exatos 2 segundos", oggOpus(48000*2+312, 312), 2, true},
		{"posição final menor que o pre-skip", oggOpus(100, 312), 0, false},
		{"não é ogg", []byte(strings.Repeat("mp3 qualquer ", 10)), 0, false},
		{"ogg sem OpusHead", append([]byte("OggS"), bytes.Repeat([]byte{0}, 80)...), 0, false},
		{"truncado", []byte("OggS"), 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := OggOpusDuration(tt.data)
			if ok != tt.ok || got != tt.seconds {
				t.Errorf("duração = %d ok=%v, quero %d ok=%v", got, ok, tt.seconds, tt.ok)
			}
		})
	}
}

func TestFetchURL(t *testing.T) {
	body := bytes.Repeat([]byte("a"), 100)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fotos/gato.jpg":
			w.Header().Set("Content-Type", "image/jpeg; charset=binary")
			_, _ = w.Write(body)
		case "/disposition":
			w.Header().Set("Content-Type", "application/pdf")
			w.Header().Set("Content-Disposition", `attachment; filename="../../nota fiscal.pdf"`)
			_, _ = w.Write(body)
		case "/sem-tipo":
			w.Header()["Content-Type"] = nil
			_, _ = w.Write(body)
		case "/stream":
			// Sem Content-Length: o teto precisa valer também na leitura.
			w.(http.Flusher).Flush()
			_, _ = w.Write(body)
		case "/vazio":
			w.WriteHeader(http.StatusOK)
		case "/redirect-ftp":
			http.Redirect(w, r, "ftp://exemplo.test/arquivo", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := NewFetchClient()

	tests := []struct {
		name     string
		url      string
		max      int64
		err      error
		mimetype string
		filename string
	}{
		{"imagem com nome pelo caminho", server.URL + "/fotos/gato.jpg?x=1", 1000, nil, "image/jpeg", "gato.jpg"},
		{"nome pelo Content-Disposition, sem caminho", server.URL + "/disposition", 1000, nil, "application/pdf", "nota fiscal.pdf"},
		{"sem Content-Type vira octet-stream", server.URL + "/sem-tipo", 1000, nil, "application/octet-stream", "sem-tipo"},
		{"no limite exato passa", server.URL + "/fotos/gato.jpg", 100, nil, "image/jpeg", "gato.jpg"},
		{"acima do limite pelo Content-Length", server.URL + "/fotos/gato.jpg", 99, ErrTooLarge, "", ""},
		{"acima do limite sem Content-Length", server.URL + "/stream", 99, ErrTooLarge, "", ""},
		{"404", server.URL + "/nada", 1000, ErrFetchFailed, "", ""},
		{"corpo vazio", server.URL + "/vazio", 1000, ErrEmptyMedia, "", ""},
		{"redirecionamento para outro protocolo", server.URL + "/redirect-ftp", 1000, ErrInvalidURLProtocol, "", ""},
		{"protocolo file", "file:///etc/passwd", 1000, ErrInvalidURLProtocol, "", ""},
		{"sem host", "http://", 1000, ErrInvalidURL, "", ""},
		{"texto qualquer", "não é url", 1000, ErrInvalidURL, "", ""},
		{"link-local (metadados) bloqueado", "http://169.254.169.254/latest/meta-data", 1000, ErrFetchFailed, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := FetchURL(context.Background(), client, tt.url, tt.max)
			if !errors.Is(err, tt.err) {
				t.Fatalf("erro = %v, quero %v", err, tt.err)
			}
			if err != nil {
				return
			}
			if got.Mimetype != tt.mimetype || got.Filename != tt.filename || !bytes.Equal(got.Data, body) {
				t.Errorf("mimetype %q filename %q len %d", got.Mimetype, got.Filename, len(got.Data))
			}
		})
	}
}

func TestFindAttachment(t *testing.T) {
	doc := &waE2E.Message{DocumentWithCaptionMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{
		DocumentMessage: &waE2E.DocumentMessage{FileName: proto.String("a.pdf"), Mimetype: proto.String("application/pdf"), FileLength: proto.Uint64(9), DirectPath: proto.String("/d")}}}}
	att, ok := FindAttachment(doc)
	if !ok || att.Filename != "a.pdf" || att.Mimetype != "application/pdf" || att.Size != 9 || att.Message.GetDirectPath() != "/d" {
		t.Errorf("documento = %+v ok=%v", att, ok)
	}
	if got := FilenameFor(att, "ID1"); got != "a.pdf" {
		t.Errorf("FilenameFor documento = %q", got)
	}

	tests := []struct {
		name     string
		message  *waE2E.Message
		ok       bool
		filename string
	}{
		{"imagem", &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Mimetype: proto.String("image/jpeg")}}, true, "ID1.jpg"},
		{"voz", &waE2E.Message{AudioMessage: &waE2E.AudioMessage{Mimetype: proto.String("audio/ogg; codecs=opus")}}, true, "ID1.ogg"},
		{"vídeo", &waE2E.Message{VideoMessage: &waE2E.VideoMessage{Mimetype: proto.String("video/mp4")}}, true, "ID1.mp4"},
		{"vídeo de bolha", &waE2E.Message{PtvMessage: &waE2E.VideoMessage{Mimetype: proto.String("video/mp4")}}, true, "ID1.mp4"},
		{"figurinha", &waE2E.Message{StickerMessage: &waE2E.StickerMessage{Mimetype: proto.String("image/webp")}}, true, "ID1.webp"},
		{"mimetype desconhecido fica só com o id", &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Mimetype: proto.String("image/x-estranho")}}, true, "ID1"},
		{"sem mimetype", &waE2E.Message{ImageMessage: &waE2E.ImageMessage{}}, true, "ID1"},
		{"texto não tem anexo", &waE2E.Message{Conversation: proto.String("oi")}, false, ""},
		{"nil", nil, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			att, ok := FindAttachment(tt.message)
			if ok != tt.ok {
				t.Fatalf("ok = %v", ok)
			}
			if ok && FilenameFor(att, "ID1") != tt.filename {
				t.Errorf("filename = %q, quero %q", FilenameFor(att, "ID1"), tt.filename)
			}
		})
	}
}

// oggOpus monta um Ogg Opus mínimo: página do OpusHead (com pre-skip) e uma última página com a posição final.
func oggOpus(granule uint64, preSkip uint16) []byte {
	page := func(granule uint64, payload []byte) []byte {
		header := make([]byte, 27)
		copy(header, "OggS")
		binary.LittleEndian.PutUint64(header[6:], granule)
		header[26] = 1
		return append(append(header, byte(len(payload))), payload...)
	}
	head := make([]byte, 19)
	copy(head, "OpusHead")
	head[8] = 1
	head[9] = 1
	binary.LittleEndian.PutUint16(head[10:], preSkip)
	return append(page(0, head), page(granule, bytes.Repeat([]byte{0xAA}, 20))...)
}

func pngImage(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 120, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}
