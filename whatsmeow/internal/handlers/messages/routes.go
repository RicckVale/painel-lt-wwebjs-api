// Package messages tem as rotas de mensagens: envio, resposta, reação, edição, exclusão, encaminhamento,
// download de mídia e estado de digitação (espelho do que messageController.js, parte do
// clientController.js e do chatController.js fazem no Node). Uma rota por arquivo; a lógica fica em
// internal/messaging.
package messages

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/rs/zerolog"

	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/messaging"
	"floume/wwebjs-whatsmeow/internal/serialize"
)

// Service é a parte do motor de mensagens que as rotas usam. O *messaging.Service implementa;
// os testes usam um fake.
type Service interface {
	Send(ctx context.Context, sessionID string, req messaging.SendRequest) (*serialize.Message, error)
	Reply(ctx context.Context, sessionID, messageID string, req messaging.SendRequest) (*serialize.Message, error)
	React(ctx context.Context, sessionID, chatID, messageID, reaction string) error
	Edit(ctx context.Context, sessionID, chatID, messageID, text string) (*serialize.Message, error)
	Delete(ctx context.Context, sessionID, chatID, messageID string, everyone bool) error
	Forward(ctx context.Context, sessionID, chatID, messageID, destinationChatID string) (*serialize.Message, error)
	SetChatState(ctx context.Context, sessionID, chatID string, state messaging.ChatState) error
	Star(ctx context.Context, sessionID, chatID, messageID string, starred bool) error
	DownloadMedia(ctx context.Context, sessionID, chatID, messageID string) (*messaging.DownloadedMedia, error)
	Get(ctx context.Context, sessionID, chatID, messageID string) (*serialize.Message, error)
	Quoted(ctx context.Context, sessionID, chatID, messageID string) (*serialize.Message, error)
	Author(ctx context.Context, sessionID, chatID, messageID string) (*messaging.Contact, error)
}

// Options são os limites aplicados pelas rotas.
type Options struct {
	// BodyLimit é o teto do corpo das requisições.
	BodyLimit int64
	// Timeout limita as operações simples; envios com mídia ganham uploadExtra a mais.
	Timeout time.Duration
}

const (
	defaultTimeout = 60 * time.Second
	// Envio com mídia inclui baixar a URL e subir o arquivo ao WhatsApp.
	uploadExtra = 2 * time.Minute
)

type handler struct {
	svc  Service
	log  zerolog.Logger
	opts Options
}

// Routes monta as rotas de mensagens e liga o motor de mensagens ao núcleo (serializador completo e
// hook de eventos). Sem a tabela de mensagens o serviço não pode atender: a subida falha.
func Routes(deps httpapi.Deps) []httpapi.Route {
	svc, err := messaging.Shared(deps.Sessions, deps.Log)
	if err != nil {
		panic("rotas de mensagens: " + err.Error())
	}
	return RoutesFor(svc, deps.Log, Options{BodyLimit: httpapi.BodyLimit(deps.Config), Timeout: deps.Config.DefaultQueryTimeout})
}

// RoutesFor monta as rotas sobre qualquer Service (usado nos testes).
func RoutesFor(svc Service, log zerolog.Logger, opts Options) []httpapi.Route {
	if opts.Timeout <= 0 {
		opts.Timeout = defaultTimeout
	}
	h := &handler{svc: svc, log: log, opts: opts}
	routes := []httpapi.Route{
		h.sendMessageRoute(),
		h.replyRoute(),
		h.reactRoute(),
		h.editRoute(),
		h.deleteRoute(),
		h.forwardRoute(),
		h.downloadMediaRoute(),
		h.downloadMediaAsDataRoute(),
		h.sendStateTypingRoute(),
		h.sendStateRecordingRoute(),
		h.clearStateRoute(),
		h.starRoute(),
		h.unstarRoute(),
		h.getClassInfoRoute(),
		h.getQuotedMessageRoute(),
		h.getContactRoute(),
		h.getGroupMentionsRoute(),
	}
	routes = append(routes, notSupportedRoutes()...)
	// /chat/sendSeen e /client/sendSeen ficam no módulo de conversas (internal/handlers/chat), que além do
	// recibo zera o contador de não lidas da lista. Cada rota é registrada por um módulo só.
	return routes
}

// post declara uma rota POST que exige sessão conectada, como todas as de /client, /chat e /message.
func post(path string, fn http.HandlerFunc) httpapi.Route {
	return httpapi.Route{Method: http.MethodPost, Path: path, Handler: fn, Session: httpapi.SessionConnected}
}

// decode lê o corpo JSON. Em caso de erro já responde e devolve false.
func (h *handler) decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	err := httpapi.DecodeJSON(w, r, h.opts.BodyLimit, dst)
	switch {
	case err == nil:
		return true
	case errors.Is(err, httpapi.ErrBodyTooLarge):
		httpapi.SendError(w, http.StatusRequestEntityTooLarge, httpapi.ErrBodyTooLarge.Error())
	default:
		httpapi.SendError(w, http.StatusBadRequest, "invalid request body")
	}
	return false
}

// fail responde o erro do motor com a mensagem curta dele. Erro inesperado vira 500 genérico, com o
// detalhe só no log.
func (h *handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	var known *messaging.Error
	if errors.As(err, &known) {
		httpapi.SendError(w, known.Status, known.Message)
		return
	}
	h.log.Error().Err(err).Str("sessionId", httpapi.SessionID(r)).Str("path", r.URL.Path).Msg("Erro inesperado na rota de mensagens")
	httpapi.SendError(w, http.StatusInternalServerError, "internal_error")
}

func (h *handler) context(r *http.Request, extra time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), h.opts.Timeout+extra)
}

// messageRef é o par que identifica uma mensagem nas rotas /message/*.
type messageRef struct {
	ChatID    string `json:"chatId"`
	MessageID string `json:"messageId"`
}

type resultResponse struct {
	Success bool `json:"success"`
	Result  any  `json:"result"`
}

func writeResult(w http.ResponseWriter, result any) {
	httpapi.WriteJSON(w, http.StatusOK, resultResponse{Success: true, Result: result})
}
