// Package httpapi tem os tipos e utilitários que os handlers usam para declarar rotas e responder.
// Fica separado de internal/server para os pacotes de handlers não importarem o servidor (ciclo).
package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/rs/zerolog"

	"floume/wwebjs-whatsmeow/internal/config"
	"floume/wwebjs-whatsmeow/internal/session"
)

// NotSupportedMessage é a mensagem estável de recurso sem suporte. Ainda cita o Baileys de propósito:
// é contrato público da API desde antes do whatsmeow (decisão do cutover em docs/tecnicos/whatsmeow.md).
const NotSupportedMessage = "not_supported_by_baileys"

// SessionCheck diz qual validação de sessão a rota exige (espelho dos middlewares do Node).
type SessionCheck int

const (
	// SessionNone: rota sem :sessionId (ex.: /session/getSessions).
	SessionNone SessionCheck = iota
	// SessionName: só valida o formato do sessionId (sessionNameValidation), como as rotas /session/*.
	SessionName
	// SessionConnected: valida o formato e exige sessão conectada (sessionValidation), como /client, /chat, /message…
	SessionConnected
)

// Route declara uma rota. Path usa o padrão do net/http, relativo ao BASE_PATH: "/client/sendMessage/{sessionId}".
type Route struct {
	Method  string
	Path    string
	Handler http.HandlerFunc
	// Public dispensa o x-api-key (só /ping). O padrão é exigir a chave.
	Public bool
	// RateLimit aplica o limite por IP (RATE_LIMIT_MAX / RATE_LIMIT_WINDOW_MS).
	RateLimit bool
	Session   SessionCheck
}

// Deps é o que um módulo de rotas recebe para montar os seus handlers.
type Deps struct {
	Config   *config.Config
	Sessions *session.Manager
	Log      zerolog.Logger
}

// Module monta as rotas de um grupo (sessão, cliente, chat…). É chamado uma vez na subida do servidor,
// então também é o lugar de registrar hooks de evento (Deps.Sessions.OnEvent) e o serializador.
type Module func(Deps) []Route

type errorBody struct {
	Success bool   `json:"success"`
	Error   string `json:"error"`
	Message string `json:"message,omitempty"`
}

// WriteJSON responde com JSON e o status informado.
func WriteJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// SendError responde {success:false, error}. A mensagem de "não suportado" vira sempre 501, como no Node.
func SendError(w http.ResponseWriter, status int, message string) {
	if message == NotSupportedMessage {
		WriteJSON(w, http.StatusNotImplemented, errorBody{Error: NotSupportedMessage, Message: NotSupportedMessage})
		return
	}
	WriteJSON(w, status, errorBody{Error: message})
}

// SendNotSupported responde 501 not_supported_by_baileys.
func SendNotSupported(w http.ResponseWriter) {
	SendError(w, http.StatusNotImplemented, NotSupportedMessage)
}

// SessionID devolve o :sessionId da rota.
func SessionID(r *http.Request) string {
	return r.PathValue("sessionId")
}

// ErrBodyTooLarge: corpo acima do limite (MAX_ATTACHMENT_SIZE + 1 MB, como no express.json do Node).
var ErrBodyTooLarge = errors.New("request entity too large")

// DecodeJSON lê o corpo JSON em dst, com teto de tamanho. Corpo vazio não é erro (dst fica como está).
func DecodeJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) error {
	if r.Body == nil || r.ContentLength == 0 {
		return nil
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	err := json.NewDecoder(r.Body).Decode(dst)
	if err == nil {
		return nil
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return ErrBodyTooLarge
	}
	return err
}

// BodyLimit é o teto do corpo das requisições.
func BodyLimit(cfg *config.Config) int64 {
	return cfg.MaxAttachmentSize + 1000000
}
