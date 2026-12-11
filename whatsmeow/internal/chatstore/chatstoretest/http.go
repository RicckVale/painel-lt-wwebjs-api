package chatstoretest

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"floume/wwebjs-whatsmeow/internal/httpapi"
)

// Serve monta as rotas em um mux, sem os middlewares do servidor (chave de API e sessão conectada são
// testados no pacote server).
func Serve(routes []httpapi.Route) http.Handler {
	mux := http.NewServeMux()
	for _, route := range routes {
		mux.Handle(route.Method+" "+route.Path, route.Handler)
	}
	return mux
}

// Do chama a rota e devolve o status e o corpo JSON.
func Do(t testing.TB, handler http.Handler, method, path, body string) (int, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	raw, _ := io.ReadAll(rec.Result().Body)
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s %s: resposta não é JSON (%d): %s", method, path, rec.Code, raw)
	}
	return rec.Code, out
}

// Post chama a rota POST <path>/<sessionId> com o corpo informado.
func Post(t testing.TB, handler http.Handler, path, body string) (int, map[string]any) {
	t.Helper()
	return Do(t, handler, http.MethodPost, path, body)
}
