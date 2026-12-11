// Package session cuida do ciclo de vida das sessões WhatsApp sobre o whatsmeow.
// É o equivalente Go de src/sessions.js + a parte de conexão de src/baileys/client.js:
// mapa sessionId → Session, trava por sessão, start/stop/restart/terminate, estado, QR e pareamento por código.
package session

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCompanionReg"
	wastore "go.mau.fi/whatsmeow/store"
	"google.golang.org/protobuf/proto"

	"floume/wwebjs-whatsmeow/internal/config"
	"floume/wwebjs-whatsmeow/internal/events"
	"floume/wwebjs-whatsmeow/internal/store"
)

// State é o estado da sessão, com os mesmos valores que o BaileysClient devolvia em getStateSync.
type State string

const (
	StateStarting  State = "STARTING"  // sem pareamento, conectando (ainda sem QR)
	StateUnpaired  State = "UNPAIRED"  // QR disponível, ou sessão encerrada por logout/bloqueio
	StateOpening   State = "OPENING"   // pareada, conectando ou reconectando
	StateConnected State = "CONNECTED" // pronta para uso
	StateConflict  State = "CONFLICT"  // outra conexão assumiu a mesma credencial
)

// Mensagens de status do contrato (seção 1.1).
const (
	MsgSessionNotFound     = "session_not_found"
	MsgSessionNotConnected = "session_not_connected"
	MsgSessionConnected    = "session_connected"
)

var (
	// ErrSessionNotFound: a sessão não está em memória.
	ErrSessionNotFound = errors.New(MsgSessionNotFound)
	// ErrPhoneRequired: pareamento por código sem telefone.
	ErrPhoneRequired = errors.New("phoneNumber is required")
	// ErrAlreadyPaired: pedir código de pareamento com a sessão já pareada.
	ErrAlreadyPaired = errors.New("session already paired")
	// ErrNotReady: o socket ainda não abriu para aceitar o pedido de código.
	ErrNotReady = errors.New("session_not_ready")
)

// Validation é o corpo de GET /session/status/:id ({success, state, message}).
type Validation struct {
	Success bool    `json:"success"`
	State   *string `json:"state"`
	Message string  `json:"message"`
}

// StartOutcome diz o que o start encontrou.
type StartOutcome int

const (
	// StartStarted: sessão criada, conexão em segundo plano.
	StartStarted StartOutcome = iota
	// StartInProgress: a sessão já existe e ainda não conectou.
	StartInProgress
	// StartAlreadyConnected: a sessão já existe e está conectada.
	StartAlreadyConnected
)

// WSHub é a parte do hub de WebSocket que o Manager usa.
type WSHub interface {
	Init(sessionID string)
	Terminate(sessionID string)
}

// EventHook recebe todos os eventos do whatsmeow de uma sessão, depois do tratamento do núcleo.
// É por aqui que as próximas fatias (mensagens, chats, contatos, grupos) alimentam os seus stores.
type EventHook func(sess *Session, evt any)

// Options reúne as dependências do Manager.
type Options struct {
	Config    *config.Config
	Store     *store.Store
	Publisher *events.Publisher
	Hub       WSHub
	Log       zerolog.Logger
}

// Manager guarda as sessões em memória.
type Manager struct {
	cfg   *config.Config
	store *store.Store
	pub   *events.Publisher
	hub   WSHub
	log   zerolog.Logger

	rootCtx    context.Context
	rootCancel context.CancelFunc

	mu       sync.Mutex
	sessions map[string]*Session
	locks    map[string]*sync.Mutex

	extMu      sync.RWMutex
	hooks      []EventHook
	serializer events.MessageSerializer

	// connect inicia a conexão da sessão; trocado nos testes para não abrir socket com o WhatsApp.
	connect func(*Session)
}

var deviceIdentityOnce sync.Once

// configureDeviceIdentity define como o aparelho aparece em "Dispositivos conectados".
// Mesmo perfil que o Baileys usava (Chrome em Mac OS), que é o que o pareamento por código espera.
func configureDeviceIdentity() {
	deviceIdentityOnce.Do(func() {
		wastore.DeviceProps.Os = proto.String("Mac OS")
		wastore.DeviceProps.PlatformType = waCompanionReg.DeviceProps_CHROME.Enum()
	})
}

// NewManager cria o Manager. Nenhuma sessão é iniciada aqui: veja Restore.
func NewManager(opts Options) *Manager {
	configureDeviceIdentity()
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		cfg:        opts.Config,
		store:      opts.Store,
		pub:        opts.Publisher,
		hub:        opts.Hub,
		log:        opts.Log,
		rootCtx:    ctx,
		rootCancel: cancel,
		sessions:   make(map[string]*Session),
		locks:      make(map[string]*sync.Mutex),
		serializer: events.BasicSerializer{},
	}
	m.connect = func(s *Session) { go s.connectLoop() }
	return m
}

// OnEvent registra um hook de eventos do whatsmeow. Chamar antes de iniciar sessões (na montagem das rotas).
func (m *Manager) OnEvent(hook EventHook) {
	m.extMu.Lock()
	defer m.extMu.Unlock()
	m.hooks = append(m.hooks, hook)
}

// SetSerializer troca o serializador de mensagens (a fatia de mensagens instala o completo).
func (m *Manager) SetSerializer(s events.MessageSerializer) {
	m.extMu.Lock()
	defer m.extMu.Unlock()
	m.serializer = s
}

func (m *Manager) currentSerializer() events.MessageSerializer {
	m.extMu.RLock()
	defer m.extMu.RUnlock()
	return m.serializer
}

func (m *Manager) currentHooks() []EventHook {
	m.extMu.RLock()
	defer m.extMu.RUnlock()
	return m.hooks
}

// Config devolve a configuração do serviço.
func (m *Manager) Config() *config.Config { return m.cfg }

// Publisher devolve o publicador de eventos (webhook + WebSocket).
func (m *Manager) Publisher() *events.Publisher { return m.pub }

// Store devolve o banco do serviço.
func (m *Manager) Store() *store.Store { return m.store }

func (m *Manager) lockFor(sessionID string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	lock, ok := m.locks[sessionID]
	if !ok {
		lock = &sync.Mutex{}
		m.locks[sessionID] = lock
	}
	return lock
}

// Get devolve a sessão em memória.
func (m *Manager) Get(sessionID string) (*Session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[sessionID]
	return s, ok
}

// Client devolve o cliente whatsmeow da sessão, para os handlers das próximas fatias.
func (m *Manager) Client(sessionID string) (*whatsmeow.Client, bool) {
	s, ok := m.Get(sessionID)
	if !ok {
		return nil, false
	}
	return s.client, true
}

// IDs lista as sessões em memória (GET /session/getSessions).
func (m *Manager) IDs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]string, 0, len(m.sessions))
	for id := range m.sessions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// removeIfCurrent tira a sessão do mapa só se ela ainda for a registrada para o id.
func (m *Manager) removeIfCurrent(s *Session) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions[s.ID] != s {
		return false
	}
	delete(m.sessions, s.ID)
	return true
}

// Validate devolve o status da sessão com as mesmas strings do validateSession do Node.
func (m *Manager) Validate(sessionID string) Validation {
	s, ok := m.Get(sessionID)
	if !ok {
		return Validation{Success: false, State: nil, Message: MsgSessionNotFound}
	}
	state := string(s.State())
	if state != string(StateConnected) {
		return Validation{Success: false, State: &state, Message: MsgSessionNotConnected}
	}
	return Validation{Success: true, State: &state, Message: MsgSessionConnected}
}

// QR devolve o último QR da sessão. exists=false quando a sessão não está em memória.
func (m *Manager) QR(sessionID string) (qr string, exists bool) {
	s, ok := m.Get(sessionID)
	if !ok {
		return "", false
	}
	return s.QR(), true
}

// Start cria a sessão e devolve na hora: a conexão e o QR chegam depois, em segundo plano.
func (m *Manager) Start(ctx context.Context, sessionID string) (StartOutcome, error) {
	lock := m.lockFor(sessionID)
	lock.Lock()
	defer lock.Unlock()
	return m.startLocked(ctx, sessionID)
}

func (m *Manager) startLocked(ctx context.Context, sessionID string) (StartOutcome, error) {
	if existing, ok := m.Get(sessionID); ok {
		if !existing.dead() {
			if existing.State() == StateConnected {
				return StartAlreadyConnected, nil
			}
			return StartInProgress, nil
		}
		// Sessão morta (logout, conflito, bloqueio): descarta e cria outra no lugar.
		m.removeIfCurrent(existing)
		existing.destroy()
	}

	device, err := m.store.Device(ctx, sessionID)
	if err != nil {
		return StartStarted, fmt.Errorf("carregar credencial da sessão: %w", err)
	}
	paired := device != nil
	if !paired {
		device = m.store.NewDevice()
	}

	m.log.Info().Str("sessionId", sessionID).Bool("paired", paired).Msg("Session is being initiated")
	s := newSession(m, sessionID, device, paired)
	m.mu.Lock()
	m.sessions[sessionID] = s
	m.mu.Unlock()
	m.hub.Init(sessionID)
	m.connect(s)
	return StartStarted, nil
}

// Stop para a sessão sem logout: a credencial fica no banco e o próximo start reconecta sem QR.
func (m *Manager) Stop(sessionID string) error {
	lock := m.lockFor(sessionID)
	lock.Lock()
	defer lock.Unlock()
	m.stopLocked(sessionID)
	return nil
}

func (m *Manager) stopLocked(sessionID string) bool {
	s, ok := m.Get(sessionID)
	if !ok {
		return false
	}
	m.removeIfCurrent(s)
	m.hub.Terminate(sessionID)
	s.destroy()
	return true
}

// Restart para e sobe a sessão de novo, mantendo a credencial. Sessão que não existe não é criada.
func (m *Manager) Restart(ctx context.Context, sessionID string) error {
	lock := m.lockFor(sessionID)
	lock.Lock()
	defer lock.Unlock()
	if !m.stopLocked(sessionID) {
		return nil
	}
	_, err := m.startLocked(ctx, sessionID)
	return err
}

// Terminate faz logout (quando conectada) e apaga a credencial da sessão.
// existed=false quando não havia sessão em memória: só a credencial salva é removida.
//
// Se o logout no WhatsApp falhar, nada é apagado e o erro volta para quem chamou (decisão do contrato:
// apagar sem unlink deixa o celular com um aparelho fantasma).
func (m *Manager) Terminate(ctx context.Context, sessionID string) (existed bool, err error) {
	lock := m.lockFor(sessionID)
	lock.Lock()
	defer lock.Unlock()

	s, ok := m.Get(sessionID)
	if !ok {
		return false, m.store.RemoveSessionData(ctx, sessionID)
	}

	if s.State() == StateConnected && s.client.IsLoggedIn() {
		m.log.Info().Str("sessionId", sessionID).Msg("Logging out session")
		// Logout envia o unlink, desconecta e apaga o device do sqlstore.
		if err := s.client.Logout(ctx); err != nil {
			return true, fmt.Errorf("logout no WhatsApp falhou: %w", err)
		}
		m.removeIfCurrent(s)
		m.hub.Terminate(sessionID)
		s.destroy()
		return true, m.store.DeleteSession(ctx, sessionID)
	}

	m.log.Info().Str("sessionId", sessionID).Msg("Destroying session")
	m.removeIfCurrent(s)
	m.hub.Terminate(sessionID)
	s.destroy()
	if s.client.Store.ID != nil && !s.client.Store.Deleted {
		if err := s.client.Store.Delete(ctx); err != nil {
			return true, fmt.Errorf("apagar credencial: %w", err)
		}
	}
	return true, m.store.RemoveSessionData(ctx, sessionID)
}

// Flush encerra sessões em lote. Com onlyInactive, preserva as conectadas, as pareadas que estão
// reconectando e as credenciais pareadas sem sessão em memória (mesma regra do flushSessions do Node).
func (m *Manager) Flush(ctx context.Context, onlyInactive bool) error {
	ids := make(map[string]struct{})
	for _, id := range m.IDs() {
		ids[id] = struct{}{}
	}
	records, err := m.store.Sessions(ctx)
	if err != nil {
		return err
	}
	for _, record := range records {
		ids[record.SessionID] = struct{}{}
	}

	var flushed, skipped int
	for id := range ids {
		if onlyInactive {
			s, inMemory := m.Get(id)
			if !inMemory {
				// Só há linha no session_map para credencial pareada: preserva.
				skipped++
				continue
			}
			validation := m.Validate(id)
			if validation.Success {
				skipped++
				continue
			}
			state := s.State()
			if !s.dead() && s.Paired() && (state == StateStarting || state == StateOpening) {
				skipped++
				continue
			}
			m.log.Info().Str("sessionId", id).Str("state", string(state)).Msg("Flushing inactive session")
		} else {
			m.log.Info().Str("sessionId", id).Msg("Flushing session (terminate all)")
		}
		if _, err := m.Terminate(ctx, id); err != nil {
			return err
		}
		flushed++
	}
	m.log.Info().Int("flushedCount", flushed).Int("skippedCount", skipped).Msg("Session flush completed")
	return nil
}

// RequestPairingCode pede o código de pareamento (alternativa ao QR) e publica o evento `code`.
func (m *Manager) RequestPairingCode(ctx context.Context, sessionID, phone string, showNotification bool) (string, error) {
	digits := onlyDigits(phone)
	if digits == "" {
		return "", ErrPhoneRequired
	}
	s, ok := m.Get(sessionID)
	if !ok {
		return "", ErrSessionNotFound
	}
	if s.State() == StateConnected || s.Paired() {
		return "", ErrAlreadyPaired
	}
	// O socket precisa estar aberto (primeiro QR emitido) para aceitar o pedido de código.
	select {
	case <-s.qrReady:
	case <-time.After(pairingQRWait):
	case <-ctx.Done():
		return "", ctx.Err()
	case <-s.ctx.Done():
		return "", ErrNotReady
	}
	if !s.client.IsConnected() {
		return "", ErrNotReady
	}
	code, err := s.client.PairPhone(ctx, digits, showNotification, whatsmeow.PairClientChrome, pairingDisplayName)
	if err != nil {
		return "", err
	}
	s.Publish(events.Code, events.CodeData{Code: code})
	return code, nil
}

// Restore sobe de novo as sessões que já têm credencial pareada (AUTO_START_SESSIONS).
func (m *Manager) Restore(ctx context.Context) {
	records, err := m.store.Sessions(ctx)
	if err != nil {
		m.log.Error().Err(err).Msg("Failed to restore sessions")
		return
	}
	for _, record := range records {
		m.log.Warn().Str("sessionId", record.SessionID).Msg("Existing session detected")
		if _, err := m.Start(ctx, record.SessionID); err != nil {
			m.log.Error().Err(err).Str("sessionId", record.SessionID).Msg("Failed to restore session")
		}
	}
}

// StartWatchdog confere periodicamente as sessões pareadas: reconecta a que ficou sem socket e derruba
// a conexão que está há tempo demais sem receber nada (BAILEYS_PROBE_INTERVAL_MS / BAILEYS_INBOUND_SILENCE_MS).
func (m *Manager) StartWatchdog() {
	interval := m.cfg.ProbeInterval
	if interval <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-m.rootCtx.Done():
				return
			case <-ticker.C:
				m.mu.Lock()
				sessions := make([]*Session, 0, len(m.sessions))
				for _, s := range m.sessions {
					sessions = append(sessions, s)
				}
				m.mu.Unlock()
				for _, s := range sessions {
					s.watchdogTick(m.cfg.InboundSilence)
				}
			}
		}
	}()
}

// Shutdown desconecta todas as sessões sem logout (encerramento do processo).
func (m *Manager) Shutdown() {
	for _, id := range m.IDs() {
		if err := m.Stop(id); err != nil {
			m.log.Error().Err(err).Str("sessionId", id).Msg("Falha ao parar sessão no encerramento")
		}
	}
	m.rootCancel()
}

func onlyDigits(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			out = append(out, s[i])
		}
	}
	return string(out)
}
