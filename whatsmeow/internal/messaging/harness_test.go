package messaging

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	waEvents "go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	_ "modernc.org/sqlite"

	"floume/wwebjs-whatsmeow/internal/events"
	"floume/wwebjs-whatsmeow/internal/msgstore"
)

var (
	meDevice = types.NewADJID("5511888880000", 0, 5)
	me       = types.NewJID("5511888880000", types.DefaultUserServer)
	meLID    = types.NewJID("99000000000001", types.HiddenUserServer)
	maria    = types.NewJID("5511999990000", types.DefaultUserServer)
	mariaLID = types.NewJID("123456789012345", types.HiddenUserServer)
	joao     = types.NewJID("5511777770000", types.DefaultUserServer)
	group    = types.NewJID("120363000000000001", types.GroupServer)
	now      = time.Unix(1765450000, 0)
)

const (
	sessionID = "loja"
	mariaChat = "5511999990000@c.us"
	groupChat = "120363000000000001@g.us"
)

type sentMessage struct {
	to      types.JID
	message *waE2E.Message
}

type readCall struct {
	ids    []types.MessageID
	chat   types.JID
	sender types.JID
}

type presenceCall struct {
	chat  types.JID
	state types.ChatPresence
	media types.ChatPresenceMedia
}

// fakeClient responde como o *whatsmeow.Client, sem WhatsApp.
type fakeClient struct {
	mu          sync.Mutex
	sent        []sentMessage
	sendErr     error
	nextID      int
	uploads     []whatsmeow.MediaType
	uploadSizes []int
	uploadErr   error
	download    []byte
	downloadErr error
	downloads   int
	reads       []readCall
	readErr     error
	presences   []presenceCall
	presenceErr error
	patches     []appstate.PatchInfo
}

func (f *fakeClient) SendMessage(_ context.Context, to types.JID, message *waE2E.Message, _ ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sendErr != nil {
		return whatsmeow.SendResponse{}, f.sendErr
	}
	f.nextID++
	f.sent = append(f.sent, sentMessage{to: to, message: message})
	return whatsmeow.SendResponse{ID: types.MessageID(fmt.Sprintf("3EB0SENT%d", f.nextID)), Timestamp: now}, nil
}

func (f *fakeClient) Upload(_ context.Context, data []byte, kind whatsmeow.MediaType) (whatsmeow.UploadResponse, error) {
	if f.uploadErr != nil {
		return whatsmeow.UploadResponse{}, f.uploadErr
	}
	f.uploads = append(f.uploads, kind)
	f.uploadSizes = append(f.uploadSizes, len(data))
	return whatsmeow.UploadResponse{URL: "https://mmg.test/x", DirectPath: "/v/x", MediaKey: []byte{1}, FileEncSHA256: []byte{2}, FileSHA256: []byte{3}, FileLength: uint64(len(data))}, nil
}

func (f *fakeClient) Download(context.Context, whatsmeow.DownloadableMessage) ([]byte, error) {
	f.downloads++
	return f.download, f.downloadErr
}

func (f *fakeClient) MarkRead(_ context.Context, ids []types.MessageID, _ time.Time, chat, sender types.JID, _ ...types.ReceiptType) error {
	if f.readErr != nil {
		return f.readErr
	}
	f.reads = append(f.reads, readCall{ids: ids, chat: chat, sender: sender})
	return nil
}

func (f *fakeClient) SendChatPresence(_ context.Context, chat types.JID, state types.ChatPresence, media types.ChatPresenceMedia) error {
	if f.presenceErr != nil {
		return f.presenceErr
	}
	f.presences = append(f.presences, presenceCall{chat: chat, state: state, media: media})
	return nil
}

func (f *fakeClient) SendAppState(_ context.Context, patch appstate.PatchInfo) error {
	f.patches = append(f.patches, patch)
	return nil
}

func messageKey(chat, sender types.JID, id types.MessageID) *waCommon.MessageKey {
	key := &waCommon.MessageKey{RemoteJID: proto.String(chat.String()), ID: proto.String(string(id)), FromMe: proto.Bool(sender.IsEmpty() || sender.User == me.User)}
	if !key.GetFromMe() && chat.Server == types.GroupServer {
		key.Participant = proto.String(sender.String())
	}
	return key
}

func (f *fakeClient) BuildReaction(chat, sender types.JID, id types.MessageID, reaction string) *waE2E.Message {
	return &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Key: messageKey(chat, sender, id), Text: proto.String(reaction), SenderTimestampMS: proto.Int64(now.UnixMilli())}}
}

func (f *fakeClient) BuildRevoke(chat, sender types.JID, id types.MessageID) *waE2E.Message {
	return &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_REVOKE.Enum(), Key: messageKey(chat, sender, id)}}
}

func (f *fakeClient) BuildEdit(chat types.JID, id types.MessageID, content *waE2E.Message) *waE2E.Message {
	return &waE2E.Message{EditedMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), Key: messageKey(chat, types.EmptyJID, id), EditedMessage: content}}}}
}

func (f *fakeClient) BuildPollCreation(name string, options []string, selectable int) *waE2E.Message {
	poll := &waE2E.PollCreationMessage{Name: proto.String(name), SelectableOptionsCount: proto.Uint32(uint32(selectable))}
	for _, option := range options {
		poll.Options = append(poll.Options, &waE2E.PollCreationMessage_Option{OptionName: proto.String(option)})
	}
	return &waE2E.Message{PollCreationMessageV3: poll}
}

// ParseWebMessage monta o evento como o whatsmeow faz com uma mensagem do histórico.
func (f *fakeClient) ParseWebMessage(chat types.JID, web *waWeb.WebMessageInfo) (*waEvents.Message, error) {
	if web.GetKey().GetID() == "INVALIDA" {
		return nil, errors.New("mensagem inválida")
	}
	info := types.MessageInfo{ID: types.MessageID(web.GetKey().GetID()), PushName: web.GetPushName(), Timestamp: time.Unix(int64(web.GetMessageTimestamp()), 0)}
	info.Chat, info.IsFromMe, info.IsGroup = chat, web.GetKey().GetFromMe(), chat.Server == types.GroupServer
	switch {
	case info.IsFromMe:
		info.Sender = me
	case web.GetParticipant() != "":
		info.Sender, _ = types.ParseJID(web.GetParticipant())
	default:
		info.Sender = chat
	}
	return &waEvents.Message{Info: info, Message: web.GetMessage(), RawMessage: web.GetMessage(), SourceWebMsg: web}, nil
}

type published struct {
	dataType string
	data     any
}

type fakeSessions struct {
	sess *Session
}

func (f fakeSessions) Session(id string) (*Session, bool) {
	if f.sess == nil || id != f.sess.ID {
		return nil, false
	}
	return f.sess, true
}

func (f fakeSessions) SessionByAccount(account types.JID) (*Session, bool) {
	if f.sess == nil || account.User != f.sess.Me.User {
		return nil, false
	}
	return f.sess, true
}

type lidMap map[string]types.JID

func (m lidMap) PNForLID(lid types.JID) (types.JID, bool) {
	pn, ok := m[lid.User]
	return pn, ok
}

// harness junta o motor, o armazenamento em SQLite temporário e os fakes.
type harness struct {
	t      *testing.T
	svc    *Service
	store  *msgstore.Store
	client *fakeClient
	sess   *Session

	mu     sync.Mutex
	events []published
}

func newHarness(t *testing.T, cfg Config) *harness {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "t.db")+"?_pragma=busy_timeout(5000)&_pragma=synchronous(OFF)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store, err := msgstore.Open(context.Background(), db, 500)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxAttachmentSize == 0 {
		cfg.MaxAttachmentSize = 1000
	}
	if cfg.HistoryWebhookMaxAgeSeconds == 0 {
		cfg.HistoryWebhookMaxAgeSeconds = 900
	}
	cfg.Now = func() time.Time { return now }
	h := &harness{t: t, store: store, client: &fakeClient{download: []byte("bytes-da-midia")}}
	h.sess = &Session{
		ID: sessionID, Me: meDevice, MeLID: meLID, Client: h.client, Resolver: lidMap{},
		ContactName: func(j types.JID) string {
			if j.User == joao.User {
				return "João Silva"
			}
			return ""
		},
		Publish: func(dataType string, data any) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.events = append(h.events, published{dataType, data})
		},
	}
	h.svc = New(cfg, store, fakeSessions{sess: h.sess}, zerolog.Nop())
	h.svc.async = func(f func()) { f() }
	return h
}

// receive entrega um evento como o núcleo faz: serializa, publica `message` ou `message_create` e chama o hook.
func (h *harness) receive(evt *waEvents.Message) (publishedByCore bool) {
	h.t.Helper()
	msg, ok := h.svc.Message(meDevice, evt)
	if ok {
		dataType := events.Message
		if evt.Info.IsFromMe {
			dataType = events.MessageCreate
		}
		h.sess.Publish(dataType, events.MessageData{Message: msg})
	}
	h.svc.HandleEvent(h.sess, evt)
	return ok
}

func (h *harness) reset() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = nil
}

func (h *harness) types() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]string, 0, len(h.events))
	for _, evt := range h.events {
		out = append(out, evt.dataType)
	}
	return out
}

// payload devolve o `data` do n-ésimo evento do tipo, como JSON decodificado (o que o CRM recebe).
func (h *harness) payload(dataType string, n int) map[string]any {
	h.t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, evt := range h.events {
		if evt.dataType != dataType {
			continue
		}
		if n > 0 {
			n--
			continue
		}
		raw, err := json.Marshal(evt.data)
		if err != nil {
			h.t.Fatal(err)
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			h.t.Fatal(err)
		}
		return out
	}
	h.t.Fatalf("evento %s não publicado; publicados: %v", dataType, h.typesLocked())
	return nil
}

func (h *harness) typesLocked() []string {
	out := make([]string, 0, len(h.events))
	for _, evt := range h.events {
		out = append(out, evt.dataType)
	}
	return out
}

func (h *harness) stored(id string) *msgstore.Record {
	h.t.Helper()
	rec, err := h.store.Find(context.Background(), sessionID, id)
	if err != nil {
		h.t.Fatal(err)
	}
	return rec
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

// dig lê um caminho dentro do JSON decodificado ("message", "_data", "id", "id").
func dig(value any, path ...string) any {
	for _, key := range path {
		object, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		value = object[key]
	}
	return value
}

func text(body string) *waE2E.Message {
	return &waE2E.Message{Conversation: proto.String(body)}
}

func image(size uint64) *waE2E.Message {
	return &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Mimetype: proto.String("image/jpeg"), FileLength: proto.Uint64(size), Caption: proto.String("foto"),
		DirectPath: proto.String("/v/img"), MediaKey: []byte{9}}}
}

// incoming monta um evento ao vivo recebido de `sender` na conversa `chat`.
func incoming(id string, chat, sender types.JID, message *waE2E.Message) *waEvents.Message {
	info := types.MessageInfo{ID: types.MessageID(id), PushName: "Maria", Timestamp: now.Add(-time.Minute)}
	info.Chat, info.Sender, info.IsGroup = chat, sender, chat.Server == types.GroupServer
	info.IsFromMe = sender.User == me.User
	return &waEvents.Message{Info: info, Message: message, RawMessage: message}
}
