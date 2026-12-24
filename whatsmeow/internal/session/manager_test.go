package session

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/whatsmeow/proto/waAdv"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	waEvents "go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"floume/wwebjs-whatsmeow/internal/config"
	"floume/wwebjs-whatsmeow/internal/events"
	"floume/wwebjs-whatsmeow/internal/store"
)

type published struct {
	sessionID, dataType, body string
}

// recorder faz o papel do webhook: guarda o que seria enviado, já no JSON do envelope.
type recorder struct {
	mu    sync.Mutex
	items []published
}

func (r *recorder) Send(url, sessionID, dataType string, data any) {
	body, _ := json.Marshal(data)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items = append(r.items, published{sessionID, dataType, string(body)})
}

func (r *recorder) types() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.items))
	for _, item := range r.items {
		out = append(out, item.dataType)
	}
	return out
}

func (r *recorder) bodyOf(dataType string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, item := range r.items {
		if item.dataType == dataType {
			return item.body, true
		}
	}
	return "", false
}

func (r *recorder) waitFor(t *testing.T, dataType string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if body, ok := r.bodyOf(dataType); ok {
			return body
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("evento %q não foi publicado; vieram %v", dataType, r.types())
	return ""
}

type fakeHub struct {
	mu         sync.Mutex
	inited     []string
	terminated []string
}

func (h *fakeHub) Init(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.inited = append(h.inited, id)
}

func (h *fakeHub) Terminate(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.terminated = append(h.terminated, id)
}

type harness struct {
	m     *Manager
	rec   *recorder
	hub   *fakeHub
	store *store.Store
}

// newHarness monta um Manager com banco temporário e sem conexão de rede: connect é trocado por no-op,
// e os testes entregam os eventos do whatsmeow direto em handleEvent.
func newHarness(t *testing.T, env map[string]string) *harness {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "whatsmeow.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.FromEnv(func(key string) string { return env[key] })
	rec := &recorder{}
	hub := &fakeHub{}
	pub := events.NewPublisher(rec, nil, cfg.WebhookURLFor, cfg.DisabledCallbacks)
	m := NewManager(Options{Config: cfg, Store: st, Publisher: pub, Hub: hub, Log: zerolog.Nop()})
	m.connect = func(*Session) {}
	t.Cleanup(func() {
		m.Shutdown()
		_ = st.Close()
	})
	return &harness{m: m, rec: rec, hub: hub, store: st}
}

func (h *harness) start(t *testing.T, id string) *Session {
	t.Helper()
	outcome, err := h.m.Start(context.Background(), id)
	if err != nil || outcome != StartStarted {
		t.Fatalf("Start(%s) = %v, %v", id, outcome, err)
	}
	s, ok := h.m.Get(id)
	if !ok {
		t.Fatalf("sessão %s não ficou em memória", id)
	}
	return s
}

// pairDevice grava um device pareado no sqlstore e no session_map, como o whatsmeow faz no pair-success.
func (h *harness) pairDevice(t *testing.T, id string, jid types.JID) {
	t.Helper()
	ctx := context.Background()
	device := h.store.NewDevice()
	device.ID = &jid
	device.Account = &waAdv.ADVSignedDeviceIdentity{
		Details: []byte{1}, AccountSignature: make([]byte, 64), AccountSignatureKey: make([]byte, 32), DeviceSignature: make([]byte, 64),
	}
	if err := device.Save(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.store.SetSessionJID(ctx, id, jid); err != nil {
		t.Fatal(err)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

var (
	meJID      = types.NewADJID("5511888880000", 0, 7)
	contactJID = types.NewJID("5511999990000", types.DefaultUserServer)
)

func TestValidateUnknownSessionMatchesContract(t *testing.T) {
	h := newHarness(t, nil)
	got := mustJSON(t, h.m.Validate("nao-existe"))
	if want := `{"success":false,"state":null,"message":"session_not_found"}`; got != want {
		t.Errorf("status = %s, esperado %s", got, want)
	}
}

func TestStartOutcomesAndStatusStrings(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	s := h.start(t, "s1")

	if got := mustJSON(t, h.m.Validate("s1")); got != `{"success":false,"state":"STARTING","message":"session_not_connected"}` {
		t.Errorf("status de sessão subindo = %s", got)
	}
	if outcome, _ := h.m.Start(ctx, "s1"); outcome != StartInProgress {
		t.Errorf("segundo start = %v, esperado StartInProgress", outcome)
	}

	s.handleEvent(&waEvents.Connected{})
	if got := mustJSON(t, h.m.Validate("s1")); got != `{"success":true,"state":"CONNECTED","message":"session_connected"}` {
		t.Errorf("status conectado = %s", got)
	}
	if outcome, _ := h.m.Start(ctx, "s1"); outcome != StartAlreadyConnected {
		t.Errorf("start de sessão conectada = %v, esperado StartAlreadyConnected", outcome)
	}
	if ids := h.m.IDs(); len(ids) != 1 || ids[0] != "s1" {
		t.Errorf("IDs = %v", ids)
	}
}

func TestQREventPublishesAndExposesCode(t *testing.T) {
	h := newHarness(t, nil)
	s := h.start(t, "s1")

	if qr, exists := h.m.QR("s1"); !exists || qr != "" {
		t.Fatalf("antes do QR: qr=%q exists=%v", qr, exists)
	}
	s.handleEvent(&waEvents.QR{Codes: []string{"2@primeiro,abc", "2@segundo,abc"}})

	if body := h.rec.waitFor(t, events.QR); body != `{"qr":"2@primeiro,abc"}` {
		t.Errorf("webhook qr = %s", body)
	}
	if qr, _ := h.m.QR("s1"); qr != "2@primeiro,abc" {
		t.Errorf("QR da sessão = %q", qr)
	}
	if s.State() != StateUnpaired {
		t.Errorf("estado com QR = %s, esperado UNPAIRED", s.State())
	}
	select {
	case <-s.qrReady:
	default:
		t.Error("qrReady deveria fechar no primeiro QR (o pareamento por código espera por ele)")
	}
	if _, exists := h.m.QR("outra"); exists {
		t.Error("sessão desconhecida não tem QR")
	}
}

func TestConnectedPublishesAuthenticatedThenReady(t *testing.T) {
	h := newHarness(t, nil)
	s := h.start(t, "s1")
	s.handleEvent(&waEvents.QR{Codes: []string{"2@x"}})
	h.rec.waitFor(t, events.QR)

	s.handleEvent(&waEvents.Connected{})

	types := h.rec.types()
	n := len(types)
	if n < 2 || types[n-2] != events.Authenticated || types[n-1] != events.Ready {
		t.Fatalf("esperado ... authenticated, ready no fim; veio %v", types)
	}
	if body, _ := h.rec.bodyOf(events.Ready); body != "null" {
		t.Errorf("ready não leva data; veio %s", body)
	}
	if qr, _ := h.m.QR("s1"); qr != "" {
		t.Errorf("QR deveria sumir ao conectar, veio %q", qr)
	}
}

func TestPairSuccessSavesSessionMap(t *testing.T) {
	h := newHarness(t, nil)
	s := h.start(t, "s1")
	s.handleEvent(&waEvents.QR{Codes: []string{"2@x"}})
	h.rec.waitFor(t, events.QR)

	s.handleEvent(&waEvents.PairSuccess{ID: meJID, Platform: "android"})

	jid, ok, err := h.store.SessionJID(context.Background(), "s1")
	if err != nil || !ok || jid != meJID {
		t.Fatalf("session_map após pareamento = %v ok=%v err=%v", jid, ok, err)
	}
	if s.State() != StateOpening || s.QR() != "" {
		t.Errorf("após pareamento: estado=%s qr=%q", s.State(), s.QR())
	}
}

func TestLoggedOutPublishesLogoutAndForgetsSession(t *testing.T) {
	h := newHarness(t, nil)
	h.pairDevice(t, "s1", meJID)
	s := h.start(t, "s1")
	if !s.Paired() || s.State() != StateOpening {
		t.Fatalf("sessão restaurada deveria estar pareada e OPENING: paired=%v state=%s", s.Paired(), s.State())
	}

	s.handleEvent(&waEvents.LoggedOut{Reason: waEvents.ConnectFailureLoggedOut})

	if body := h.rec.waitFor(t, events.Disconnected); body != `{"reason":"LOGOUT"}` {
		t.Errorf("disconnected = %s", body)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, inMemory := h.m.Get("s1")
		_, inMap, _ := h.store.SessionJID(context.Background(), "s1")
		if !inMemory && !inMap {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Error("após logout a sessão deveria sair da memória e do session_map")
}

func TestBanPublishesAuthFailureAndForbidden(t *testing.T) {
	h := newHarness(t, nil)
	s := h.start(t, "s1")
	s.handleEvent(&waEvents.LoggedOut{OnConnect: true, Reason: waEvents.ConnectFailureUnknownLogout})

	if _, ok := h.rec.bodyOf(events.AuthFailure); !ok {
		t.Errorf("406 deveria publicar auth_failure; veio %v", h.rec.types())
	}
	if body := h.rec.waitFor(t, events.Disconnected); body != `{"reason":"FORBIDDEN"}` {
		t.Errorf("disconnected = %s", body)
	}
}

func TestStreamReplacedIsConflictAndNextStartRecreates(t *testing.T) {
	h := newHarness(t, nil)
	s := h.start(t, "s1")
	s.handleEvent(&waEvents.Connected{})
	s.handleEvent(&waEvents.StreamReplaced{})

	if body := h.rec.waitFor(t, events.Disconnected); body != `{"reason":"CONFLICT"}` {
		t.Errorf("disconnected = %s", body)
	}
	if got := mustJSON(t, h.m.Validate("s1")); got != `{"success":false,"state":"CONFLICT","message":"session_not_connected"}` {
		t.Errorf("status em conflito = %s", got)
	}
	outcome, err := h.m.Start(context.Background(), "s1")
	if err != nil || outcome != StartStarted {
		t.Fatalf("start de sessão morta deveria recriar: %v %v", outcome, err)
	}
	if again, _ := h.m.Get("s1"); again == s {
		t.Error("a sessão em conflito deveria ter sido trocada por uma nova")
	}
}

func TestConnectionLostOnlyAfterThreeFailures(t *testing.T) {
	h := newHarness(t, nil)
	h.pairDevice(t, "s1", meJID)
	s := h.start(t, "s1")
	s.handleEvent(&waEvents.Connected{})

	s.handleEvent(&waEvents.Disconnected{})
	s.onAutoReconnectError(context.DeadlineExceeded)
	if _, ok := h.rec.bodyOf(events.Disconnected); ok {
		t.Fatal("duas falhas ainda não avisam o CRM")
	}
	if s.State() != StateOpening {
		t.Errorf("reconectando = %s, esperado OPENING", s.State())
	}
	s.onAutoReconnectError(context.DeadlineExceeded)
	if body := h.rec.waitFor(t, events.Disconnected); body != `{"reason":"CONNECTION_LOST"}` {
		t.Errorf("disconnected = %s", body)
	}
	before := len(h.rec.types())
	s.onAutoReconnectError(context.DeadlineExceeded)
	if len(h.rec.types()) != before {
		t.Error("CONNECTION_LOST sai uma vez só por queda")
	}
}

func TestMessageAndReceiptPublishContractEvents(t *testing.T) {
	h := newHarness(t, nil)
	h.pairDevice(t, "s1", meJID)
	s := h.start(t, "s1")
	s.handleEvent(&waEvents.Connected{})

	incoming := &waEvents.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: contactJID, Sender: contactJID},
			ID:            "3EB0IN", PushName: "Maria", Timestamp: time.Unix(1765450000, 0),
		},
		Message: &waE2E.Message{Conversation: proto.String("Olá")},
	}
	s.handleEvent(incoming)
	var data struct {
		Message struct {
			ID struct {
				Serialized string `json:"_serialized"`
			} `json:"id"`
			Body, From, To string
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(h.rec.waitFor(t, events.Message)), &data); err != nil {
		t.Fatal(err)
	}
	if data.Message.ID.Serialized != "false_5511999990000@c.us_3EB0IN" || data.Message.Body != "Olá" ||
		data.Message.From != "5511999990000@c.us" || data.Message.To != "5511888880000@c.us" {
		t.Errorf("webhook message = %+v", data.Message)
	}

	outgoing := &waEvents.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: contactJID, Sender: meJID, IsFromMe: true},
			ID:            "3EB0OUT", Timestamp: time.Unix(1765450001, 0),
		},
		Message: &waE2E.Message{Conversation: proto.String("resposta do celular")},
	}
	s.handleEvent(outgoing)
	h.rec.waitFor(t, events.MessageCreate)

	s.handleEvent(&waEvents.Receipt{
		MessageSource: types.MessageSource{Chat: contactJID, Sender: contactJID},
		MessageIDs:    []types.MessageID{"3EB0OUT"}, Timestamp: time.Unix(1765450002, 0), Type: types.ReceiptTypeRead,
	})
	var ack struct {
		Ack     int `json:"ack"`
		Message struct {
			ID struct {
				Serialized string `json:"_serialized"`
			} `json:"id"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(h.rec.waitFor(t, events.MessageAck)), &ack); err != nil {
		t.Fatal(err)
	}
	if ack.Ack != 3 || ack.Message.ID.Serialized != "true_5511999990000@c.us_3EB0OUT" {
		t.Errorf("webhook message_ack = %+v", ack)
	}

	count := 0
	for _, dataType := range h.rec.types() {
		if dataType == events.Message {
			count++
		}
	}
	if count != 1 {
		t.Errorf("mensagem própria não pode virar webhook message: %d", count)
	}
}

func TestHistoryMessageOutsideWindowIsNotPublished(t *testing.T) {
	now := time.Unix(1765450000, 0)
	cases := []struct {
		maxAge int
		age    time.Duration
		want   bool
	}{
		{900, 10 * time.Minute, true},
		{900, 20 * time.Minute, false},
		{0, time.Second, false},
		{-1, 48 * time.Hour, true},
	}
	for _, c := range cases {
		if got := withinHistoryWindow(c.maxAge, now.Add(-c.age), now); got != c.want {
			t.Errorf("maxAge=%d idade=%v: %v, esperado %v", c.maxAge, c.age, got, c.want)
		}
	}
}

func TestStopKeepsCredentialAndRestartRecreates(t *testing.T) {
	h := newHarness(t, nil)
	h.pairDevice(t, "s1", meJID)
	first := h.start(t, "s1")

	if err := h.m.Restart(context.Background(), "s1"); err != nil {
		t.Fatal(err)
	}
	second, ok := h.m.Get("s1")
	if !ok || second == first {
		t.Fatal("restart deveria trocar a sessão em memória")
	}
	if err := h.m.Stop("s1"); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.m.Get("s1"); ok {
		t.Error("stop tira a sessão da memória")
	}
	if _, paired, _ := h.store.SessionJID(context.Background(), "s1"); !paired {
		t.Error("stop não pode apagar a credencial")
	}
	if err := h.m.Restart(context.Background(), "s1"); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.m.Get("s1"); ok {
		t.Error("restart de sessão parada não cria sessão (o controller responde session_not_found)")
	}
	if len(h.hub.terminated) == 0 {
		t.Error("stop deveria encerrar o WebSocket da sessão")
	}
}

func TestTerminateRemovesCredential(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	h.pairDevice(t, "em-memoria", meJID)
	other := types.NewADJID("5511777770000", 0, 3)
	h.pairDevice(t, "so-no-banco", other)
	h.start(t, "em-memoria")

	existed, err := h.m.Terminate(ctx, "em-memoria")
	if err != nil || !existed {
		t.Fatalf("Terminate em memória = %v, %v", existed, err)
	}
	existed, err = h.m.Terminate(ctx, "so-no-banco")
	if err != nil || existed {
		t.Fatalf("Terminate sem sessão em memória = %v, %v (esperado existed=false)", existed, err)
	}
	for id, jid := range map[string]types.JID{"em-memoria": meJID, "so-no-banco": other} {
		if _, ok, _ := h.store.SessionJID(ctx, id); ok {
			t.Errorf("%s: session_map deveria estar limpo", id)
		}
		if device, _ := h.store.Container.GetDevice(ctx, jid); device != nil {
			t.Errorf("%s: device deveria ter saído do sqlstore", id)
		}
	}
	if _, ok := h.m.Get("em-memoria"); ok {
		t.Error("terminate tira a sessão da memória")
	}
}

func TestFlushInactivePreservesPairedAndConnected(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	h.pairDevice(t, "reconectando", meJID)
	h.pairDevice(t, "parada-no-banco", types.NewADJID("5511777770000", 0, 3))
	h.start(t, "reconectando")
	h.start(t, "aguardando-qr")
	connected := h.start(t, "conectada")
	connected.handleEvent(&waEvents.Connected{})

	if err := h.m.Flush(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.m.Get("aguardando-qr"); ok {
		t.Error("sessão sem pareamento e sem conexão é inativa: deveria sair")
	}
	for _, id := range []string{"reconectando", "conectada"} {
		if _, ok := h.m.Get(id); !ok {
			t.Errorf("%s deveria ser preservada", id)
		}
	}
	if _, ok, _ := h.store.SessionJID(ctx, "parada-no-banco"); !ok {
		t.Error("credencial pareada sem sessão em memória deveria ser preservada")
	}
}

func TestRequestPairingCodeValidations(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()

	if _, err := h.m.RequestPairingCode(ctx, "s1", "(sem dígitos)", true); err != ErrPhoneRequired {
		t.Errorf("sem telefone = %v, esperado ErrPhoneRequired", err)
	}
	if _, err := h.m.RequestPairingCode(ctx, "s1", "5511999990000", true); err != ErrSessionNotFound {
		t.Errorf("sessão desconhecida = %v, esperado ErrSessionNotFound", err)
	}
	h.pairDevice(t, "pareada", meJID)
	h.start(t, "pareada")
	if _, err := h.m.RequestPairingCode(ctx, "pareada", "5511999990000", true); err != ErrAlreadyPaired {
		t.Errorf("sessão pareada = %v, esperado ErrAlreadyPaired", err)
	}
}

func TestRestoreStartsOnlyPairedSessions(t *testing.T) {
	h := newHarness(t, nil)
	h.pairDevice(t, "a", meJID)
	h.pairDevice(t, "b", types.NewADJID("5511777770000", 0, 3))

	h.m.Restore(context.Background())

	if ids := h.m.IDs(); len(ids) != 2 || ids[0] != "a" || ids[1] != "b" {
		t.Errorf("sessões restauradas = %v", ids)
	}
}

func TestEventHooksReceiveEveryEvent(t *testing.T) {
	h := newHarness(t, nil)
	var seen []string
	h.m.OnEvent(func(sess *Session, evt any) {
		if _, ok := evt.(*waEvents.Connected); ok {
			seen = append(seen, sess.ID)
		}
	})
	s := h.start(t, "s1")
	s.handleEvent(&waEvents.Connected{})
	if len(seen) != 1 || seen[0] != "s1" {
		t.Errorf("hook não recebeu o evento: %v", seen)
	}
}

func TestDisabledCallbackIsNotPublished(t *testing.T) {
	h := newHarness(t, map[string]string{"DISABLED_CALLBACKS": "change_state|ready"})
	s := h.start(t, "s1")
	s.handleEvent(&waEvents.Connected{})
	for _, dataType := range h.rec.types() {
		if dataType == events.Ready || dataType == events.ChangeState {
			t.Errorf("%s está em DISABLED_CALLBACKS e foi publicado", dataType)
		}
	}
	if _, ok := h.rec.bodyOf(events.Authenticated); !ok {
		t.Error("authenticated deveria ser publicado")
	}
}

func TestConnectedPresenceFollowsMarkOnlineOnConnect(t *testing.T) {
	t.Run("default false does not send presence", func(t *testing.T) {
		h := newHarness(t, nil)
		s := h.start(t, "s1")
		called := make(chan types.Presence, 1)
		s.sendPresence = func(_ context.Context, p types.Presence) error {
			called <- p
			return nil
		}
		s.handleEvent(&waEvents.Connected{})
		h.rec.waitFor(t, events.Ready)
		select {
		case p := <-called:
			t.Fatalf("não deveria enviar presença com MARK_ONLINE_ON_CONNECT=false, enviou %q", p)
		case <-time.After(50 * time.Millisecond):
		}
	})

	t.Run("true sends PresenceAvailable", func(t *testing.T) {
		h := newHarness(t, map[string]string{"MARK_ONLINE_ON_CONNECT": "true"})
		s := h.start(t, "s1")
		called := make(chan types.Presence, 1)
		s.sendPresence = func(_ context.Context, p types.Presence) error {
			called <- p
			return nil
		}
		s.handleEvent(&waEvents.Connected{})
		select {
		case p := <-called:
			if p != types.PresenceAvailable {
				t.Fatalf("presença = %q, esperado %q", p, types.PresenceAvailable)
			}
		case <-time.After(time.Second):
			t.Fatal("esperava envio de PresenceAvailable com MARK_ONLINE_ON_CONNECT=true")
		}
	})
}
