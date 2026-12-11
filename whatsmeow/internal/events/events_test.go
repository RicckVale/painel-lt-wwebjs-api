package events

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	waEvents "go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"floume/wwebjs-whatsmeow/internal/webhook"
)

type sent struct {
	url, sessionID, dataType string
	data                     any
}

type fakeWebhook struct{ calls []sent }

func (f *fakeWebhook) Send(url, sessionID, dataType string, data any) {
	f.calls = append(f.calls, sent{url, sessionID, dataType, data})
}

type fakeWS struct{ calls []sent }

func (f *fakeWS) Broadcast(sessionID, dataType string, data any) {
	f.calls = append(f.calls, sent{"", sessionID, dataType, data})
}

func asMap(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func parseJSON(t *testing.T, raw string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

var (
	me      = types.NewJID("5511888880000", types.DefaultUserServer)
	contact = types.NewJID("5511999990000", types.DefaultUserServer)
	group   = types.NewJID("120363000000000000", types.GroupServer)
)

func TestPublisherSendsToWebhookAndWebSocket(t *testing.T) {
	wh, sock := &fakeWebhook{}, &fakeWS{}
	urlFor := func(id string) string { return "http://crm/" + id }
	p := NewPublisher(wh, sock, urlFor, []string{"message_ack"})

	p.Publish("s1", QR, QRData{QR: "2@abc"})
	p.Publish("s1", MessageAck, MessageAckData{Ack: 3})
	p.Publish("s1", Ready, nil)

	if len(wh.calls) != 2 || len(sock.calls) != 2 {
		t.Fatalf("message_ack está em DISABLED_CALLBACKS: webhook=%d ws=%d", len(wh.calls), len(sock.calls))
	}
	if wh.calls[0].url != "http://crm/s1" || wh.calls[0].dataType != "qr" || wh.calls[1].dataType != "ready" {
		t.Errorf("chamadas do webhook erradas: %+v", wh.calls)
	}
	if p.Enabled(MessageAck) || !p.Enabled(Ready) {
		t.Error("Enabled não respeita DISABLED_CALLBACKS")
	}
}

func TestLifecyclePayloadsMatchContract(t *testing.T) {
	cases := []struct {
		dataType string
		data     any
		want     string
	}{
		{QR, QRData{QR: "2@AbC...,..."}, `{"dataType":"qr","data":{"qr":"2@AbC...,..."},"sessionId":"minha-sessao"}`},
		{Disconnected, DisconnectedData{Reason: ReasonLogout}, `{"dataType":"disconnected","data":{"reason":"LOGOUT"},"sessionId":"minha-sessao"}`},
		{AuthFailure, AuthFailureData{Msg: "falhou"}, `{"dataType":"auth_failure","data":{"msg":"falhou"},"sessionId":"minha-sessao"}`},
		{Code, CodeData{Code: "ABCD-1234"}, `{"dataType":"code","data":{"code":"ABCD-1234"},"sessionId":"minha-sessao"}`},
		{Ready, nil, `{"dataType":"ready","sessionId":"minha-sessao"}`},
		{Authenticated, nil, `{"dataType":"authenticated","sessionId":"minha-sessao"}`},
		{HistoryReady, HistoryReadyData{SyncType: "RECENT", IsLatest: true, Chats: 12, Messages: 340},
			`{"dataType":"history_ready","data":{"syncType":"RECENT","isLatest":true,"chats":12,"messages":340},"sessionId":"minha-sessao"}`},
	}
	for _, c := range cases {
		got, err := webhook.Encode("minha-sessao", c.dataType, c.data)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != c.want {
			t.Errorf("%s:\n veio     %s\n esperado %s", c.dataType, got, c.want)
		}
	}
}

// O JSON esperado é o exemplo da seção 2.3 do contrato (mensagem de texto recebida 1:1).
func TestBasicSerializerTextMessageMatchesContractExample(t *testing.T) {
	evt := &waEvents.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: contact, Sender: contact},
			ID:            "3EB0A1B2C3D4",
			PushName:      "Maria",
			Timestamp:     time.Unix(1765450000, 0),
		},
		Message: &waE2E.Message{Conversation: proto.String("Olá")},
	}
	msg, ok := BasicSerializer{}.Message(me, evt)
	if !ok {
		t.Fatal("mensagem de texto deveria ser publicada")
	}
	want := parseJSON(t, `{
      "_data": {
        "id": { "fromMe": false, "remote": "5511999990000@c.us", "id": "3EB0A1B2C3D4", "_serialized": "false_5511999990000@c.us_3EB0A1B2C3D4" },
        "body": "Olá", "type": "chat", "t": 1765450000, "from": "5511999990000@c.us", "to": "5511888880000@c.us",
        "notifyName": "Maria", "ack": 0, "isNewMsg": true, "star": false, "broadcast": false, "fromMe": false
      },
      "id": { "fromMe": false, "remote": "5511999990000@c.us", "id": "3EB0A1B2C3D4", "_serialized": "false_5511999990000@c.us_3EB0A1B2C3D4" },
      "ack": 0, "hasMedia": false, "body": "Olá", "type": "chat", "timestamp": 1765450000,
      "from": "5511999990000@c.us", "to": "5511888880000@c.us", "fromMe": false,
      "hasQuotedMsg": false, "isForwarded": false, "isStatus": false, "mentionedIds": [], "vCards": [], "links": []
    }`)
	if got := asMap(t, msg); !reflect.DeepEqual(got, want) {
		gotJSON, _ := json.MarshalIndent(got, "", " ")
		wantJSON, _ := json.MarshalIndent(want, "", " ")
		t.Errorf("mensagem diferente do contrato:\nveio %s\nesperado %s", gotJSON, wantJSON)
	}
}

func TestBasicSerializerGroupMessageHasAuthorAndParticipant(t *testing.T) {
	evt := &waEvents.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: group, Sender: contact, IsGroup: true},
			ID:            "3EB0GROUP",
			Timestamp:     time.Unix(1765450000, 0),
		},
		Message: &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("oi grupo")}},
	}
	msg, ok := BasicSerializer{}.Message(me, evt)
	if !ok {
		t.Fatal("mensagem de grupo deveria ser publicada")
	}
	got := asMap(t, msg)
	id := got["id"].(map[string]any)
	if got["from"] != "120363000000000000@g.us" || got["author"] != "5511999990000@c.us" {
		t.Errorf("from/author errados: from=%v author=%v", got["from"], got["author"])
	}
	if id["_serialized"] != "false_120363000000000000@g.us_3EB0GROUP_5511999990000@c.us" {
		t.Errorf("_serialized de grupo = %v", id["_serialized"])
	}
	participant, _ := id["participant"].(map[string]any)
	if participant["_serialized"] != "5511999990000@c.us" || participant["server"] != "c.us" {
		t.Errorf("id.participant = %v", id["participant"])
	}
	if got["_data"].(map[string]any)["author"] != "5511999990000@c.us" {
		t.Errorf("_data.author = %v", got["_data"].(map[string]any)["author"])
	}
}

// Mensagem endereçada por LID com telefone alternativo sai com from @c.us (teste gravado no Baileys).
func TestBasicSerializerLidWithPhoneAltUsesPhone(t *testing.T) {
	lid := types.NewJID("123456789012345", types.HiddenUserServer)
	evt := &waEvents.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: lid, Sender: lid, SenderAlt: contact},
			ID:            "3EB0LID",
			Timestamp:     time.Unix(1765450000, 0),
		},
		Message: &waE2E.Message{Conversation: proto.String("oi")},
	}
	msg, _ := BasicSerializer{}.Message(me, evt)
	got := asMap(t, msg)
	if got["from"] != "5511999990000@c.us" {
		t.Errorf("from = %v, esperado o telefone", got["from"])
	}
	if got["_data"].(map[string]any)["lid"] != "123456789012345@lid" {
		t.Errorf("_data.lid = %v", got["_data"].(map[string]any)["lid"])
	}
}

func TestBasicSerializerOutgoingAndMedia(t *testing.T) {
	evt := &waEvents.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: contact, Sender: me, IsFromMe: true},
			ID:            "3EB0OUT",
			Timestamp:     time.Unix(1765450000, 0),
		},
		Message: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
			Caption: proto.String("legenda"), Mimetype: proto.String("image/jpeg"), FileLength: proto.Uint64(2048),
		}},
	}
	msg, ok := BasicSerializer{}.Message(me, evt)
	if !ok {
		t.Fatal("imagem enviada deveria ser publicada")
	}
	got := asMap(t, msg)
	if got["from"] != "5511888880000@c.us" || got["to"] != "5511999990000@c.us" || got["fromMe"] != true {
		t.Errorf("from/to de mensagem própria errados: %v", got)
	}
	if got["type"] != "image" || got["hasMedia"] != true || got["body"] != "legenda" || got["ack"] != float64(AckServer) {
		t.Errorf("mídia serializada errada: %v", got)
	}
	data := got["_data"].(map[string]any)
	if data["mimetype"] != "image/jpeg" || data["size"] != float64(2048) {
		t.Errorf("_data de mídia = %v", data)
	}
	if got["id"].(map[string]any)["_serialized"] != "true_5511999990000@c.us_3EB0OUT" {
		t.Errorf("_serialized = %v", got["id"])
	}
}

func TestBasicSerializerSkipsWhatIsNotAPlainMessage(t *testing.T) {
	base := types.MessageInfo{MessageSource: types.MessageSource{Chat: contact, Sender: contact}, ID: "X", Timestamp: time.Unix(1, 0)}
	status := base
	status.Chat = types.NewJID("status", types.BroadcastServer)
	edited := base
	edited.Edit = types.EditAttributeMessageEdit

	cases := map[string]*waEvents.Message{
		"reação":        {Info: base, Message: &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Text: proto.String("👍")}}},
		"protocolo":     {Info: base, Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{}}},
		"status":        {Info: status, Message: &waE2E.Message{Conversation: proto.String("x")}},
		"edição":        {Info: edited, Message: &waE2E.Message{Conversation: proto.String("x")}},
		"sem conteúdo":  {Info: base, Message: &waE2E.Message{}},
		"mensagem nula": {Info: base},
	}
	for name, evt := range cases {
		if _, ok := (BasicSerializer{}).Message(me, evt); ok {
			t.Errorf("%s não deveria virar webhook message no serializador básico", name)
		}
	}
}

// Formato do exemplo `message_ack` da seção 2.3 do contrato.
func TestAckTargetMatchesContractExample(t *testing.T) {
	receipt := &waEvents.Receipt{
		MessageSource: types.MessageSource{Chat: contact, Sender: contact},
		MessageIDs:    []types.MessageID{"3EB0A1B2C3D4"},
		Timestamp:     time.Unix(1765450100, 0),
		Type:          types.ReceiptTypeRead,
	}
	ack, ok := AckFromReceipt(receipt.Type)
	if !ok || ack != AckRead {
		t.Fatalf("recibo read = %d/%v, esperado 3", ack, ok)
	}
	body, err := webhook.Encode("minha-sessao", MessageAck, MessageAckData{
		Message: BasicSerializer{}.AckTarget(me, receipt, receipt.MessageIDs[0], ack), Ack: ack,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := parseJSON(t, string(body))
	data := got["data"].(map[string]any)
	message := data["message"].(map[string]any)
	wantID := map[string]any{"fromMe": true, "remote": "5511999990000@c.us", "id": "3EB0A1B2C3D4", "_serialized": "true_5511999990000@c.us_3EB0A1B2C3D4"}
	if !reflect.DeepEqual(message["id"], wantID) {
		t.Errorf("message.id = %v", message["id"])
	}
	if data["ack"] != float64(3) || message["ack"] != float64(3) || message["fromMe"] != true {
		t.Errorf("ack errado: %v", data)
	}
}

func TestAckFromReceiptScale(t *testing.T) {
	cases := []struct {
		receipt types.ReceiptType
		ack     int
		ok      bool
	}{
		{types.ReceiptTypeDelivered, 2, true},
		{types.ReceiptTypeRead, 3, true},
		{types.ReceiptTypePlayed, 4, true},
		{types.ReceiptTypeServerError, -1, true},
		{types.ReceiptTypeReadSelf, 0, false},
		{types.ReceiptTypeRetry, 0, false},
		{types.ReceiptTypeSender, 0, false},
	}
	for _, c := range cases {
		ack, ok := AckFromReceipt(c.receipt)
		if ack != c.ack || ok != c.ok {
			t.Errorf("recibo %q = %d/%v, esperado %d/%v", c.receipt, ack, ok, c.ack, c.ok)
		}
	}
}
