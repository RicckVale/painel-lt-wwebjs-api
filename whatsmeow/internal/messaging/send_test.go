package messaging

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"

	"floume/wwebjs-whatsmeow/internal/events"
	"floume/wwebjs-whatsmeow/internal/serialize"
)

func b64(data string) string { return base64.StdEncoding.EncodeToString([]byte(data)) }

func mediaJSON(mimetype, filename string) []byte {
	return []byte(`{"mimetype":"` + mimetype + `","data":"` + b64("conteudo") + `","filename":"` + filename + `"}`)
}

func TestSendContentTypes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/grande.bin" {
			_, _ = w.Write(bytes.Repeat([]byte("x"), 5000))
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write([]byte("%PDF-1.4"))
	}))
	defer server.Close()

	tests := []struct {
		name    string
		req     SendRequest
		to      string
		uploads []whatsmeow.MediaType
		check   func(t *testing.T, sent *waE2E.Message, out *serialize.Message)
	}{
		{"texto", SendRequest{ChatID: mariaChat, ContentType: ContentString, Content: []byte(`"Olá"`)}, maria.String(), nil,
			func(t *testing.T, sent *waE2E.Message, out *serialize.Message) {
				if sent.GetConversation() != "Olá" || out.Type != "chat" || out.Body != "Olá" {
					t.Errorf("sent=%v out=%+v", sent, out)
				}
			}},
		{"texto para número sem sufixo e para grupo usa o JID certo", SendRequest{ChatID: "5511999990000", ContentType: ContentString, Content: []byte(`"oi"`)}, maria.String(), nil, nil},
		{"texto com menções", SendRequest{ChatID: groupChat, ContentType: ContentString, Content: []byte(`"oi @5511999990000"`),
			Options: SendOptions{Mentions: jsonList(`"5511999990000@c.us"`, `{"id":{"_serialized":"5511777770000@c.us"}}`, `"lixo"`, `"120363000000000001@g.us"`)}}, group.String(), nil,
			func(t *testing.T, sent *waE2E.Message, out *serialize.Message) {
				want := []string{maria.String(), joao.String()}
				if got := sent.GetExtendedTextMessage().GetContextInfo().GetMentionedJID(); !reflect.DeepEqual(got, want) {
					t.Errorf("mentionedJID = %v", got)
				}
				if !reflect.DeepEqual(out.MentionedIDs, []string{mariaChat, "5511777770000@c.us"}) || out.Author != "5511888880000@c.us" {
					t.Errorf("out = %+v", out)
				}
			}},
		{"imagem com legenda", SendRequest{ChatID: mariaChat, ContentType: ContentMedia, Content: mediaJSON("image/jpeg", "foto.jpg"), Options: SendOptions{Caption: "veja"}},
			maria.String(), []whatsmeow.MediaType{whatsmeow.MediaImage},
			func(t *testing.T, sent *waE2E.Message, out *serialize.Message) {
				img := sent.GetImageMessage()
				if img.GetCaption() != "veja" || img.GetMimetype() != "image/jpeg" || img.GetDirectPath() != "/v/x" || img.GetFileLength() != 8 {
					t.Errorf("image = %v", img)
				}
				if out.Type != "image" || !out.HasMedia || out.Body != "veja" {
					t.Errorf("out = %+v", out)
				}
			}},
		{"áudio de voz (PTT)", SendRequest{ChatID: mariaChat, ContentType: ContentMedia, Content: mediaJSON("audio/mpeg", ""), Options: SendOptions{SendAudioAsVoice: true}},
			maria.String(), []whatsmeow.MediaType{whatsmeow.MediaAudio},
			func(t *testing.T, sent *waE2E.Message, out *serialize.Message) {
				if !sent.GetAudioMessage().GetPTT() || sent.GetAudioMessage().GetMimetype() != "audio/ogg; codecs=opus" || out.Type != "ptt" {
					t.Errorf("audio = %v out.type=%s", sent.GetAudioMessage(), out.Type)
				}
			}},
		{"vídeo como gif", SendRequest{ChatID: mariaChat, ContentType: ContentMedia, Content: mediaJSON("video/mp4", ""), Options: SendOptions{SendVideoAsGif: true}},
			maria.String(), []whatsmeow.MediaType{whatsmeow.MediaVideo},
			func(t *testing.T, sent *waE2E.Message, out *serialize.Message) {
				if !sent.GetVideoMessage().GetGifPlayback() || !out.IsGif {
					t.Errorf("video = %v", sent.GetVideoMessage())
				}
			}},
		{"documento", SendRequest{ChatID: mariaChat, ContentType: ContentMedia, Content: mediaJSON("application/pdf", "nota.pdf")},
			maria.String(), []whatsmeow.MediaType{whatsmeow.MediaDocument},
			func(t *testing.T, sent *waE2E.Message, out *serialize.Message) {
				if sent.GetDocumentMessage().GetFileName() != "nota.pdf" || out.Type != "document" || out.Data.Filename != "nota.pdf" {
					t.Errorf("document = %v", sent.GetDocumentMessage())
				}
			}},
		{"imagem forçada como documento", SendRequest{ChatID: mariaChat, ContentType: ContentMedia, Content: mediaJSON("image/png", "a.png"), Options: SendOptions{SendMediaAsDocument: true}},
			maria.String(), []whatsmeow.MediaType{whatsmeow.MediaDocument},
			func(t *testing.T, sent *waE2E.Message, _ *serialize.Message) {
				if sent.GetDocumentMessage() == nil {
					t.Error("deveria ser documento")
				}
			}},
		{"texto com options.media vira mídia com legenda", SendRequest{ChatID: mariaChat, ContentType: ContentString, Content: []byte(`"legenda"`),
			Options: SendOptions{Media: &MediaContent{Mimetype: "image/png", Data: b64("png")}}}, maria.String(), []whatsmeow.MediaType{whatsmeow.MediaImage},
			func(t *testing.T, sent *waE2E.Message, _ *serialize.Message) {
				if sent.GetImageMessage().GetCaption() != "legenda" {
					t.Errorf("image = %v", sent.GetImageMessage())
				}
			}},
		{"mídia por URL", SendRequest{ChatID: mariaChat, ContentType: ContentMediaFromURL, Content: []byte(`"` + server.URL + `/docs/contrato.pdf"`), Options: SendOptions{Caption: "segue"}},
			maria.String(), []whatsmeow.MediaType{whatsmeow.MediaDocument},
			func(t *testing.T, sent *waE2E.Message, _ *serialize.Message) {
				doc := sent.GetDocumentMessage()
				if doc.GetFileName() != "contrato.pdf" || doc.GetMimetype() != "application/pdf" || doc.GetCaption() != "segue" || doc.GetFileLength() != 8 {
					t.Errorf("document = %v", doc)
				}
			}},
		{"localização com descrição em texto", SendRequest{ChatID: mariaChat, ContentType: ContentLocation, Content: []byte(`{"latitude":-23.5,"longitude":"-46.6","description":"Loja"}`)},
			maria.String(), nil,
			func(t *testing.T, sent *waE2E.Message, out *serialize.Message) {
				loc := sent.GetLocationMessage()
				if loc.GetDegreesLatitude() != -23.5 || loc.GetDegreesLongitude() != -46.6 || loc.GetName() != "Loja" || loc.Address != nil {
					t.Errorf("location = %v", loc)
				}
				if out.Type != "location" || out.Location == nil || out.Location.Latitude != -23.5 {
					t.Errorf("out = %+v", out)
				}
			}},
		{"localização com descrição em objeto", SendRequest{ChatID: mariaChat, ContentType: ContentLocation,
			Content: []byte(`{"latitude":1,"longitude":2,"description":{"name":"Loja","address":"Rua A","url":"https://x.test"}}`)}, maria.String(), nil,
			func(t *testing.T, sent *waE2E.Message, _ *serialize.Message) {
				loc := sent.GetLocationMessage()
				if loc.GetName() != "Loja" || loc.GetAddress() != "Rua A" || loc.GetURL() != "https://x.test" {
					t.Errorf("location = %v", loc)
				}
			}},
		{"contato salvo usa o nome", SendRequest{ChatID: mariaChat, ContentType: ContentContact, Content: []byte(`{"contactId":"5511777770000"}`)}, maria.String(), nil,
			func(t *testing.T, sent *waE2E.Message, out *serialize.Message) {
				want := "BEGIN:VCARD\nVERSION:3.0\nFN:João Silva\nTEL;type=CELL;type=VOICE;waid=5511777770000:+5511777770000\nEND:VCARD"
				if sent.GetContactMessage().GetVcard() != want || sent.GetContactMessage().GetDisplayName() != "João Silva" {
					t.Errorf("contact = %v", sent.GetContactMessage())
				}
				if out.Type != "vcard" || !reflect.DeepEqual(out.VCards, []string{want}) {
					t.Errorf("out = %+v", out)
				}
			}},
		{"contato sem nome usa o número", SendRequest{ChatID: mariaChat, ContentType: ContentContact, Content: []byte(`{"contactId":"5511999990000@c.us"}`)}, maria.String(), nil,
			func(t *testing.T, sent *waE2E.Message, _ *serialize.Message) {
				if sent.GetContactMessage().GetDisplayName() != "5511999990000" {
					t.Errorf("contact = %v", sent.GetContactMessage())
				}
			}},
		{"enquete de resposta única", SendRequest{ChatID: mariaChat, ContentType: ContentPoll, Content: []byte(`{"pollName":" Gato ou cão? ","pollOptions":["Gato",{"name":"Cão"},""]}`)},
			maria.String(), nil,
			func(t *testing.T, sent *waE2E.Message, out *serialize.Message) {
				poll := sent.GetPollCreationMessageV3()
				if poll.GetName() != "Gato ou cão?" || len(poll.GetOptions()) != 2 || poll.GetSelectableOptionsCount() != 1 {
					t.Errorf("poll = %v", poll)
				}
				if out.Type != "poll_creation" || out.PollName != "Gato ou cão?" || len(out.PollOptions) != 2 || *out.AllowMultipleAnswers {
					t.Errorf("out = %+v", out)
				}
			}},
		{"enquete de múltipla escolha", SendRequest{ChatID: mariaChat, ContentType: ContentPoll,
			Content: []byte(`{"pollName":"Quais?","pollOptions":["A","B","C"],"options":{"allowMultipleAnswers":true}}`)}, maria.String(), nil,
			func(t *testing.T, sent *waE2E.Message, out *serialize.Message) {
				if sent.GetPollCreationMessageV3().GetSelectableOptionsCount() != 3 || !*out.AllowMultipleAnswers {
					t.Errorf("poll = %v", sent.GetPollCreationMessageV3())
				}
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, Config{})
			out, err := h.svc.Send(t.Context(), sessionID, tt.req)
			if err != nil {
				t.Fatalf("erro = %v", err)
			}
			if len(h.client.sent) != 1 || h.client.sent[0].to.String() != tt.to {
				t.Fatalf("enviadas = %+v, quero 1 para %s", h.client.sent, tt.to)
			}
			if !reflect.DeepEqual(h.client.uploads, tt.uploads) {
				t.Errorf("uploads = %v, quero %v", h.client.uploads, tt.uploads)
			}
			// Resposta: mensagem nossa, ack 1, com o id devolvido pelo servidor (o api/ lê message.id._serialized e message.id.id).
			if out.ID.ID != "3EB0SENT1" || !out.FromMe || out.Ack != events.AckServer || out.Timestamp != now.Unix() || out.From != "5511888880000@c.us" {
				t.Errorf("out = %+v", out)
			}
			// O eco sai uma vez (`message_create`), seguido do ack de servidor.
			if got := h.types(); !equalStrings(got, []string{events.MessageCreate, events.MessageAck}) {
				t.Errorf("eventos = %v", got)
			}
			if create := h.payload(events.MessageCreate, 0); dig(create, "message", "id", "id") != "3EB0SENT1" {
				t.Errorf("message_create = %v", create)
			}
			if ack := h.payload(events.MessageAck, 0); ack["ack"] != float64(1) || dig(ack, "message", "id", "id") != "3EB0SENT1" {
				t.Errorf("message_ack = %v", ack)
			}
			if rec := h.stored("3EB0SENT1"); rec == nil || !rec.Source.FromMe || rec.Ack != events.AckServer {
				t.Errorf("guardada = %+v", rec)
			}
			if tt.check != nil {
				tt.check(t, h.client.sent[0].message, out)
			}
		})
	}
}

func jsonList(items ...string) []json.RawMessage {
	out := make([]json.RawMessage, 0, len(items))
	for _, item := range items {
		out = append(out, json.RawMessage(item))
	}
	return out
}

func TestSendRejectsInvalidInput(t *testing.T) {
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), 5000))
	}))
	defer big.Close()

	tests := []struct {
		name    string
		session string
		req     SendRequest
		setup   func(c *fakeClient)
		want    *Error
	}{
		{"sessão inexistente", "outra", SendRequest{ChatID: mariaChat, ContentType: ContentString, Content: []byte(`"oi"`)}, nil, ErrSessionNotFound},
		{"chatId vazio", sessionID, SendRequest{ContentType: ContentString, Content: []byte(`"oi"`)}, nil, ErrChatIDRequired},
		{"chatId inválido", sessionID, SendRequest{ChatID: "abc@c.us", ContentType: ContentString, Content: []byte(`"oi"`)}, nil, ErrInvalidChatID},
		{"canal não é atendido", sessionID, SendRequest{ChatID: "120363@newsletter", ContentType: ContentString, Content: []byte(`"oi"`)}, nil, ErrNotSupported},
		{"contentType desconhecido", sessionID, SendRequest{ChatID: mariaChat, ContentType: "Buttons", Content: []byte(`{}`)}, nil, ErrInvalidContentType},
		{"contentType vazio", sessionID, SendRequest{ChatID: mariaChat, Content: []byte(`"oi"`)}, nil, ErrInvalidContentType},
		{"texto que não é string", sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentString, Content: []byte(`{"a":1}`)}, nil, ErrInvalidContent},
		{"texto vazio", sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentString, Content: []byte(`""`)}, nil, ErrInvalidContent},
		{"sem content", sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentString}, nil, ErrInvalidContent},
		{"mídia sem mimetype", sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentMedia, Content: []byte(`{"data":"` + b64("x") + `"}`)}, nil, ErrInvalidMedia},
		{"mídia sem dados", sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentMedia, Content: []byte(`{"mimetype":"image/png"}`)}, nil, ErrInvalidMedia},
		{"mídia com base64 inválido", sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentMedia, Content: []byte(`{"mimetype":"image/png","data":"@@@"}`)}, nil, ErrInvalidMedia},
		{"options.media incompleto", sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentString, Content: []byte(`"x"`), Options: SendOptions{Media: &MediaContent{Mimetype: "image/png"}}}, nil, ErrInvalidMedia},
		{"figurinha que não é webp", sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentMedia, Content: mediaJSON("image/png", ""), Options: SendOptions{SendMediaAsSticker: true}}, nil, ErrStickerNeedsWebp},
		{"URL com protocolo proibido", sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentMediaFromURL, Content: []byte(`"file:///etc/passwd"`)}, nil, ErrInvalidURLProtocol},
		{"URL inválida", sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentMediaFromURL, Content: []byte(`"não é url"`)}, nil, ErrInvalidMediaURL},
		{"URL acima de MAX_ATTACHMENT_SIZE", sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentMediaFromURL, Content: []byte(`"` + big.URL + `/grande.bin"`)}, nil, ErrMediaTooLarge},
		{"URL que não responde", sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentMediaFromURL, Content: []byte(`"http://127.0.0.1:1/x"`)}, nil, ErrMediaURLFailed},
		{"localização fora da faixa", sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentLocation, Content: []byte(`{"latitude":91,"longitude":0}`)}, nil, ErrInvalidContent},
		{"localização sem coordenadas", sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentLocation, Content: []byte(`{"description":"x"}`)}, nil, ErrInvalidContent},
		{"contato sem id", sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentContact, Content: []byte(`{}`)}, nil, ErrInvalidContent},
		{"contato que é grupo", sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentContact, Content: []byte(`{"contactId":"120363000000000001@g.us"}`)}, nil, ErrInvalidContent},
		{"enquete com uma opção", sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentPoll, Content: []byte(`{"pollName":"x","pollOptions":["só uma"]}`)}, nil, ErrInvalidContent},
		{"enquete sem nome", sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentPoll, Content: []byte(`{"pollOptions":["a","b"]}`)}, nil, ErrInvalidContent},
		{"enquete com opções demais", sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentPoll, Content: []byte(`{"pollName":"x","pollOptions":["1","2","3","4","5","6","7","8","9","10","11","12","13"]}`)}, nil, ErrInvalidContent},
		{"falha no upload", sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentMedia, Content: mediaJSON("image/png", "")}, func(c *fakeClient) { c.uploadErr = errors.New("mmg fora") }, ErrUploadFailed},
		{"falha no envio", sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentString, Content: []byte(`"oi"`)}, func(c *fakeClient) { c.sendErr = errors.New("server returned error 479: token secreto") }, ErrSendFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, Config{})
			if tt.setup != nil {
				tt.setup(h.client)
			}
			out, err := h.svc.Send(t.Context(), tt.session, tt.req)
			if !errors.Is(err, tt.want) || out != nil {
				t.Fatalf("erro = %v, quero %v", err, tt.want)
			}
			// O detalhe técnico do erro nunca vai na mensagem que a rota devolve.
			if strings.Contains(err.Error(), "token secreto") {
				t.Errorf("erro vazou detalhe interno: %q", err.Error())
			}
			// Envio recusado ou falho não publica eco nem guarda mensagem.
			if got := h.types(); len(got) != 0 {
				t.Errorf("eventos = %v", got)
			}
			if len(h.client.sent) != 0 {
				t.Errorf("algo foi enviado: %+v", h.client.sent)
			}
		})
	}
}

func TestSendWithQuotedMessageID(t *testing.T) {
	h := newHarness(t, Config{})
	h.receive(incoming("IN1", group, maria, &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
		Text: proto.String("pergunta"), ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String("MAIS-ANTIGA"), QuotedMessage: text("x")}}}))
	h.reset()

	out, err := h.svc.Send(t.Context(), sessionID, SendRequest{ChatID: groupChat, ContentType: ContentString, Content: []byte(`"resposta"`),
		Options: SendOptions{QuotedMessageID: "false_120363000000000001@g.us_IN1_5511999990000@c.us"}})
	if err != nil {
		t.Fatal(err)
	}
	info := h.client.sent[0].message.GetExtendedTextMessage().GetContextInfo()
	if info.GetStanzaID() != "IN1" || info.GetParticipant() != maria.String() || info.GetQuotedMessage().GetExtendedTextMessage().GetText() != "pergunta" {
		t.Errorf("contextInfo = %v", info)
	}
	if info.GetQuotedMessage().GetExtendedTextMessage().GetContextInfo() != nil {
		t.Error("a citação não deve carregar a citação da mensagem citada")
	}
	if !out.HasQuotedMsg || out.Data.QuotedStanzaID != "IN1" || out.Data.QuotedMsg.Body != "pergunta" || out.Data.QuotedMsg.Author != mariaChat {
		t.Errorf("out = %+v", out.Data)
	}

	// Citação que o serviço não conhece é ignorada, como no Node: a mensagem segue sem ela.
	if _, err := h.svc.Send(t.Context(), sessionID, SendRequest{ChatID: groupChat, ContentType: ContentString, Content: []byte(`"sem citação"`),
		Options: SendOptions{QuotedMessageID: "NAO-EXISTE"}}); err != nil {
		t.Fatal(err)
	}
	if got := h.client.sent[1].message; got.GetConversation() != "sem citação" {
		t.Errorf("mensagem = %v", got)
	}
}

func TestReply(t *testing.T) {
	h := newHarness(t, Config{})
	lidEvt := incoming("IN1", mariaLID, mariaLID, image(100))
	lidEvt.Info.SenderAlt = maria
	h.receive(lidEvt)
	h.reset()

	// Responde com mídia: a citação vai no ContextInfo da imagem, e o destino é a conversa informada.
	out, err := h.svc.Reply(t.Context(), sessionID, "IN1", SendRequest{ChatID: mariaChat, ContentType: ContentMedia, Content: mediaJSON("image/png", "")})
	if err != nil {
		t.Fatal(err)
	}
	info := h.client.sent[0].message.GetImageMessage().GetContextInfo()
	if info.GetStanzaID() != "IN1" || info.GetParticipant() != mariaLID.String() || info.GetQuotedMessage().GetImageMessage().GetCaption() != "foto" {
		t.Errorf("contextInfo = %v", info)
	}
	if h.client.sent[0].to != maria || !out.HasQuotedMsg || out.Data.QuotedMsg.Type != "image" {
		t.Errorf("to=%v out=%+v", h.client.sent[0].to, out.Data)
	}

	// Sem chatId, responde na conversa da mensagem original (aqui, o LID em que ela chegou).
	if _, err := h.svc.Reply(t.Context(), sessionID, "IN1", SendRequest{ContentType: ContentString, Content: []byte(`"ok"`)}); err != nil {
		t.Fatal(err)
	}
	if h.client.sent[1].to != mariaLID {
		t.Errorf("destino = %v", h.client.sent[1].to)
	}

	// Resposta a mensagem nossa: o participante da citação é a nossa conta.
	own, _ := h.svc.Send(t.Context(), sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentString, Content: []byte(`"minha"`)})
	if _, err := h.svc.Reply(t.Context(), sessionID, own.ID.Serialized, SendRequest{ChatID: mariaChat, ContentType: ContentString, Content: []byte(`"complemento"`)}); err != nil {
		t.Fatal(err)
	}
	if got := h.client.sent[3].message.GetExtendedTextMessage().GetContextInfo().GetParticipant(); got != me.String() {
		t.Errorf("participante = %q", got)
	}

	for name, tc := range map[string]struct {
		session, messageID string
		want               *Error
	}{
		"mensagem inexistente": {sessionID, "NAO-EXISTE", ErrMessageNotFound},
		"sem messageId":        {sessionID, " ", ErrMessageIDRequired},
		"sessão inexistente":   {"outra", "IN1", ErrSessionNotFound},
	} {
		if _, err := h.svc.Reply(t.Context(), tc.session, tc.messageID, SendRequest{ChatID: mariaChat, ContentType: ContentString, Content: []byte(`"x"`)}); !errors.Is(err, tc.want) {
			t.Errorf("%s: erro = %v, quero %v", name, err, tc.want)
		}
	}
}

func TestReact(t *testing.T) {
	h := newHarness(t, Config{})
	groupEvt := incoming("G1", group, mariaLID, text("no grupo"))
	groupEvt.Info.SenderAlt = maria
	h.receive(groupEvt)
	own, _ := h.svc.Send(t.Context(), sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentString, Content: []byte(`"minha"`)})
	h.reset()

	// Reação à mensagem de outro membro do grupo: a chave leva o participante no endereço em que a mensagem chegou.
	if err := h.svc.React(t.Context(), sessionID, groupChat, "G1", "👍"); err != nil {
		t.Fatal(err)
	}
	sent := h.client.sent[1]
	key := sent.message.GetReactionMessage().GetKey()
	if sent.to != group || key.GetID() != "G1" || key.GetFromMe() || key.GetParticipant() != mariaLID.String() || sent.message.GetReactionMessage().GetText() != "👍" {
		t.Errorf("reação enviada = %v para %v", sent.message, sent.to)
	}
	reaction := h.payload(events.MessageReaction, 0)["reaction"]
	if dig(reaction, "fromMe") != true || dig(reaction, "senderId") != "5511888880000@c.us" || dig(reaction, "msgId", "id") != "G1" ||
		dig(reaction, "msgId", "fromMe") != false || dig(reaction, "id", "remote") != groupChat || dig(reaction, "reaction") != "👍" {
		t.Errorf("message_reaction = %v", reaction)
	}

	// Reação (e remoção) na nossa própria mensagem.
	h.reset()
	if err := h.svc.React(t.Context(), sessionID, mariaChat, own.ID.Serialized, ""); err != nil {
		t.Fatal(err)
	}
	if key := h.client.sent[2].message.GetReactionMessage().GetKey(); !key.GetFromMe() || key.GetID() != own.ID.ID {
		t.Errorf("chave = %v", key)
	}
	if reaction := h.payload(events.MessageReaction, 0)["reaction"]; dig(reaction, "msgId", "fromMe") != true || dig(reaction, "reaction") != "" {
		t.Errorf("message_reaction = %v", reaction)
	}

	h.reset()
	if err := h.svc.React(t.Context(), sessionID, mariaChat, "NAO-EXISTE", "👍"); !errors.Is(err, ErrMessageNotFound) {
		t.Errorf("erro = %v", err)
	}
	h.client.sendErr = errors.New("falhou")
	if err := h.svc.React(t.Context(), sessionID, groupChat, "G1", "👍"); !errors.Is(err, ErrSendFailed) {
		t.Errorf("erro = %v", err)
	}
	if got := h.types(); len(got) != 0 {
		t.Errorf("reação que falhou publicou %v", got)
	}
}

func TestEdit(t *testing.T) {
	h := newHarness(t, Config{})
	h.receive(incoming("IN1", maria, maria, text("do contato")))
	own, _ := h.svc.Send(t.Context(), sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentString, Content: []byte(`"texto antigo"`)})
	photo, _ := h.svc.Send(t.Context(), sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentMedia, Content: mediaJSON("image/png", ""), Options: SendOptions{Caption: "legenda antiga"}})
	h.reset()

	out, err := h.svc.Edit(t.Context(), sessionID, mariaChat, own.ID.ID, "texto novo")
	if err != nil {
		t.Fatal(err)
	}
	protocol := h.client.sent[2].message.GetEditedMessage().GetMessage().GetProtocolMessage()
	if protocol.GetType() != waE2E.ProtocolMessage_MESSAGE_EDIT || protocol.GetKey().GetID() != own.ID.ID || protocol.GetEditedMessage().GetConversation() != "texto novo" {
		t.Errorf("edição enviada = %v", protocol)
	}
	// A resposta é a mensagem original (mesmo id) com o corpo novo.
	if out.ID.ID != own.ID.ID || out.Body != "texto novo" {
		t.Errorf("out = %+v", out)
	}
	data := h.payload(events.MessageEdit, 0)
	if data["newBody"] != "texto novo" || data["prevBody"] != "texto antigo" || dig(data, "message", "id", "id") != own.ID.ID {
		t.Errorf("message_edit = %v", data)
	}
	if rec := h.stored(own.ID.ID); rec.Source.Message.GetConversation() != "texto novo" {
		t.Errorf("guardada = %v", rec.Source.Message)
	}

	// Mídia com legenda: a mídia fica e a legenda muda.
	if _, err := h.svc.Edit(t.Context(), sessionID, mariaChat, photo.ID.ID, "legenda nova"); err != nil {
		t.Fatal(err)
	}
	edited := h.client.sent[3].message.GetEditedMessage().GetMessage().GetProtocolMessage().GetEditedMessage().GetImageMessage()
	if edited.GetCaption() != "legenda nova" || edited.GetDirectPath() != "/v/x" {
		t.Errorf("imagem editada = %v", edited)
	}

	tests := []struct {
		name, id, text string
		want           *Error
	}{
		{"mensagem de terceiro não pode ser editada", "IN1", "x", ErrNotOwnMessage},
		{"mensagem inexistente", "NAO-EXISTE", "x", ErrMessageNotFound},
		{"texto vazio", own.ID.ID, "", ErrInvalidContent},
	}
	for _, tt := range tests {
		if _, err := h.svc.Edit(t.Context(), sessionID, mariaChat, tt.id, tt.text); !errors.Is(err, tt.want) {
			t.Errorf("%s: erro = %v, quero %v", tt.name, err, tt.want)
		}
	}
	if len(h.client.sent) != 4 {
		t.Errorf("edição recusada enviou algo: %d envios", len(h.client.sent))
	}
}

func TestDelete(t *testing.T) {
	h := newHarness(t, Config{})
	own, _ := h.svc.Send(t.Context(), sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentString, Content: []byte(`"vou apagar"`)})
	groupEvt := incoming("G1", group, maria, text("spam"))
	h.receive(groupEvt)
	h.receive(incoming("IN1", maria, maria, text("só para mim")))
	h.reset()

	// Para todos, mensagem nossa.
	if err := h.svc.Delete(t.Context(), sessionID, mariaChat, own.ID.ID, true); err != nil {
		t.Fatal(err)
	}
	revoke := h.client.sent[1].message.GetProtocolMessage()
	if revoke.GetType() != waE2E.ProtocolMessage_REVOKE || revoke.GetKey().GetID() != own.ID.ID || !revoke.GetKey().GetFromMe() {
		t.Errorf("revogação enviada = %v", revoke)
	}
	data := h.payload(events.MessageRevokeEveryone, 0)
	if dig(data, "message", "_data", "protocolMessageKey", "id") != own.ID.ID || dig(data, "message", "_data", "protocolMessageKey", "fromMe") != true ||
		dig(data, "message", "type") != "revoked" || dig(data, "revokedMsg", "body") != "vou apagar" {
		t.Errorf("message_revoke_everyone = %v", data)
	}
	if rec := h.stored(own.ID.ID); rec == nil || !rec.Revoked {
		t.Errorf("guardada = %+v", rec)
	}
	// Depois de apagada, a mensagem aparece como `revoked` e não pode mais ser editada.
	if got, _ := h.svc.Get(t.Context(), sessionID, mariaChat, own.ID.ID); got == nil || got.Type != "revoked" {
		t.Errorf("Get = %+v", got)
	}
	if _, err := h.svc.Edit(t.Context(), sessionID, mariaChat, own.ID.ID, "x"); !errors.Is(err, ErrMessageNotFound) {
		t.Errorf("editar apagada: %v", err)
	}

	// Para todos, mensagem de outro membro (admin do grupo): a chave leva o autor.
	if err := h.svc.Delete(t.Context(), sessionID, groupChat, "G1", true); err != nil {
		t.Fatal(err)
	}
	if key := h.client.sent[2].message.GetProtocolMessage().GetKey(); key.GetFromMe() || key.GetParticipant() != maria.String() {
		t.Errorf("chave = %v", key)
	}

	// Só para mim: nada é enviado ao WhatsApp e nenhum evento sai; a mensagem sai do armazenamento.
	h.reset()
	before := len(h.client.sent)
	if err := h.svc.Delete(t.Context(), sessionID, mariaChat, "IN1", false); err != nil {
		t.Fatal(err)
	}
	if len(h.client.sent) != before || len(h.types()) != 0 || h.stored("IN1") != nil {
		t.Errorf("apagar para mim: envios=%d eventos=%v guardada=%v", len(h.client.sent)-before, h.types(), h.stored("IN1"))
	}

	if err := h.svc.Delete(t.Context(), sessionID, mariaChat, "IN1", true); !errors.Is(err, ErrMessageNotFound) {
		t.Errorf("erro = %v", err)
	}
	h.client.sendErr = errors.New("falhou")
	if err := h.svc.Delete(t.Context(), sessionID, groupChat, "G1", true); !errors.Is(err, ErrSendFailed) {
		t.Errorf("erro = %v", err)
	}
}

func TestForward(t *testing.T) {
	h := newHarness(t, Config{})
	h.receive(incoming("IN1", maria, maria, &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
		Caption: proto.String("foto"), DirectPath: proto.String("/v/orig"), MediaKey: []byte{7},
		ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String("Q"), QuotedMessage: text("citada"), ForwardingScore: proto.Uint32(2), IsForwarded: proto.Bool(true)}}}))
	h.receive(incoming("IN2", maria, maria, text("texto simples")))
	h.reset()

	out, err := h.svc.Forward(t.Context(), sessionID, mariaChat, "IN1", "5511777770000@c.us")
	if err != nil {
		t.Fatal(err)
	}
	sent := h.client.sent[0]
	img := sent.message.GetImageMessage()
	// Mesma mídia (sem novo upload), marca de encaminhada com a contagem somada, sem a citação de origem.
	if sent.to != joao || img.GetDirectPath() != "/v/orig" || !img.GetContextInfo().GetIsForwarded() || img.GetContextInfo().GetForwardingScore() != 3 ||
		img.GetContextInfo().GetQuotedMessage() != nil || len(h.client.uploads) != 0 {
		t.Errorf("encaminhada = %v para %v", sent.message, sent.to)
	}
	if !out.IsForwarded || out.ForwardingScore != 3 || out.HasQuotedMsg || out.ID.Remote != "5511777770000@c.us" || !out.FromMe {
		t.Errorf("out = %+v", out)
	}
	if got := h.types(); !equalStrings(got, []string{events.MessageCreate, events.MessageAck}) {
		t.Errorf("eventos = %v", got)
	}
	// A mensagem original não é alterada pelo encaminhamento.
	if rec := h.stored("IN1"); rec.Source.Message.GetImageMessage().GetContextInfo().GetStanzaID() != "Q" {
		t.Error("o encaminhamento alterou a mensagem original")
	}

	// Texto simples vira extendedText para carregar a marca.
	if _, err := h.svc.Forward(t.Context(), sessionID, mariaChat, "IN2", groupChat); err != nil {
		t.Fatal(err)
	}
	if ext := h.client.sent[1].message.GetExtendedTextMessage(); ext.GetText() != "texto simples" || !ext.GetContextInfo().GetIsForwarded() || ext.GetContextInfo().GetForwardingScore() != 1 {
		t.Errorf("texto encaminhado = %v", h.client.sent[1].message)
	}

	tests := []struct {
		name, id, dest string
		want           *Error
	}{
		{"mensagem inexistente", "NAO-EXISTE", "5511777770000@c.us", ErrMessageNotFound},
		{"destino vazio", "IN1", "", ErrChatIDRequired},
		{"destino inválido", "IN1", "x@y", ErrInvalidChatID},
		{"destino canal", "IN1", "1@newsletter", ErrNotSupported},
	}
	for _, tt := range tests {
		if _, err := h.svc.Forward(t.Context(), sessionID, mariaChat, tt.id, tt.dest); !errors.Is(err, tt.want) {
			t.Errorf("%s: erro = %v, quero %v", tt.name, err, tt.want)
		}
	}
}

func TestMarkSeen(t *testing.T) {
	h := newHarness(t, Config{})
	lid := incoming("L1", mariaLID, mariaLID, text("1"))
	lid.Info.SenderAlt = maria
	h.receive(lid)
	h.receive(incoming("P1", maria, maria, text("2")))
	h.receive(incoming("G1", group, maria, text("g1")))
	h.receive(incoming("G2", group, joao, text("g2")))
	h.receive(incoming("G3", group, maria, text("g3")))
	if _, err := h.svc.Send(t.Context(), sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentString, Content: []byte(`"minha"`)}); err != nil {
		t.Fatal(err)
	}

	// 1:1: um recibo por endereço em que a mensagem chegou (LID e telefone), sem remetente.
	if err := h.svc.MarkSeen(t.Context(), sessionID, mariaChat); err != nil {
		t.Fatal(err)
	}
	want := []readCall{{ids: []types.MessageID{"L1"}, chat: mariaLID}, {ids: []types.MessageID{"P1"}, chat: maria}}
	if !reflect.DeepEqual(h.client.reads, want) {
		t.Errorf("recibos = %+v", h.client.reads)
	}
	// Já lidas: a segunda chamada não manda recibo de novo.
	if err := h.svc.MarkSeen(t.Context(), sessionID, mariaChat); err != nil || len(h.client.reads) != 2 {
		t.Errorf("segunda chamada: err=%v recibos=%d", err, len(h.client.reads))
	}

	// Grupo: um recibo por participante, com o remetente.
	h.client.reads = nil
	if err := h.svc.MarkSeen(t.Context(), sessionID, groupChat); err != nil {
		t.Fatal(err)
	}
	want = []readCall{{ids: []types.MessageID{"G1", "G3"}, chat: group, sender: maria}, {ids: []types.MessageID{"G2"}, chat: group, sender: joao}}
	if !reflect.DeepEqual(h.client.reads, want) {
		t.Errorf("recibos do grupo = %+v", h.client.reads)
	}

	tests := []struct {
		name, chatID string
		want         *Error
	}{
		{"chatId inválido", "abc", ErrChatNotFound},
		{"chatId vazio", "", ErrChatNotFound},
		{"canal", "1@newsletter", ErrNotSupported},
	}
	for _, tt := range tests {
		if err := h.svc.MarkSeen(t.Context(), sessionID, tt.chatID); !errors.Is(err, tt.want) {
			t.Errorf("%s: erro = %v, quero %v", tt.name, err, tt.want)
		}
	}
	if err := h.svc.MarkSeen(t.Context(), sessionID, "5511777770000@c.us"); err != nil {
		t.Errorf("conversa sem mensagens: %v", err)
	}
	if err := h.svc.MarkSeen(t.Context(), "outra", mariaChat); !errors.Is(err, ErrSessionNotFound) {
		t.Errorf("sessão inexistente: %v", err)
	}

	// Falha no recibo: a mensagem continua não lida para a próxima tentativa.
	h.receive(incoming("P2", maria, maria, text("3")))
	h.client.readErr = errors.New("falhou")
	if err := h.svc.MarkSeen(t.Context(), sessionID, mariaChat); !errors.Is(err, ErrOperationFailed) {
		t.Errorf("erro = %v", err)
	}
	h.client.readErr, h.client.reads = nil, nil
	if err := h.svc.MarkSeen(t.Context(), sessionID, mariaChat); err != nil || len(h.client.reads) != 1 || h.client.reads[0].ids[0] != "P2" {
		t.Errorf("nova tentativa: err=%v recibos=%+v", err, h.client.reads)
	}
}

func TestSetChatState(t *testing.T) {
	tests := []struct {
		state ChatState
		want  presenceCall
	}{
		{StateTyping, presenceCall{chat: maria, state: types.ChatPresenceComposing, media: types.ChatPresenceMediaText}},
		{StateRecording, presenceCall{chat: maria, state: types.ChatPresenceComposing, media: types.ChatPresenceMediaAudio}},
		{StateClear, presenceCall{chat: maria, state: types.ChatPresencePaused, media: types.ChatPresenceMediaText}},
	}
	for _, tt := range tests {
		t.Run(string(tt.state), func(t *testing.T) {
			h := newHarness(t, Config{})
			if err := h.svc.SetChatState(t.Context(), sessionID, mariaChat, tt.state); err != nil {
				t.Fatal(err)
			}
			if len(h.client.presences) != 1 || h.client.presences[0] != tt.want {
				t.Errorf("presença = %+v", h.client.presences)
			}
		})
	}
	h := newHarness(t, Config{})
	if err := h.svc.SetChatState(t.Context(), sessionID, "abc", StateTyping); !errors.Is(err, ErrChatNotFound) {
		t.Errorf("chatId inválido: %v", err)
	}
	h.client.presenceErr = errors.New("falhou")
	if err := h.svc.SetChatState(t.Context(), sessionID, mariaChat, StateTyping); !errors.Is(err, ErrOperationFailed) {
		t.Errorf("falha do cliente: %v", err)
	}
}

func TestStar(t *testing.T) {
	h := newHarness(t, Config{})
	h.receive(incoming("IN1", maria, maria, text("importante")))
	if err := h.svc.Star(t.Context(), sessionID, mariaChat, "IN1", true); err != nil {
		t.Fatal(err)
	}
	if len(h.client.patches) != 1 || !h.stored("IN1").Source.Starred {
		t.Errorf("patches=%d starred=%v", len(h.client.patches), h.stored("IN1").Source.Starred)
	}
	if got, _ := h.svc.Get(t.Context(), sessionID, mariaChat, "IN1"); !got.IsStarred || !got.Data.Star {
		t.Errorf("Get = %+v", got)
	}
	if err := h.svc.Star(t.Context(), sessionID, mariaChat, "IN1", false); err != nil || h.stored("IN1").Source.Starred {
		t.Errorf("desmarcar: %v", err)
	}
	if err := h.svc.Star(t.Context(), sessionID, mariaChat, "NAO-EXISTE", true); !errors.Is(err, ErrMessageNotFound) {
		t.Errorf("erro = %v", err)
	}
}

func TestDownloadMedia(t *testing.T) {
	h := newHarness(t, Config{})
	h.receive(incoming("IMG", maria, maria, image(5000)))
	h.receive(incoming("DOC", maria, maria, &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{FileName: proto.String("nota.pdf"), Mimetype: proto.String("application/pdf")}}))
	h.receive(incoming("TXT", maria, maria, text("sem mídia")))
	h.client.downloads = 0

	got, err := h.svc.DownloadMedia(t.Context(), sessionID, mariaChat, "IMG")
	if err != nil || got.Mimetype != "image/jpeg" || got.Filename != "" || string(got.Data) != "bytes-da-midia" {
		t.Errorf("imagem = %+v err=%v", got, err)
	}
	got, err = h.svc.DownloadMedia(t.Context(), sessionID, "", "false_5511999990000@c.us_DOC")
	if err != nil || got.Filename != "nota.pdf" || got.Mimetype != "application/pdf" {
		t.Errorf("documento = %+v err=%v", got, err)
	}

	tests := []struct {
		name, id string
		setup    func()
		want     *Error
	}{
		{"mensagem sem mídia", "TXT", nil, ErrMediaNotFound},
		{"mensagem inexistente", "NAO-EXISTE", nil, ErrMessageNotFound},
		{"mídia expirada no servidor", "IMG", func() { h.client.downloadErr = whatsmeow.ErrMediaDownloadFailedWith404 }, ErrDownloadFailed},
	}
	for _, tt := range tests {
		if tt.setup != nil {
			tt.setup()
		}
		if _, err := h.svc.DownloadMedia(t.Context(), sessionID, mariaChat, tt.id); !errors.Is(err, tt.want) {
			t.Errorf("%s: erro = %v, quero %v", tt.name, err, tt.want)
		}
	}
}

func TestGetQuotedAuthorAndList(t *testing.T) {
	h := newHarness(t, Config{})
	first := incoming("IN1", group, joao, text("primeira"))
	first.Info.Timestamp = now.Add(-3 * time.Minute)
	h.receive(first)
	replyEvt := incoming("IN2", group, mariaLID, &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
		Text: proto.String("resposta"), ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String("IN1"), QuotedMessage: text("primeira")}}})
	replyEvt.Info.SenderAlt = maria
	replyEvt.Info.Timestamp = now.Add(-2 * time.Minute)
	h.receive(replyEvt)
	orphan := incoming("IN3", group, maria, &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
		Text: proto.String("cita o que não temos"), ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String("SUMIU"), QuotedMessage: text("?")}}})
	h.receive(orphan)

	quoted, err := h.svc.Quoted(t.Context(), sessionID, groupChat, "IN2")
	if err != nil || quoted == nil || quoted.ID.ID != "IN1" || quoted.Body != "primeira" {
		t.Errorf("Quoted = %+v err=%v", quoted, err)
	}
	for _, id := range []string{"IN1", "IN3"} {
		if quoted, err := h.svc.Quoted(t.Context(), sessionID, groupChat, id); err != nil || quoted != nil {
			t.Errorf("Quoted(%s) = %+v err=%v, quero nil", id, quoted, err)
		}
	}
	if _, err := h.svc.Quoted(t.Context(), sessionID, groupChat, "NAO-EXISTE"); !errors.Is(err, ErrMessageNotFound) {
		t.Errorf("erro = %v", err)
	}
	if _, err := h.svc.Get(t.Context(), sessionID, groupChat, "NAO-EXISTE"); !errors.Is(err, ErrMessageNotFound) {
		t.Errorf("erro = %v", err)
	}

	// Autor: contato salvo tem nome; LID com telefone alternativo sai com o telefone.
	author, err := h.svc.Author(t.Context(), sessionID, groupChat, "IN1")
	if err != nil || author.ID.Serialized != "5511777770000@c.us" || *author.Number != "5511777770000" || author.Name != "João Silva" || !author.IsMyContact || author.IsMe {
		t.Errorf("Author(IN1) = %+v err=%v", author, err)
	}
	author, _ = h.svc.Author(t.Context(), sessionID, groupChat, "IN2")
	if author.ID.Serialized != mariaChat || author.Pushname != "Maria" || author.IsMyContact {
		t.Errorf("Author(IN2) = %+v", author)
	}
	own, _ := h.svc.Send(t.Context(), sessionID, SendRequest{ChatID: groupChat, ContentType: ContentString, Content: []byte(`"minha"`)})
	if author, _ = h.svc.Author(t.Context(), sessionID, groupChat, own.ID.ID); !author.IsMe || author.ID.Serialized != "5511888880000@c.us" {
		t.Errorf("Author(minha) = %+v", author)
	}

	// Lista em ordem cronológica, com limite pegando as mais recentes.
	list, err := h.svc.List(t.Context(), sessionID, groupChat, 2, 0)
	if err != nil || len(list) != 2 || list[0].ID.ID != "IN3" || list[1].ID.ID != own.ID.ID {
		t.Errorf("List = %v err=%v", list, err)
	}
	if list, _ = h.svc.List(t.Context(), sessionID, groupChat, 0, now.Add(-90*time.Second).Unix()); len(list) != 2 || list[0].ID.ID != "IN1" {
		t.Errorf("List antes de = %v", list)
	}
	if _, err := h.svc.List(t.Context(), sessionID, "abc", 0, 0); !errors.Is(err, ErrChatNotFound) {
		t.Errorf("erro = %v", err)
	}
}
