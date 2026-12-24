package session

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/whatsmeow"
	wastore "go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	waEvents "go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"

	"floume/wwebjs-whatsmeow/internal/events"
)

const (
	// Depois de quantas falhas seguidas de reconexão o CRM é avisado com `disconnected: CONNECTION_LOST`.
	disconnectNotifyAfterFailures = 3
	maxReconnectDelay             = 30 * time.Second
	// O whatsmeow espera `falhas * 2s` entre tentativas, sem teto: 15 falhas = 30s.
	maxAutoReconnectErrors = 15
	// O primeiro QR de uma conexão vale 60s e os seguintes 20s (mesma regra do QRChannel do whatsmeow).
	firstQRTimeout = 60 * time.Second
	nextQRTimeout  = 20 * time.Second
	pairingQRWait  = 20 * time.Second
	// Nome exibido no pareamento por código, no formato "Browser (OS)" que o servidor valida.
	pairingDisplayName = "Chrome (Mac OS)"
	seenDelay          = time.Second
)

// Session é uma sessão WhatsApp em memória.
type Session struct {
	ID string

	mgr          *Manager
	client       *whatsmeow.Client
	sendPresence func(context.Context, types.Presence) error
	log          zerolog.Logger
	ctx    context.Context
	cancel context.CancelFunc

	connecting atomic.Bool
	// qrReady fecha quando o primeiro QR chega (o pareamento por código espera por isso).
	qrReady     chan struct{}
	qrReadyOnce sync.Once

	mu                 sync.Mutex
	state              State
	qr                 string
	qrPending          []string
	qrStop             chan struct{}
	terminal           bool
	destroyed          bool
	connectedOnce      bool
	reconnectFailures  int
	disconnectNotified bool
	mapSaved           bool
	lastInbound        time.Time
	missingSocketTicks int

	// appState limita as tentativas de reparo do app state corrompido (appstate.go).
	appState *appStateRepair
}

func newSession(m *Manager, id string, device *wastore.Device, paired bool) *Session {
	ctx, cancel := context.WithCancel(m.rootCtx)
	log := m.log.With().Str("sessionId", id).Logger()
	s := &Session{
		ID:       id,
		mgr:      m,
		log:      log,
		ctx:      ctx,
		cancel:   cancel,
		qrReady:  make(chan struct{}),
		state:    StateStarting,
		mapSaved: paired,
		appState: newAppStateRepair(appStateRepairCooldown),
	}
	if paired {
		s.state = StateOpening
	}
	// O whatsmeow é verboso em info/debug: só acompanha o LOG_LEVEL quando ele é debug ou trace.
	waLevel := zerolog.WarnLevel
	if log.GetLevel() < zerolog.InfoLevel {
		waLevel = log.GetLevel()
	}
	client := whatsmeow.NewClient(device, waLog.Zerolog(log.Level(waLevel)))
	client.EnableAutoReconnect = true
	client.InitialAutoReconnect = true
	client.AutoReconnectHook = s.onAutoReconnectError
	client.AddEventHandler(s.handleEvent)
	s.client = client
	s.sendPresence = client.SendPresence
	return s
}

// Client devolve o cliente whatsmeow da sessão.
func (s *Session) Client() *whatsmeow.Client { return s.client }

// State devolve o estado atual.
func (s *Session) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// QR devolve o QR vigente ("" quando não há).
func (s *Session) QR() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.qr
}

// Paired diz se a sessão já tem credencial (device com JID).
func (s *Session) Paired() bool {
	return s.client.Store.ID != nil
}

// Me devolve o JID da conta pareada (vazio antes do pareamento).
func (s *Session) Me() types.JID {
	if id := s.client.Store.ID; id != nil {
		return *id
	}
	return types.EmptyJID
}

// Publish envia um evento desta sessão ao webhook e ao WebSocket.
func (s *Session) Publish(dataType string, data any) {
	s.mgr.pub.Publish(s.ID, dataType, data)
}

// dead: sessão que não volta sozinha (logout, conflito, bloqueio) ou já destruída. O próximo start a recria.
func (s *Session) dead() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.terminal || s.destroyed
}

func (s *Session) isDestroyed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.destroyed
}

func (s *Session) setState(state State) {
	s.mu.Lock()
	if s.state == state || s.destroyed {
		s.mu.Unlock()
		return
	}
	s.state = state
	s.mu.Unlock()
	s.Publish(events.ChangeState, events.StateData{State: string(state)})
}

func (s *Session) markTerminal(state State) {
	s.mu.Lock()
	s.terminal = true
	s.mu.Unlock()
	s.stopQR()
	s.setState(state)
}

// destroy para a sessão sem logout e sem publicar eventos.
func (s *Session) destroy() {
	s.mu.Lock()
	if s.destroyed {
		s.mu.Unlock()
		return
	}
	s.destroyed = true
	s.mu.Unlock()
	s.stopQR()
	s.client.RemoveEventHandlers()
	s.client.Disconnect()
	s.cancel()
}

// connectLoop abre a conexão. Sessão pareada: uma chamada basta, porque o whatsmeow reconecta sozinho
// (InitialAutoReconnect). Sessão sem pareamento: tenta de novo com espera crescente, até sair um QR.
func (s *Session) connectLoop() {
	if !s.connecting.CompareAndSwap(false, true) {
		return
	}
	defer s.connecting.Store(false)

	for attempt := 1; ; attempt++ {
		if s.dead() || s.ctx.Err() != nil {
			return
		}
		// O contexto vale pela vida da conexão (keep-alive, fila de eventos e reconexão): não usar timeout aqui.
		err := s.client.ConnectContext(s.ctx)
		if err == nil || errors.Is(err, whatsmeow.ErrAlreadyConnected) {
			return
		}
		if s.dead() || s.ctx.Err() != nil {
			return
		}
		if s.Paired() {
			// Erro não recuperável de sessão pareada (ex.: device apagado): não adianta insistir.
			s.log.Error().Err(err).Msg("Initialize error")
			s.Publish(events.AuthFailure, events.AuthFailureData{Msg: truncate(err.Error(), 200)})
			s.markTerminal(StateUnpaired)
			return
		}
		delay := backoff(attempt)
		s.log.Warn().Err(err).Int("attempt", attempt).Dur("delay", delay).Msg("Falha ao conectar; tentando de novo")
		select {
		case <-time.After(delay):
		case <-s.ctx.Done():
			return
		}
	}
}

func backoff(attempt int) time.Duration {
	shift := min(max(attempt-1, 0), 5)
	return min(time.Second<<shift, maxReconnectDelay)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// handleEvent recebe todos os eventos do whatsmeow desta sessão.
// Nada aqui chama Disconnect de forma síncrona: o handler roda dentro da fila de eventos do cliente.
func (s *Session) handleEvent(raw any) {
	if s.isDestroyed() {
		return
	}
	switch evt := raw.(type) {
	case *waEvents.QR:
		s.onQR(evt.Codes)
	case *waEvents.RotateADVSecret:
		s.onRotateADVSecret(evt)
	case *waEvents.QRScannedWithoutMultidevice:
		s.log.Warn().Msg("QR lido por um celular sem multi-dispositivo")
	case *waEvents.PairSuccess:
		s.onPairSuccess(evt)
	case *waEvents.PairError:
		s.log.Error().Err(evt.Error).Msg("Falha ao concluir o pareamento")
		s.Publish(events.AuthFailure, events.AuthFailureData{Msg: errText(evt.Error, "pair error")})
	case *waEvents.Connected:
		s.onConnected()
	case *waEvents.Disconnected:
		s.onDisconnected()
	case *waEvents.LoggedOut:
		s.onLoggedOut(evt)
	case *waEvents.StreamReplaced:
		s.log.Warn().Msg("Conexão substituída por outra com a mesma credencial")
		s.markTerminal(StateConflict)
		s.Publish(events.Disconnected, events.DisconnectedData{Reason: events.ReasonConflict})
	case *waEvents.TemporaryBan:
		s.log.Error().Str("ban", evt.String()).Msg("Conta com bloqueio temporário no WhatsApp")
		s.failPermanently("temporarily banned: "+evt.String(), events.ReasonForbidden)
	case *waEvents.ClientOutdated:
		s.log.Error().Msg("WhatsApp recusou a versão do cliente (405): atualizar o whatsmeow")
		s.failPermanently("client outdated (405)", events.ReasonMultideviceMismatch)
	case *waEvents.ConnectFailure:
		s.onConnectFailure(evt)
	case *waEvents.KeepAliveTimeout:
		s.onKeepAliveTimeout(evt)
	case *waEvents.Message:
		s.onMessage(evt)
	case *waEvents.Receipt:
		s.onReceipt(evt)
	case *waEvents.AppStateSyncError:
		s.onAppStateSyncError(evt)
	case *waEvents.AppStateSyncComplete:
		s.onAppStateSyncComplete(evt)
	}
	for _, hook := range s.mgr.currentHooks() {
		hook(s, raw)
	}
}

func errText(err error, fallback string) string {
	if err == nil {
		return fallback
	}
	return truncate(err.Error(), 200)
}

// failPermanently: a sessão parou e não reconecta sozinha, mas a credencial continua salva.
func (s *Session) failPermanently(msg, reason string) {
	s.markTerminal(StateUnpaired)
	s.Publish(events.AuthFailure, events.AuthFailureData{Msg: msg})
	s.Publish(events.Disconnected, events.DisconnectedData{Reason: reason})
}

// ---- QR ----

func (s *Session) onQR(codes []string) {
	if len(codes) == 0 {
		return
	}
	stop := make(chan struct{})
	s.mu.Lock()
	if s.destroyed || s.terminal {
		s.mu.Unlock()
		return
	}
	if s.qrStop != nil {
		close(s.qrStop)
	}
	s.qrStop = stop
	s.qrPending = append([]string(nil), codes...)
	s.mu.Unlock()
	go s.rotateQR(stop)
}

// rotateQR publica um QR por vez até o pareamento, a parada da sessão ou o fim dos códigos.
func (s *Session) rotateQR(stop chan struct{}) {
	timeout := firstQRTimeout
	for {
		s.mu.Lock()
		if s.qrStop != stop {
			s.mu.Unlock()
			return
		}
		if len(s.qrPending) == 0 {
			s.qr = ""
			s.qrStop = nil
			s.mu.Unlock()
			// Códigos esgotados: o servidor fecha o socket. Derruba e reconecta para sair QR novo.
			s.log.Debug().Msg("QR codes esgotados; reconectando para gerar outros")
			s.client.Disconnect()
			s.setState(StateStarting)
			go s.connectLoop()
			return
		}
		code := s.qrPending[0]
		s.qrPending = s.qrPending[1:]
		s.qr = code
		s.mu.Unlock()

		s.setState(StateUnpaired)
		s.Publish(events.QR, events.QRData{QR: code})
		s.qrReadyOnce.Do(func() { close(s.qrReady) })

		select {
		case <-time.After(timeout):
		case <-stop:
			return
		case <-s.ctx.Done():
			return
		}
		timeout = nextQRTimeout
	}
}

// stopQR encerra a rotação e apaga o QR vigente.
func (s *Session) stopQR() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.qrStop != nil {
		close(s.qrStop)
		s.qrStop = nil
	}
	s.qr = ""
	s.qrPending = nil
}

// onRotateADVSecret troca o segredo nos QRs que ainda não foram lidos e republica o vigente.
func (s *Session) onRotateADVSecret(evt *waEvents.RotateADVSecret) {
	s.mu.Lock()
	if s.qr == "" {
		s.mu.Unlock()
		return
	}
	s.qr = strings.Replace(s.qr, evt.OldSecret, evt.NewSecret, 1)
	for i, code := range s.qrPending {
		s.qrPending[i] = strings.Replace(code, evt.OldSecret, evt.NewSecret, 1)
	}
	current := s.qr
	s.mu.Unlock()
	s.Publish(events.QR, events.QRData{QR: current})
}

// ---- conexão ----

func (s *Session) onPairSuccess(evt *waEvents.PairSuccess) {
	s.stopQR()
	s.log.Info().Str("platform", evt.Platform).Msg("Pareamento concluído")
	s.saveSessionMap(evt.ID)
	// O whatsmeow reconecta sozinho logo depois do pareamento (stream error 515): a sessão passa a OPENING.
	s.setState(StateOpening)
}

func (s *Session) saveSessionMap(id types.JID) {
	if id.IsEmpty() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.mgr.store.SetSessionJID(ctx, s.ID, id); err != nil {
		s.log.Error().Err(err).Msg("Falha ao gravar o session_map: a sessão não seria restaurada no próximo boot")
		return
	}
	s.mu.Lock()
	s.mapSaved = true
	s.mu.Unlock()
}

func (s *Session) onConnected() {
	s.stopQR()
	s.mu.Lock()
	s.connectedOnce = true
	s.reconnectFailures = 0
	s.disconnectNotified = false
	s.lastInbound = time.Now()
	s.missingSocketTicks = 0
	needsMap := !s.mapSaved
	s.mu.Unlock()
	if needsMap {
		s.saveSessionMap(s.Me())
	}

	s.setState(StateConnected)
	if s.mgr.cfg.MarkOnlineOnConnect {
		// Por padrão fica false: enviar PresenceAvailable mantém o aparelho "active" e suprime push no iPhone.
		go func() {
			ctx, cancel := context.WithTimeout(s.ctx, s.mgr.cfg.DefaultQueryTimeout)
			defer cancel()
			if err := s.sendPresence(ctx, types.PresenceAvailable); err != nil {
				s.log.Debug().Err(err).Msg("Presença inicial não enviada")
			}
		}()
	}
	go s.checkAppStateAfterConnect()
	// Igual ao wwebjs atual: authenticated e ready saem juntos a cada conexão aberta.
	s.Publish(events.Authenticated, nil)
	s.Publish(events.Ready, nil)
}

// onDisconnected: o socket caiu por rede ou pelo servidor (não por Disconnect nosso).
func (s *Session) onDisconnected() {
	if s.dead() {
		return
	}
	if !s.Paired() {
		// Sem credencial o whatsmeow não reconecta sozinho: recomeça o ciclo do QR.
		s.stopQR()
		s.setState(StateStarting)
		go func() {
			select {
			case <-time.After(time.Second):
				s.connectLoop()
			case <-s.ctx.Done():
			}
		}()
		return
	}
	s.setState(StateOpening)
	s.noteReconnectFailure()
}

// onAutoReconnectError é chamado pelo whatsmeow a cada tentativa de reconexão que falha.
func (s *Session) onAutoReconnectError(err error) bool {
	if s.dead() {
		return false
	}
	if s.client.AutoReconnectErrors > maxAutoReconnectErrors {
		s.client.AutoReconnectErrors = maxAutoReconnectErrors
	}
	s.log.Warn().Err(err).Msg("Reconexão falhou; tentando de novo")
	s.noteReconnectFailure()
	return true
}

func (s *Session) noteReconnectFailure() {
	s.mu.Lock()
	s.reconnectFailures++
	notify := s.connectedOnce && s.reconnectFailures >= disconnectNotifyAfterFailures && !s.disconnectNotified
	if notify {
		s.disconnectNotified = true
	}
	s.mu.Unlock()
	if notify {
		s.Publish(events.Disconnected, events.DisconnectedData{Reason: events.ReasonConnectionLost})
	}
}

func (s *Session) onLoggedOut(evt *waEvents.LoggedOut) {
	s.log.Warn().Int("reason", int(evt.Reason)).Bool("onConnect", evt.OnConnect).Msg("Sessão desvinculada pelo WhatsApp")
	switch evt.Reason {
	case waEvents.ConnectFailureMainDeviceGone, waEvents.ConnectFailureUnknownLogout:
		// 403 (conta bloqueada no aparelho principal) e 406 (suspeita de banimento).
		if evt.Reason == waEvents.ConnectFailureUnknownLogout {
			s.log.Error().Msg("Logout 406: suspeita de banimento do número")
		}
		s.failPermanently("logged out: "+evt.Reason.String(), events.ReasonForbidden)
	default:
		s.markTerminal(StateUnpaired)
		s.Publish(events.Disconnected, events.DisconnectedData{Reason: events.ReasonLogout})
	}
	// O whatsmeow já apagou o device do sqlstore. Falta tirar a sessão da memória e do session_map
	// para o próximo start gerar QR novo.
	go func() {
		s.mgr.removeIfCurrent(s)
		s.mgr.hub.Terminate(s.ID)
		s.destroy()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.mgr.store.DeleteSession(ctx, s.ID); err != nil {
			s.log.Error().Err(err).Msg("Falha ao limpar o session_map após logout")
		}
	}()
}

func (s *Session) onConnectFailure(evt *waEvents.ConnectFailure) {
	switch evt.Reason {
	case waEvents.ConnectFailureServiceUnavailable, waEvents.ConnectFailureInternalServerError:
		// O whatsmeow reconecta sozinho nesses casos.
		s.log.Warn().Int("reason", int(evt.Reason)).Msg("Falha temporária do servidor ao conectar")
		return
	}
	s.log.Error().Int("reason", int(evt.Reason)).Str("message", evt.Message).Msg("Conexão recusada pelo WhatsApp")
	s.failPermanently("connect failure: "+evt.Reason.String(), events.ReasonForbidden)
}

// onKeepAliveTimeout: ping sem resposta. Depois de BAILEYS_PROBE_MAX_FAILURES seguidos, derruba o socket
// para a reconexão normal rodar (socket zumbi: TCP meio-aberto que não emite close).
func (s *Session) onKeepAliveTimeout(evt *waEvents.KeepAliveTimeout) {
	if evt.ErrorCount < s.mgr.cfg.ProbeMaxFailures {
		return
	}
	s.log.Warn().Int("errorCount", evt.ErrorCount).Time("lastSuccess", evt.LastSuccess).Msg("Keep-alive sem resposta: reiniciando a conexão")
	go s.client.ResetConnection()
}

// watchdogTick roda a cada BAILEYS_PROBE_INTERVAL_MS.
func (s *Session) watchdogTick(inboundSilence time.Duration) {
	if s.dead() || !s.Paired() {
		return
	}
	if !s.client.IsConnected() {
		s.mu.Lock()
		s.missingSocketTicks++
		stuck := s.missingSocketTicks >= 2
		s.mu.Unlock()
		// Duas rodadas seguidas sem socket: a reconexão automática parou (ex.: falhou logo após o pareamento).
		if stuck {
			s.log.Warn().Msg("Sessão pareada sem socket: forçando nova conexão")
			go s.connectLoop()
		}
		return
	}
	s.mu.Lock()
	s.missingSocketTicks = 0
	silent := inboundSilence > 0 && s.state == StateConnected && !s.lastInbound.IsZero() && time.Since(s.lastInbound) > inboundSilence
	if silent {
		s.lastInbound = time.Now()
	}
	s.mu.Unlock()
	if silent {
		s.log.Warn().Dur("silence", inboundSilence).Msg("Sessão conectada sem receber nada: reiniciando a conexão")
		go s.client.ResetConnection()
	}
}

// ---- mensagens (esqueleto; a fatia de mensagens completa com mídia, reação, edição e revogação) ----

func (s *Session) noteInbound() {
	s.mu.Lock()
	s.lastInbound = time.Now()
	s.mu.Unlock()
}

// withinHistoryWindow aplica BAILEYS_HISTORY_WEBHOOK_MAX_AGE_SECONDS (0 = nunca; -1 = sem limite).
func withinHistoryWindow(maxAgeSeconds int, ts, now time.Time) bool {
	if maxAgeSeconds < 0 {
		return true
	}
	if maxAgeSeconds == 0 {
		return false
	}
	return now.Sub(ts) <= time.Duration(maxAgeSeconds)*time.Second
}

func (s *Session) onMessage(evt *waEvents.Message) {
	s.noteInbound()
	// Mensagem que veio do histórico (e não ao vivo) só vira webhook dentro da janela: o ingest do CRM
	// trata webhook `message` como ao vivo (chatbot, notificação, lead scoring).
	if evt.SourceWebMsg != nil && !withinHistoryWindow(s.mgr.cfg.HistoryWebhookMaxAgeSeconds, evt.Info.Timestamp, time.Now()) {
		return
	}
	msg, ok := s.mgr.currentSerializer().Message(s.Me(), evt)
	if !ok {
		return
	}
	if evt.Info.IsFromMe {
		s.Publish(events.MessageCreate, events.MessageData{Message: msg})
		return
	}
	s.Publish(events.Message, events.MessageData{Message: msg})
	if s.mgr.cfg.SetMessagesAsSeen {
		go s.markSeen(evt.Info)
	}
}

func (s *Session) markSeen(info types.MessageInfo) {
	// Pequena espera para a mensagem ser processada antes do visto (igual ao Node).
	select {
	case <-time.After(seenDelay):
	case <-s.ctx.Done():
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, s.mgr.cfg.DefaultQueryTimeout)
	defer cancel()
	if err := s.client.MarkRead(ctx, []types.MessageID{info.ID}, time.Now(), info.Chat, info.Sender); err != nil {
		s.log.Error().Err(err).Msg("Failed to send seen status")
	}
}

func (s *Session) onReceipt(evt *waEvents.Receipt) {
	s.noteInbound()
	ack, ok := events.AckFromReceipt(evt.Type)
	// Recibo de aparelho nosso não muda o ack; em grupo o recibo é por participante e hoje não vira webhook.
	if !ok || evt.IsFromMe || evt.IsGroup {
		return
	}
	serializer := s.mgr.currentSerializer()
	for _, id := range evt.MessageIDs {
		s.Publish(events.MessageAck, events.MessageAckData{Message: serializer.AckTarget(s.Me(), evt, id, ack), Ack: ack})
	}
}
