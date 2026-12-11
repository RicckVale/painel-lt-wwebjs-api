package messaging

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/whatsmeow"
	wastore "go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"

	"floume/wwebjs-whatsmeow/internal/events"
	"floume/wwebjs-whatsmeow/internal/msgstore"
	"floume/wwebjs-whatsmeow/internal/session"
)

const lookupTimeout = 3 * time.Second

// managerSessions adapta o session.Manager do núcleo ao SessionProvider.
type managerSessions struct {
	mgr *session.Manager
}

func (m managerSessions) Session(sessionID string) (*Session, bool) {
	s, ok := m.mgr.Get(sessionID)
	if !ok {
		return nil, false
	}
	return adaptSession(s), true
}

func (m managerSessions) SessionByAccount(me types.JID) (*Session, bool) {
	if me.IsEmpty() {
		return nil, false
	}
	for _, id := range m.mgr.IDs() {
		s, ok := m.mgr.Get(id)
		if !ok {
			continue
		}
		if own := s.Me(); own.User == me.User && own.Server == me.Server {
			return adaptSession(s), true
		}
	}
	return nil, false
}

func adaptSession(s *session.Session) *Session {
	client := s.Client()
	out := &Session{ID: s.ID, Me: s.Me(), Client: client, Publish: s.Publish}
	if device := client.Store; device != nil {
		out.MeLID = device.GetLID()
		if device.LIDs != nil {
			out.Resolver = lidResolver{store: device.LIDs}
		}
		if device.Contacts != nil {
			out.ContactName = contactNamer(device.Contacts)
		}
	}
	return out
}

// lidResolver consulta o LID store do whatsmeow (que já mantém cache em memória).
type lidResolver struct {
	store wastore.LIDStore
}

func (r lidResolver) PNForLID(lid types.JID) (types.JID, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), lookupTimeout)
	defer cancel()
	pn, err := r.store.GetPNForLID(ctx, lid)
	if err != nil || pn.IsEmpty() {
		return types.EmptyJID, false
	}
	return pn, true
}

func contactNamer(contacts wastore.ContactStore) func(types.JID) string {
	return func(jid types.JID) string {
		ctx, cancel := context.WithTimeout(context.Background(), lookupTimeout)
		defer cancel()
		info, err := contacts.GetContact(ctx, jid)
		if err != nil || !info.Found {
			return ""
		}
		return firstNonEmpty(info.FullName, info.FirstName, info.BusinessName)
	}
}

var (
	sharedMu sync.Mutex
	shared   = make(map[*session.Manager]*Service)
)

// Shared devolve o motor de mensagens ligado ao Manager, criando-o na primeira chamada: abre a tabela
// de mensagens, instala o serializador completo e registra o hook de eventos. Chamar na montagem das
// rotas, antes de as sessões subirem. Outros módulos de rotas (ex.: fetchMessages) usam o mesmo motor.
func Shared(mgr *session.Manager, log zerolog.Logger) (*Service, error) {
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if svc, ok := shared[mgr]; ok {
		return svc, nil
	}
	cfg := mgr.Config()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	store, err := msgstore.Open(ctx, mgr.Store().DB, cfg.StoreMaxMessagesPerChat)
	if err != nil {
		return nil, fmt.Errorf("abrir armazenamento de mensagens: %w", err)
	}
	publisher := mgr.Publisher()
	svc := New(Config{
		MaxAttachmentSize:           cfg.MaxAttachmentSize,
		HistoryWebhookMaxAgeSeconds: cfg.HistoryWebhookMaxAgeSeconds,
		HistoryReadyDebounce:        cfg.HistoryReadyDebounce,
		QueryTimeout:                cfg.DefaultQueryTimeout,
		MediaEnabled:                func() bool { return publisher == nil || publisher.Enabled(events.Media) },
	}, store, managerSessions{mgr: mgr}, log)
	mgr.SetSerializer(svc)
	mgr.OnEvent(func(s *session.Session, evt any) { svc.HandleEvent(adaptSession(s), evt) })
	shared[mgr] = svc
	return svc, nil
}

// Garante em compilação que o cliente real atende à interface do motor.
var _ WAClient = (*whatsmeow.Client)(nil)
var _ events.MessageSerializer = (*Service)(nil)
