package chatstore_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	waEvents "go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"floume/wwebjs-whatsmeow/internal/chatstore"
	"floume/wwebjs-whatsmeow/internal/chatstore/chatstoretest"
	"floume/wwebjs-whatsmeow/internal/events"
)

var (
	ctx      = context.Background()
	baseTime = time.Unix(1765450000, 0)
	maria    = types.NewJID("5511999990000", types.DefaultUserServer)
	mariaLID = types.NewJID("123456789012345", types.HiddenUserServer)
	group    = types.NewJID("120363000000000001", types.GroupServer)
)

const (
	mariaID = "5511999990000@c.us"
	groupID = "120363000000000001@g.us"
)

type fixture struct {
	svc      *chatstore.Service
	sessions *chatstoretest.Sessions
	sess     *chatstoretest.Session
	now      time.Time
}

func newFixture(t *testing.T, env map[string]string) *fixture {
	t.Helper()
	svc, sessions := chatstoretest.New(t, chatstoretest.Env(env))
	f := &fixture{svc: svc, sessions: sessions, now: baseTime}
	svc.WithClock(func() time.Time { return f.now })
	f.sess = sessions.Add(chatstoretest.NewSession("s1"))
	return f
}

func text(body string) *waE2E.Message {
	return &waE2E.Message{Conversation: proto.String(body)}
}

func liveMessage(chat, sender types.JID, id string, fromMe bool, ts time.Time, content *waE2E.Message) *waEvents.Message {
	return &waEvents.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsFromMe: fromMe, IsGroup: chat.Server == types.GroupServer},
			ID:            types.MessageID(id),
			Timestamp:     ts,
			PushName:      "Maria",
		},
		Message:    content,
		RawMessage: content,
	}
}

func asMaps(t *testing.T, list any) []map[string]any {
	t.Helper()
	raw, err := json.Marshal(list)
	if err != nil {
		t.Fatalf("resposta não serializa: %v", err)
	}
	var out []map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("resposta não é lista de objetos: %v (%s)", err, raw)
	}
	return out
}

func asMap(t *testing.T, value any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("resposta não serializa: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("resposta não é objeto: %v (%s)", err, raw)
	}
	return out
}

func serializedID(m map[string]any) string {
	id, _ := m["id"].(map[string]any)
	s, _ := id["_serialized"].(string)
	return s
}

func (f *fixture) fetch(t *testing.T, chatID string, opts chatstore.FetchOptions) []map[string]any {
	t.Helper()
	out, err := f.svc.FetchMessages(ctx, "s1", chatID, opts)
	if err != nil {
		t.Fatalf("FetchMessages: %v", err)
	}
	return asMaps(t, out)
}

func (f *fixture) chats(t *testing.T, opts chatstore.ChatListOptions) []map[string]any {
	t.Helper()
	out, err := f.svc.Chats(ctx, "s1", opts)
	if err != nil {
		t.Fatalf("Chats: %v", err)
	}
	return asMaps(t, out)
}

func bodies(list []map[string]any) []string {
	out := make([]string, 0, len(list))
	for _, m := range list {
		body, _ := m["body"].(string)
		out = append(out, body)
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestParseChatID(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"5511999990000@c.us", "5511999990000@s.whatsapp.net", true},
		{"5511999990000@s.whatsapp.net", "5511999990000@s.whatsapp.net", true},
		{"5511999990000:12@s.whatsapp.net", "5511999990000@s.whatsapp.net", true},
		{"+55 (11) 99999-0000", "5511999990000@s.whatsapp.net", true},
		{"123456789012345@lid", "123456789012345@lid", true},
		{"120363000000000001@g.us", "120363000000000001@g.us", true},
		{"120363111@newsletter", "120363111@newsletter", true},
		{"", "", false},
		{"sem-numero", "", false},
		{"5511@exemplo.com", "", false},
		{"55 11@c.us", "", false},
		{"@c.us", "", false},
	}
	for _, tc := range cases {
		got, ok := chatstore.ParseChatID(tc.in)
		if ok != tc.ok || (ok && got.String() != tc.want) {
			t.Errorf("ParseChatID(%q) = %q, %v; esperado %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestLiveMessageIsStoredAndCountsAsUnread(t *testing.T) {
	f := newFixture(t, nil)
	evt := liveMessage(maria, maria, "A1", false, baseTime, text("Olá"))
	f.svc.HandleEvent(f.sess, evt)
	// O mesmo id de novo (reentrega) não conta outra vez.
	f.svc.HandleEvent(f.sess, evt)
	// Mensagem nossa, enviada pelo celular, não conta como não lida.
	f.svc.HandleEvent(f.sess, liveMessage(maria, f.sess.MeJID, "A2", true, baseTime.Add(time.Second), text("Oi, Maria")))

	msgs := f.fetch(t, mariaID, chatstore.FetchOptions{})
	if got := bodies(msgs); !equalStrings(got, []string{"Olá", "Oi, Maria"}) {
		t.Fatalf("mensagens guardadas = %v", got)
	}
	if got := serializedID(msgs[0]); got != "false_5511999990000@c.us_A1" {
		t.Errorf("id serializado = %q", got)
	}

	unread := f.sess.Events(events.UnreadCount)
	if len(unread) != 1 {
		t.Fatalf("unread_count publicado %d vezes; esperado 1", len(unread))
	}
	payload := unread[0].JSON(t)
	if payload["chatId"] != mariaID || payload["unreadCount"] != float64(1) {
		t.Errorf("payload de unread_count = %v", payload)
	}
	if id, _ := payload["id"].(map[string]any); id["_serialized"] != mariaID {
		t.Errorf("unread_count sem id._serialized: %v", payload)
	}

	chats := f.chats(t, chatstore.ChatListOptions{})
	if len(chats) != 1 || chats[0]["unreadCount"] != float64(1) || chats[0]["timestamp"] != float64(baseTime.Unix()+1) {
		t.Fatalf("conversa = %v", chats)
	}
	if last, _ := chats[0]["lastMessage"].(map[string]any); last["body"] != "Oi, Maria" {
		t.Errorf("lastMessage = %v", chats[0]["lastMessage"])
	}
}

func TestMessagesThatAreNotContentAreNotStored(t *testing.T) {
	f := newFixture(t, nil)
	status := types.NewJID("status", types.BroadcastServer)
	channel := types.NewJID("120363111", types.NewsletterServer)
	f.svc.HandleEvent(f.sess, liveMessage(status, maria, "S1", false, baseTime, text("status")))
	f.svc.HandleEvent(f.sess, liveMessage(channel, channel, "N1", false, baseTime, text("canal")))
	f.svc.HandleEvent(f.sess, liveMessage(maria, maria, "R1", false, baseTime, &waE2E.Message{
		ReactionMessage: &waE2E.ReactionMessage{Text: proto.String("👍")},
	}))
	f.svc.HandleEvent(f.sess, liveMessage(maria, maria, "K1", false, baseTime, &waE2E.Message{
		SenderKeyDistributionMessage: &waE2E.SenderKeyDistributionMessage{GroupID: proto.String("x")},
	}))
	if chats := f.chats(t, chatstore.ChatListOptions{}); len(chats) != 0 {
		t.Fatalf("nenhuma conversa era esperada, veio %v", chats)
	}
	if got := f.sess.Events(events.UnreadCount); len(got) != 0 {
		t.Fatalf("unread_count não era esperado: %v", got)
	}
}

func TestLIDMessageWithPhoneAlternateUsesPhoneChat(t *testing.T) {
	f := newFixture(t, nil)
	evt := liveMessage(mariaLID, mariaLID, "L1", false, baseTime, text("via LID"))
	evt.Info.SenderAlt = maria
	f.svc.HandleEvent(f.sess, evt)

	msgs := f.fetch(t, mariaID, chatstore.FetchOptions{})
	if len(msgs) != 1 || msgs[0]["from"] != mariaID {
		t.Fatalf("mensagem de LID com telefone alternativo deveria sair como @c.us: %v", msgs)
	}
	// Pedir pelo LID devolve a mesma conversa quando o mapa é conhecido.
	f.sess.MapLID(mariaLID, maria)
	if byLID := f.fetch(t, "123456789012345@lid", chatstore.FetchOptions{}); len(byLID) != 1 {
		t.Fatalf("fetch pelo LID = %v", byLID)
	}
}

func TestChatBornAsLIDMovesToPhoneWhenMappingAppears(t *testing.T) {
	f := newFixture(t, nil)
	f.svc.HandleEvent(f.sess, liveMessage(mariaLID, mariaLID, "L1", false, baseTime, text("antes")))
	if chats := f.chats(t, chatstore.ChatListOptions{}); len(chats) != 1 || serializedID(chats[0]) != "123456789012345@lid" {
		t.Fatalf("sem mapa a conversa fica no LID: %v", chats)
	}

	f.sess.MapLID(mariaLID, maria)
	f.svc.HandleEvent(f.sess, liveMessage(mariaLID, mariaLID, "L2", false, baseTime.Add(time.Minute), text("depois")))

	chats := f.chats(t, chatstore.ChatListOptions{})
	if len(chats) != 1 || serializedID(chats[0]) != mariaID {
		t.Fatalf("a conversa deveria ter migrado para o telefone, sem duplicar: %v", chats)
	}
	if chats[0]["unreadCount"] != float64(2) {
		t.Errorf("o contador deveria acompanhar a conversa migrada: %v", chats[0]["unreadCount"])
	}
	msgs := f.fetch(t, mariaID, chatstore.FetchOptions{})
	if got := bodies(msgs); !equalStrings(got, []string{"antes", "depois"}) {
		t.Fatalf("mensagens após migração = %v", got)
	}
	for _, m := range msgs {
		if m["from"] != mariaID {
			t.Errorf("mensagem guardada deveria sair pelo telefone: from=%v", m["from"])
		}
	}
}

func TestRevokeRemovesAndEditReplacesStoredMessage(t *testing.T) {
	f := newFixture(t, nil)
	f.svc.HandleEvent(f.sess, liveMessage(maria, maria, "A1", false, baseTime, text("primeira")))
	f.svc.HandleEvent(f.sess, liveMessage(maria, maria, "A2", false, baseTime.Add(time.Second), text("segunda")))

	f.svc.HandleEvent(f.sess, liveMessage(maria, maria, "E1", false, baseTime.Add(2*time.Second), &waE2E.Message{
		ProtocolMessage: &waE2E.ProtocolMessage{
			Type:          waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
			Key:           &waCommon.MessageKey{ID: proto.String("A2")},
			EditedMessage: text("segunda (editada)"),
		},
	}))
	f.svc.HandleEvent(f.sess, liveMessage(maria, maria, "V1", false, baseTime.Add(3*time.Second), &waE2E.Message{
		ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_REVOKE.Enum(),
			Key:  &waCommon.MessageKey{ID: proto.String("A1")},
		},
	}))

	if got := bodies(f.fetch(t, mariaID, chatstore.FetchOptions{})); !equalStrings(got, []string{"segunda (editada)"}) {
		t.Fatalf("depois de revogar e editar = %v", got)
	}
	found, err := f.svc.SearchMessages(ctx, "s1", "EDITADA", chatstore.SearchOptions{})
	if err != nil || len(found) != 1 {
		t.Fatalf("a busca deveria achar o texto editado sem diferenciar maiúsculas: %v, %v", found, err)
	}
}

func TestFetchMessagesFilters(t *testing.T) {
	f := newFixture(t, nil)
	f.sess.IsConnected = false // sem pedido de histórico neste teste
	for i := 1; i <= 5; i++ {
		fromMe := i%2 == 0
		sender := maria
		if fromMe {
			sender = f.sess.MeJID
		}
		f.svc.HandleEvent(f.sess, liveMessage(maria, sender, fmt.Sprintf("M%d", i), fromMe, baseTime.Add(time.Duration(i)*time.Minute), text(fmt.Sprintf("m%d", i))))
	}
	if got := bodies(f.fetch(t, mariaID, chatstore.FetchOptions{Limit: 2})); !equalStrings(got, []string{"m4", "m5"}) {
		t.Errorf("limit devolve as mais novas em ordem crescente: %v", got)
	}
	yes := true
	if got := bodies(f.fetch(t, mariaID, chatstore.FetchOptions{FromMe: &yes})); !equalStrings(got, []string{"m2", "m4"}) {
		t.Errorf("fromMe=true: %v", got)
	}
	since := baseTime.Add(4 * time.Minute).Unix()
	if got := bodies(f.fetch(t, mariaID, chatstore.FetchOptions{Since: &since})); !equalStrings(got, []string{"m4", "m5"}) {
		t.Errorf("since: %v", got)
	}
	if got := bodies(f.fetch(t, mariaID, chatstore.FetchOptions{MessageID: "false_5511999990000@c.us_M3"})); !equalStrings(got, []string{"m3"}) {
		t.Errorf("messageId serializado: %v", got)
	}
	if _, err := f.svc.FetchMessages(ctx, "s1", "isto não é um chat", chatstore.FetchOptions{}); !errors.Is(err, chatstore.ErrChatNotFound) {
		t.Errorf("id inválido deveria dar ErrChatNotFound, veio %v", err)
	}
}

func TestMessagesPerChatAreCapped(t *testing.T) {
	f := newFixture(t, map[string]string{"BAILEYS_STORE_MAX_MESSAGES_PER_CHAT": "50"})
	f.sess.IsConnected = false
	for i := 1; i <= 55; i++ {
		f.svc.HandleEvent(f.sess, liveMessage(maria, maria, fmt.Sprintf("M%03d", i), false, baseTime.Add(time.Duration(i)*time.Second), text(fmt.Sprintf("m%d", i))))
	}
	msgs := f.fetch(t, mariaID, chatstore.FetchOptions{})
	if len(msgs) != 50 {
		t.Fatalf("guardadas %d mensagens; teto 50", len(msgs))
	}
	if msgs[0]["body"] != "m6" || msgs[49]["body"] != "m55" {
		t.Errorf("deveriam sobrar as 50 mais novas: primeira=%v última=%v", msgs[0]["body"], msgs[49]["body"])
	}
}

func TestSessionsAreIsolated(t *testing.T) {
	f := newFixture(t, nil)
	other := f.sessions.Add(chatstoretest.NewSession("s2"))
	other.IsConnected = false
	f.svc.HandleEvent(f.sess, liveMessage(maria, maria, "A1", false, baseTime, text("só da s1")))

	chats, err := f.svc.Chats(ctx, "s2", chatstore.ChatListOptions{})
	if err != nil || len(chats) != 0 {
		t.Fatalf("a sessão s2 não pode ver conversas da s1: %v, %v", chats, err)
	}
	msgs, err := f.svc.FetchMessages(ctx, "s2", mariaID, chatstore.FetchOptions{})
	if err != nil || len(msgs) != 0 {
		t.Fatalf("a sessão s2 não pode ver mensagens da s1: %v, %v", msgs, err)
	}
	found, err := f.svc.SearchMessages(ctx, "s2", "s1", chatstore.SearchOptions{})
	if err != nil || len(found) != 0 {
		t.Fatalf("a busca da s2 não pode achar mensagens da s1: %v, %v", found, err)
	}
	if _, err := f.svc.Chats(ctx, "nao-existe", chatstore.ChatListOptions{}); !errors.Is(err, chatstore.ErrSessionNotFound) {
		t.Errorf("sessão fora da memória deveria dar ErrSessionNotFound, veio %v", err)
	}
}

func TestReceiptRaisesAckOfStoredMessage(t *testing.T) {
	f := newFixture(t, nil)
	f.sess.IsConnected = false
	f.svc.HandleEvent(f.sess, liveMessage(maria, f.sess.MeJID, "A1", true, baseTime, text("enviada")))
	receipt := func(kind types.ReceiptType) *waEvents.Receipt {
		return &waEvents.Receipt{
			MessageSource: types.MessageSource{Chat: maria, Sender: maria},
			MessageIDs:    []types.MessageID{"A1"}, Type: kind, Timestamp: baseTime,
		}
	}
	f.svc.HandleEvent(f.sess, receipt(types.ReceiptTypeRead))
	// Recibo atrasado de entrega não pode regredir o ack.
	f.svc.HandleEvent(f.sess, receipt(types.ReceiptTypeDelivered))

	msgs := f.fetch(t, mariaID, chatstore.FetchOptions{})
	if len(msgs) != 1 || msgs[0]["ack"] != float64(events.AckRead) {
		t.Fatalf("ack guardado = %v; esperado 3", msgs[0]["ack"])
	}
	if data, _ := msgs[0]["_data"].(map[string]any); data["ack"] != float64(events.AckRead) {
		t.Errorf("_data.ack = %v", data["ack"])
	}
}

func TestReadOnAnotherDeviceZeroesUnread(t *testing.T) {
	f := newFixture(t, nil)
	f.svc.HandleEvent(f.sess, liveMessage(maria, maria, "A1", false, baseTime, text("oi")))
	f.sess.ResetEvents()
	f.svc.HandleEvent(f.sess, &waEvents.Receipt{
		MessageSource: types.MessageSource{Chat: maria, Sender: f.sess.MeJID, IsFromMe: true},
		MessageIDs:    []types.MessageID{"A1"}, Type: types.ReceiptTypeReadSelf, Timestamp: baseTime,
	})
	unread := f.sess.Events(events.UnreadCount)
	if len(unread) != 1 || unread[0].JSON(t)["unreadCount"] != float64(0) {
		t.Fatalf("unread_count 0 era esperado: %v", unread)
	}
	pending, err := f.svc.PendingReads(ctx, "s1", mariaID)
	if err != nil || len(pending) != 0 {
		t.Fatalf("não deveria sobrar mensagem para marcar como lida: %v, %v", pending, err)
	}
}

func TestAppStateEventsUpdateChatAndNotifyOnlyOnChange(t *testing.T) {
	f := newFixture(t, nil)
	f.svc.HandleEvent(f.sess, liveMessage(maria, maria, "A1", false, baseTime, text("oi")))
	f.sess.ResetEvents()

	archive := func(archived, fullSync bool) {
		f.svc.HandleEvent(f.sess, &waEvents.Archive{JID: maria, Timestamp: baseTime, FromFullSync: fullSync,
			Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(archived)}})
	}
	archive(true, false)
	archive(true, false) // repetido: sem evento novo
	got := f.sess.Events(events.ChatArchived)
	if len(got) != 1 {
		t.Fatalf("chat_archived publicado %d vezes; esperado 1", len(got))
	}
	payload := got[0].JSON(t)
	if payload["archived"] != true || payload["currState"] != true || payload["prevState"] != false || payload["chatId"] != mariaID {
		t.Errorf("payload de chat_archived = %v", payload)
	}
	archive(false, false)
	if got := f.sess.Events(events.ChatArchived); len(got) != 2 || got[1].JSON(t)["archived"] != false {
		t.Errorf("desarquivar deveria publicar chat_archived com archived=false: %v", got)
	}

	f.svc.HandleEvent(f.sess, &waEvents.Pin{JID: maria, Timestamp: baseTime, Action: &waSyncAction.PinAction{Pinned: proto.Bool(true)}})
	f.svc.HandleEvent(f.sess, &waEvents.Mute{JID: maria, Timestamp: baseTime, Action: &waSyncAction.MuteAction{
		Muted: proto.Bool(true), MuteEndTimestamp: proto.Int64(baseTime.Add(8 * time.Hour).UnixMilli())}})
	if got := f.sess.Events(events.ChatPinned); len(got) != 1 || got[0].JSON(t)["pinned"] != true {
		t.Errorf("chat_pinned = %v", got)
	}
	muted := f.sess.Events(events.ChatMuted)
	if len(muted) != 1 || muted[0].JSON(t)["muteExpiration"] != float64(baseTime.Add(8*time.Hour).Unix()) {
		t.Errorf("chat_muted deveria levar o fim do silêncio em segundos: %v", muted)
	}

	chat := f.chats(t, chatstore.ChatListOptions{})[0]
	if chat["archived"] != false || chat["pinned"] != true || chat["isMuted"] != true {
		t.Errorf("conversa depois dos eventos = %v", chat)
	}
	// O silêncio com prazo expira sozinho.
	f.now = baseTime.Add(9 * time.Hour)
	if chat := f.chats(t, chatstore.ChatListOptions{})[0]; chat["isMuted"] != false {
		t.Errorf("silêncio vencido deveria sair como isMuted=false: %v", chat)
	}
	f.now = baseTime

	f.svc.HandleEvent(f.sess, &waEvents.Pin{JID: maria, Action: &waSyncAction.PinAction{Pinned: proto.Bool(false)}})
	f.svc.HandleEvent(f.sess, &waEvents.Mute{JID: maria, Action: &waSyncAction.MuteAction{Muted: proto.Bool(false)}})
	if len(f.sess.Events(events.ChatUnpinned)) != 1 || len(f.sess.Events(events.ChatUnmuted)) != 1 {
		t.Errorf("chat_unpinned e chat_unmuted eram esperados: %v", f.sess.Events(""))
	}
}

func TestFullSyncAppStateDoesNotNotify(t *testing.T) {
	f := newFixture(t, nil)
	f.svc.HandleEvent(f.sess, &waEvents.Archive{JID: maria, FromFullSync: true, Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(true)}})
	f.svc.HandleEvent(f.sess, &waEvents.Pin{JID: group, FromFullSync: true, Timestamp: baseTime, Action: &waSyncAction.PinAction{Pinned: proto.Bool(true)}})
	f.svc.HandleEvent(f.sess, &waEvents.Mute{JID: group, FromFullSync: true, Action: &waSyncAction.MuteAction{Muted: proto.Bool(true), MuteEndTimestamp: proto.Int64(-1)}})
	f.svc.HandleEvent(f.sess, &waEvents.MarkChatAsRead{JID: maria, FromFullSync: true, Action: &waSyncAction.MarkChatAsReadAction{Read: proto.Bool(false)}})
	if got := f.sess.Events(""); len(got) != 0 {
		t.Fatalf("sincronização completa não é novidade para o CRM: %v", got)
	}
	chats := f.chats(t, chatstore.ChatListOptions{})
	if len(chats) != 2 {
		t.Fatalf("o estado deveria ter sido guardado: %v", chats)
	}
	byID := map[string]map[string]any{}
	for _, c := range chats {
		byID[serializedID(c)] = c
	}
	if byID[mariaID]["archived"] != true || byID[mariaID]["unreadCount"] != float64(1) {
		t.Errorf("conversa arquivada e não lida = %v", byID[mariaID])
	}
	if byID[groupID]["pinned"] != true || byID[groupID]["isMuted"] != true || byID[groupID]["muteExpiration"] != float64(-1) {
		t.Errorf("grupo fixado e silenciado para sempre = %v", byID[groupID])
	}
}

func TestMarkAsUnreadDeleteAndClearFromPhone(t *testing.T) {
	f := newFixture(t, nil)
	f.sess.IsConnected = false
	f.svc.HandleEvent(f.sess, liveMessage(maria, f.sess.MeJID, "A1", true, baseTime, text("enviada")))
	f.svc.HandleEvent(f.sess, &waEvents.MarkChatAsRead{JID: maria, Action: &waSyncAction.MarkChatAsReadAction{Read: proto.Bool(false)}})
	if got := f.sess.Events(events.UnreadCount); len(got) != 1 || got[0].JSON(t)["unreadCount"] != float64(1) {
		t.Fatalf("marcar como não lida deveria publicar unread_count 1: %v", got)
	}

	f.svc.HandleEvent(f.sess, &waEvents.ClearChat{JID: maria})
	if msgs := f.fetch(t, mariaID, chatstore.FetchOptions{}); len(msgs) != 0 {
		t.Fatalf("limpar pelo celular deveria apagar as mensagens guardadas: %v", msgs)
	}
	if chats := f.chats(t, chatstore.ChatListOptions{}); len(chats) != 1 {
		t.Fatalf("limpar mantém a conversa: %v", chats)
	}
	f.svc.HandleEvent(f.sess, &waEvents.DeleteChat{JID: maria})
	if chats := f.chats(t, chatstore.ChatListOptions{}); len(chats) != 0 {
		t.Fatalf("apagar pelo celular deveria tirar a conversa da lista: %v", chats)
	}
}

func webMessage(id string, fromMe bool, ts time.Time, body string, status waWeb.WebMessageInfo_Status) *waHistorySync.HistorySyncMsg {
	return &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
		Key:              &waCommon.MessageKey{ID: proto.String(id), FromMe: proto.Bool(fromMe), RemoteJID: proto.String(maria.String())},
		Message:          text(body),
		MessageTimestamp: proto.Uint64(uint64(ts.Unix())),
		Status:           status.Enum(),
		PushName:         proto.String("Maria"),
	}}
}

func historySync(kind waHistorySync.HistorySync_HistorySyncType, convs ...*waHistorySync.Conversation) *waEvents.HistorySync {
	return &waEvents.HistorySync{Data: &waHistorySync.HistorySync{SyncType: kind.Enum(), Conversations: convs}}
}

func TestHistorySyncStoresChatsAndOnlyRecentNewMessagesBecomeWebhooks(t *testing.T) {
	f := newFixture(t, nil) // janela padrão: 900 s
	f.sess.IsConnected = false
	sync := historySync(waHistorySync.HistorySync_RECENT,
		&waHistorySync.Conversation{
			ID:                    proto.String(maria.String()),
			Name:                  proto.String("Maria Souza"),
			UnreadCount:           proto.Uint32(2),
			ConversationTimestamp: proto.Uint64(uint64(baseTime.Unix())),
			Archived:              proto.Bool(true),
			Pinned:                proto.Uint32(uint32(baseTime.Unix())),
			MuteEndTime:           proto.Uint64(uint64(baseTime.Add(time.Hour).UnixMilli())),
			Messages: []*waHistorySync.HistorySyncMsg{
				webMessage("NEW-IN", false, baseTime.Add(-time.Minute), "recente recebida", waWeb.WebMessageInfo_DELIVERY_ACK),
				webMessage("NEW-OUT", true, baseTime.Add(-2*time.Minute), "recente enviada", waWeb.WebMessageInfo_READ),
				webMessage("OLD", false, baseTime.Add(-48*time.Hour), "antiga", waWeb.WebMessageInfo_READ),
				{Message: &waWeb.WebMessageInfo{Key: &waCommon.MessageKey{ID: proto.String("STUB")}, MessageTimestamp: proto.Uint64(1)}},
			},
		},
		&waHistorySync.Conversation{ID: proto.String("status@broadcast")},
	)
	f.svc.HandleEvent(f.sess, sync)

	chats := f.chats(t, chatstore.ChatListOptions{})
	if len(chats) != 1 {
		t.Fatalf("conversas = %v", chats)
	}
	chat := chats[0]
	if chat["name"] != "Maria Souza" || chat["unreadCount"] != float64(2) || chat["archived"] != true ||
		chat["pinned"] != true || chat["isMuted"] != true || chat["muteExpiration"] != float64(baseTime.Add(time.Hour).Unix()) {
		t.Errorf("conversa do histórico = %v", chat)
	}
	msgs := f.fetch(t, mariaID, chatstore.FetchOptions{})
	if got := bodies(msgs); !equalStrings(got, []string{"antiga", "recente enviada", "recente recebida"}) {
		t.Fatalf("mensagens do histórico = %v", got)
	}
	if msgs[1]["ack"] != float64(events.AckRead) {
		t.Errorf("o ack do histórico (READ) deveria virar 3: %v", msgs[1]["ack"])
	}

	// Só id novo dentro da janela vira webhook; a antiga chega ao CRM pelo fetchMessages.
	incoming, outgoing := f.sess.Events(events.Message), f.sess.Events(events.MessageCreate)
	if len(incoming) != 1 || len(outgoing) != 1 {
		t.Fatalf("webhooks do histórico: message=%d message_create=%d; esperado 1 e 1", len(incoming), len(outgoing))
	}
	if msg, _ := incoming[0].JSON(t)["message"].(map[string]any); msg["body"] != "recente recebida" {
		t.Errorf("webhook message = %v", msg)
	}
	// O histórico não mexe no contador por mensagem (o número vem da própria conversa).
	if got := f.sess.Events(events.UnreadCount); len(got) != 0 {
		t.Errorf("unread_count não era esperado no histórico: %v", got)
	}

	// O mesmo bloco de novo: nenhum id é novo, nada é publicado.
	f.sess.ResetEvents()
	f.svc.HandleEvent(f.sess, sync)
	if got := append(f.sess.Events(events.Message), f.sess.Events(events.MessageCreate)...); len(got) != 0 {
		t.Fatalf("histórico repetido não pode republicar mensagens: %v", got)
	}
}

func TestHistoryWebhookWindowZeroNeverPublishesAndNegativeAlwaysPublishes(t *testing.T) {
	for _, tc := range []struct {
		maxAge string
		want   int
	}{{"0", 0}, {"-1", 2}} {
		f := newFixture(t, map[string]string{"BAILEYS_HISTORY_WEBHOOK_MAX_AGE_SECONDS": tc.maxAge})
		f.svc.HandleEvent(f.sess, historySync(waHistorySync.HistorySync_RECENT, &waHistorySync.Conversation{
			ID: proto.String(maria.String()),
			Messages: []*waHistorySync.HistorySyncMsg{
				webMessage("A", false, baseTime.Add(-time.Minute), "recente", waWeb.WebMessageInfo_READ),
				webMessage("B", false, baseTime.Add(-72*time.Hour), "antiga", waWeb.WebMessageInfo_READ),
			},
		}))
		if got := len(f.sess.Events(events.Message)); got != tc.want {
			t.Errorf("janela %s: %d webhooks message; esperado %d", tc.maxAge, got, tc.want)
		}
	}
}

func TestHistoryReadyAfterPairingIsImmediateWithCounts(t *testing.T) {
	f := newFixture(t, nil)
	f.svc.HandleEvent(f.sess, &waEvents.PairSuccess{})
	f.svc.HandleEvent(f.sess, &waEvents.Connected{})
	conv := &waHistorySync.Conversation{ID: proto.String(maria.String()), Messages: []*waHistorySync.HistorySyncMsg{
		webMessage("A", false, baseTime.Add(-72*time.Hour), "antiga", waWeb.WebMessageInfo_READ),
		webMessage("B", false, baseTime.Add(-71*time.Hour), "antiga 2", waWeb.WebMessageInfo_READ),
	}}
	f.svc.HandleEvent(f.sess, historySync(waHistorySync.HistorySync_INITIAL_BOOTSTRAP, conv))

	ready := f.sess.Events(events.HistoryReady)
	if len(ready) != 1 {
		t.Fatalf("history_ready publicado %d vezes; esperado 1", len(ready))
	}
	payload := ready[0].JSON(t)
	// chats e messages são contagens, nunca listas.
	if payload["syncType"] != "INITIAL_BOOTSTRAP" || payload["isLatest"] != true || payload["chats"] != float64(1) || payload["messages"] != float64(2) {
		t.Errorf("payload de history_ready = %v", payload)
	}
	// Bloco seguinte, já fora do lote: não gera outro history_ready (mesma regra do Node).
	f.svc.HandleEvent(f.sess, historySync(waHistorySync.HistorySync_RECENT, conv))
	if got := f.sess.Events(events.HistoryReady); len(got) != 1 {
		t.Errorf("bloco fora de lote não deveria publicar history_ready: %v", got)
	}
}

func TestHistoryReadyOnReconnectIsDebouncedIntoOneEvent(t *testing.T) {
	f := newFixture(t, map[string]string{"BAILEYS_HISTORY_READY_DEBOUNCE_MS": "30"})
	f.svc.HandleEvent(f.sess, &waEvents.Connected{})
	conv := &waHistorySync.Conversation{ID: proto.String(maria.String()), Messages: []*waHistorySync.HistorySyncMsg{
		webMessage("A", false, baseTime.Add(-72*time.Hour), "antiga", waWeb.WebMessageInfo_READ),
	}}
	f.svc.HandleEvent(f.sess, historySync(waHistorySync.HistorySync_RECENT, conv))
	f.svc.HandleEvent(f.sess, historySync(waHistorySync.HistorySync_RECENT, conv, &waHistorySync.Conversation{ID: proto.String(group.String())}))
	if got := f.sess.Events(events.HistoryReady); len(got) != 0 {
		t.Fatalf("history_ready não pode sair antes do debounce: %v", got)
	}

	deadline := time.Now().Add(3 * time.Second)
	for len(f.sess.Events(events.HistoryReady)) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	ready := f.sess.Events(events.HistoryReady)
	if len(ready) != 1 {
		t.Fatalf("history_ready publicado %d vezes; esperado 1", len(ready))
	}
	payload := ready[0].JSON(t)
	if payload["isLatest"] != false || payload["chats"] != float64(3) || payload["messages"] != float64(2) {
		t.Errorf("o lote deveria somar os dois blocos: %v", payload)
	}
}

func TestOnDemandHistoryIsNotAHistoryReady(t *testing.T) {
	f := newFixture(t, nil)
	f.svc.HandleEvent(f.sess, &waEvents.PairSuccess{})
	f.svc.HandleEvent(f.sess, historySync(waHistorySync.HistorySync_ON_DEMAND, &waHistorySync.Conversation{ID: proto.String(maria.String())}))
	if got := f.sess.Events(events.HistoryReady); len(got) != 0 {
		t.Fatalf("resposta de pedido sob demanda não é history_ready: %v", got)
	}
}

func TestSyncHistoryWaitsForInitialHistoryWhenStoreIsEmpty(t *testing.T) {
	f := newFixture(t, nil)
	result, err := f.svc.SyncHistory(ctx, "s1", mariaID, chatstore.SyncOptions{})
	if err != nil {
		t.Fatalf("SyncHistory: %v", err)
	}
	if result["message"] != "history_sync_waiting_initial" || result["success"] != true {
		t.Errorf("resposta = %v", result)
	}
	if got := f.sess.PeerRequests(); len(got) != 0 {
		t.Errorf("sem âncora não se pede histórico ao celular: %v", got)
	}
}

func TestSyncHistoryAsksForMessagesBeforeTheOldestAndWaitsForThePhone(t *testing.T) {
	f := newFixture(t, nil)
	f.svc.HandleEvent(f.sess, liveMessage(maria, maria, "NEWER", false, baseTime, text("mais nova")))
	f.svc.HandleEvent(f.sess, liveMessage(maria, maria, "OLDEST", false, baseTime.Add(-time.Hour), text("mais antiga")))

	// O celular responde com um bloco ON_DEMAND assim que recebe o pedido.
	f.sess.OnPeer = func(*waE2E.Message) {
		go f.svc.HandleEvent(f.sess, historySync(waHistorySync.HistorySync_ON_DEMAND, &waHistorySync.Conversation{
			ID: proto.String(maria.String()),
			Messages: []*waHistorySync.HistorySyncMsg{
				webMessage("H1", false, baseTime.Add(-2*time.Hour), "do histórico 1", waWeb.WebMessageInfo_READ),
				webMessage("H2", true, baseTime.Add(-3*time.Hour), "do histórico 2", waWeb.WebMessageInfo_READ),
			},
		}))
	}
	result, err := f.svc.SyncHistory(ctx, "s1", mariaID, chatstore.SyncOptions{Count: 30})
	if err != nil {
		t.Fatalf("SyncHistory: %v", err)
	}
	if result["syncType"] != "ON_DEMAND" || result["received"] != 2 || result["count"] != 30 || result["requestId"] != "REQ1" {
		t.Errorf("resposta = %v", result)
	}
	requests := f.sess.PeerRequests()
	if len(requests) != 1 {
		t.Fatalf("pedidos ao celular = %d; esperado 1", len(requests))
	}
	req := requests[0].GetProtocolMessage().GetPeerDataOperationRequestMessage().GetHistorySyncOnDemandRequest()
	if req.GetOldestMsgID() != "OLDEST" || req.GetChatJID() != maria.String() || req.GetOnDemandMsgCount() != 30 ||
		req.GetOldestMsgTimestampMS() != baseTime.Add(-time.Hour).Unix() {
		t.Errorf("pedido de histórico = %v", req)
	}
	if got := bodies(f.fetch(t, mariaID, chatstore.FetchOptions{})); !equalStrings(got, []string{"do histórico 2", "do histórico 1", "mais antiga", "mais nova"}) {
		t.Errorf("mensagens depois do pedido = %v", got)
	}

	// Segundo pedido para a mesma conversa dentro de 30 minutos: cooldown, sem falar com o celular.
	again, err := f.svc.SyncHistory(ctx, "s1", mariaID, chatstore.SyncOptions{})
	if err != nil || again["reason"] != "history_sync_cooldown" || again["pending"] != false {
		t.Errorf("cooldown esperado: %v, %v", again, err)
	}
	if got := f.sess.PeerRequests(); len(got) != 1 {
		t.Errorf("o cooldown não pode gerar pedido novo: %d", len(got))
	}
	// Passado o cooldown, pede de novo; sem resposta e sem espera, devolve pendente.
	f.now = baseTime.Add(31 * time.Minute)
	f.sess.OnPeer = nil
	noWait := time.Duration(0)
	pending, err := f.svc.SyncHistory(ctx, "s1", mariaID, chatstore.SyncOptions{Timeout: &noWait})
	if err != nil || pending["pending"] != true || pending["syncType"] != "ON_DEMAND" {
		t.Errorf("pendente esperado: %v, %v", pending, err)
	}
}

func TestSyncHistoryLatestUsesSyntheticAnchorAndOwnCooldown(t *testing.T) {
	f := newFixture(t, nil)
	noWait := time.Duration(0)
	result, err := f.svc.SyncHistory(ctx, "s1", mariaID, chatstore.SyncOptions{Latest: true, Timeout: &noWait})
	if err != nil || result["pending"] != true {
		t.Fatalf("latest com store vazio deveria pedir a página recente: %v, %v", result, err)
	}
	req := f.sess.PeerRequests()[0].GetProtocolMessage().GetPeerDataOperationRequestMessage().GetHistorySyncOnDemandRequest()
	if req.GetChatJID() != maria.String() || req.GetOldestMsgFromMe() || req.GetOldestMsgTimestampMS() != baseTime.Unix() || req.GetOldestMsgID() == "" {
		t.Errorf("âncora do latest = %v", req)
	}
	again, _ := f.svc.SyncHistory(ctx, "s1", mariaID, chatstore.SyncOptions{Latest: true, Timeout: &noWait})
	if again["reason"] != "history_sync_cooldown" {
		t.Errorf("o latest tem cooldown próprio: %v", again)
	}
}

func TestSyncHistoryFailures(t *testing.T) {
	f := newFixture(t, nil)
	f.svc.HandleEvent(f.sess, liveMessage(maria, maria, "A1", false, baseTime, text("oi")))

	f.sess.IsConnected = false
	if _, err := f.svc.SyncHistory(ctx, "s1", mariaID, chatstore.SyncOptions{}); !errors.Is(err, chatstore.ErrHistoryNotConnected) {
		t.Errorf("sessão fora do ar deveria dar ErrHistoryNotConnected, veio %v", err)
	}
	f.sess.IsConnected = true
	if _, err := f.svc.SyncHistory(ctx, "s1", "status@broadcast", chatstore.SyncOptions{}); !errors.Is(err, chatstore.ErrChatNotFound) {
		t.Errorf("status@broadcast não tem histórico: %v", err)
	}

	boom := errors.New("sem conexão com o celular")
	f.sess.PeerErr = boom
	if _, err := f.svc.SyncHistory(ctx, "s1", mariaID, chatstore.SyncOptions{}); !errors.Is(err, boom) {
		t.Fatalf("o erro do envio deveria voltar: %v", err)
	}
	// Pedido que falhou não consome o cooldown.
	f.sess.PeerErr = nil
	noWait := time.Duration(0)
	result, err := f.svc.SyncHistory(ctx, "s1", mariaID, chatstore.SyncOptions{Timeout: &noWait})
	if err != nil || result["pending"] != true {
		t.Errorf("depois da falha o pedido deveria ser aceito: %v, %v", result, err)
	}
}

func TestFetchMessagesNeverAsksThePhone(t *testing.T) {
	f := newFixture(t, map[string]string{"BAILEYS_HISTORY_ON_DEMAND_TIMEOUT_MS": "3000"})
	f.svc.HandleEvent(f.sess, liveMessage(maria, maria, "A1", false, baseTime, text("guardada")))
	// Mesmo com limit maior que o guardado, a leitura só devolve o que está no banco local.
	if got := bodies(f.fetch(t, mariaID, chatstore.FetchOptions{Limit: 10})); !equalStrings(got, []string{"guardada"}) {
		t.Fatalf("fetchMessages deveria devolver só o guardado: %v", got)
	}
	if got := len(f.sess.PeerRequests()); got != 0 {
		t.Errorf("fetchMessages não pode pedir histórico ao celular: %d pedidos", got)
	}
}

func TestSyncHistorySessionCapLimitsRequestsToThePhone(t *testing.T) {
	f := newFixture(t, nil)
	noWait := time.Duration(0)
	chatN := func(i int) string { return fmt.Sprintf("5511%08d@s.whatsapp.net", i) }
	seed := func(i int) {
		jid := types.NewJID(fmt.Sprintf("5511%08d", i), types.DefaultUserServer)
		f.svc.HandleEvent(f.sess, liveMessage(jid, jid, fmt.Sprintf("M%d", i), false, baseTime, text("oi")))
	}
	for i := 0; i < 25; i++ {
		seed(i)
	}
	// Rajada: o primeiro sai, o segundo (outra conversa, mesmo instante) é barrado pelo intervalo mínimo.
	first, err := f.svc.SyncHistory(ctx, "s1", chatN(0), chatstore.SyncOptions{Timeout: &noWait})
	if err != nil || first["pending"] != true {
		t.Fatalf("primeiro pedido deveria sair: %v, %v", first, err)
	}
	burst, err := f.svc.SyncHistory(ctx, "s1", chatN(1), chatstore.SyncOptions{Timeout: &noWait})
	if err != nil || burst["reason"] != "history_sync_cooldown" || burst["scope"] != "session" {
		t.Fatalf("rajada deveria ser barrada: %v, %v", burst, err)
	}
	if got := len(f.sess.PeerRequests()); got != 1 {
		t.Fatalf("a rajada barrada não pode chegar ao celular: %d pedidos", got)
	}
	// Um a cada 15 s: passa até o teto de 20 por hora, depois barra.
	sent := 1
	for i := 1; i < 25; i++ {
		f.now = f.now.Add(15 * time.Second)
		res, err := f.svc.SyncHistory(ctx, "s1", chatN(i), chatstore.SyncOptions{Timeout: &noWait})
		if err != nil {
			t.Fatal(err)
		}
		if res["pending"] == true {
			sent++
		}
	}
	if sent != 20 || len(f.sess.PeerRequests()) != 20 {
		t.Fatalf("teto por hora = %d enviados (%d no celular); esperado 20", sent, len(f.sess.PeerRequests()))
	}
	// A janela é deslizante: uma hora depois do primeiro pedido, volta a liberar.
	f.now = baseTime.Add(time.Hour + time.Minute)
	if res, _ := f.svc.SyncHistory(ctx, "s1", chatN(24), chatstore.SyncOptions{Timeout: &noWait}); res["pending"] != true {
		t.Errorf("passada a hora o pedido deveria sair: %v", res)
	}
}

func TestChatsListOrderNamesAndFilters(t *testing.T) {
	f := newFixture(t, nil)
	joao := types.NewJID("5511777770000", types.DefaultUserServer)
	f.sess.ContactsMap[maria] = types.ContactInfo{Found: true, FullName: "Maria da Agenda", PushName: "Maria"}
	f.sess.ContactsMap[joao] = types.ContactInfo{Found: true, PushName: "João"}
	f.svc.HandleEvent(f.sess, liveMessage(maria, maria, "A1", false, baseTime, text("oi")))
	f.svc.HandleEvent(f.sess, liveMessage(joao, f.sess.MeJID, "B1", true, baseTime.Add(time.Minute), text("olá João")))
	f.svc.HandleEvent(f.sess, liveMessage(group, maria, "G1", false, baseTime.Add(2*time.Minute), text("no grupo")))

	chats := f.chats(t, chatstore.ChatListOptions{})
	if len(chats) != 3 {
		t.Fatalf("conversas = %d", len(chats))
	}
	names := []string{chats[0]["name"].(string), chats[1]["name"].(string), chats[2]["name"].(string)}
	// Mais recente primeiro. Nome: agenda, depois pushname; grupo sem metadados cai no id.
	if !equalStrings(names, []string{"120363000000000001", "João", "Maria da Agenda"}) {
		t.Errorf("ordem e nomes = %v", names)
	}
	if chats[0]["isGroup"] != true || chats[1]["isGroup"] != false || chats[0]["isChannel"] != false {
		t.Errorf("isGroup/isChannel = %v", chats)
	}

	yes := true
	unread := f.chats(t, chatstore.ChatListOptions{Unread: &yes})
	if len(unread) != 2 {
		t.Errorf("unread=true deveria trazer só as não lidas (grupo e Maria): %v", unread)
	}
	since := baseTime.Add(time.Minute).Unix()
	if got := f.chats(t, chatstore.ChatListOptions{Since: &since}); len(got) != 2 {
		t.Errorf("since = %v", got)
	}
	if got := f.chats(t, chatstore.ChatListOptions{Limit: 1}); len(got) != 1 || serializedID(got[0]) != groupID {
		t.Errorf("limit = %v", got)
	}
}

func TestChatByID(t *testing.T) {
	f := newFixture(t, nil)
	f.sess.ContactsMap[maria] = types.ContactInfo{Found: true, PushName: "Maria"}

	// Conversa que ainda não está no store: volta zerada, com o nome do contato.
	chat, err := f.svc.ChatByID(ctx, "s1", mariaID)
	if err != nil {
		t.Fatalf("ChatByID: %v", err)
	}
	got := asMap(t, chat)
	if serializedID(got) != mariaID || got["name"] != "Maria" || got["unreadCount"] != float64(0) || got["isGroup"] != false {
		t.Errorf("conversa nova = %v", got)
	}

	for _, id := range []string{"", "abc", "status@broadcast", "x@exemplo.com"} {
		if _, err := f.svc.ChatByID(ctx, "s1", id); !errors.Is(err, chatstore.ErrChatNotFound) {
			t.Errorf("ChatByID(%q) deveria dar ErrChatNotFound, veio %v", id, err)
		}
	}
	if _, err := f.svc.ChatByID(ctx, "s1", "120363111@newsletter"); !errors.Is(err, chatstore.ErrNotSupported) {
		t.Errorf("canal não é conversa: %v", err)
	}
	// Grupo desconhecido para esta conta e fora do store.
	if _, err := f.svc.ChatByID(ctx, "s1", groupID); !errors.Is(err, chatstore.ErrChatNotFound) {
		t.Errorf("grupo inexistente deveria dar ErrChatNotFound, veio %v", err)
	}
}

func TestChatByIDGroupCarriesMetadataWithPhoneParticipants(t *testing.T) {
	f := newFixture(t, nil)
	f.sess.MapLID(mariaLID, maria)
	f.sess.Groups[group] = &types.GroupInfo{
		JID:           group,
		OwnerJID:      f.sess.MeJID,
		GroupName:     types.GroupName{Name: "Equipe"},
		GroupTopic:    types.GroupTopic{Topic: "Descrição da equipe"},
		GroupAnnounce: types.GroupAnnounce{IsAnnounce: true},
		GroupCreated:  baseTime,
		Participants: []types.GroupParticipant{
			{JID: f.sess.MeJID, IsAdmin: true, IsSuperAdmin: true},
			{JID: mariaLID, LID: mariaLID}, // só o LID: resolve pelo mapa
		},
	}
	chat, err := f.svc.ChatByID(ctx, "s1", groupID)
	if err != nil {
		t.Fatalf("ChatByID: %v", err)
	}
	got := asMap(t, chat)
	if got["name"] != "Equipe" || got["isGroup"] != true || got["description"] != "Descrição da equipe" || got["createdAt"] != float64(baseTime.Unix()) {
		t.Errorf("grupo = %v", got)
	}
	meta, _ := got["groupMetadata"].(map[string]any)
	if meta["subject"] != "Equipe" || meta["announce"] != true || meta["size"] != float64(2) {
		t.Errorf("groupMetadata = %v", meta)
	}
	participants, _ := got["participants"].([]any)
	if len(participants) != 2 {
		t.Fatalf("participantes = %v", participants)
	}
	second, _ := participants[1].(map[string]any)
	if id, _ := second["id"].(map[string]any); id["_serialized"] != mariaID {
		t.Errorf("participante com LID mapeado deveria sair pelo telefone: %v", second)
	}
	first, _ := participants[0].(map[string]any)
	if first["isAdmin"] != true || first["isSuperAdmin"] != true {
		t.Errorf("dono do grupo = %v", first)
	}

	// Segunda consulta usa o cache de 5 minutos; depois disso consulta de novo.
	if _, err := f.svc.ChatByID(ctx, "s1", groupID); err != nil {
		t.Fatal(err)
	}
	if f.sess.GroupCalls != 1 {
		t.Errorf("consultas de metadados = %d; esperado 1 (cache)", f.sess.GroupCalls)
	}
	f.now = baseTime.Add(6 * time.Minute)
	if _, err := f.svc.ChatByID(ctx, "s1", groupID); err != nil {
		t.Fatal(err)
	}
	if f.sess.GroupCalls != 2 {
		t.Errorf("cache vencido deveria consultar de novo: %d", f.sess.GroupCalls)
	}
}

func TestGroupEventsPublishNotificationsAndKeepName(t *testing.T) {
	f := newFixture(t, nil)
	admin := types.NewJID("5511666660000", types.DefaultUserServer)
	f.svc.HandleEvent(f.sess, &waEvents.JoinedGroup{Sender: &admin, GroupInfo: types.GroupInfo{JID: group, GroupName: types.GroupName{Name: "Equipe"}}})
	f.svc.HandleEvent(f.sess, &waEvents.GroupInfo{JID: group, Sender: &admin, Name: &types.GroupName{Name: "Equipe 2"},
		Join: []types.JID{maria}, Leave: []types.JID{mariaLID}, Promote: []types.JID{maria}})

	joins := f.sess.Events(events.GroupJoin)
	if len(joins) != 2 {
		t.Fatalf("group_join publicado %d vezes; esperado 2", len(joins))
	}
	own, _ := joins[0].JSON(t)["notification"].(map[string]any)
	if own["chatId"] != groupID || own["author"] != "5511666660000@c.us" || own["type"] != "add" {
		t.Errorf("notificação de entrada = %v", own)
	}
	if recipients, _ := own["recipientIds"].([]any); len(recipients) != 1 || recipients[0] != "5511888880000@c.us" {
		t.Errorf("quem entrou foi a própria conta: %v", own["recipientIds"])
	}
	if len(f.sess.Events(events.GroupLeave)) != 1 || len(f.sess.Events(events.GroupAdminChanged)) != 1 {
		t.Errorf("group_leave e group_admin_changed eram esperados: %v", f.sess.Events(""))
	}
	chats := f.chats(t, chatstore.ChatListOptions{})
	if len(chats) != 1 || chats[0]["name"] != "Equipe 2" {
		t.Errorf("o nome do grupo deveria acompanhar a mudança: %v", chats)
	}
}

func TestContactsMergeLIDAndPhone(t *testing.T) {
	f := newFixture(t, nil)
	f.sess.MapLID(mariaLID, maria)
	f.sess.ContactsMap[maria] = types.ContactInfo{Found: true, FullName: "Maria Souza", FirstName: "Maria"}
	f.sess.ContactsMap[mariaLID] = types.ContactInfo{Found: true, PushName: "Mari", BusinessName: "Loja da Maria"}
	onlyLID := types.NewJID("999000111222333", types.HiddenUserServer)
	f.sess.ContactsMap[onlyLID] = types.ContactInfo{Found: true, PushName: "Sem telefone"}
	f.sess.ContactsMap[f.sess.MeJID] = types.ContactInfo{Found: true, PushName: "Eu"}

	list, err := f.svc.Contacts(ctx, "s1")
	if err != nil {
		t.Fatalf("Contacts: %v", err)
	}
	contacts := asMaps(t, list)
	if len(contacts) != 3 {
		t.Fatalf("o mesmo contato como LID e telefone deveria sair uma vez: %v", contacts)
	}
	byID := map[string]map[string]any{}
	for _, c := range contacts {
		byID[serializedID(c)] = c
	}
	m := byID[mariaID]
	if m["name"] != "Maria Souza" || m["pushname"] != "Mari" || m["verifiedName"] != "Loja da Maria" || m["shortName"] != "Maria" ||
		m["number"] != "5511999990000" || m["isMyContact"] != true || m["isBusiness"] != true || m["lid"] != "123456789012345@lid" || m["isUser"] != true {
		t.Errorf("contato mesclado = %v", m)
	}
	lidOnly := byID["999000111222333@lid"]
	if lidOnly["number"] != nil || lidOnly["isMyContact"] != false || lidOnly["lid"] != "999000111222333@lid" {
		t.Errorf("contato só com LID = %v", lidOnly)
	}
	if byID["5511888880000@c.us"]["isMe"] != true {
		t.Errorf("a própria conta deveria sair com isMe: %v", byID["5511888880000@c.us"])
	}

	// Pedir pelo LID devolve o contato do telefone.
	one, err := f.svc.ContactByID(ctx, "s1", "123456789012345@lid")
	if err != nil {
		t.Fatalf("ContactByID: %v", err)
	}
	if got := asMap(t, one); serializedID(got) != mariaID || got["name"] != "Maria Souza" {
		t.Errorf("ContactByID pelo LID = %v", got)
	}
	// Contato desconhecido volta só com o id.
	unknown, err := f.svc.ContactByID(ctx, "s1", "5511000000000")
	if err != nil {
		t.Fatalf("ContactByID desconhecido: %v", err)
	}
	if got := asMap(t, unknown); serializedID(got) != "5511000000000@c.us" || got["isMyContact"] != false {
		t.Errorf("contato desconhecido = %v", got)
	}
	if _, err := f.svc.ContactByID(ctx, "s1", "nada"); !errors.Is(err, chatstore.ErrChatNotFound) {
		t.Errorf("id inválido: %v", err)
	}

	pairs, err := f.svc.LidAndPhone(ctx, "s1", []string{"123456789012345@lid", mariaID, "5511000000000@c.us", "lixo"})
	if err != nil {
		t.Fatalf("LidAndPhone: %v", err)
	}
	got := asMaps(t, pairs)
	if got[0]["pn"] != mariaID || got[1]["lid"] != "123456789012345@lid" || got[2]["lid"] != nil || got[2]["pn"] != "5511000000000@c.us" || got[3]["pn"] != nil {
		t.Errorf("LidAndPhone = %v", got)
	}
}

func TestPairingAndLogoutPurgeTheSession(t *testing.T) {
	for name, evt := range map[string]any{"novo pareamento": &waEvents.PairSuccess{}, "logout": &waEvents.LoggedOut{}} {
		f := newFixture(t, nil)
		f.sess.IsConnected = false
		other := f.sessions.Add(chatstoretest.NewSession("s2"))
		other.IsConnected = false
		f.svc.HandleEvent(f.sess, liveMessage(maria, maria, "A1", false, baseTime, text("oi")))
		f.svc.HandleEvent(other, liveMessage(maria, maria, "A1", false, baseTime, text("oi")))

		f.svc.HandleEvent(f.sess, evt)

		if chats := f.chats(t, chatstore.ChatListOptions{}); len(chats) != 0 {
			t.Errorf("%s: as conversas da sessão deveriam ter sido apagadas: %v", name, chats)
		}
		if msgs := f.fetch(t, mariaID, chatstore.FetchOptions{}); len(msgs) != 0 {
			t.Errorf("%s: as mensagens da sessão deveriam ter sido apagadas: %v", name, msgs)
		}
		kept, err := f.svc.Chats(ctx, "s2", chatstore.ChatListOptions{})
		if err != nil || len(kept) != 1 {
			t.Errorf("%s: a outra sessão não pode ser afetada: %v, %v", name, kept, err)
		}
	}
}

func TestStoreMessageKeepsMessagesSentByTheAPI(t *testing.T) {
	f := newFixture(t, nil)
	f.sess.IsConnected = false
	sent := liveMessage(maria, f.sess.MeJID, "SENT1", true, baseTime, text("enviada pela API"))
	if err := f.svc.StoreMessage(ctx, "s1", sent); err != nil {
		t.Fatalf("StoreMessage: %v", err)
	}
	if got := bodies(f.fetch(t, mariaID, chatstore.FetchOptions{})); !equalStrings(got, []string{"enviada pela API"}) {
		t.Fatalf("a mensagem enviada deveria aparecer no fetchMessages: %v", got)
	}
	if got := f.sess.Events(events.UnreadCount); len(got) != 0 {
		t.Errorf("mensagem enviada não é não lida: %v", got)
	}
	stored, err := f.svc.Message(ctx, "s1", mariaID, "true_5511999990000@c.us_SENT1")
	if err != nil || stored == nil || stored.Event().Message.GetConversation() != "enviada pela API" {
		t.Fatalf("Message deveria devolver o proto guardado: %v, %v", stored, err)
	}
	// Sem a conversa, acha pelo id.
	if anywhere, err := f.svc.Message(ctx, "s1", "", "SENT1"); err != nil || anywhere == nil {
		t.Errorf("Message sem chatId: %v, %v", anywhere, err)
	}
	if missing, err := f.svc.Message(ctx, "s1", mariaID, "NAO-EXISTE"); err != nil || missing != nil {
		t.Errorf("mensagem inexistente deveria voltar nil: %v, %v", missing, err)
	}
	ts, key := f.svc.LastMessageKey(ctx, "s1", mariaID)
	if key.GetID() != "SENT1" || !key.GetFromMe() || key.GetRemoteJID() != maria.String() || ts.Unix() != baseTime.Unix() {
		t.Errorf("LastMessageKey = %v, %v", ts, key)
	}
}

func TestPendingReadsGroupsBySenderInGroups(t *testing.T) {
	f := newFixture(t, nil)
	joao := types.NewJID("5511777770000", types.DefaultUserServer)
	f.svc.HandleEvent(f.sess, liveMessage(group, maria, "G1", false, baseTime, text("a")))
	f.svc.HandleEvent(f.sess, liveMessage(group, joao, "G2", false, baseTime.Add(time.Second), text("b")))
	f.svc.HandleEvent(f.sess, liveMessage(group, maria, "G3", false, baseTime.Add(2*time.Second), text("c")))
	f.svc.HandleEvent(f.sess, liveMessage(group, f.sess.MeJID, "G4", true, baseTime.Add(3*time.Second), text("minha")))

	batches, err := f.svc.PendingReads(ctx, "s1", groupID)
	if err != nil {
		t.Fatalf("PendingReads: %v", err)
	}
	if len(batches) != 2 {
		t.Fatalf("um lote por remetente era esperado: %v", batches)
	}
	total := 0
	for _, b := range batches {
		if b.Chat != group || b.Sender.IsEmpty() {
			t.Errorf("lote de grupo precisa de conversa e remetente: %+v", b)
		}
		total += len(b.IDs)
	}
	if total != 3 {
		t.Errorf("mensagens a marcar = %d; esperado 3 (a nossa não entra)", total)
	}
	if err := f.svc.MarkChatRead(ctx, "s1", groupID); err != nil {
		t.Fatal(err)
	}
	if again, _ := f.svc.PendingReads(ctx, "s1", groupID); len(again) != 0 {
		t.Errorf("depois de marcar não sobra nada: %v", again)
	}
	if chat := f.chats(t, chatstore.ChatListOptions{})[0]; chat["unreadCount"] != float64(0) {
		t.Errorf("contador depois de marcar como lida = %v", chat["unreadCount"])
	}
}

// Com o motor de mensagens ligado, o `message` do histórico sai só por ele (com o webhook media); o
// chatstore continua gravando e publicando o history_ready.
func TestHistoryMessagesCanBeLeftToTheMessageEngine(t *testing.T) {
	f := newFixture(t, nil)
	f.sess.IsConnected = false
	f.svc.DisableHistoryMessages()
	f.svc.HandleEvent(f.sess, &waEvents.PairSuccess{})
	f.svc.HandleEvent(f.sess, historySync(waHistorySync.HistorySync_INITIAL_BOOTSTRAP, &waHistorySync.Conversation{
		ID: proto.String(maria.String()),
		Messages: []*waHistorySync.HistorySyncMsg{
			webMessage("NEW-IN", false, baseTime.Add(-time.Minute), "recente recebida", waWeb.WebMessageInfo_DELIVERY_ACK),
		},
	}))
	if got := append(f.sess.Events(events.Message), f.sess.Events(events.MessageCreate)...); len(got) != 0 {
		t.Errorf("o chatstore não deveria publicar mensagem do histórico: %v", got)
	}
	if got := f.sess.Events(events.HistoryReady); len(got) != 1 {
		t.Errorf("history_ready = %d; quero 1", len(got))
	}
	if got := bodies(f.fetch(t, mariaID, chatstore.FetchOptions{})); !equalStrings(got, []string{"recente recebida"}) {
		t.Errorf("a mensagem segue guardada para o fetchMessages: %v", got)
	}
}

// Edição e exclusão feitas pela API chegam como protocolo pelo StoreMessage.
func TestStoreMessageAppliesEditAndRevokeFromTheAPI(t *testing.T) {
	f := newFixture(t, nil)
	f.sess.IsConnected = false
	me := f.sess.MeJID
	for _, evt := range []*waEvents.Message{
		liveMessage(maria, me, "S1", true, baseTime, text("primeira")),
		liveMessage(maria, me, "S2", true, baseTime.Add(time.Second), text("segunda")),
		liveMessage(maria, me, "E1", true, baseTime.Add(2*time.Second), &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), Key: &waCommon.MessageKey{ID: proto.String("S2")}, EditedMessage: text("segunda (editada)"),
		}}),
		liveMessage(maria, me, "S1", true, baseTime.Add(3*time.Second), &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_REVOKE.Enum(), Key: &waCommon.MessageKey{ID: proto.String("S1")},
		}}),
	} {
		if err := f.svc.StoreMessage(ctx, "s1", evt); err != nil {
			t.Fatalf("StoreMessage(%s): %v", evt.Info.ID, err)
		}
	}
	if got := bodies(f.fetch(t, mariaID, chatstore.FetchOptions{})); !equalStrings(got, []string{"segunda (editada)"}) {
		t.Errorf("depois de editar e apagar pela API = %v", got)
	}
}

type fakeEngine struct {
	serializer events.MessageSerializer
	hooks      []func(string, *waEvents.Message)
	readyOff   bool
}

func (e *fakeEngine) StoredSerializer() events.MessageSerializer { return e.serializer }
func (e *fakeEngine) DisableHistoryReady()                       { e.readyOff = true }
func (e *fakeEngine) OnOwnMessage(hook func(string, *waEvents.Message)) {
	e.hooks = append(e.hooks, hook)
}

// Link deixa um publicador por webhook e liga o envio pela API ao store.
func TestLinkWiresTheMessageEngine(t *testing.T) {
	f := newFixture(t, nil)
	f.sess.IsConnected = false
	engine := &fakeEngine{serializer: events.BasicSerializer{}}
	chatstore.Link(f.svc, engine)
	if !engine.readyOff || len(engine.hooks) != 1 {
		t.Fatalf("Link: readyOff=%v hooks=%d", engine.readyOff, len(engine.hooks))
	}
	engine.hooks[0]("s1", liveMessage(maria, f.sess.MeJID, "API1", true, baseTime, text("pela API")))
	if got := bodies(f.fetch(t, mariaID, chatstore.FetchOptions{})); !equalStrings(got, []string{"pela API"}) {
		t.Errorf("o envio pela API deveria aparecer no fetchMessages: %v", got)
	}
	// Sessão que já saiu da memória: o hook não derruba nada.
	engine.hooks[0]("outra", liveMessage(maria, f.sess.MeJID, "API2", true, baseTime, text("x")))
	// O history_ready segue com o chatstore; a mensagem do histórico, não.
	f.svc.HandleEvent(f.sess, &waEvents.PairSuccess{})
	f.svc.HandleEvent(f.sess, historySync(waHistorySync.HistorySync_INITIAL_BOOTSTRAP, &waHistorySync.Conversation{
		ID:       proto.String(maria.String()),
		Messages: []*waHistorySync.HistorySyncMsg{webMessage("H1", false, baseTime.Add(-time.Minute), "recente", waWeb.WebMessageInfo_DELIVERY_ACK)},
	}))
	if got := f.sess.Events(events.Message); len(got) != 0 {
		t.Errorf("message do histórico publicado pelo chatstore: %v", got)
	}
	if got := f.sess.Events(events.HistoryReady); len(got) != 1 {
		t.Errorf("history_ready = %d; quero 1", len(got))
	}
}
