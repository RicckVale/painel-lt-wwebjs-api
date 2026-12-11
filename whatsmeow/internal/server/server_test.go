package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/rs/zerolog"

	"floume/wwebjs-whatsmeow/internal/config"
	"floume/wwebjs-whatsmeow/internal/events"
	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/session"
	"floume/wwebjs-whatsmeow/internal/store"
	"floume/wwebjs-whatsmeow/internal/ws"
)

func okHandler(w http.ResponseWriter, r *http.Request) {
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"success": true, "sessionId": httpapi.SessionID(r)})
}

// testModule declara uma rota de cada tipo, como os módulos reais fazem.
func testModule(httpapi.Deps) []httpapi.Route {
	return []httpapi.Route{
		{Method: http.MethodGet, Path: "/ping", Handler: okHandler, Public: true},
		{Method: http.MethodGet, Path: "/session/getSessions", Handler: okHandler},
		{Method: http.MethodGet, Path: "/session/status/{sessionId}", Handler: okHandler, Session: httpapi.SessionName},
		{Method: http.MethodPost, Path: "/client/sendMessage/{sessionId}", Handler: okHandler, Session: httpapi.SessionConnected},
		{Method: http.MethodPost, Path: "/localCallbackExample", Handler: okHandler, RateLimit: true},
	}
}

type testServer struct {
	handler http.Handler
	hub     *ws.Hub
}

func newTestServer(t *testing.T, env map[string]string) *testServer {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "whatsmeow.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.FromEnv(func(key string) string { return env[key] })
	hub := ws.NewHub(cfg.EnableWebSocket, zerolog.Nop())
	pub := events.NewPublisher(nil, hub, cfg.WebhookURLFor, cfg.DisabledCallbacks)
	manager := session.NewManager(session.Options{Config: cfg, Store: st, Publisher: pub, Hub: hub, Log: zerolog.Nop()})
	t.Cleanup(func() {
		manager.Shutdown()
		_ = st.Close()
	})
	deps := httpapi.Deps{Config: cfg, Sessions: manager, Log: zerolog.Nop()}
	return &testServer{handler: New(deps, hub, []httpapi.Module{testModule}), hub: hub}
}

func (s *testServer) do(method, path string, headers map[string]string) (*http.Response, string) {
	req := httptest.NewRequest(method, path, nil)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	s.handler.ServeHTTP(rec, req)
	body, _ := io.ReadAll(rec.Result().Body)
	return rec.Result(), strings.TrimSpace(string(body))
}

func TestAPIKeyRequiredWhenConfigured(t *testing.T) {
	s := newTestServer(t, map[string]string{"API_KEY": "segredo"})
	const forbidden = `{"success":false,"error":"Invalid API key"}`

	for name, headers := range map[string]map[string]string{
		"sem header":   nil,
		"chave errada": {"x-api-key": "outra"},
		"chave vazia":  {"x-api-key": ""},
		"prefixo":      {"x-api-key": "segred"},
	} {
		resp, body := s.do(http.MethodGet, "/session/getSessions", headers)
		if resp.StatusCode != http.StatusForbidden || body != forbidden {
			t.Errorf("%s: %d %s, esperado 403 %s", name, resp.StatusCode, body, forbidden)
		}
	}

	resp, _ := s.do(http.MethodGet, "/session/getSessions", map[string]string{"x-api-key": "segredo"})
	if resp.StatusCode != http.StatusOK {
		t.Errorf("chave certa deveria passar: %d", resp.StatusCode)
	}
	// O header é case-insensitive, como no Express.
	resp, _ = s.do(http.MethodGet, "/session/getSessions", map[string]string{"X-API-KEY": "segredo"})
	if resp.StatusCode != http.StatusOK {
		t.Errorf("X-API-KEY em maiúsculas deveria passar: %d", resp.StatusCode)
	}
}

func TestPingIsPublicAndAPIKeyOptionalWhenUnset(t *testing.T) {
	withKey := newTestServer(t, map[string]string{"API_KEY": "segredo"})
	if resp, _ := withKey.do(http.MethodGet, "/ping", nil); resp.StatusCode != http.StatusOK {
		t.Errorf("/ping não exige chave: %d", resp.StatusCode)
	}
	withoutKey := newTestServer(t, nil)
	if resp, _ := withoutKey.do(http.MethodGet, "/session/getSessions", nil); resp.StatusCode != http.StatusOK {
		t.Errorf("sem API_KEY configurada não há checagem: %d", resp.StatusCode)
	}
}

func TestAPIKeyIsCheckedBeforeSessionValidation(t *testing.T) {
	s := newTestServer(t, map[string]string{"API_KEY": "segredo"})
	resp, _ := s.do(http.MethodGet, "/session/status/nome%20invalido", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("sem chave a resposta é 403 antes de qualquer validação: %d", resp.StatusCode)
	}
}

func TestSessionNameValidation(t *testing.T) {
	s := newTestServer(t, nil)
	resp, body := s.do(http.MethodGet, "/session/status/nome%20com%20espaco", nil)
	if want := `{"success":false,"error":"Session should be alphanumerical or -"}`; resp.StatusCode != http.StatusUnprocessableEntity || body != want {
		t.Errorf("id inválido: %d %s", resp.StatusCode, body)
	}
	resp, _ = s.do(http.MethodGet, "/session/status/f8377d8d-a589_OK", nil)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("id com letras, dígitos, _ e - é válido: %d", resp.StatusCode)
	}
}

func TestSessionConnectedRouteAnswers404WhenSessionIsMissing(t *testing.T) {
	s := newTestServer(t, nil)
	resp, body := s.do(http.MethodPost, "/client/sendMessage/nao-existe", nil)
	if want := `{"success":false,"error":"session_not_found"}`; resp.StatusCode != http.StatusNotFound || body != want {
		t.Errorf("sessão inexistente: %d %s, esperado 404 %s", resp.StatusCode, body, want)
	}
	resp, _ = s.do(http.MethodPost, "/client/sendMessage/id%20ruim", nil)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("o formato do id é validado antes da sessão: %d", resp.StatusCode)
	}
}

func TestRateLimitFixedWindow(t *testing.T) {
	s := newTestServer(t, map[string]string{"RATE_LIMIT_MAX": "2", "RATE_LIMIT_WINDOW_MS": "60000"})

	for i := 1; i <= 2; i++ {
		resp, _ := s.do(http.MethodPost, "/localCallbackExample", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("requisição %d dentro do limite: %d", i, resp.StatusCode)
		}
		if got := resp.Header.Get("X-RateLimit-Limit"); got != "2" {
			t.Errorf("X-RateLimit-Limit = %q", got)
		}
	}
	resp, body := s.do(http.MethodPost, "/localCallbackExample", nil)
	if resp.StatusCode != http.StatusTooManyRequests || body != rateLimitMessage {
		t.Errorf("acima do limite: %d %q", resp.StatusCode, body)
	}
	if resp.Header.Get("Retry-After") == "" || resp.Header.Get("X-RateLimit-Remaining") != "0" {
		t.Errorf("headers do 429: %v", resp.Header)
	}
	// Rota sem RateLimit não é contada.
	if resp, _ := s.do(http.MethodGet, "/ping", nil); resp.StatusCode != http.StatusOK {
		t.Errorf("/ping não tem rate limit: %d", resp.StatusCode)
	}
}

func TestRateLimiterWindowResetsAndIsPerClient(t *testing.T) {
	now := time.Unix(1765450000, 0)
	rl := newRateLimiter(1, time.Second, false)
	rl.now = func() time.Time { return now }

	if hits, _ := rl.hit("1.1.1.1"); hits != 1 {
		t.Fatalf("primeira = %d", hits)
	}
	if hits, _ := rl.hit("1.1.1.1"); hits != 2 {
		t.Fatalf("segunda na mesma janela = %d", hits)
	}
	if hits, _ := rl.hit("2.2.2.2"); hits != 1 {
		t.Errorf("outro IP tem a própria contagem: %d", hits)
	}
	now = now.Add(time.Second)
	if hits, _ := rl.hit("1.1.1.1"); hits != 1 {
		t.Errorf("janela nova zera a contagem: %d", hits)
	}
}

func TestClientIPHonoursTrustProxy(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.1:5555"
	req.Header.Set("X-Forwarded-For", "203.0.113.9, 10.0.0.1")
	if got := clientIP(req, false); got != "10.0.0.1" {
		t.Errorf("sem TRUST_PROXY vale o IP do socket: %q", got)
	}
	if got := clientIP(req, true); got != "203.0.113.9" {
		t.Errorf("com TRUST_PROXY vale o primeiro X-Forwarded-For: %q", got)
	}
}

func TestBasePathPrefixesRoutes(t *testing.T) {
	s := newTestServer(t, map[string]string{"BASE_PATH": "/wa"})
	if resp, _ := s.do(http.MethodGet, "/wa/ping", nil); resp.StatusCode != http.StatusOK {
		t.Errorf("/wa/ping: %d", resp.StatusCode)
	}
	resp, body := s.do(http.MethodGet, "/ping", nil)
	if resp.StatusCode != http.StatusNotFound || body != `{"success":false,"error":"Not Found"}` {
		t.Errorf("fora do BASE_PATH: %d %s", resp.StatusCode, body)
	}
}

func TestCORSDefaultsAndPreflight(t *testing.T) {
	open := newTestServer(t, nil)
	resp, _ := open.do(http.MethodGet, "/ping", map[string]string{"Origin": "https://qualquer.com"})
	if resp.Header.Get("Access-Control-Allow-Origin") != "*" || resp.Header.Get("Access-Control-Allow-Credentials") != "true" {
		t.Errorf("CORS padrão: %v", resp.Header)
	}
	resp, _ = open.do(http.MethodOptions, "/session/getSessions", map[string]string{"Access-Control-Request-Headers": "x-api-key"})
	if resp.StatusCode != http.StatusNoContent || resp.Header.Get("Access-Control-Allow-Headers") != "x-api-key" {
		t.Errorf("preflight: %d %v", resp.StatusCode, resp.Header)
	}

	restricted := newTestServer(t, map[string]string{"ALLOWED_ORIGINS": "https://floume.com.br"})
	resp, _ = restricted.do(http.MethodGet, "/ping", map[string]string{"Origin": "https://floume.com.br"})
	if resp.Header.Get("Access-Control-Allow-Origin") != "https://floume.com.br" {
		t.Errorf("origem permitida deveria ser refletida: %v", resp.Header)
	}
	resp, _ = restricted.do(http.MethodGet, "/ping", map[string]string{"Origin": "https://outro.com"})
	if resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("origem fora da lista não recebe o header: %v", resp.Header)
	}
}

func TestWebSocketDeliversSessionEvents(t *testing.T) {
	s := newTestServer(t, map[string]string{"ENABLE_WEBSOCKET": "true"})
	srv := httptest.NewServer(s.handler)
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if conn, _, err := websocket.Dial(ctx, wsURL+"/ws/desconhecida", nil); err == nil {
		conn.CloseNow()
		t.Fatal("sessão que não existe não deveria aceitar WebSocket")
	}

	s.hub.Init("s1")
	conn, _, err := websocket.Dial(ctx, wsURL+"/ws/s1", nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.CloseNow()

	// O cliente entra no hub logo depois do handshake; repete o envio até ele estar registrado.
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			case <-time.After(20 * time.Millisecond):
				s.hub.Broadcast("s1", events.QR, events.QRData{QR: "2@abc"})
			}
		}
	}()
	_, message, err := conn.Read(ctx)
	close(done)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if want := `{"dataType":"qr","data":{"qr":"2@abc"},"sessionId":"s1"}`; string(message) != want {
		t.Errorf("mensagem do WebSocket = %s, esperado %s", message, want)
	}

	s.hub.Terminate("s1")
	readCtx, cancelRead := context.WithTimeout(ctx, 2*time.Second)
	defer cancelRead()
	for {
		if _, _, err := conn.Read(readCtx); err != nil {
			break
		}
	}
	if readCtx.Err() != nil {
		t.Error("Terminate deveria fechar a conexão do cliente")
	}
}

func TestSessionFromPathToleratesNodeDoubleSlash(t *testing.T) {
	cases := []struct {
		basePath, path, want string
		ok                   bool
	}{
		{"/", "/ws/s1", "s1", true},
		{"/", "//ws/s1", "s1", true},
		{"/wa", "/wa/ws/s1", "s1", true},
		{"/wa", "/ws/s1", "", false},
		{"/", "/session/status/s1", "", false},
		{"/", "/ws/", "", false},
	}
	for _, c := range cases {
		got, ok := ws.SessionFromPath(c.basePath, c.path)
		if got != c.want || ok != c.ok {
			t.Errorf("SessionFromPath(%q, %q) = %q, %v; esperado %q, %v", c.basePath, c.path, got, ok, c.want, c.ok)
		}
	}
}
