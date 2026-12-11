package messages

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"floume/wwebjs-whatsmeow/internal/events"
	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/jid"
	"floume/wwebjs-whatsmeow/internal/messaging"
	"floume/wwebjs-whatsmeow/internal/serialize"
)

// fakeService responde como o motor de mensagens e anota o que as rotas pediram.
type fakeService struct {
	err     error
	message *serialize.Message
	quoted  *serialize.Message
	media   *messaging.DownloadedMedia
	contact *messaging.Contact

	calls []string
	send  messaging.SendRequest
}

func (f *fakeService) note(parts ...string) { f.calls = append(f.calls, strings.Join(parts, "|")) }

func (f *fakeService) Send(_ context.Context, session string, req messaging.SendRequest) (*serialize.Message, error) {
	f.send = req
	f.note("send", session, req.ChatID, req.ContentType, string(req.Content))
	return f.message, f.err
}
func (f *fakeService) Reply(_ context.Context, session, messageID string, req messaging.SendRequest) (*serialize.Message, error) {
	f.send = req
	f.note("reply", session, messageID, req.ChatID, req.ContentType, string(req.Content))
	return f.message, f.err
}
func (f *fakeService) React(_ context.Context, session, chat, id, reaction string) error {
	f.note("react", session, chat, id, reaction)
	return f.err
}
func (f *fakeService) Edit(_ context.Context, session, chat, id, text string) (*serialize.Message, error) {
	f.note("edit", session, chat, id, text)
	return f.message, f.err
}
func (f *fakeService) Delete(_ context.Context, session, chat, id string, everyone bool) error {
	f.note("delete", session, chat, id, boolText(everyone))
	return f.err
}
func (f *fakeService) Forward(_ context.Context, session, chat, id, dest string) (*serialize.Message, error) {
	f.note("forward", session, chat, id, dest)
	return f.message, f.err
}
func (f *fakeService) MarkSeen(_ context.Context, session, chat string) error {
	f.note("seen", session, chat)
	return f.err
}
func (f *fakeService) SetChatState(_ context.Context, session, chat string, state messaging.ChatState) error {
	f.note("state", session, chat, string(state))
	return f.err
}
func (f *fakeService) Star(_ context.Context, session, chat, id string, starred bool) error {
	f.note("star", session, chat, id, boolText(starred))
	return f.err
}
func (f *fakeService) DownloadMedia(_ context.Context, session, chat, id string) (*messaging.DownloadedMedia, error) {
	f.note("download", session, chat, id)
	return f.media, f.err
}
func (f *fakeService) Get(_ context.Context, session, chat, id string) (*serialize.Message, error) {
	f.note("get", session, chat, id)
	return f.message, f.err
}
func (f *fakeService) Quoted(_ context.Context, session, chat, id string) (*serialize.Message, error) {
	f.note("quoted", session, chat, id)
	return f.quoted, f.err
}
func (f *fakeService) Author(_ context.Context, session, chat, id string) (*messaging.Contact, error) {
	f.note("author", session, chat, id)
	return f.contact, f.err
}

func boolText(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

const bodyLimit = 2000

func call(t *testing.T, svc Service, path, body string) (*http.Response, string) {
	t.Helper()
	mux := http.NewServeMux()
	for _, route := range RoutesFor(svc, zerolog.Nop(), Options{BodyLimit: bodyLimit}) {
		mux.Handle(route.Method+" "+route.Path, route.Handler)
	}
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(http.MethodPost, path, reader)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	raw, _ := io.ReadAll(rec.Result().Body)
	return rec.Result(), strings.TrimSpace(string(raw))
}

func sample() *serialize.Message {
	id := events.MessageID{FromMe: true, Remote: "5511999990000@c.us", ID: "3EB0A1", Serialized: "true_5511999990000@c.us_3EB0A1"}
	return &serialize.Message{ID: id, Ack: 1, Body: "oi", Type: "chat", FromMe: true, VCards: []string{}, MentionedIDs: []string{}, GroupMentions: []any{}, Links: []any{}}
}

const ref = `{"chatId":"5511999990000@c.us","messageId":"3EB0A1"`

func TestRoutesCallTheServiceAndAnswerLikeTheContract(t *testing.T) {
	number := "5511999990000"
	tests := []struct {
		name     string
		path     string
		body     string
		svc      *fakeService
		wantCall string
		// contains: trechos que a resposta precisa ter (o envelope de cada rota do Node).
		contains []string
	}{
		{"sendMessage texto", "/client/sendMessage/loja", `{"chatId":"5511999990000@c.us","contentType":"string","content":"Olá"}`,
			&fakeService{message: sample()}, `send|loja|5511999990000@c.us|string|"Olá"`,
			[]string{`{"success":true,"message":{`, `"_serialized":"true_5511999990000@c.us_3EB0A1"`, `"id":"3EB0A1"`}},
		{"sendMessage mídia por URL", "/client/sendMessage/loja", `{"chatId":"5511999990000@c.us","contentType":"MessageMediaFromURL","content":"https://x.test/a.pdf","options":{"caption":"segue"}}`,
			&fakeService{message: sample()}, `send|loja|5511999990000@c.us|MessageMediaFromURL|"https://x.test/a.pdf"`, []string{`{"success":true,"message":{`}},
		{"reply", "/message/reply/loja", ref + `,"contentType":"string","content":"resposta"}`,
			&fakeService{message: sample()}, `reply|loja|3EB0A1|5511999990000@c.us|string|"resposta"`, []string{`{"success":true,"repliedMessage":{`}},
		{"react", "/message/react/loja", ref + `,"reaction":"👍"}`, &fakeService{}, "react|loja|5511999990000@c.us|3EB0A1|👍", []string{`{"success":true,"result":true}`}},
		{"react sem reaction remove", "/message/react/loja", ref + `}`, &fakeService{}, "react|loja|5511999990000@c.us|3EB0A1|", []string{`{"success":true,"result":true}`}},
		{"edit", "/message/edit/loja", ref + `,"content":"novo"}`, &fakeService{message: sample()}, "edit|loja|5511999990000@c.us|3EB0A1|novo", []string{`{"success":true,"message":{`}},
		{"delete para todos", "/message/delete/loja", ref + `,"everyone":true}`, &fakeService{}, "delete|loja|5511999990000@c.us|3EB0A1|true", []string{`{"success":true,"result":true}`}},
		{"delete sem everyone é só local", "/message/delete/loja", ref + `,"clearMedia":true}`, &fakeService{}, "delete|loja|5511999990000@c.us|3EB0A1|false", []string{`{"success":true,"result":true}`}},
		{"forward", "/message/forward/loja", ref + `,"destinationChatId":"5511777770000@c.us"}`,
			&fakeService{message: sample()}, "forward|loja|5511999990000@c.us|3EB0A1|5511777770000@c.us", []string{`{"success":true,"result":{`, `"id":"3EB0A1"`}},
		{"downloadMedia com nome", "/message/downloadMedia/loja", ref + `}`,
			&fakeService{media: &messaging.DownloadedMedia{Mimetype: "application/pdf", Filename: "nota.pdf", Data: []byte("pdf!")}}, "download|loja|5511999990000@c.us|3EB0A1",
			[]string{`{"success":true,"messageMedia":{"mimetype":"application/pdf","data":"cGRmIQ==","filename":"nota.pdf","filesize":4}}`}},
		{"downloadMedia sem nome", "/message/downloadMedia/loja", ref + `}`,
			&fakeService{media: &messaging.DownloadedMedia{Mimetype: "image/jpeg", Data: []byte("jpg")}}, "download|loja|5511999990000@c.us|3EB0A1",
			[]string{`"filename":null`, `"filesize":3`}},
		{"chat/sendSeen", "/chat/sendSeen/loja", `{"chatId":"5511999990000@c.us"}`, &fakeService{}, "seen|loja|5511999990000@c.us", []string{`{"success":true,"result":true}`}},
		{"client/sendSeen", "/client/sendSeen/loja", `{"chatId":"5511999990000@c.us"}`, &fakeService{}, "seen|loja|5511999990000@c.us", []string{`{"success":true,"result":true}`}},
		{"sendStateTyping", "/chat/sendStateTyping/loja", `{"chatId":"5511999990000@c.us"}`, &fakeService{}, "state|loja|5511999990000@c.us|typing", []string{`{"success":true,"result":true}`}},
		{"sendStateRecording", "/chat/sendStateRecording/loja", `{"chatId":"5511999990000@c.us"}`, &fakeService{}, "state|loja|5511999990000@c.us|recording", []string{`{"success":true,"result":true}`}},
		{"clearState", "/chat/clearState/loja", `{"chatId":"5511999990000@c.us"}`, &fakeService{}, "state|loja|5511999990000@c.us|clear", []string{`{"success":true,"result":true}`}},
		{"star", "/message/star/loja", ref + `}`, &fakeService{}, "star|loja|5511999990000@c.us|3EB0A1|true", []string{`{"success":true,"result":true}`}},
		{"unstar", "/message/unstar/loja", ref + `}`, &fakeService{}, "star|loja|5511999990000@c.us|3EB0A1|false", []string{`{"success":true,"result":true}`}},
		{"getClassInfo", "/message/getClassInfo/loja", ref + `}`, &fakeService{message: sample()}, "get|loja|5511999990000@c.us|3EB0A1", []string{`{"success":true,"message":{`}},
		{"getQuotedMessage", "/message/getQuotedMessage/loja", ref + `}`, &fakeService{quoted: sample()}, "quoted|loja|5511999990000@c.us|3EB0A1", []string{`{"success":true,"quotedMessage":{`}},
		{"getQuotedMessage sem citação", "/message/getQuotedMessage/loja", ref + `}`, &fakeService{}, "quoted|loja|5511999990000@c.us|3EB0A1", []string{`{"success":true}`}},
		{"getContact", "/message/getContact/loja", ref + `}`,
			&fakeService{contact: &messaging.Contact{ID: &jid.WID{Server: "c.us", User: number, Serialized: number + "@c.us"}, Number: &number, IsUser: true}},
			"author|loja|5511999990000@c.us|3EB0A1", []string{`{"success":true,"contact":{"id":{"server":"c.us","user":"5511999990000","_serialized":"5511999990000@c.us"},"number":"5511999990000"`}},
		{"getGroupMentions", "/message/getGroupMentions/loja", ref + `}`, &fakeService{message: sample()}, "get|loja|5511999990000@c.us|3EB0A1", []string{`{"success":true,"result":[]}`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, body := call(t, tt.svc, tt.path, tt.body)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d corpo = %s", resp.StatusCode, body)
			}
			if !reflect.DeepEqual(tt.svc.calls, []string{tt.wantCall}) {
				t.Errorf("chamadas = %v, quero [%s]", tt.svc.calls, tt.wantCall)
			}
			for _, want := range tt.contains {
				if !strings.Contains(body, want) {
					t.Errorf("resposta sem %s:\n%s", want, body)
				}
			}
		})
	}
}

func TestSendMessagePassesOptions(t *testing.T) {
	svc := &fakeService{message: sample()}
	body := `{"chatId":"5511999990000@c.us","contentType":"MessageMedia","content":{"mimetype":"audio/ogg","data":"AAAA","filename":"a.ogg"},
		"options":{"sendAudioAsVoice":true,"sendVideoAsGif":true,"caption":"c","quotedMessageId":"Q1","mentions":["5511777770000@c.us"],"waitUntilMsgSent":true,"linkPreview":false}}`
	if resp, raw := call(t, svc, "/client/sendMessage/loja", body); resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d %s", resp.StatusCode, raw)
	}
	opts := svc.send.Options
	if !opts.SendAudioAsVoice || !opts.SendVideoAsGif || opts.Caption != "c" || opts.QuotedMessageID != "Q1" || len(opts.Mentions) != 1 {
		t.Errorf("options = %+v", opts)
	}
}

func TestDownloadMediaAsDataIsBinary(t *testing.T) {
	svc := &fakeService{media: &messaging.DownloadedMedia{Mimetype: "application/pdf", Filename: "nota fiscal\r\nX-Evil: 1.pdf", Data: []byte("%PDF")}}
	resp, body := call(t, svc, "/message/downloadMediaAsData/loja", ref+`}`)
	if resp.StatusCode != http.StatusOK || body != "%PDF" {
		t.Fatalf("status = %d corpo = %q", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Content-Type"); got != "application/pdf" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := resp.Header.Get("Content-Length"); got != "4" {
		t.Errorf("Content-Length = %q", got)
	}
	// O nome vem do remetente: quebra de linha não pode virar outro header.
	if got := resp.Header.Get("Content-Disposition"); got != "attachment; filename=nota%20fiscal%0D%0AX-Evil:%201.pdf" || resp.Header.Get("X-Evil") != "" {
		t.Errorf("Content-Disposition = %q", got)
	}

	svc = &fakeService{media: &messaging.DownloadedMedia{Mimetype: "image/jpeg", Data: []byte("jpg")}}
	resp, _ = call(t, svc, "/message/downloadMediaAsData/loja", ref+`}`)
	if resp.Header.Get("Content-Disposition") != "" {
		t.Error("mídia sem nome não leva Content-Disposition")
	}

	svc = &fakeService{err: messaging.ErrMediaNotFound}
	resp, body = call(t, svc, "/message/downloadMediaAsData/loja", ref+`}`)
	if resp.StatusCode != http.StatusInternalServerError || body != `{"success":false,"error":"Message media not found"}` {
		t.Errorf("erro = %d %s", resp.StatusCode, body)
	}
}

func TestErrorsFromTheServiceBecomeShortResponses(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		status int
		body   string
	}{
		{"mensagem não encontrada segue o status do Node", messaging.ErrMessageNotFound, 500, `{"success":false,"error":"Message not found"}`},
		{"contentType inválido", messaging.ErrInvalidContentType, 400, `{"success":false,"error":"invalid contentType"}`},
		{"chatId inválido", messaging.ErrInvalidChatID, 400, `{"success":false,"error":"invalid chatId"}`},
		{"mídia grande demais", messaging.ErrMediaTooLarge, 413, `{"success":false,"error":"media too large"}`},
		{"canal não suportado vira 501 com o texto que o api/ trata", messaging.ErrNotSupported, 501, `{"success":false,"error":"not_supported_by_baileys","message":"not_supported_by_baileys"}`},
		{"falha de envio", messaging.ErrSendFailed, 500, `{"success":false,"error":"message_send_failed"}`},
		{"erro inesperado não vaza detalhe", errors.New("SQLITE_BUSY: /dados/sessions/whatsmeow.db"), 500, `{"success":false,"error":"internal_error"}`},
	}
	paths := []struct{ path, body string }{
		{"/client/sendMessage/loja", `{"chatId":"x","contentType":"string","content":"oi"}`},
		{"/message/reply/loja", ref + `,"contentType":"string","content":"oi"}`},
		{"/message/react/loja", ref + `}`},
		{"/message/edit/loja", ref + `,"content":"x"}`},
		{"/message/delete/loja", ref + `}`},
		{"/message/forward/loja", ref + `}`},
		{"/message/downloadMedia/loja", ref + `}`},
		{"/chat/sendSeen/loja", `{"chatId":"x"}`},
		{"/chat/sendStateTyping/loja", `{"chatId":"x"}`},
		{"/message/star/loja", ref + `}`},
		{"/message/getClassInfo/loja", ref + `}`},
		{"/message/getQuotedMessage/loja", ref + `}`},
		{"/message/getContact/loja", ref + `}`},
		{"/message/getGroupMentions/loja", ref + `}`},
	}
	for _, tt := range tests {
		for _, p := range paths {
			resp, body := call(t, &fakeService{err: tt.err}, p.path, p.body)
			if resp.StatusCode != tt.status || body != tt.body {
				t.Errorf("%s em %s: %d %s\n quero %d %s", tt.name, p.path, resp.StatusCode, body, tt.status, tt.body)
			}
		}
	}
}

func TestInvalidBodiesAreRejectedBeforeTheService(t *testing.T) {
	tests := []struct {
		name   string
		path   string
		body   string
		status int
		want   string
	}{
		{"JSON quebrado", "/client/sendMessage/loja", `{"chatId":`, 400, `{"success":false,"error":"invalid request body"}`},
		{"chatId com tipo errado", "/client/sendMessage/loja", `{"chatId":123}`, 400, `{"success":false,"error":"invalid request body"}`},
		{"options com tipo errado", "/client/sendMessage/loja", `{"chatId":"x","options":{"sendAudioAsVoice":"sim"}}`, 400, `{"success":false,"error":"invalid request body"}`},
		{"everyone com tipo errado", "/message/delete/loja", ref + `,"everyone":"true"}`, 400, `{"success":false,"error":"invalid request body"}`},
		{"edit com content que não é texto", "/message/edit/loja", ref + `,"content":{"a":1}}`, 400, `{"success":false,"error":"invalid content"}`},
		{"edit sem content", "/message/edit/loja", ref + `}`, 400, `{"success":false,"error":"invalid content"}`},
		{"corpo acima do limite", "/client/sendMessage/loja", `{"chatId":"x","contentType":"string","content":"` + strings.Repeat("a", bodyLimit) + `"}`, 413, `{"success":false,"error":"request entity too large"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &fakeService{message: sample()}
			resp, body := call(t, svc, tt.path, tt.body)
			if resp.StatusCode != tt.status || body != tt.want {
				t.Errorf("%d %s\n quero %d %s", resp.StatusCode, body, tt.status, tt.want)
			}
			if len(svc.calls) != 0 {
				t.Errorf("o serviço foi chamado: %v", svc.calls)
			}
		})
	}
}

func TestNotSupportedRoutesAnswer501(t *testing.T) {
	want := `{"success":false,"error":"not_supported_by_baileys","message":"not_supported_by_baileys"}`
	for _, path := range notSupportedPaths {
		svc := &fakeService{}
		resp, body := call(t, svc, strings.Replace(path, "{sessionId}", "loja", 1), ref+`}`)
		if resp.StatusCode != http.StatusNotImplemented || body != want || len(svc.calls) != 0 {
			t.Errorf("%s: %d %s", path, resp.StatusCode, body)
		}
	}
}

// Todas as rotas de mensagens exigem x-api-key e sessão conectada, e nenhum caminho se repete
// (o ServeMux derruba a subida do serviço com padrão duplicado).
func TestEveryRouteRequiresKeyAndConnectedSession(t *testing.T) {
	routes := RoutesFor(&fakeService{}, zerolog.Nop(), Options{BodyLimit: bodyLimit})
	seen := make(map[string]bool)
	for _, route := range routes {
		key := route.Method + " " + route.Path
		if seen[key] {
			t.Errorf("rota duplicada: %s", key)
		}
		seen[key] = true
		if route.Public || route.Session != httpapi.SessionConnected || route.Method != http.MethodPost || !strings.HasSuffix(route.Path, "/{sessionId}") {
			t.Errorf("rota %s: public=%v session=%v", key, route.Public, route.Session)
		}
	}
	for _, want := range []string{
		"POST /client/sendMessage/{sessionId}", "POST /client/sendSeen/{sessionId}", "POST /chat/sendSeen/{sessionId}",
		"POST /chat/sendStateTyping/{sessionId}", "POST /chat/sendStateRecording/{sessionId}", "POST /chat/clearState/{sessionId}",
		"POST /message/reply/{sessionId}", "POST /message/react/{sessionId}", "POST /message/edit/{sessionId}", "POST /message/delete/{sessionId}",
		"POST /message/forward/{sessionId}", "POST /message/downloadMedia/{sessionId}", "POST /message/downloadMediaAsData/{sessionId}",
		"POST /message/getContact/{sessionId}", "POST /message/getClassInfo/{sessionId}", "POST /message/getQuotedMessage/{sessionId}",
		"POST /message/star/{sessionId}", "POST /message/unstar/{sessionId}", "POST /message/getGroupMentions/{sessionId}",
		"POST /message/getInfo/{sessionId}", "POST /message/getMentions/{sessionId}", "POST /message/getOrder/{sessionId}",
		"POST /message/getPayment/{sessionId}", "POST /message/getPollVotes/{sessionId}", "POST /message/getReactions/{sessionId}",
		"POST /message/runMethod/{sessionId}",
	} {
		if !seen[want] {
			t.Errorf("rota do contrato ausente: %s", want)
		}
	}
	if len(routes) != 26 {
		t.Errorf("rotas = %d, quero 26 (todas as /message do contrato e as 6 de envio, lido e estado)", len(routes))
	}
}
