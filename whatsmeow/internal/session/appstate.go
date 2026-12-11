package session

import (
	"context"
	"errors"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	waEvents "go.mau.fi/whatsmeow/types/events"
)

// Reparo do app state (arquivados, fixados, silenciados, nomes de contato) quando o whatsmeow
// acusa estado corrompido: "mismatching LTHash" ou "mismatching patch MAC".
//
//   - Erro num patch incremental: o estado local pode estar errado. Um full sync (apaga a versão
//     local e baixa o snapshot do servidor) resolve.
//   - Erro no snapshot do full sync: o snapshot do servidor não bate com o próprio MAC. Repetir o
//     full sync baixa o mesmo snapshot e falha de novo. O remédio é o mesmo do WhatsApp Web: pedir
//     ao celular uma cópia da coleção (COMPANION_SYNCD_SNAPSHOT_FATAL_RECOVERY). A resposta chega
//     como mensagem de protocolo e o whatsmeow a aplica sozinho (AppStateSyncComplete com Recovery).
//
// Cada ação vale uma vez por coleção a cada appStateRepairCooldown, para não entrar em laço
// com o servidor nem incomodar o celular.
const appStateRepairCooldown = 30 * time.Minute

// Espera depois de cada conexão antes de conferir coleções sem versão local. Dá tempo para as chaves
// de app state chegarem no primeiro pareamento (o whatsmeow faz o fetch inicial quando elas chegam).
const appStateCheckDelay = time.Minute

type appStateAction int

const (
	appStateNone appStateAction = iota
	appStateFullSync
	appStateRecovery
)

func (a appStateAction) String() string {
	switch a {
	case appStateFullSync:
		return "full_sync"
	case appStateRecovery:
		return "recovery"
	default:
		return "none"
	}
}

type appStateAttempts struct {
	fullSync time.Time
	recovery time.Time
}

type appStateRepair struct {
	mu       sync.Mutex
	cooldown time.Duration
	last     map[appstate.WAPatchName]*appStateAttempts
}

func newAppStateRepair(cooldown time.Duration) *appStateRepair {
	return &appStateRepair{cooldown: cooldown, last: make(map[appstate.WAPatchName]*appStateAttempts)}
}

// isAppStateCorruption diz se o erro é de estado inconsistente (e não de rede, chave ausente ou limite).
func isAppStateCorruption(err error) bool {
	return errors.Is(err, appstate.ErrMismatchingLTHash) || errors.Is(err, appstate.ErrMismatchingPatchMAC)
}

// next decide o que fazer com um AppStateSyncError e já registra a tentativa.
func (r *appStateRepair) next(evt *waEvents.AppStateSyncError, now time.Time) appStateAction {
	if evt == nil || !isAppStateCorruption(evt.Error) {
		return appStateNone
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	att := r.last[evt.Name]
	if att == nil {
		att = &appStateAttempts{}
		r.last[evt.Name] = att
	}
	allowed := func(last time.Time) bool { return last.IsZero() || now.Sub(last) >= r.cooldown }
	if !evt.FullSync && allowed(att.fullSync) {
		att.fullSync = now
		return appStateFullSync
	}
	if allowed(att.recovery) {
		att.recovery = now
		return appStateRecovery
	}
	return appStateNone
}

// onAppStateSyncError roda dentro do fetch do whatsmeow, que segura o lock do app state:
// qualquer chamada ao cliente aqui precisa ir para outra goroutine.
func (s *Session) onAppStateSyncError(evt *waEvents.AppStateSyncError) {
	if !isAppStateCorruption(evt.Error) {
		return
	}
	action := s.appState.next(evt, time.Now())
	s.log.Warn().Err(evt.Error).Str("collection", string(evt.Name)).Bool("fullSync", evt.FullSync).
		Stringer("action", action).Msg("App state inconsistente")
	switch action {
	case appStateFullSync:
		go s.resyncAppState(evt.Name)
	case appStateRecovery:
		go s.requestAppStateRecovery(evt.Name)
	}
}

func (s *Session) resyncAppState(name appstate.WAPatchName) {
	ctx, cancel := context.WithTimeout(s.ctx, 2*time.Minute)
	defer cancel()
	// Se o full sync também falhar, o whatsmeow emite outro AppStateSyncError (FullSync=true)
	// e a próxima etapa é pedir a coleção ao celular.
	if err := s.client.FetchAppState(ctx, name, true, false); err != nil {
		s.log.Warn().Err(err).Str("collection", string(name)).Msg("Full sync do app state falhou")
		return
	}
	s.log.Info().Str("collection", string(name)).Msg("App state ressincronizado do zero")
}

func (s *Session) requestAppStateRecovery(name appstate.WAPatchName) {
	ctx, cancel := context.WithTimeout(s.ctx, s.mgr.cfg.DefaultQueryTimeout)
	defer cancel()
	resp, err := s.client.SendPeerMessage(ctx, whatsmeow.BuildAppStateRecoveryRequest(name))
	if err != nil {
		s.log.Warn().Err(err).Str("collection", string(name)).Msg("Pedido de recuperação do app state ao celular falhou")
		return
	}
	s.log.Info().Str("collection", string(name)).Str("requestId", string(resp.ID)).
		Msg("Recuperação do app state pedida ao celular")
}

// checkAppStateAfterConnect busca as coleções que ficaram sem versão local (ex.: snapshot corrompido
// numa conexão anterior). Coleção já sincronizada não gera tráfego (onlyIfNotSynced). Uma falha de
// corrupção aqui cai em onAppStateSyncError, que pede a coleção ao celular.
func (s *Session) checkAppStateAfterConnect() {
	select {
	case <-time.After(appStateCheckDelay):
	case <-s.ctx.Done():
		return
	}
	for _, name := range appstate.AllPatchNames {
		if s.dead() || !s.client.IsLoggedIn() {
			return
		}
		ctx, cancel := context.WithTimeout(s.ctx, 2*time.Minute)
		err := s.client.FetchAppState(ctx, name, false, true)
		cancel()
		if err != nil {
			s.log.Debug().Err(err).Str("collection", string(name)).Msg("Conferência do app state após conectar falhou")
		}
	}
}

func (s *Session) onAppStateSyncComplete(evt *waEvents.AppStateSyncComplete) {
	if evt.Recovery {
		s.log.Info().Str("collection", string(evt.Name)).Uint64("version", evt.Version).
			Msg("App state recuperado pelo celular")
	}
}
