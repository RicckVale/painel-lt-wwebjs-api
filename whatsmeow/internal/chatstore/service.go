// Package chatstore é o armazenamento local de conversas e mensagens recentes do serviço Go
// (equivalente a src/baileys/store.js + a parte de histórico de src/baileys/client.js).
//
// O whatsmeow não guarda conversas nem mensagens: /client/getChats e /chat/fetchMessages leem daqui.
// As tabelas floume_chats e floume_messages ficam no mesmo SQLite do serviço. Contatos e o mapa
// LID → telefone NÃO são duplicados: vêm do store do próprio whatsmeow (Directory).
//
// O pacote se alimenta sozinho pelos eventos do whatsmeow (HandleEvent, plugado em For) e publica os
// eventos de conversa do contrato: unread_count, chat_archived, chat_muted/unmuted, chat_pinned/unpinned,
// group_join/leave/admin_changed e history_ready.
package chatstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	waEvents "go.mau.fi/whatsmeow/types/events"

	"floume/wwebjs-whatsmeow/internal/config"
	"floume/wwebjs-whatsmeow/internal/events"
)

var (
	// ErrSessionNotFound: a sessão não está em memória.
	ErrSessionNotFound = errors.New("session_not_found")
	// ErrChatNotFound: o id não tem forma de conversa ou o grupo não existe para esta conta.
	ErrChatNotFound = errors.New("Chat not Found")
	// ErrNotSupported: recurso sem suporte (canal tratado como conversa, por exemplo).
	ErrNotSupported = errors.New("not_supported_by_baileys")
	// ErrHistoryNotConnected: pedido de histórico com a sessão fora do ar.
	ErrHistoryNotConnected = errors.New("history_sync_not_connected")
)

// Directory é a leitura de contatos e do mapa LID ↔ telefone (store do whatsmeow em produção).
type Directory interface {
	PNForLID(ctx context.Context, lid types.JID) (types.JID, bool)
	LIDForPN(ctx context.Context, pn types.JID) (types.JID, bool)
	Contact(ctx context.Context, user types.JID) types.ContactInfo
	AllContacts(ctx context.Context) map[types.JID]types.ContactInfo
}

// Client é a parte do *whatsmeow.Client que o store usa. As assinaturas são as do whatsmeow.
type Client interface {
	ParseWebMessage(chatJID types.JID, webMsg *waWeb.WebMessageInfo) (*waEvents.Message, error)
	BuildHistorySyncRequest(lastKnownMessageInfo *types.MessageInfo, count int) *waE2E.Message
	SendPeerMessage(ctx context.Context, message *waE2E.Message) (whatsmeow.SendResponse, error)
	GetGroupInfo(ctx context.Context, jid types.JID) (*types.GroupInfo, error)
}

// SessionContext é o que o store precisa de uma sessão: identidade, publicação de eventos, contatos e cliente.
type SessionContext interface {
	SessionID() string
	// Me é o JID da conta pareada (vazio antes do pareamento).
	Me() types.JID
	Connected() bool
	Publish(dataType string, data any)
	Directory
	Client
}

// Sessions resolve a sessão em memória pelo id.
type Sessions interface {
	Lookup(sessionID string) (SessionContext, bool)
}

// Service reúne o store e as regras de conversa, histórico e contatos.
type Service struct {
	db       *sql.DB
	cfg      *config.Config
	log      zerolog.Logger
	sessions Sessions
	now      func() time.Time

	// Espera pela resposta do celular ao pedido de histórico e cooldown entre pedidos (30 min, como no Node).
	historyCooldown time.Duration
	// Teto global por sessão de pedidos HISTORY_SYNC_ON_DEMAND ao celular: cada um sai com push high_force e
	// acorda o aparelho. historyMinGap é o intervalo mínimo entre dois pedidos; historyHourlyMax, o máximo por hora.
	historyMinGap    time.Duration
	historyHourlyMax int

	mu         sync.Mutex
	serializer events.MessageSerializer
	states     map[string]*sessionState

	// historyMessagesOff: o `message` do histórico sai pelo motor de mensagens (ver Link).
	historyMessagesOff atomic.Bool
}

// sessionState é o estado em memória de uma sessão: lote do history_ready, pedidos de histórico e caches.
type sessionState struct {
	mu sync.Mutex

	batch      *historyBatch
	batchTimer *time.Timer
	// firstHistory: o próximo bloco de histórico é o primeiro depois do pareamento (isLatest do Baileys).
	firstHistory bool

	waiters        []*onDemandWaiter
	cooldownOlder  map[string]time.Time
	cooldownLatest map[string]time.Time
	// peerRequests guarda o horário dos pedidos de histórico enviados na última hora (janela deslizante).
	peerRequests []time.Time

	groups   map[string]groupCacheEntry
	numberID map[string]numberIDEntry
}

type groupCacheEntry struct {
	info *types.GroupInfo
	at   time.Time
}

type numberIDEntry struct {
	jid       types.JID
	found     bool
	expiresAt time.Time
}

// New cria as tabelas (se faltarem) e devolve o serviço.
func New(ctx context.Context, db *sql.DB, cfg *config.Config, log zerolog.Logger, sessions Sessions) (*Service, error) {
	if _, err := db.ExecContext(ctx, schema); err != nil {
		return nil, fmt.Errorf("criar tabelas de conversas e mensagens: %w", err)
	}
	return &Service{
		db:               db,
		cfg:              cfg,
		log:              log,
		sessions:         sessions,
		now:              time.Now,
		historyCooldown:  30 * time.Minute,
		historyMinGap:    10 * time.Second,
		historyHourlyMax: 20,
		serializer:       events.BasicSerializer{},
		states:           make(map[string]*sessionState),
	}, nil
}

// WithClock troca o relógio do serviço (testes: silêncio que expira, janela de idade, cooldown).
func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

// SetSerializer troca o serializador usado para devolver mensagens guardadas (fetchMessages, lastMessage,
// searchMessages) e para publicar as mensagens novas do histórico. A fatia de mensagens deve chamar isto
// junto com session.Manager.SetSerializer, para as duas saídas terem o mesmo formato.
func (s *Service) SetSerializer(serializer events.MessageSerializer) {
	if serializer == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.serializer = serializer
}

// DisableHistoryMessages deixa o webhook `message`/`message_create` das mensagens novas do histórico para
// outro publicador (o motor de mensagens, que também manda o `media`). O histórico continua gravado aqui
// e o history_ready continua saindo daqui.
func (s *Service) DisableHistoryMessages() {
	s.historyMessagesOff.Store(true)
}

func (s *Service) currentSerializer() events.MessageSerializer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.serializer
}

func (s *Service) state(sessionID string) *sessionState {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.states[sessionID]
	if !ok {
		st = &sessionState{
			cooldownOlder:  make(map[string]time.Time),
			cooldownLatest: make(map[string]time.Time),
			groups:         make(map[string]groupCacheEntry),
			numberID:       make(map[string]numberIDEntry),
		}
		s.states[sessionID] = st
	}
	return st
}

func (s *Service) session(sessionID string) (SessionContext, error) {
	sc, ok := s.sessions.Lookup(sessionID)
	if !ok {
		return nil, ErrSessionNotFound
	}
	return sc, nil
}

// PurgeSession apaga conversas, mensagens e o estado em memória da sessão. Chamado quando a sessão é
// desvinculada ou pareada de novo: o histórico antigo não vale para a credencial nova.
func (s *Service) PurgeSession(ctx context.Context, sessionID string) error {
	s.mu.Lock()
	st := s.states[sessionID]
	delete(s.states, sessionID)
	s.mu.Unlock()
	if st != nil {
		st.mu.Lock()
		if st.batchTimer != nil {
			st.batchTimer.Stop()
		}
		for _, w := range st.waiters {
			w.resolve(nil)
		}
		st.mu.Unlock()
	}
	return deleteSessionRows(ctx, s.db, sessionID)
}

// withTx roda fn em uma transação.
func (s *Service) withTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// canonicalChat resolve o JID para o id de conversa do Floume e, se uma conversa que nasceu com o LID
// acabou de ganhar telefone, passa a conversa e as mensagens para o id do telefone.
func (s *Service) canonicalChat(ctx context.Context, sc SessionContext, primary, alt types.JID) (types.JID, string) {
	canonical := canonicalJID(ctx, sc, primary, alt)
	chatID := chatIDOf(canonical)
	primary = primary.ToNonAD()
	if primary.Server == types.HiddenUserServer && canonical != primary {
		lidID := chatIDOf(primary)
		if exists, err := chatExists(ctx, s.db, sc.SessionID(), lidID); err == nil && exists {
			if err := moveChat(ctx, s.db, sc.SessionID(), lidID, chatID); err != nil {
				s.log.Warn().Err(err).Str("sessionId", sc.SessionID()).Msg("Falha ao migrar conversa de LID para telefone")
			}
		}
	}
	return canonical, chatID
}

// ResolveChatID valida o id informado pelo CRM e devolve o JID canônico (telefone quando o LID é
// conhecido) e o id de conversa correspondente. Só aceita pessoa, LID e grupo: canal é ErrNotSupported.
func (s *Service) ResolveChatID(ctx context.Context, sessionID, id string) (types.JID, string, error) {
	sc, err := s.session(sessionID)
	if err != nil {
		return types.EmptyJID, "", err
	}
	parsed, ok := ParseChatID(id)
	if !ok {
		return types.EmptyJID, "", ErrChatNotFound
	}
	if IsNewsletterJID(parsed) {
		return types.EmptyJID, "", ErrNotSupported
	}
	if !isStoredChat(parsed) {
		return types.EmptyJID, "", ErrChatNotFound
	}
	canonical, chatID := s.canonicalChat(ctx, sc, parsed, types.EmptyJID)
	return canonical, chatID, nil
}
