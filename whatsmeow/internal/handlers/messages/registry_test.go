package messages_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"floume/wwebjs-whatsmeow/internal/config"
	"floume/wwebjs-whatsmeow/internal/events"
	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/messaging"
	"floume/wwebjs-whatsmeow/internal/server"
	"floume/wwebjs-whatsmeow/internal/session"
	"floume/wwebjs-whatsmeow/internal/store"
	"floume/wwebjs-whatsmeow/internal/ws"
)

// Sobe o servidor de verdade com o registro de produção (server.Modules), sem WhatsApp: prova que o
// módulo de mensagens monta sem padrão duplicado e que as rotas passam pelos middlewares do núcleo.
func TestMessageRoutesMountOnTheRealServer(t *testing.T) {
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "whatsmeow.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"API_KEY": "segredo"}
	cfg := config.FromEnv(func(key string) string { return env[key] })
	hub := ws.NewHub(cfg.EnableWebSocket, zerolog.Nop())
	pub := events.NewPublisher(nil, hub, cfg.WebhookURLFor, cfg.DisabledCallbacks)
	manager := session.NewManager(session.Options{Config: cfg, Store: st, Publisher: pub, Hub: hub, Log: zerolog.Nop()})
	t.Cleanup(func() {
		manager.Shutdown()
		_ = st.Close()
	})
	deps := httpapi.Deps{Config: cfg, Sessions: manager, Log: zerolog.Nop()}
	handler := server.New(deps, hub, server.Modules)

	do := func(path, key, body string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		if key != "" {
			req.Header.Set("x-api-key", key)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		raw, _ := io.ReadAll(rec.Result().Body)
		return rec.Result().StatusCode, strings.TrimSpace(string(raw))
	}

	const send = `{"chatId":"5511999990000@c.us","contentType":"string","content":"oi"}`
	tests := []struct {
		name, path, key string
		status          int
		body            string
	}{
		{"sem chave", "/client/sendMessage/loja", "", 403, `{"success":false,"error":"Invalid API key"}`},
		{"chave errada", "/message/react/loja", "errada", 403, `{"success":false,"error":"Invalid API key"}`},
		{"sessionId inválido", "/client/sendMessage/lo%20ja", "segredo", 422, `{"success":false,"error":"Session should be alphanumerical or -"}`},
		{"sessão inexistente", "/client/sendMessage/loja", "segredo", 404, `{"success":false,"error":"session_not_found"}`},
		{"sessão inexistente em rota de mensagem", "/message/downloadMedia/loja", "segredo", 404, `{"success":false,"error":"session_not_found"}`},
		{"sessão inexistente em estado de conversa", "/chat/sendStateTyping/loja", "segredo", 404, `{"success":false,"error":"session_not_found"}`},
		{"rota 501 também exige sessão", "/message/getInfo/loja", "segredo", 404, `{"success":false,"error":"session_not_found"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := do(tt.path, tt.key, send)
			if status != tt.status || body != tt.body {
				t.Errorf("%d %s\n quero %d %s", status, body, tt.status, tt.body)
			}
		})
	}

	// O motor é um só por Manager: outro módulo que pedir (ex.: fetchMessages) recebe o mesmo.
	first, err := messaging.Shared(manager, zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	second, _ := messaging.Shared(manager, zerolog.Nop())
	if first == nil || first != second {
		t.Error("messaging.Shared deveria devolver sempre o mesmo motor para o mesmo Manager")
	}
	if _, err := first.List(context.Background(), "loja", "5511999990000@c.us", 10, 0); err != messaging.ErrSessionNotFound {
		t.Errorf("List sem sessão: %v", err)
	}
}
