package serialize

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

var (
	meJID    = types.NewJID("5511888880000", types.DefaultUserServer)
	meLID    = types.NewJID("99000000000001", types.HiddenUserServer)
	maria    = types.NewJID("5511999990000", types.DefaultUserServer)
	mariaLID = types.NewJID("123456789012345", types.HiddenUserServer)
	group    = types.NewJID("120363000000000001", types.GroupServer)
)

type mapResolver map[string]types.JID

func (m mapResolver) PNForLID(lid types.JID) (types.JID, bool) {
	pn, ok := m[lid.User]
	return pn, ok
}

func testCtx() Context {
	return Context{Me: meJID, MeLID: meLID, Resolver: mapResolver{}}
}

func text(body string) *waE2E.Message {
	return &waE2E.Message{Conversation: proto.String(body)}
}

// O exemplo 2.3 do contrato: texto recebido 1:1.
func TestSerializeContractExample(t *testing.T) {
	src := Source{ID: "3EB0A1B2C3D4", Chat: maria, Sender: maria, PushName: "Maria", Timestamp: 1765450000, Message: text("Olá")}
	got := Serialize(src, testCtx(), DefaultAck(false))

	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	wantID := map[string]any{"fromMe": false, "remote": "5511999990000@c.us", "id": "3EB0A1B2C3D4", "_serialized": "false_5511999990000@c.us_3EB0A1B2C3D4"}
	wantData := map[string]any{
		"id": wantID, "body": "Olá", "type": "chat", "t": float64(1765450000), "from": "5511999990000@c.us",
		"to": "5511888880000@c.us", "notifyName": "Maria", "ack": float64(0), "isNewMsg": true, "star": false,
		"broadcast": false, "fromMe": false,
	}
	if !reflect.DeepEqual(decoded["_data"], wantData) {
		t.Errorf("_data = %v\nquero  %v", decoded["_data"], wantData)
	}
	for key, want := range map[string]any{
		"id": wantID, "ack": float64(0), "hasMedia": false, "body": "Olá", "type": "chat", "timestamp": float64(1765450000),
		"from": "5511999990000@c.us", "to": "5511888880000@c.us", "fromMe": false, "hasQuotedMsg": false,
		"isForwarded": false, "isStatus": false, "mentionedIds": []any{}, "vCards": []any{}, "links": []any{},
	} {
		if !reflect.DeepEqual(decoded[key], want) {
			t.Errorf("%s = %v, quero %v", key, decoded[key], want)
		}
	}
	if _, has := decoded["author"]; has {
		t.Error("author não deve existir em conversa 1:1")
	}
}

func TestSerializeAddressing(t *testing.T) {
	resolver := mapResolver{mariaLID.User: maria}
	tests := []struct {
		name       string
		src        Source
		ctx        Context
		remote     string
		from, to   string
		author     string
		lid        string
		serialized string
	}{
		{
			name:   "LID com telefone alternativo sai como @c.us",
			src:    Source{ID: "A1", Chat: mariaLID, Sender: mariaLID, SenderAlt: maria, Message: text("oi")},
			ctx:    testCtx(),
			remote: "5511999990000@c.us", from: "5511999990000@c.us", to: "5511888880000@c.us",
			lid: "123456789012345@lid", serialized: "false_5511999990000@c.us_A1",
		},
		{
			name:   "LID resolvido pelo LID store",
			src:    Source{ID: "A2", Chat: mariaLID, Sender: mariaLID, Message: text("oi")},
			ctx:    Context{Me: meJID, Resolver: resolver},
			remote: "5511999990000@c.us", from: "5511999990000@c.us", to: "5511888880000@c.us",
			lid: "123456789012345@lid", serialized: "false_5511999990000@c.us_A2",
		},
		{
			name:   "LID desconhecido fica como @lid",
			src:    Source{ID: "A3", Chat: mariaLID, Sender: mariaLID, Message: text("oi")},
			ctx:    testCtx(),
			remote: "123456789012345@lid", from: "123456789012345@lid", to: "5511888880000@c.us",
			lid: "123456789012345@lid", serialized: "false_123456789012345@lid_A3",
		},
		{
			name:   "enviada por mim para LID usa o telefone do destinatário",
			src:    Source{ID: "A4", Chat: mariaLID, Sender: meLID, RecipientAlt: maria, FromMe: true, Message: text("oi")},
			ctx:    testCtx(),
			remote: "5511999990000@c.us", from: "5511888880000@c.us", to: "5511999990000@c.us",
			lid: "123456789012345@lid", serialized: "true_5511999990000@c.us_A4",
		},
		{
			name:   "grupo com author e participante no id",
			src:    Source{ID: "A5", Chat: group, Sender: mariaLID, SenderAlt: maria, Message: text("oi")},
			ctx:    testCtx(),
			remote: "120363000000000001@g.us", from: "120363000000000001@g.us", to: "5511888880000@c.us",
			author: "5511999990000@c.us", serialized: "false_120363000000000001@g.us_A5_5511999990000@c.us",
		},
		{
			name:   "grupo enviado por mim: author sou eu e o id não leva participante",
			src:    Source{ID: "A6", Chat: group, Sender: meLID, FromMe: true, Message: text("oi")},
			ctx:    testCtx(),
			remote: "120363000000000001@g.us", from: "5511888880000@c.us", to: "120363000000000001@g.us",
			author: "5511888880000@c.us", serialized: "true_120363000000000001@g.us_A6",
		},
		{
			name:   "device no JID é descartado",
			src:    Source{ID: "A7", Chat: maria, Sender: types.NewADJID(maria.User, 0, 12), Message: text("oi")},
			ctx:    testCtx(),
			remote: "5511999990000@c.us", from: "5511999990000@c.us", to: "5511888880000@c.us",
			serialized: "false_5511999990000@c.us_A7",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Serialize(tt.src, tt.ctx, 0)
			if got.ID.Remote != tt.remote || got.ID.Serialized != tt.serialized {
				t.Errorf("id = %+v, quero remote %q serialized %q", got.ID, tt.remote, tt.serialized)
			}
			if got.From != tt.from || got.To != tt.to || got.Data.From != tt.from || got.Data.To != tt.to {
				t.Errorf("from/to = %q/%q, quero %q/%q", got.From, got.To, tt.from, tt.to)
			}
			if got.Author != tt.author || got.Data.Author != tt.author {
				t.Errorf("author = %q, quero %q", got.Author, tt.author)
			}
			if got.Data.LID != tt.lid {
				t.Errorf("_data.lid = %q, quero %q", got.Data.LID, tt.lid)
			}
			if tt.src.IsGroup() && (got.ID.Participant == nil || got.ID.Participant.Serialized == "") {
				t.Error("id.participant ausente em mensagem de grupo")
			}
		})
	}
}

func TestSerializeContent(t *testing.T) {
	quoted := &waE2E.ContextInfo{
		StanzaID: proto.String("QUOTED1"), Participant: proto.String(mariaLID.String()),
		QuotedMessage: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("foto antiga")}},
		MentionedJID:  []string{maria.String(), "5511777770000:3@s.whatsapp.net"},
		IsForwarded:   proto.Bool(true), ForwardingScore: proto.Uint32(2),
	}
	resolver := mapResolver{mariaLID.User: maria}
	ctx := Context{Me: meJID, Resolver: resolver}

	tests := []struct {
		name    string
		message *waE2E.Message
		check   func(t *testing.T, m *Message)
	}{
		{"texto estendido com citação, menções e encaminhada",
			&waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("resposta"), ContextInfo: quoted}},
			func(t *testing.T, m *Message) {
				if m.Type != "chat" || m.Body != "resposta" || !m.HasQuotedMsg || !m.IsForwarded || m.ForwardingScore != 2 {
					t.Errorf("mensagem = %+v", m)
				}
				q := m.Data.QuotedMsg
				if q == nil || q.Type != "image" || q.Body != "foto antiga" || q.Author != "5511999990000@c.us" {
					t.Errorf("quotedMsg = %+v", q)
				}
				if m.Data.QuotedStanzaID != "QUOTED1" || m.Data.QuotedParticipant == nil || m.Data.QuotedParticipant.Serialized != "123456789012345@lid" {
					t.Errorf("quotedStanzaID/quotedParticipant = %q / %+v", m.Data.QuotedStanzaID, m.Data.QuotedParticipant)
				}
				want := []string{"5511999990000@c.us", "5511777770000@c.us"}
				if !reflect.DeepEqual(m.MentionedIDs, want) {
					t.Errorf("mentionedIds = %v, quero %v", m.MentionedIDs, want)
				}
			}},
		{"imagem com legenda",
			&waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("veja"), Mimetype: proto.String("image/jpeg"), FileLength: proto.Uint64(1234)}},
			func(t *testing.T, m *Message) {
				if m.Type != "image" || !m.HasMedia || m.Body != "veja" || m.Data.Caption != "veja" || m.Data.Mimetype != "image/jpeg" || m.Data.Size != 1234 {
					t.Errorf("mensagem = %+v", m)
				}
				if m.Data.IsViewOnce == nil || *m.Data.IsViewOnce {
					t.Error("isViewOnce deveria ser false")
				}
			}},
		{"áudio de voz com duração",
			&waE2E.Message{AudioMessage: &waE2E.AudioMessage{PTT: proto.Bool(true), Seconds: proto.Uint32(7), Mimetype: proto.String("audio/ogg; codecs=opus")}},
			func(t *testing.T, m *Message) {
				if m.Type != "ptt" || !m.HasMedia || m.Duration != "7" || m.Data.Duration != "7" || m.Body != "" {
					t.Errorf("mensagem = %+v", m)
				}
			}},
		{"áudio comum", &waE2E.Message{AudioMessage: &waE2E.AudioMessage{Mimetype: proto.String("audio/mpeg")}},
			func(t *testing.T, m *Message) {
				if m.Type != "audio" || m.Duration != "" {
					t.Errorf("mensagem = %+v", m)
				}
			}},
		{"vídeo como gif", &waE2E.Message{VideoMessage: &waE2E.VideoMessage{GifPlayback: proto.Bool(true), Seconds: proto.Uint32(3)}},
			func(t *testing.T, m *Message) {
				if m.Type != "video" || !m.IsGif || m.Duration != "3" {
					t.Errorf("mensagem = %+v", m)
				}
			}},
		{"documento com legenda dentro de envelope",
			&waE2E.Message{DocumentWithCaptionMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{
				DocumentMessage: &waE2E.DocumentMessage{FileName: proto.String("contrato.pdf"), Caption: proto.String("segue"), Mimetype: proto.String("application/pdf")}}}},
			func(t *testing.T, m *Message) {
				if m.Type != "document" || m.Data.Filename != "contrato.pdf" || m.Body != "segue" {
					t.Errorf("mensagem = %+v", m)
				}
			}},
		{"figurinha", &waE2E.Message{StickerMessage: &waE2E.StickerMessage{Mimetype: proto.String("image/webp")}},
			func(t *testing.T, m *Message) {
				if m.Type != "sticker" || !m.HasMedia {
					t.Errorf("mensagem = %+v", m)
				}
			}},
		{"foto de visualização única em conversa temporária",
			&waE2E.Message{EphemeralMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{ViewOnceMessageV2: &waE2E.FutureProofMessage{
				Message: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Mimetype: proto.String("image/jpeg")}}}}}},
			func(t *testing.T, m *Message) {
				if m.Type != "image" || !m.IsEphemeral || m.Data.IsViewOnce == nil || !*m.Data.IsViewOnce {
					t.Errorf("mensagem = %+v", m)
				}
			}},
		{"localização",
			&waE2E.Message{LocationMessage: &waE2E.LocationMessage{DegreesLatitude: proto.Float64(-23.5), DegreesLongitude: proto.Float64(-46.6),
				Name: proto.String("Loja"), Address: proto.String("Rua A, 10"), URL: proto.String("https://exemplo.test")}},
			func(t *testing.T, m *Message) {
				want := &Location{Latitude: -23.5, Longitude: -46.6, Description: "Loja\nRua A, 10", Name: "Loja", Address: "Rua A, 10", URL: "https://exemplo.test"}
				if m.Type != "location" || m.Body != "Loja" || !reflect.DeepEqual(m.Location, want) {
					t.Errorf("mensagem = %+v location = %+v", m, m.Location)
				}
			}},
		{"contato", &waE2E.Message{ContactMessage: &waE2E.ContactMessage{DisplayName: proto.String("João"), Vcard: proto.String("BEGIN:VCARD")}},
			func(t *testing.T, m *Message) {
				if m.Type != "vcard" || m.Body != "BEGIN:VCARD" || !reflect.DeepEqual(m.VCards, []string{"BEGIN:VCARD"}) {
					t.Errorf("mensagem = %+v", m)
				}
			}},
		{"vários contatos",
			&waE2E.Message{ContactsArrayMessage: &waE2E.ContactsArrayMessage{DisplayName: proto.String("2 contatos"), Contacts: []*waE2E.ContactMessage{
				{Vcard: proto.String("V1")}, {Vcard: proto.String("V2")}}}},
			func(t *testing.T, m *Message) {
				if m.Type != "multi_vcard" || m.Body != "2 contatos" || m.Data.Body != "2 contatos" || !reflect.DeepEqual(m.VCards, []string{"V1", "V2"}) {
					t.Errorf("mensagem = %+v", m)
				}
			}},
		{"enquete de resposta única",
			&waE2E.Message{PollCreationMessageV3: &waE2E.PollCreationMessage{Name: proto.String("Gato ou cão?"), SelectableOptionsCount: proto.Uint32(1),
				Options: []*waE2E.PollCreationMessage_Option{{OptionName: proto.String("Gato")}, {OptionName: proto.String("Cão")}}}},
			func(t *testing.T, m *Message) {
				want := []PollOption{{Name: "Gato", LocalID: 0}, {Name: "Cão", LocalID: 1}}
				if m.Type != "poll_creation" || m.Body != "Gato ou cão?" || m.PollName != "Gato ou cão?" || !reflect.DeepEqual(m.PollOptions, want) {
					t.Errorf("mensagem = %+v", m)
				}
				if m.AllowMultipleAnswers == nil || *m.AllowMultipleAnswers {
					t.Error("allowMultipleAnswers deveria ser false")
				}
			}},
		{"enquete de múltipla escolha",
			&waE2E.Message{PollCreationMessage: &waE2E.PollCreationMessage{Name: proto.String("Quais?"), SelectableOptionsCount: proto.Uint32(0)}},
			func(t *testing.T, m *Message) {
				if m.AllowMultipleAnswers == nil || !*m.AllowMultipleAnswers {
					t.Error("allowMultipleAnswers deveria ser true")
				}
			}},
		{"resposta de lista",
			&waE2E.Message{ListResponseMessage: &waE2E.ListResponseMessage{Title: proto.String("Opção 2"),
				SingleSelectReply: &waE2E.ListResponseMessage_SingleSelectReply{SelectedRowID: proto.String("row-2")}}},
			func(t *testing.T, m *Message) {
				if m.Type != "list_response" || m.Body != "Opção 2" || m.SelectedRowID != "row-2" {
					t.Errorf("mensagem = %+v", m)
				}
			}},
		{"revogação", &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_REVOKE.Enum(), Key: &waCommon.MessageKey{ID: proto.String("X")}}},
			func(t *testing.T, m *Message) {
				if m.Type != "revoked" {
					t.Errorf("type = %q", m.Type)
				}
			}},
		{"tipo que o serviço não conhece vira unknown", &waE2E.Message{KeepInChatMessage: &waE2E.KeepInChatMessage{}},
			func(t *testing.T, m *Message) {
				if m.Type != "unknown" || m.Body != "" {
					t.Errorf("mensagem = %+v", m)
				}
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.check(t, Serialize(Source{ID: "ID1", Chat: maria, Sender: maria, Message: tt.message}, ctx, 0))
		})
	}
}

func TestDescribeEmptyAndInfraOnly(t *testing.T) {
	for name, message := range map[string]*waE2E.Message{
		"nil":                   nil,
		"vazia":                 {},
		"só chave de grupo":     {SenderKeyDistributionMessage: &waE2E.SenderKeyDistributionMessage{}},
		"só messageContextInfo": {MessageContextInfo: &waE2E.MessageContextInfo{}},
	} {
		if got := Describe(message); got.Key != "" {
			t.Errorf("%s: Key = %q, quero vazio", name, got.Key)
		}
	}
}

func TestDescribeUnwrapsDeviceSent(t *testing.T) {
	message := &waE2E.Message{DeviceSentMessage: &waE2E.DeviceSentMessage{Message: text("do celular")}}
	if got := Describe(message); got.Key != KeyConversation || got.Body != "do celular" {
		t.Errorf("Describe = %+v", got)
	}
}

func TestSerializeReaction(t *testing.T) {
	reaction := func(fromMe bool, participant string) *waE2E.Message {
		key := &waCommon.MessageKey{ID: proto.String("TARGET1"), FromMe: proto.Bool(fromMe)}
		if participant != "" {
			key.Participant = proto.String(participant)
		}
		return &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Key: key, Text: proto.String("👍"), SenderTimestampMS: proto.Int64(1765450100123)}}
	}
	tests := []struct {
		name         string
		src          Source
		targetFromMe bool
		senderID     string
	}{
		{"terceiro reage à nossa mensagem em 1:1", Source{ID: "R1", Chat: maria, Sender: maria, Message: reaction(false, "")}, true, "5511999990000@c.us"},
		{"terceiro reage à própria mensagem", Source{ID: "R2", Chat: maria, Sender: maria, Message: reaction(true, "")}, false, "5511999990000@c.us"},
		{"nós reagimos à mensagem do contato", Source{ID: "R3", Chat: maria, Sender: meJID, FromMe: true, Message: reaction(false, "")}, false, "5511888880000@c.us"},
		{"grupo: reação à nossa mensagem (por LID)", Source{ID: "R4", Chat: group, Sender: maria, Message: reaction(false, meLID.String())}, true, "5511999990000@c.us"},
		{"grupo: reação à mensagem de outro membro", Source{ID: "R5", Chat: group, Sender: maria, Message: reaction(false, "5511777770000@s.whatsapp.net")}, false, "5511999990000@c.us"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := testCtx()
			key := Unwrap(tt.src.Message).GetReactionMessage().GetKey()
			targetFromMe := TargetFromMe(tt.src, ctx, key)
			if targetFromMe != tt.targetFromMe {
				t.Fatalf("TargetFromMe = %v, quero %v", targetFromMe, tt.targetFromMe)
			}
			got, ok := SerializeReaction(tt.src, ctx, targetFromMe)
			if !ok {
				t.Fatal("reação não serializada")
			}
			if got.Reaction != "👍" || got.Timestamp != 1765450100 || got.SenderID != tt.senderID || got.MsgID.ID != "TARGET1" ||
				got.MsgID.FromMe != tt.targetFromMe || got.FromMe != tt.src.FromMe || got.Ack != 1 || got.Orphan != 0 {
				t.Errorf("reaction = %+v", got)
			}
		})
	}
	if _, ok := SerializeReaction(Source{ID: "R", Chat: maria, Message: text("oi")}, testCtx(), false); ok {
		t.Error("mensagem de texto não é reação")
	}
}

func TestParseMessageID(t *testing.T) {
	tests := []struct {
		in   string
		want ParsedMessageID
	}{
		{"3EB0A1", ParsedMessageID{ID: "3EB0A1"}},
		{" true_5511999990000@c.us_3EB0A1 ", ParsedMessageID{HasKey: true, FromMe: true, Remote: "5511999990000@c.us", ID: "3EB0A1"}},
		{"false_120363000000000001@g.us_3EB0A1_5511999990000@c.us",
			ParsedMessageID{HasKey: true, Remote: "120363000000000001@g.us", ID: "3EB0A1", Participant: "5511999990000@c.us"}},
		{"", ParsedMessageID{}},
	}
	for _, tt := range tests {
		if got := ParseMessageID(tt.in); got != tt.want {
			t.Errorf("ParseMessageID(%q) = %+v, quero %+v", tt.in, got, tt.want)
		}
	}
}

func TestParseChatJID(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr error
	}{
		{"5511999990000@c.us", "5511999990000@s.whatsapp.net", nil},
		{"5511999990000:12@s.whatsapp.net", "5511999990000@s.whatsapp.net", nil},
		{"+55 (11) 99999-0000", "5511999990000@s.whatsapp.net", nil},
		{"123456789012345@lid", "123456789012345@lid", nil},
		{"120363000000000001@g.us", "120363000000000001@g.us", nil},
		{"", "", ErrChatIDRequired},
		{"   ", "", ErrChatIDRequired},
		{"abc", "", ErrInvalidChatID},
		{"abc@c.us", "", ErrInvalidChatID},
		{"status@broadcast", "", ErrInvalidChatID},
		{"120363@newsletter", "", ErrChannelNotSupported},
	}
	for _, tt := range tests {
		got, err := ParseChatJID(tt.in)
		if !errors.Is(err, tt.wantErr) {
			t.Errorf("ParseChatJID(%q) erro = %v, quero %v", tt.in, err, tt.wantErr)
			continue
		}
		if err == nil && got.String() != tt.want {
			t.Errorf("ParseChatJID(%q) = %q, quero %q", tt.in, got.String(), tt.want)
		}
	}
}

func TestDeviceType(t *testing.T) {
	for id, want := range map[string]string{"3EB0A1B2": "web", "BAE5FFFF": "web", "3A80E857F9B44AF60C2C": "ios", "ABCDEF0123456789ABCDEF0123456789": "android", "XYZ": "unknown"} {
		if got := DeviceType(id); got != want {
			t.Errorf("DeviceType(%q) = %q, quero %q", id, got, want)
		}
	}
}

func TestSetContextInfo(t *testing.T) {
	info := &waE2E.ContextInfo{StanzaID: proto.String("Q1")}

	plain := text("oi")
	if !SetContextInfo(plain, info) || plain.GetConversation() != "" || plain.GetExtendedTextMessage().GetText() != "oi" ||
		plain.GetExtendedTextMessage().GetContextInfo().GetStanzaID() != "Q1" {
		t.Errorf("texto simples não virou extendedText com contexto: %v", plain)
	}

	image := &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("c")}}
	if !SetContextInfo(image, info) || image.GetImageMessage().GetContextInfo().GetStanzaID() != "Q1" {
		t.Errorf("imagem sem contexto: %v", image)
	}
	if !SetContextInfo(image, nil) || image.GetImageMessage().GetContextInfo() != nil {
		t.Error("contexto não foi removido")
	}

	if SetContextInfo(&waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{}}, info) {
		t.Error("reação não aceita ContextInfo")
	}
	if SetContextInfo(nil, info) || SetContextInfo(&waE2E.Message{}, info) {
		t.Error("mensagem vazia não aceita ContextInfo")
	}
}
