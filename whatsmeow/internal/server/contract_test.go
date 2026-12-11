package server

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"floume/wwebjs-whatsmeow/internal/config"
	"floume/wwebjs-whatsmeow/internal/events"
	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/session"
	"floume/wwebjs-whatsmeow/internal/store"
	"floume/wwebjs-whatsmeow/internal/ws"
)

// contractFile é a tabela de rotas do contrato (seção 1.3): fonte única da lista de rotas.
const contractFile = "../../../docs/tecnicos/whatsmeow-contrato.md"

// pendingRoutes são as rotas do contrato que nenhum módulo registra ainda (fatia de cliente e sessão:
// getClassInfo, getState, getWWebVersion e setStatus são P0, usadas pelo api/). A lista só pode diminuir:
// rota nova registrada sai daqui (o teste avisa), e rota do contrato que sumir do registro quebra o teste.
var pendingRoutes = map[string]bool{
	"POST /localCallbackExample":                        true,
	"GET /client/getClassInfo/{sessionId}":              true,
	"GET /client/getState/{sessionId}":                  true,
	"GET /client/getWWebVersion/{sessionId}":            true,
	"POST /client/setStatus/{sessionId}":                true,
	"DELETE /client/deleteProfilePicture/{sessionId}":   true,
	"POST /client/openChatWindow/{sessionId}":           true,
	"POST /client/openChatWindowAt/{sessionId}":         true,
	"POST /client/resetState/{sessionId}":               true,
	"POST /client/runMethod/{sessionId}":                true,
	"POST /client/sendPresenceAvailable/{sessionId}":    true,
	"POST /client/sendPresenceUnavailable/{sessionId}":  true,
	"POST /client/setAutoDownloadAudio/{sessionId}":     true,
	"POST /client/setAutoDownloadDocuments/{sessionId}": true,
	"POST /client/setAutoDownloadPhotos/{sessionId}":    true,
	"POST /client/setAutoDownloadVideos/{sessionId}":    true,
	"POST /client/setBackgroundSync/{sessionId}":        true,
	"POST /client/setDisplayName/{sessionId}":           true,
	"POST /client/setProfilePicture/{sessionId}":        true,
}

var contractRow = regexp.MustCompile("^\\| P[012] \\| (GET|POST|DELETE|PUT) \\| `([^`]+)` \\|")

func contractRoutes(t *testing.T) []string {
	t.Helper()
	f, err := os.Open(contractFile)
	if err != nil {
		t.Fatalf("contrato não encontrado: %v", err)
	}
	defer f.Close()
	var out []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		if m := contractRow.FindStringSubmatch(scanner.Text()); m != nil {
			out = append(out, m[1]+" "+m[2])
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// Sobe o servidor com o registro de produção e chama cada rota do contrato: rota sem dono cai no
// catch-all (404 "Not Found"); rota registrada passa pelos middlewares e responde outra coisa (aqui,
// session_not_found, porque não há sessão).
func TestEveryContractRouteIsMounted(t *testing.T) {
	routes := contractRoutes(t)
	if len(routes) != 149 {
		t.Fatalf("o contrato lista %d rotas; esperado 149", len(routes))
	}
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "whatsmeow.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.FromEnv(func(string) string { return "" })
	hub := ws.NewHub(cfg.EnableWebSocket, zerolog.Nop())
	pub := events.NewPublisher(nil, hub, cfg.WebhookURLFor, cfg.DisabledCallbacks)
	manager := session.NewManager(session.Options{Config: cfg, Store: st, Publisher: pub, Hub: hub, Log: zerolog.Nop()})
	t.Cleanup(func() {
		manager.Shutdown()
		_ = st.Close()
	})
	handler := New(httpapi.Deps{Config: cfg, Sessions: manager, Log: zerolog.Nop()}, hub, Modules)

	var missing, nowMounted []string
	for _, route := range routes {
		method, path, _ := strings.Cut(route, " ")
		target := strings.ReplaceAll(path, "{sessionId}", "sessao-inexistente")
		req := httptest.NewRequest(method, target, strings.NewReader(`{}`))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		// Sem rota, o catch-all do servidor responde 404 {"error":"Not Found"}; método errado dá 405.
		unmatched := rec.Code == http.StatusMethodNotAllowed ||
			(rec.Code == http.StatusNotFound && strings.Contains(rec.Body.String(), `"error":"Not Found"`))
		mounted := !unmatched
		switch {
		case !mounted && !pendingRoutes[route]:
			missing = append(missing, route)
		case mounted && pendingRoutes[route]:
			nowMounted = append(nowMounted, route)
		}
	}
	sort.Strings(missing)
	sort.Strings(nowMounted)
	if len(missing) > 0 {
		t.Errorf("rotas do contrato sem módulo:\n  %s", strings.Join(missing, "\n  "))
	}
	if len(nowMounted) > 0 {
		t.Errorf("rotas já registradas: tire de pendingRoutes:\n  %s", strings.Join(nowMounted, "\n  "))
	}
}
