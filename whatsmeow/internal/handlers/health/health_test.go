package health

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"floume/wwebjs-whatsmeow/internal/config"
	"floume/wwebjs-whatsmeow/internal/httpapi"
)

func depsWith(env map[string]string) httpapi.Deps {
	return httpapi.Deps{Config: config.FromEnv(func(key string) string { return env[key] }), Log: zerolog.Nop()}
}

func serve(routes []httpapi.Route, method, path, body string) (int, string) {
	mux := http.NewServeMux()
	for _, route := range routes {
		mux.Handle(route.Method+" "+route.Path, route.Handler)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	raw, _ := io.ReadAll(rec.Result().Body)
	return rec.Code, strings.TrimSpace(string(raw))
}

func TestPing(t *testing.T) {
	routes := Routes(depsWith(nil))
	if len(routes) != 1 || !routes[0].Public {
		t.Fatalf("por padrão só existe /ping, público: %+v", routes)
	}
	status, body := serve(routes, http.MethodGet, "/ping", "")
	if status != 200 || body != `{"success":true,"message":"pong"}` {
		t.Errorf("/ping = %d %s", status, body)
	}
}

func TestLocalCallbackExampleOnlyWhenEnabled(t *testing.T) {
	dir := t.TempDir()
	routes := Routes(depsWith(map[string]string{"ENABLE_LOCAL_CALLBACK_EXAMPLE": "true", "SESSIONS_PATH": dir}))
	if len(routes) != 2 {
		t.Fatalf("com a flag ligada existem 2 rotas: %d", len(routes))
	}
	callback := routes[1]
	if callback.Public || !callback.RateLimit {
		t.Errorf("o callback exige x-api-key e rate limit, como no Node: %+v", callback)
	}
	payload := `{"dataType":"message","data":{"message":{"body":"oi"}},"sessionId":"s1"}`
	status, body := serve(routes, http.MethodPost, "/localCallbackExample", payload)
	if status != 200 || body != `{"success":true}` {
		t.Fatalf("callback = %d %s", status, body)
	}
	logged, err := os.ReadFile(filepath.Join(dir, "message_log.txt"))
	if err != nil || string(logged) != payload+"\r\n" {
		t.Errorf("message_log.txt = %q (%v)", logged, err)
	}
}
