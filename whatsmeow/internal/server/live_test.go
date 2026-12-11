package server

import (
	"bytes"
	"context"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"floume/wwebjs-whatsmeow/internal/config"
	"floume/wwebjs-whatsmeow/internal/events"
	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/session"
	"floume/wwebjs-whatsmeow/internal/store"
	"floume/wwebjs-whatsmeow/internal/webhook"
	"floume/wwebjs-whatsmeow/internal/ws"
)

// TestLiveSessionQR é o teste de fumaça da fatia: sobe o serviço inteiro (registro real de rotas,
// Manager, sqlstore, webhook) e abre uma sessão de verdade contra o WhatsApp até sair o QR.
// Não pareia nada. Só roda com WHATSMEOW_LIVE_TEST=1, porque precisa de rede:
//
//	WHATSMEOW_LIVE_TEST=1 go test ./internal/server -run TestLiveSessionQR -v
func TestLiveSessionQR(t *testing.T) {
	if os.Getenv("WHATSMEOW_LIVE_TEST") != "1" {
		t.Skip("teste com rede: defina WHATSMEOW_LIVE_TEST=1 para rodar")
	}

	var mu sync.Mutex
	var received []string
	var apiKeys []string
	crm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		received = append(received, string(body))
		apiKeys = append(apiKeys, r.Header.Get("x-api-key"))
		mu.Unlock()
	}))
	defer crm.Close()

	env := map[string]string{
		"API_KEY":          "chave-de-teste",
		"BASE_WEBHOOK_URL": crm.URL,
		"SESSIONS_PATH":    filepath.Join(t.TempDir(), "sessions"),
	}
	cfg := config.FromEnv(func(key string) string { return env[key] })
	st, err := store.Open(context.Background(), cfg.DatabasePath(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	log := zerolog.New(zerolog.NewTestWriter(t)).Level(zerolog.InfoLevel)
	dispatcher := webhook.New(webhook.Options{Enabled: cfg.EnableWebhook, APIKey: cfg.APIKey, Log: log})
	hub := ws.NewHub(cfg.EnableWebSocket, log)
	publisher := events.NewPublisher(dispatcher, hub, cfg.WebhookURLFor, cfg.DisabledCallbacks)
	manager := session.NewManager(session.Options{Config: cfg, Store: st, Publisher: publisher, Hub: hub, Log: log})
	defer manager.Shutdown()
	handler := New(httpapi.Deps{Config: cfg, Sessions: manager, Log: log}, hub, Modules)

	call := func(method, path string) (int, string, http.Header) {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("x-api-key", "chave-de-teste")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code, strings.TrimSpace(rec.Body.String()), rec.Header()
	}

	const id = "fumaca-whatsmeow"
	if status, body, _ := call(http.MethodGet, "/session/start/"+id); status != 202 || body != `{"success":true,"message":"session_initialization_started"}` {
		t.Fatalf("start = %d %s", status, body)
	}
	if status, body, _ := call(http.MethodGet, "/session/start/"+id); status != 202 || body != `{"success":true,"message":"session_initialization_in_progress"}` {
		t.Errorf("segundo start = %d %s", status, body)
	}

	var qr string
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		_, body, _ := call(http.MethodGet, "/session/qr/"+id)
		var parsed struct {
			Success bool   `json:"success"`
			QR      string `json:"qr"`
		}
		_ = json.Unmarshal([]byte(body), &parsed)
		if parsed.Success && parsed.QR != "" {
			qr = parsed.QR
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if qr == "" {
		t.Fatal("o QR não chegou em 45s")
	}
	// O whatsmeow entrega o QR como "https://wa.me/settings/linked_devices#<ref>,<noise>,<identity>,<adv>,<tipo>".
	// O CRM trata o texto como opaco; aqui só se confere a forma, sem imprimir o conteúdo.
	_, fragment, _ := strings.Cut(qr, "#")
	if parts := strings.Split(fragment, ","); len(parts) < 4 {
		t.Errorf("QR com formato inesperado (%d partes, %d caracteres)", len(parts), len(qr))
	}

	if _, body, _ := call(http.MethodGet, "/session/status/"+id); body != `{"success":false,"state":"UNPAIRED","message":"session_not_connected"}` {
		t.Errorf("status aguardando QR = %s", body)
	}
	status, _, header := call(http.MethodGet, "/session/qr/"+id+"/image")
	if status != 200 || header.Get("Content-Type") != "image/png" {
		t.Errorf("imagem do QR = %d %s", status, header.Get("Content-Type"))
	}
	req := httptest.NewRequest(http.MethodGet, "/session/qr/"+id+"/image", nil)
	req.Header.Set("x-api-key", "chave-de-teste")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if _, err := png.Decode(bytes.NewReader(rec.Body.Bytes())); err != nil {
		t.Errorf("imagem do QR não é PNG válido: %v", err)
	}

	// O webhook `qr` precisa ter chegado ao "CRM" com o x-api-key e o envelope do contrato.
	webhookDeadline := time.Now().Add(5 * time.Second)
	gotQRWebhook := false
	for time.Now().Before(webhookDeadline) && !gotQRWebhook {
		mu.Lock()
		for i, body := range received {
			var envelope struct {
				DataType  string `json:"dataType"`
				SessionID string `json:"sessionId"`
				Data      struct {
					QR string `json:"qr"`
				} `json:"data"`
			}
			if json.Unmarshal([]byte(body), &envelope) == nil && envelope.DataType == "qr" {
				gotQRWebhook = envelope.SessionID == id && envelope.Data.QR != "" && apiKeys[i] == "chave-de-teste"
			}
		}
		mu.Unlock()
		time.Sleep(100 * time.Millisecond)
	}
	if !gotQRWebhook {
		t.Error("webhook qr não chegou com sessionId, data.qr e x-api-key")
	}

	if _, body, _ := call(http.MethodGet, "/session/getSessions"); body != `{"success":true,"result":["`+id+`"]}` {
		t.Errorf("getSessions = %s", body)
	}
	if status, body, _ := call(http.MethodGet, "/session/terminate/"+id); status != 200 || body != `{"success":true,"message":"Logged out successfully"}` {
		t.Errorf("terminate = %d %s", status, body)
	}
	if _, body, _ := call(http.MethodGet, "/session/status/"+id); body != `{"success":false,"state":null,"message":"session_not_found"}` {
		t.Errorf("status após terminate = %s", body)
	}
	devices, err := st.Container.GetAllDevices(context.Background())
	if err != nil || len(devices) != 0 {
		t.Errorf("sessão não pareada não deixa device no banco: %d (%v)", len(devices), err)
	}
}
