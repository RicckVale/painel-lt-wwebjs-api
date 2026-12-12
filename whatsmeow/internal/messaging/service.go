// Package messaging é o motor de mensagens do serviço: recebe os eventos do whatsmeow e publica os
// webhooks de mensagem do contrato, e executa os envios que as rotas pedem.
//
// Liga-se ao núcleo pelos dois pontos de extensão do session.Manager: SetSerializer (o núcleo publica
// `message`, `message_create` e `message_ack` com o que este pacote serializa) e OnEvent (reação, edição,
// revogação, webhook `media` e histórico). Nada aqui fala com o WhatsApp diretamente: tudo passa pela
// interface WAClient, que o *whatsmeow.Client satisfaz e os testes substituem por um fake.
package messaging

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	waEvents "go.mau.fi/whatsmeow/types/events"

	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/media"
	"floume/wwebjs-whatsmeow/internal/msgstore"
	"floume/wwebjs-whatsmeow/internal/serialize"
)

// WAClient é a parte do *whatsmeow.Client que o motor de mensagens usa.
type WAClient interface {
	SendMessage(ctx context.Context, to types.JID, message *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error)
	Upload(ctx context.Context, plaintext []byte, appInfo whatsmeow.MediaType) (whatsmeow.UploadResponse, error)
	Download(ctx context.Context, msg whatsmeow.DownloadableMessage) ([]byte, error)
	MarkRead(ctx context.Context, ids []types.MessageID, timestamp time.Time, chat, sender types.JID, receiptTypeExtra ...types.ReceiptType) error
	SendChatPresence(ctx context.Context, jid types.JID, state types.ChatPresence, media types.ChatPresenceMedia) error
	SendAppState(ctx context.Context, patch appstate.PatchInfo) error
	BuildReaction(chat, sender types.JID, id types.MessageID, reaction string) *waE2E.Message
	BuildRevoke(chat, sender types.JID, id types.MessageID) *waE2E.Message
	BuildEdit(chat types.JID, id types.MessageID, newContent *waE2E.Message) *waE2E.Message
	BuildPollCreation(name string, optionNames []string, selectableOptionCount int) *waE2E.Message
	ParseWebMessage(chatJID types.JID, webMsg *waWeb.WebMessageInfo) (*waEvents.Message, error)
}

// Session é o que o motor precisa de uma sessão conectada.
type Session struct {
	ID string
	// Me é o telefone da conta pareada; MeLID, o LID da mesma conta (pode ser vazio).
	Me     types.JID
	MeLID  types.JID
	Client WAClient
	// Resolver troca LID por telefone (LID store). Pode ser nil.
	Resolver serialize.Resolver
	// ContactName devolve o nome salvo do contato, ou "". Pode ser nil.
	ContactName func(types.JID) string
	// Publish envia um evento desta sessão ao webhook e ao WebSocket.
	Publish func(dataType string, data any)
}

// Context devolve o contexto de serialização da sessão.
func (s *Session) Context() serialize.Context {
	return serialize.Context{Me: s.Me.ToNonAD(), MeLID: s.MeLID.ToNonAD(), Resolver: s.Resolver}
}

// Account é o telefone da conta, usado para separar mensagens de contas diferentes na mesma sessão.
func (s *Session) Account() string { return s.Me.User }

// SessionProvider localiza sessões em memória.
type SessionProvider interface {
	Session(sessionID string) (*Session, bool)
	// SessionByAccount acha a sessão pela conta pareada (o serializador do núcleo só recebe o JID).
	SessionByAccount(me types.JID) (*Session, bool)
}

// Config são os ajustes do motor (vêm das variáveis de ambiente do serviço).
type Config struct {
	// MaxAttachmentSize limita a mídia baixada por URL e a que vira webhook `media`.
	MaxAttachmentSize int64
	// HistoryWebhookMaxAgeSeconds: idade máxima da mensagem de histórico que vira webhook (0 = nunca; -1 = sem limite).
	HistoryWebhookMaxAgeSeconds int
	// HistoryReadyDebounce: silêncio depois do último lote de histórico até sair o `history_ready`.
	HistoryReadyDebounce time.Duration
	// QueryTimeout limita cada operação em segundo plano (download de mídia do webhook).
	QueryTimeout time.Duration
	// MediaEnabled diz se o webhook `media` está ligado (DISABLED_CALLBACKS). nil = ligado.
	MediaEnabled func() bool
	// Now é o relógio; nil = time.Now.
	Now func() time.Time
}

const (
	maxMediaDownloads  = 4
	defaultQueryTimout = 60 * time.Second
)

// Service é o motor de mensagens.
type Service struct {
	cfg      Config
	store    *msgstore.Store
	sessions SessionProvider
	log      zerolog.Logger
	fetch    *http.Client

	// decisions liga a chamada do serializador (feita pelo núcleo) ao hook do mesmo evento.
	decisions sync.Map
	mediaSem  chan struct{}
	// mediaGone lembra downloads que voltaram 403/404/410 (media_negcache.go).
	mediaGone mediaNegativeCache

	historyMu      sync.Mutex
	historyBatches map[string]*historyBatch
	historyLocks   map[string]*sync.Mutex

	// async roda trabalho em segundo plano; os testes trocam por execução direta.
	async func(func())

	// Integração com o chatstore (integration.go).
	hooksMu         sync.Mutex
	ownHooks        []func(sessionID string, evt *waEvents.Message)
	historyReadyOff atomic.Bool
}

// New cria o motor.
func New(cfg Config, store *msgstore.Store, sessions SessionProvider, log zerolog.Logger) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.QueryTimeout <= 0 {
		cfg.QueryTimeout = defaultQueryTimout
	}
	return &Service{
		cfg: cfg, store: store, sessions: sessions, log: log,
		fetch:          media.NewFetchClient(),
		mediaSem:       make(chan struct{}, maxMediaDownloads),
		historyBatches: make(map[string]*historyBatch),
		historyLocks:   make(map[string]*sync.Mutex),
		async:          func(f func()) { go f() },
	}
}

// Error é um erro com a resposta HTTP que a rota deve dar. A mensagem é curta e segura para o cliente;
// o detalhe técnico fica só no log.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return e.Message }

func newError(status int, message string) *Error { return &Error{Status: status, Message: message} }

// Os status seguem o Node: "não encontrado" de mensagem é 500 porque 404 nas rotas do serviço significa
// sessão inexistente (session_not_found) e o CRM reage a isso.
var (
	ErrSessionNotFound    = newError(http.StatusNotFound, "session_not_found")
	ErrChatIDRequired     = newError(http.StatusBadRequest, "chatId is required")
	ErrInvalidChatID      = newError(http.StatusBadRequest, "invalid chatId")
	ErrChatNotFound       = newError(http.StatusNotFound, "Chat not Found")
	ErrNotSupported       = newError(http.StatusNotImplemented, httpapi.NotSupportedMessage)
	ErrInvalidContentType = newError(http.StatusBadRequest, "invalid contentType")
	ErrInvalidContent     = newError(http.StatusBadRequest, "invalid content")
	ErrInvalidOptions     = newError(http.StatusBadRequest, "invalid options")
	ErrInvalidMedia       = newError(http.StatusBadRequest, "invalid media options")
	ErrStickerNeedsWebp   = newError(http.StatusBadRequest, "sticker media must be image/webp")
	ErrInvalidMediaURL    = newError(http.StatusBadRequest, "invalid media url")
	ErrInvalidURLProtocol = newError(http.StatusBadRequest, "invalid media url protocol")
	ErrMediaTooLarge      = newError(http.StatusRequestEntityTooLarge, "media too large")
	ErrMediaURLFailed     = newError(http.StatusBadGateway, "media_url_download_failed")
	ErrMessageIDRequired  = newError(http.StatusBadRequest, "messageId is required")
	ErrMessageNotFound    = newError(http.StatusInternalServerError, "Message not found")
	ErrMediaNotFound      = newError(http.StatusInternalServerError, "Message media not found")
	ErrNotOwnMessage      = newError(http.StatusBadRequest, "only own messages can be edited")
	ErrSendFailed         = newError(http.StatusInternalServerError, "message_send_failed")
	ErrUploadFailed       = newError(http.StatusInternalServerError, "media_upload_failed")
	ErrDownloadFailed     = newError(http.StatusInternalServerError, "media_download_failed")
	ErrOperationFailed    = newError(http.StatusInternalServerError, "operation_failed")
)

func chatIDError(err error) *Error {
	switch {
	case errors.Is(err, serialize.ErrChatIDRequired):
		return ErrChatIDRequired
	case errors.Is(err, serialize.ErrChannelNotSupported):
		return ErrNotSupported
	default:
		return ErrInvalidChatID
	}
}

func (s *Service) session(sessionID string) (*Session, *Error) {
	sess, ok := s.sessions.Session(sessionID)
	if !ok || sess.Client == nil {
		return nil, ErrSessionNotFound
	}
	return sess, nil
}

// record monta o registro de armazenamento da mensagem.
func record(sess *Session, src serialize.Source, ack int) msgstore.Record {
	return msgstore.Record{SessionID: sess.ID, Account: sess.Account(), ChatID: src.Remote(sess.Context()), Source: src, Ack: ack}
}

// serializeRecord serializa uma mensagem guardada, com o ack gravado.
func serializeRecord(sess *Session, rec *msgstore.Record) *serialize.Message {
	msg := serialize.Serialize(rec.Source, sess.Context(), rec.Ack)
	if rec.Revoked {
		msg.Type, msg.Data.Type = serialize.TypeRevoked, serialize.TypeRevoked
	}
	return msg
}

// lookup acha a mensagem guardada pelo id que a API recebe.
func (s *Service) lookup(ctx context.Context, sess *Session, chatID, messageID string) (*msgstore.Record, *Error) {
	if serialize.ParseMessageID(messageID).ID == "" {
		return nil, ErrMessageIDRequired
	}
	rec, err := s.store.Lookup(ctx, sess.ID, chatID, messageID)
	if err != nil {
		s.log.Error().Err(err).Str("sessionId", sess.ID).Msg("Falha ao ler mensagem do armazenamento")
		return nil, ErrOperationFailed
	}
	if rec == nil {
		return nil, ErrMessageNotFound
	}
	return rec, nil
}

func (s *Service) now() time.Time { return s.cfg.Now() }
