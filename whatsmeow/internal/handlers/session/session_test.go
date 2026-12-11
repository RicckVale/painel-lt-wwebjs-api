package session

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	core "floume/wwebjs-whatsmeow/internal/session"
)

// fakeService responde como o Manager, sem WhatsApp.
type fakeService struct {
	startOutcome core.StartOutcome
	startErr     error
	state        string // "" = sessão não existe
	qr           string
	exists       bool
	terminated   bool
	terminateErr error
	pairingCode  string
	pairingErr   error
	ids          []string

	gotPhone        string
	gotNotification bool
	flushedInactive []bool
	restarted       []string
}

func (f *fakeService) Start(context.Context, string) (core.StartOutcome, error) {
	return f.startOutcome, f.startErr
}
func (f *fakeService) Stop(string) error { return nil }
func (f *fakeService) Restart(_ context.Context, id string) error {
	f.restarted = append(f.restarted, id)
	return nil
}
func (f *fakeService) Terminate(context.Context, string) (bool, error) {
	return f.terminated, f.terminateErr
}
func (f *fakeService) Flush(_ context.Context, onlyInactive bool) error {
	f.flushedInactive = append(f.flushedInactive, onlyInactive)
	return nil
}
func (f *fakeService) Validate(string) core.Validation {
	if f.state == "" {
		return core.Validation{Message: core.MsgSessionNotFound}
	}
	state := f.state
	if state != string(core.StateConnected) {
		return core.Validation{State: &state, Message: core.MsgSessionNotConnected}
	}
	return core.Validation{Success: true, State: &state, Message: core.MsgSessionConnected}
}
func (f *fakeService) QR(string) (string, bool) { return f.qr, f.exists }
func (f *fakeService) RequestPairingCode(_ context.Context, _ string, phone string, show bool) (string, error) {
	f.gotPhone, f.gotNotification = phone, show
	return f.pairingCode, f.pairingErr
}
func (f *fakeService) IDs() []string { return f.ids }

func call(t *testing.T, svc Service, method, path, body string) (*http.Response, string) {
	t.Helper()
	mux := http.NewServeMux()
	for _, route := range RoutesFor(svc, zerolog.Nop(), 1<<20) {
		mux.Handle(route.Method+" "+route.Path, route.Handler)
	}
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	raw, _ := io.ReadAll(rec.Result().Body)
	return rec.Result(), strings.TrimSpace(string(raw))
}

func expect(t *testing.T, name string, resp *http.Response, body string, status int, want string) {
	t.Helper()
	if resp.StatusCode != status || body != want {
		t.Errorf("%s: %d %s\n esperado %d %s", name, resp.StatusCode, body, status, want)
	}
}

func TestStartResponsesMatchContract(t *testing.T) {
	cases := []struct {
		name    string
		svc     *fakeService
		status  int
		message string
	}{
		{"nova", &fakeService{startOutcome: core.StartStarted}, 202, `{"success":true,"message":"session_initialization_started"}`},
		{"subindo", &fakeService{startOutcome: core.StartInProgress}, 202, `{"success":true,"message":"session_initialization_in_progress"}`},
		{"conectada", &fakeService{startOutcome: core.StartAlreadyConnected}, 200, `{"success":true,"message":"session_already_connected"}`},
		{"erro", &fakeService{startErr: errors.New("SQLITE_BUSY: /dados/sessions/whatsmeow.db")}, 422, `{"success":false,"error":"session_start_failed"}`},
	}
	for _, c := range cases {
		resp, body := call(t, c.svc, http.MethodGet, "/session/start/s1", "")
		expect(t, c.name, resp, body, c.status, c.message)
	}
}

func TestStatusResponsesMatchContract(t *testing.T) {
	cases := map[string]string{
		"":          `{"success":false,"state":null,"message":"session_not_found"}`,
		"UNPAIRED":  `{"success":false,"state":"UNPAIRED","message":"session_not_connected"}`,
		"CONNECTED": `{"success":true,"state":"CONNECTED","message":"session_connected"}`,
	}
	for state, want := range cases {
		resp, body := call(t, &fakeService{state: state}, http.MethodGet, "/session/status/s1", "")
		expect(t, "status "+state, resp, body, 200, want)
	}
}

func TestQRTextAndImage(t *testing.T) {
	resp, body := call(t, &fakeService{}, http.MethodGet, "/session/qr/s1", "")
	expect(t, "sem sessão", resp, body, 200, `{"success":false,"message":"session_not_found"}`)

	resp, body = call(t, &fakeService{exists: true}, http.MethodGet, "/session/qr/s1", "")
	expect(t, "sem QR", resp, body, 200, `{"success":false,"message":"qr code not ready or already scanned"}`)

	withQR := &fakeService{exists: true, qr: "2@AbC,def,ghi"}
	resp, body = call(t, withQR, http.MethodGet, "/session/qr/s1", "")
	expect(t, "com QR", resp, body, 200, `{"success":true,"qr":"2@AbC,def,ghi"}`)
	if resp.Header.Get("Cache-Control") != "no-cache, no-store, must-revalidate" || resp.Header.Get("Expires") != "0" {
		t.Errorf("QR não pode ser cacheado: %v", resp.Header)
	}

	mux := http.NewServeMux()
	for _, route := range RoutesFor(withQR, zerolog.Nop(), 1<<20) {
		mux.Handle(route.Method+" "+route.Path, route.Handler)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/session/qr/s1/image", nil))
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("imagem do QR: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	img, err := png.Decode(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("a resposta não é um PNG válido: %v", err)
	}
	if size := img.Bounds().Dx(); size < 100 || size != img.Bounds().Dy() {
		t.Errorf("PNG do QR com tamanho estranho: %v", img.Bounds())
	}

	resp, body = call(t, &fakeService{exists: true}, http.MethodGet, "/session/qr/s1/image", "")
	expect(t, "imagem sem QR", resp, body, 200, `{"success":false,"message":"qr code not ready or already scanned"}`)
}

func TestRequestPairingCode(t *testing.T) {
	svc := &fakeService{pairingCode: "ABCD-1234"}
	resp, body := call(t, svc, http.MethodPost, "/session/requestPairingCode/s1", `{"phoneNumber":"+55 (11) 99999-0000"}`)
	expect(t, "código", resp, body, 200, `{"success":true,"result":"ABCD-1234","pairingCode":"ABCD-1234"}`)
	if svc.gotPhone != "+55 (11) 99999-0000" || !svc.gotNotification {
		t.Errorf("telefone/notificação repassados: %q %v", svc.gotPhone, svc.gotNotification)
	}

	svc = &fakeService{pairingCode: "X"}
	call(t, svc, http.MethodPost, "/session/requestPairingCode/s1", `{"phoneNumber":5511999990000,"showNotification":false}`)
	if svc.gotPhone != "5511999990000" || svc.gotNotification {
		t.Errorf("telefone numérico e showNotification=false: %q %v", svc.gotPhone, svc.gotNotification)
	}

	const required = `{"success":false,"error":"phoneNumber is required"}`
	for name, payload := range map[string]string{"sem corpo": "", "vazio": `{}`, "sem dígitos": `{"phoneNumber":"abc"}`} {
		resp, body = call(t, &fakeService{}, http.MethodPost, "/session/requestPairingCode/s1", payload)
		expect(t, name, resp, body, 400, required)
	}

	resp, body = call(t, &fakeService{}, http.MethodPost, "/session/requestPairingCode/s1", `{"phoneNumber":`)
	expect(t, "JSON quebrado", resp, body, 400, `{"success":false,"error":"invalid request body"}`)

	resp, body = call(t, &fakeService{pairingErr: core.ErrSessionNotFound}, http.MethodPost, "/session/requestPairingCode/s1", `{"phoneNumber":"5511"}`)
	expect(t, "sem sessão", resp, body, 200, `{"success":false,"message":"session_not_found"}`)

	resp, body = call(t, &fakeService{pairingErr: core.ErrAlreadyPaired}, http.MethodPost, "/session/requestPairingCode/s1", `{"phoneNumber":"5511"}`)
	expect(t, "já pareada", resp, body, 500, `{"success":false,"error":"session already paired"}`)

	resp, body = call(t, &fakeService{pairingErr: errors.New("detalhe interno do socket")}, http.MethodPost, "/session/requestPairingCode/s1", `{"phoneNumber":"5511"}`)
	expect(t, "erro interno não vaza", resp, body, 500, `{"success":false,"error":"pairing_code_request_failed"}`)
}

func TestStopRestartTerminateAndFlush(t *testing.T) {
	resp, body := call(t, &fakeService{}, http.MethodGet, "/session/stop/s1", "")
	expect(t, "stop", resp, body, 200, `{"success":true,"message":"Session stopped successfully"}`)

	missing := &fakeService{}
	resp, body = call(t, missing, http.MethodGet, "/session/restart/s1", "")
	expect(t, "restart sem sessão", resp, body, 200, `{"success":false,"state":null,"message":"session_not_found"}`)
	if len(missing.restarted) != 0 {
		t.Error("restart de sessão inexistente não pode chamar o Manager")
	}

	existing := &fakeService{state: "OPENING"}
	resp, body = call(t, existing, http.MethodGet, "/session/restart/s1", "")
	expect(t, "restart", resp, body, 200, `{"success":true,"message":"Restarted successfully"}`)
	if len(existing.restarted) != 1 {
		t.Error("restart deveria chamar o Manager")
	}

	resp, body = call(t, &fakeService{terminated: true}, http.MethodGet, "/session/terminate/s1", "")
	expect(t, "terminate", resp, body, 200, `{"success":true,"message":"Logged out successfully"}`)

	resp, body = call(t, &fakeService{terminated: false}, http.MethodGet, "/session/terminate/s1", "")
	expect(t, "terminate sem sessão", resp, body, 200, `{"success":true,"message":"session_not_found_auth_removed"}`)

	resp, body = call(t, &fakeService{terminateErr: errors.New("logout no WhatsApp falhou: timeout")}, http.MethodGet, "/session/terminate/s1", "")
	expect(t, "terminate com erro", resp, body, 500, `{"success":false,"error":"session_terminate_failed"}`)

	flush := &fakeService{}
	resp, body = call(t, flush, http.MethodGet, "/session/terminateInactive", "")
	expect(t, "terminateInactive", resp, body, 200, `{"success":true,"message":"Flush completed successfully"}`)
	resp, body = call(t, flush, http.MethodGet, "/session/terminateAll", "")
	expect(t, "terminateAll", resp, body, 200, `{"success":true,"message":"Flush completed successfully"}`)
	if len(flush.flushedInactive) != 2 || !flush.flushedInactive[0] || flush.flushedInactive[1] {
		t.Errorf("terminateInactive → onlyInactive=true; terminateAll → false. Veio %v", flush.flushedInactive)
	}
}

func TestGetSessionsAndScreenshot(t *testing.T) {
	resp, body := call(t, &fakeService{}, http.MethodGet, "/session/getSessions", "")
	expect(t, "sem sessões", resp, body, 200, `{"success":true,"result":[]}`)

	resp, body = call(t, &fakeService{ids: []string{"a", "b"}}, http.MethodGet, "/session/getSessions", "")
	expect(t, "com sessões", resp, body, 200, `{"success":true,"result":["a","b"]}`)

	resp, body = call(t, &fakeService{}, http.MethodGet, "/session/getPageScreenshot/s1", "")
	expect(t, "screenshot", resp, body, 501, `{"success":false,"error":"not_supported_by_baileys","message":"not_supported_by_baileys"}`)
}
