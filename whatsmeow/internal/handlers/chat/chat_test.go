package chat

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	waEvents "go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"floume/wwebjs-whatsmeow/internal/chatstore"
	"floume/wwebjs-whatsmeow/internal/chatstore/chatstoretest"
	"floume/wwebjs-whatsmeow/internal/handlers/common"
)

var (
	baseTime = time.Unix(1765450000, 0)
	maria    = types.NewJID("5511999990000", types.DefaultUserServer)
	mariaLID = types.NewJID("123456789012345", types.HiddenUserServer)
	group    = types.NewJID("120363000000000001", types.GroupServer)
)

const (
	mariaID = "5511999990000@c.us"
	groupID = "120363000000000001@g.us"
)

type readCall struct {
	ids    []types.MessageID
	chat   types.JID
	sender types.JID
}

// fakeWA grava o que seria enviado ao WhatsApp.
type fakeWA struct {
	patches []appstate.PatchInfo
	reads   []readCall
	err     error
}

func (f *fakeWA) SendAppState(_ context.Context, patch appstate.PatchInfo) error {
	if f.err != nil {
		return f.err
	}
	f.patches = append(f.patches, patch)
	return nil
}

func (f *fakeWA) MarkRead(_ context.Context, ids []types.MessageID, _ time.Time, chat, sender types.JID, _ ...types.ReceiptType) error {
	if f.err != nil {
		return f.err
	}
	f.reads = append(f.reads, readCall{ids: ids, chat: chat, sender: sender})
	return nil
}

type fakeBackend struct{ wa *fakeWA }

func (b fakeBackend) WA(string) (WA, bool) { return b.wa, b.wa != nil }

type fixture struct {
	t       *testing.T
	store   *chatstore.Service
	sess    *chatstoretest.Session
	wa      *fakeWA
	handler http.Handler
	now     time.Time
}

func newFixture(t *testing.T) *fixture { return newFixtureEnv(t, nil) }

func newFixtureEnv(t *testing.T, env map[string]string) *fixture {
	t.Helper()
	store, sessions := chatstoretest.New(t, chatstoretest.Env(env))
	f := &fixture{t: t, store: store, wa: &fakeWA{}, now: baseTime}
	store.WithClock(func() time.Time { return f.now })
	f.sess = sessions.Add(chatstoretest.NewSession("s1"))
	f.handler = chatstoretest.Serve(RoutesFor(fakeBackend{f.wa}, store, common.Options{Log: zerolog.Nop(), BodyLimit: 1 << 20, QueryTimeout: 5 * time.Second}))
	return f
}

func (f *fixture) post(path, body string) (int, map[string]any) {
	f.t.Helper()
	return chatstoretest.Post(f.t, f.handler, path+"/s1", body)
}

func (f *fixture) receive(chat, sender types.JID, id string, fromMe bool, offset time.Duration, body string) {
	content := &waE2E.Message{Conversation: proto.String(body)}
	f.store.HandleEvent(f.sess, &waEvents.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsFromMe: fromMe, IsGroup: chat.Server == types.GroupServer},
			ID:            types.MessageID(id), Timestamp: baseTime.Add(offset),
		},
		Message: content, RawMessage: content,
	})
}

// chat devolve a conversa como o CRM a veria em /client/getChatById.
func (f *fixture) chat(id string) map[string]any {
	f.t.Helper()
	status, body := f.post("/client/getChatById", `{"chatId":"`+id+`"}`)
	if status != http.StatusOK {
		f.t.Fatalf("getChatById(%s) = %d %v", id, status, body)
	}
	chat, _ := body["chat"].(map[string]any)
	return chat
}

func wantError(t *testing.T, status int, body map[string]any, wantStatus int, wantError string) {
	t.Helper()
	if status != wantStatus || body["success"] != false || body["error"] != wantError {
		t.Errorf("resposta = %d %v; esperado %d com error=%q", status, body, wantStatus, wantError)
	}
}

func TestGetChatsListsStoredChats(t *testing.T) {
	f := newFixture(t)
	f.receive(maria, maria, "A1", false, 0, "oi")
	f.receive(group, maria, "G1", false, time.Minute, "no grupo")
	f.receive(types.NewJID("5511777770000", types.DefaultUserServer), f.sess.MeJID, "B1", true, 2*time.Minute, "enviada")

	status, body := chatstoretest.Do(t, f.handler, http.MethodGet, "/client/getChats/s1", "")
	chats, _ := body["chats"].([]any)
	if status != http.StatusOK || body["success"] != true || len(chats) != 3 {
		t.Fatalf("GET getChats = %d %v", status, body)
	}
	first, _ := chats[0].(map[string]any)
	if id, _ := first["id"].(map[string]any); id["_serialized"] != "5511777770000@c.us" {
		t.Errorf("a conversa mais recente vem primeiro: %v", first["id"])
	}
	if last, _ := first["lastMessage"].(map[string]any); last["body"] != "enviada" {
		t.Errorf("lastMessage = %v", first["lastMessage"])
	}

	status, body = f.post("/client/getChats", `{"searchOptions":{"unread":true,"limit":"1"}}`)
	chats, _ = body["chats"].([]any)
	if status != http.StatusOK || len(chats) != 1 {
		t.Fatalf("POST getChats com filtros = %d %v", status, body)
	}
	if only, _ := chats[0].(map[string]any); only["unreadCount"] != float64(1) {
		t.Errorf("unread=true deveria trazer conversa não lida: %v", only)
	}
	// Sem conversa nenhuma a lista sai vazia, nunca null.
	empty := newFixture(t)
	_, body = chatstoretest.Do(t, empty.handler, http.MethodGet, "/client/getChats/s1", "")
	if list, ok := body["chats"].([]any); !ok || len(list) != 0 {
		t.Errorf("lista vazia deveria ser []: %v", body["chats"])
	}
}

func TestChatLookupErrorsFollowTheNodeContract(t *testing.T) {
	f := newFixture(t)
	// /client/getChatById: o Node lançava "Chat not found" (500).
	status, body := f.post("/client/getChatById", `{"chatId":"isto não é um chat"}`)
	wantError(t, status, body, http.StatusInternalServerError, "Chat not found")
	// /chat/*: 404 "Chat not Found".
	for _, path := range []string{"/chat/getClassInfo", "/chat/fetchMessages", "/chat/getContact", "/chat/sendSeen", "/chat/delete", "/chat/clearMessages"} {
		status, body = f.post(path, `{"chatId":""}`)
		wantError(t, status, body, http.StatusNotFound, "Chat not Found")
	}
	// Operações em /client/*: o Node lançava "Chat not Found" (500).
	status, body = f.post("/client/archiveChat", `{"chatId":"x@exemplo.com"}`)
	wantError(t, status, body, http.StatusInternalServerError, "Chat not Found")
	// Canal não é conversa: 501 do contrato.
	for _, path := range []string{"/client/getChatById", "/chat/getClassInfo", "/client/pinChat", "/chat/fetchMessages"} {
		status, body = f.post(path, `{"chatId":"120363111@newsletter"}`)
		wantError(t, status, body, http.StatusNotImplemented, "not_supported_by_baileys")
	}
	// Corpo que não é JSON.
	status, body = f.post("/client/archiveChat", `{"chatId":`)
	wantError(t, status, body, http.StatusBadRequest, "invalid request body")
	if len(f.wa.patches) != 0 {
		t.Errorf("nenhum patch deveria ter sido enviado: %v", f.wa.patches)
	}
}

func TestArchiveSendsPatchWithLastMessageAndUpdatesStore(t *testing.T) {
	f := newFixture(t)
	f.receive(maria, maria, "A1", false, 0, "oi")
	status, body := f.post("/client/pinChat", `{"chatId":"`+mariaID+`"}`)
	if status != http.StatusOK || body["result"] != true {
		t.Fatalf("pinChat = %d %v", status, body)
	}

	status, body = f.post("/client/archiveChat", `{"chatId":"`+mariaID+`"}`)
	if status != http.StatusOK || body["success"] != true || body["result"] != true {
		t.Fatalf("archiveChat = %d %v", status, body)
	}
	patch := f.wa.patches[1]
	// Arquivar leva junto o unpin (regra do WhatsApp).
	if len(patch.Mutations) != 2 || patch.Mutations[0].Index[0] != appstate.IndexArchive || patch.Mutations[0].Index[1] != maria.String() {
		t.Fatalf("patch de arquivar = %+v", patch)
	}
	action := patch.Mutations[0].Value.GetArchiveChatAction()
	if !action.GetArchived() {
		t.Errorf("archived deveria ser true: %v", action)
	}
	msgs := action.GetMessageRange().GetMessages()
	if len(msgs) != 1 || msgs[0].GetKey().GetID() != "A1" || msgs[0].GetKey().GetFromMe() || action.GetMessageRange().GetLastMessageTimestamp() != baseTime.Unix() {
		t.Errorf("o patch precisa da última mensagem da conversa: %v", action.GetMessageRange())
	}
	if chat := f.chat(mariaID); chat["archived"] != true || chat["pinned"] != false {
		t.Errorf("conversa depois de arquivar = %v", chat)
	}

	status, body = f.post("/client/unarchiveChat", `{"chatId":"`+mariaID+`"}`)
	if status != http.StatusOK || body["result"] != true {
		t.Fatalf("unarchiveChat = %d %v", status, body)
	}
	if got := f.wa.patches[2].Mutations; len(got) != 1 || got[0].Value.GetArchiveChatAction().GetArchived() {
		t.Errorf("patch de desarquivar = %+v", got)
	}
	if chat := f.chat(mariaID); chat["archived"] != false {
		t.Errorf("conversa depois de desarquivar = %v", chat)
	}
}

func TestPinAndUnpinReturnTheNodeResults(t *testing.T) {
	f := newFixture(t)
	status, body := f.post("/client/pinChat", `{"chatId":"`+mariaID+`"}`)
	if status != http.StatusOK || body["result"] != true {
		t.Fatalf("pinChat = %d %v", status, body)
	}
	if m := f.wa.patches[0].Mutations[0]; m.Index[0] != appstate.IndexPin || !m.Value.GetPinAction().GetPinned() {
		t.Errorf("patch de fixar = %+v", m)
	}
	if chat := f.chat(mariaID); chat["pinned"] != true {
		t.Errorf("conversa fixada = %v", chat)
	}
	status, body = f.post("/client/unpinChat", `{"chatId":"`+mariaID+`"}`)
	if status != http.StatusOK || body["result"] != false {
		t.Fatalf("unpinChat devolve result:false, como no Node: %d %v", status, body)
	}
	if chat := f.chat(mariaID); chat["pinned"] != false {
		t.Errorf("conversa desafixada = %v", chat)
	}
}

func TestMuteWithAndWithoutDateAndUnmute(t *testing.T) {
	f := newFixture(t)
	until := baseTime.Add(8 * time.Hour).Unix()
	status, body := f.post("/client/muteChat", `{"chatId":"`+mariaID+`","unmuteDate":`+itoa(until)+`}`)
	if status != http.StatusOK || body["success"] != true {
		t.Fatalf("muteChat = %d %v", status, body)
	}
	if _, has := body["result"]; has {
		t.Errorf("muteChat responde só success, como no Node: %v", body)
	}
	action := f.wa.patches[0].Mutations[0].Value.GetMuteAction()
	if !action.GetMuted() || action.GetMuteEndTimestamp() != until*1000 {
		t.Errorf("o fim do silêncio vai em milissegundos: %v", action)
	}
	if chat := f.chat(mariaID); chat["isMuted"] != true || chat["muteExpiration"] != float64(until) {
		t.Errorf("conversa silenciada com prazo = %v", chat)
	}

	// Sem data: para sempre (-1).
	f.post("/client/muteChat", `{"chatId":"`+groupIDForMute+`"}`)
	if got := f.wa.patches[1].Mutations[0].Value.GetMuteAction().GetMuteEndTimestamp(); got != -1 {
		t.Errorf("sem unmuteDate o silêncio é para sempre (-1): %d", got)
	}

	status, body = f.post("/client/unmuteChat", `{"chatId":"`+mariaID+`"}`)
	result, _ := body["result"].(map[string]any)
	if status != http.StatusOK || result["isMuted"] != false || result["muteExpiration"] != float64(0) {
		t.Fatalf("unmuteChat = %d %v", status, body)
	}
	if got := f.wa.patches[2].Mutations[0].Value.GetMuteAction(); got.GetMuted() || got.MuteEndTimestamp != nil {
		t.Errorf("patch de reativar o som = %v", got)
	}
	if chat := f.chat(mariaID); chat["isMuted"] != false {
		t.Errorf("conversa com som = %v", chat)
	}
}

// Conversa 1:1 qualquer, só para o segundo mute do teste acima.
const groupIDForMute = "5511777770000@c.us"

func itoa(n int64) string {
	var b strings.Builder
	if n == 0 {
		return "0"
	}
	digits := []byte{}
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	b.Write(digits)
	return b.String()
}

func TestMarkUnreadRoutes(t *testing.T) {
	f := newFixture(t)
	f.receive(maria, f.sess.MeJID, "A1", true, 0, "enviada")
	status, body := f.post("/client/markChatUnread", `{"chatId":"`+mariaID+`"}`)
	if status != http.StatusOK || body["success"] != true {
		t.Fatalf("markChatUnread = %d %v", status, body)
	}
	if _, has := body["result"]; has {
		t.Errorf("markChatUnread responde só success: %v", body)
	}
	m := f.wa.patches[0].Mutations[0]
	if m.Index[0] != appstate.IndexMarkChatAsRead || m.Value.GetMarkChatAsReadAction().GetRead() {
		t.Errorf("patch de não lida = %+v", m)
	}
	if chat := f.chat(mariaID); chat["unreadCount"] != float64(1) {
		t.Errorf("conversa marcada como não lida = %v", chat)
	}
	status, body = f.post("/chat/markUnread", `{"chatId":"`+mariaID+`"}`)
	if status != http.StatusOK || body["result"] != true {
		t.Fatalf("/chat/markUnread = %d %v", status, body)
	}
}

func TestDeleteAndClearMessages(t *testing.T) {
	f := newFixture(t)
	f.receive(maria, maria, "A1", false, 0, "oi")

	status, body := f.post("/chat/clearMessages", `{"chatId":"`+mariaID+`"}`)
	if status != http.StatusOK || body["result"] != true {
		t.Fatalf("clearMessages = %d %v", status, body)
	}
	clear := f.wa.patches[0]
	index := clear.Mutations[0].Index
	if clear.Type != appstate.WAPatchRegularHigh || len(index) != 4 || index[0] != appstate.IndexClearChat || index[1] != maria.String() ||
		clear.Mutations[0].Version != 6 || clear.Mutations[0].Value.GetClearChatAction().GetMessageRange().GetMessages()[0].GetKey().GetID() != "A1" {
		t.Errorf("patch de limpar = %+v", clear)
	}
	_, body = f.post("/chat/fetchMessages", `{"chatId":"`+mariaID+`"}`)
	if msgs, _ := body["messages"].([]any); len(msgs) != 0 {
		t.Errorf("limpar apaga as mensagens guardadas: %v", body)
	}
	_, list := chatstoretest.Do(t, f.handler, http.MethodGet, "/client/getChats/s1", "")
	if chats, _ := list["chats"].([]any); len(chats) != 1 {
		t.Errorf("limpar mantém a conversa na lista: %v", list)
	}

	status, body = f.post("/chat/delete", `{"chatId":"`+mariaID+`"}`)
	if status != http.StatusOK || body["result"] != true {
		t.Fatalf("delete = %d %v", status, body)
	}
	if index := f.wa.patches[1].Mutations[0].Index; index[0] != appstate.IndexDeleteChat || index[1] != maria.String() {
		t.Errorf("patch de apagar = %v", index)
	}
	_, list = chatstoretest.Do(t, f.handler, http.MethodGet, "/client/getChats/s1", "")
	if chats, _ := list["chats"].([]any); len(chats) != 0 {
		t.Errorf("apagar tira a conversa da lista: %v", list)
	}
}

func TestSendSeenMarksUnreadMessagesPerSender(t *testing.T) {
	f := newFixture(t)
	joao := types.NewJID("5511777770000", types.DefaultUserServer)
	f.receive(maria, maria, "A1", false, 0, "oi")
	f.receive(maria, maria, "A2", false, time.Second, "tudo bem?")
	f.receive(group, maria, "G1", false, 0, "a")
	f.receive(group, joao, "G2", false, time.Second, "b")

	status, body := f.post("/chat/sendSeen", `{"chatId":"`+mariaID+`"}`)
	if status != http.StatusOK || body["result"] != true {
		t.Fatalf("/chat/sendSeen = %d %v", status, body)
	}
	if len(f.wa.reads) != 1 || len(f.wa.reads[0].ids) != 2 || f.wa.reads[0].chat != maria || !f.wa.reads[0].sender.IsEmpty() {
		t.Fatalf("recibo de leitura 1:1 = %+v", f.wa.reads)
	}
	if chat := f.chat(mariaID); chat["unreadCount"] != float64(0) {
		t.Errorf("contador depois do visto = %v", chat["unreadCount"])
	}
	// Segunda chamada: nada a marcar, mas responde normalmente.
	status, _ = f.post("/client/sendSeen", `{"chatId":"`+mariaID+`"}`)
	if status != http.StatusOK || len(f.wa.reads) != 1 {
		t.Errorf("sem mensagem pendente não há recibo novo: %d, %+v", status, f.wa.reads)
	}

	// Em grupo o recibo é por remetente.
	f.post("/client/sendSeen", `{"chatId":"`+groupID+`"}`)
	if len(f.wa.reads) != 3 {
		t.Fatalf("um recibo por remetente no grupo: %+v", f.wa.reads)
	}
	for _, call := range f.wa.reads[1:] {
		if call.chat != group || call.sender.IsEmpty() {
			t.Errorf("recibo de grupo precisa do remetente: %+v", call)
		}
	}
}

func TestLIDChatUsesPhoneWhenMappingIsKnown(t *testing.T) {
	f := newFixture(t)
	f.sess.MapLID(mariaLID, maria)
	if status, body := f.post("/client/pinChat", `{"chatId":"123456789012345@lid"}`); status != http.StatusOK {
		t.Fatalf("pinChat pelo LID = %d %v", status, body)
	}
	if got := f.wa.patches[0].Mutations[0].Index[1]; got != maria.String() {
		t.Errorf("o patch deveria ir para o telefone: %s", got)
	}
	if chat := f.chat(mariaID); chat["pinned"] != true {
		t.Errorf("a conversa do telefone deveria estar fixada: %v", chat)
	}
}

func TestWhatsAppFailureReturnsShortCodeAndKeepsStore(t *testing.T) {
	f := newFixture(t)
	f.receive(maria, maria, "A1", false, 0, "oi")
	f.wa.err = errors.New("no app state keys found: detalhe interno /root/sessions")

	cases := map[string]string{
		"/client/archiveChat":    "chat_archive_failed",
		"/client/pinChat":        "chat_pin_failed",
		"/client/muteChat":       "chat_mute_failed",
		"/client/unmuteChat":     "chat_unmute_failed",
		"/client/markChatUnread": "chat_mark_unread_failed",
		"/client/sendSeen":       "chat_send_seen_failed",
		"/chat/delete":           "chat_delete_failed",
		"/chat/clearMessages":    "chat_clear_failed",
	}
	for path, code := range cases {
		status, body := f.post(path, `{"chatId":"`+mariaID+`"}`)
		wantError(t, status, body, http.StatusInternalServerError, code)
		if strings.Contains(body["error"].(string), "app state") {
			t.Errorf("%s vazou o erro interno: %v", path, body)
		}
	}
	// Nada mudou no store: a conversa segue na lista, não arquivada, com a mensagem e o contador.
	f.wa.err = nil
	chat := f.chat(mariaID)
	if chat["archived"] != false || chat["pinned"] != false || chat["isMuted"] != false || chat["unreadCount"] != float64(1) {
		t.Errorf("falha no WhatsApp não pode alterar o store: %v", chat)
	}
	if last, _ := chat["lastMessage"].(map[string]any); last["body"] != "oi" {
		t.Errorf("a mensagem deveria continuar guardada: %v", chat)
	}
}

func TestSessionWithoutClientIsNotFound(t *testing.T) {
	store, sessions := chatstoretest.New(t, nil)
	sessions.Add(chatstoretest.NewSession("s1"))
	handler := chatstoretest.Serve(RoutesFor(fakeBackend{}, store, common.Options{Log: zerolog.Nop(), BodyLimit: 1 << 20}))
	status, body := chatstoretest.Post(t, handler, "/client/pinChat/s1", `{"chatId":"`+mariaID+`"}`)
	wantError(t, status, body, http.StatusNotFound, "session_not_found")
	// Sessão que saiu da memória entre o middleware e o handler.
	status, body = chatstoretest.Do(t, handler, http.MethodGet, "/client/getChats/outra", "")
	wantError(t, status, body, http.StatusNotFound, "session_not_found")
}

func TestFetchMessagesAndSearch(t *testing.T) {
	f := newFixture(t)
	f.sess.IsConnected = false
	f.receive(maria, maria, "A1", false, 0, "Bom dia")
	f.receive(maria, f.sess.MeJID, "A2", true, time.Minute, "bom dia, Maria")
	f.receive(group, maria, "G1", false, 2*time.Minute, "outra conversa")

	status, body := f.post("/chat/fetchMessages", `{"chatId":"`+mariaID+`","searchOptions":{"limit":1}}`)
	msgs, _ := body["messages"].([]any)
	if status != http.StatusOK || len(msgs) != 1 {
		t.Fatalf("fetchMessages = %d %v", status, body)
	}
	if last, _ := msgs[0].(map[string]any); last["body"] != "bom dia, Maria" || last["fromMe"] != true {
		t.Errorf("limit 1 devolve a mais nova: %v", last)
	}
	status, body = f.post("/chat/fetchMessages", `{"chatId":"`+mariaID+`","searchOptions":{"fromMe":false}}`)
	if msgs, _ = body["messages"].([]any); status != http.StatusOK || len(msgs) != 1 {
		t.Fatalf("fetchMessages fromMe=false = %d %v", status, body)
	}

	status, body = f.post("/client/searchMessages", `{"query":"BOM DIA"}`)
	if found, _ := body["messages"].([]any); status != http.StatusOK || len(found) != 2 {
		t.Fatalf("searchMessages = %d %v", status, body)
	}
	status, body = f.post("/client/searchMessages", `{"query":"conversa","options":{"chatId":"`+mariaID+`"}}`)
	if found, ok := body["messages"].([]any); status != http.StatusOK || !ok || len(found) != 0 {
		t.Fatalf("a busca por conversa não pode trazer mensagem de outra: %d %v", status, body)
	}
	// % e _ são texto, não curinga.
	status, body = f.post("/client/searchMessages", `{"query":"%"}`)
	if found, _ := body["messages"].([]any); status != http.StatusOK || len(found) != 0 {
		t.Fatalf("o curinga do LIKE precisa ser escapado: %d %v", status, body)
	}
}

func TestSyncHistoryRoute(t *testing.T) {
	f := newFixture(t)
	status, body := f.post("/chat/syncHistory", `{}`)
	wantError(t, status, body, http.StatusBadRequest, "chatId is required")

	status, body = f.post("/client/syncHistory", `{"chatId":"`+mariaID+`","userInitiated":true}`)
	if status != http.StatusOK || body["message"] != "history_sync_waiting_initial" {
		t.Fatalf("store vazio = %d %v", status, body)
	}

	f.receive(maria, maria, "A1", false, 0, "oi")
	f.sess.IsConnected = false
	status, body = f.post("/chat/syncHistory", `{"chatId":"`+mariaID+`","userInitiated":true}`)
	if status != http.StatusUnprocessableEntity || body["error"] != "history_sync_not_connected" || body["message"] != "history_sync_not_connected" {
		t.Fatalf("sessão fora do ar = %d %v", status, body)
	}
}

func TestSyncHistoryWithoutUserInitiatedNeverAsksThePhone(t *testing.T) {
	// Sem espera pela resposta do celular: o teste só conta pedidos.
	f := newFixtureEnv(t, map[string]string{"BAILEYS_HISTORY_ON_DEMAND_TIMEOUT_MS": "0"})
	f.receive(maria, maria, "A1", false, 0, "oi")
	for _, extra := range []string{``, `,"userInitiated":false`, `,"userInitiated":"true"`, `,"userInitiated":null`, `,"latest":true`} {
		for _, path := range []string{"/chat/syncHistory", "/client/syncHistory"} {
			status, body := f.post(path, `{"chatId":"`+mariaID+`"`+extra+`}`)
			if status != http.StatusOK || body["success"] != true || body["pending"] != false || body["reason"] != "history_sync_skipped_not_user" {
				t.Fatalf("%s%s = %d %v", path, extra, status, body)
			}
		}
	}
	if got := len(f.sess.PeerRequests()); got != 0 {
		t.Fatalf("sem userInitiated:true não pode haver pedido ao celular: %d", got)
	}

	status, body := f.post("/chat/syncHistory", `{"chatId":"`+mariaID+`","userInitiated":true}`)
	if status != http.StatusOK || body["reason"] == "history_sync_skipped_not_user" {
		t.Fatalf("com userInitiated:true o pedido deveria seguir: %d %v", status, body)
	}
	if got := len(f.sess.PeerRequests()); got != 1 {
		t.Fatalf("pedidos ao celular = %d; esperado 1", got)
	}
	// Segunda chamada explícita na mesma conversa: cooldown, sem novo envio.
	status, body = f.post("/chat/syncHistory", `{"chatId":"`+mariaID+`","userInitiated":true}`)
	if status != http.StatusOK || body["reason"] != "history_sync_cooldown" || len(f.sess.PeerRequests()) != 1 {
		t.Fatalf("cooldown = %d %v (%d pedidos)", status, body, len(f.sess.PeerRequests()))
	}
}

func TestLabelsAndRunMethodAreNotSupported(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{"/chat/getLabels", "/chat/changeLabels", "/chat/runMethod", "/client/getLabels", "/client/getLabelById", "/client/getChatLabels", "/client/getChatsByLabelId", "/client/addOrRemoveLabels"} {
		status, body := f.post(path, `{"chatId":"`+mariaID+`"}`)
		wantError(t, status, body, http.StatusNotImplemented, "not_supported_by_baileys")
		if body["message"] != "not_supported_by_baileys" {
			t.Errorf("%s: o 501 do contrato leva message: %v", path, body)
		}
	}
}

func TestGetContactOfChat(t *testing.T) {
	f := newFixture(t)
	f.sess.ContactsMap[maria] = types.ContactInfo{Found: true, FullName: "Maria Souza"}
	status, body := f.post("/chat/getContact", `{"chatId":"`+mariaID+`"}`)
	contact, _ := body["contact"].(map[string]any)
	if status != http.StatusOK || contact["name"] != "Maria Souza" || contact["number"] != "5511999990000" {
		t.Fatalf("getContact = %d %v", status, body)
	}
}
