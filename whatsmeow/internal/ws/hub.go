// Package ws espelha src/websocket.js: um "servidor" WebSocket por sessão em {BASE_PATH}/ws/{sessionId},
// que só envia o envelope {dataType, data, sessionId} e não recebe comandos.
package ws

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/rs/zerolog"

	"floume/wwebjs-whatsmeow/internal/webhook"
)

const (
	sendBuffer   = 256
	writeTimeout = 10 * time.Second
)

type client struct {
	conn *websocket.Conn
	send chan []byte
}

// Hub guarda as conexões WebSocket por sessão.
type Hub struct {
	enabled bool
	log     zerolog.Logger

	mu       sync.Mutex
	sessions map[string]map[*client]struct{}
}

// NewHub cria o hub. Com enabled=false (ENABLE_WEBSOCKET desligado) todas as operações são no-op.
func NewHub(enabled bool, log zerolog.Logger) *Hub {
	return &Hub{enabled: enabled, log: log, sessions: make(map[string]map[*client]struct{})}
}

// Enabled informa se o WebSocket está ligado.
func (h *Hub) Enabled() bool { return h.enabled }

// Init registra a sessão para aceitar conexões (initWebSocketServer). Chamar de novo não derruba ninguém.
func (h *Hub) Init(sessionID string) {
	if !h.enabled {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.sessions[sessionID]; !ok {
		h.sessions[sessionID] = make(map[*client]struct{})
	}
}

// Terminate fecha as conexões da sessão e para de aceitar novas (terminateWebSocketServer).
func (h *Hub) Terminate(sessionID string) {
	h.mu.Lock()
	clients := h.sessions[sessionID]
	delete(h.sessions, sessionID)
	h.mu.Unlock()
	for c := range clients {
		close(c.send)
		_ = c.conn.CloseNow()
	}
}

// Broadcast envia o envelope a todas as conexões da sessão (triggerWebSocket).
func (h *Hub) Broadcast(sessionID, dataType string, data any) {
	if !h.enabled {
		return
	}
	h.mu.Lock()
	clients := h.sessions[sessionID]
	if len(clients) == 0 {
		h.mu.Unlock()
		return
	}
	body, err := webhook.Encode(sessionID, dataType, data)
	if err != nil {
		h.mu.Unlock()
		h.log.Error().Err(err).Str("sessionId", sessionID).Str("dataType", dataType).Msg("Falha ao serializar evento do WebSocket")
		return
	}
	var slow []*client
	for c := range clients {
		select {
		case c.send <- body:
		default:
			slow = append(slow, c)
		}
	}
	for _, c := range slow {
		delete(clients, c)
		close(c.send)
	}
	h.mu.Unlock()
	for _, c := range slow {
		h.log.Warn().Str("sessionId", sessionID).Msg("Cliente WebSocket lento: conexão encerrada")
		_ = c.conn.CloseNow()
	}
}

// SessionFromPath extrai o sessionId de {basePath}/ws/{sessionId}. O Node monta o prefixo como
// `${basePath}/ws/`, o que com BASE_PATH="/" dá "//ws/": aqui as barras repetidas são toleradas.
func SessionFromPath(basePath, path string) (string, bool) {
	clean := collapseSlashes(path)
	prefix := collapseSlashes(strings.TrimSuffix(basePath, "/") + "/ws/")
	if !strings.HasPrefix(clean, prefix) {
		return "", false
	}
	parts := strings.Split(clean, "/")
	sessionID := parts[len(parts)-1]
	return sessionID, sessionID != ""
}

func collapseSlashes(s string) string {
	for strings.Contains(s, "//") {
		s = strings.ReplaceAll(s, "//", "/")
	}
	return s
}

// ServeSession faz o upgrade da requisição para a sessão informada. Sessão desconhecida não faz upgrade
// (o Node destrói o socket; aqui a resposta é 404).
func (h *Hub) ServeSession(w http.ResponseWriter, r *http.Request, sessionID string) {
	h.mu.Lock()
	_, known := h.sessions[sessionID]
	h.mu.Unlock()
	if !h.enabled || !known {
		http.NotFound(w, r)
		return
	}
	// O pacote ws do Node não confere Origin; mantém igual.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		h.log.Error().Err(err).Str("sessionId", sessionID).Msg("WebSocket connection error")
		return
	}
	c := &client{conn: conn, send: make(chan []byte, sendBuffer)}

	h.mu.Lock()
	clients, ok := h.sessions[sessionID]
	if !ok {
		h.mu.Unlock()
		_ = conn.CloseNow()
		return
	}
	clients[c] = struct{}{}
	h.mu.Unlock()
	h.log.Debug().Str("sessionId", sessionID).Msg("WebSocket connection established")

	// O cliente não manda comandos: CloseRead descarta o que chegar e cancela o contexto quando a conexão cai.
	ctx := conn.CloseRead(context.Background())
	for {
		select {
		case <-ctx.Done():
			h.remove(sessionID, c)
			_ = conn.CloseNow()
			h.log.Debug().Str("sessionId", sessionID).Msg("WebSocket connection closed")
			return
		case body, open := <-c.send:
			if !open {
				_ = conn.Close(websocket.StatusGoingAway, "session closed")
				return
			}
			writeCtx, cancel := context.WithTimeout(ctx, writeTimeout)
			err := conn.Write(writeCtx, websocket.MessageText, body)
			cancel()
			if err != nil {
				h.remove(sessionID, c)
				_ = conn.CloseNow()
				return
			}
		}
	}
}

func (h *Hub) remove(sessionID string, c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if clients, ok := h.sessions[sessionID]; ok {
		delete(clients, c)
	}
}
