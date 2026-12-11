package chatstore

import (
	"context"
	"sync"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	waEvents "go.mau.fi/whatsmeow/types/events"

	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/messaging"
	"floume/wwebjs-whatsmeow/internal/session"
)

var (
	registryMu sync.Mutex
	registry   = map[*session.Manager]*Service{}
)

// For devolve o Service do processo, criando-o na primeira chamada: cria as tabelas no banco do serviço
// e registra o hook de eventos no Manager. Os módulos de rotas (chat, contato, grupo, canal, mensagem)
// chamam For(deps) e compartilham a mesma instância.
//
// Falha ao criar as tabelas derruba a subida: sem elas o serviço responderia listas vazias em silêncio.
// Também liga o chatstore ao motor de mensagens (Link): um publicador por webhook.
func For(deps httpapi.Deps) *Service {
	registryMu.Lock()
	defer registryMu.Unlock()
	if svc, ok := registry[deps.Sessions]; ok {
		return svc
	}
	svc, err := New(context.Background(), deps.Sessions.Store().DB, deps.Config, deps.Log, managerSessions{deps.Sessions})
	if err != nil {
		panic("chatstore: " + err.Error())
	}
	// O motor de mensagens é um só por Manager (messaging.Shared): quem montar primeiro cria.
	engine, err := messaging.Shared(deps.Sessions, deps.Log)
	if err != nil {
		panic("chatstore: " + err.Error())
	}
	Link(svc, engine)
	deps.Sessions.OnEvent(func(sess *session.Session, evt any) {
		svc.HandleEvent(liveSession{sess}, evt)
	})
	registry[deps.Sessions] = svc
	return svc
}

type managerSessions struct{ m *session.Manager }

func (m managerSessions) Lookup(sessionID string) (SessionContext, bool) {
	sess, ok := m.m.Get(sessionID)
	if !ok {
		return nil, false
	}
	return liveSession{sess}, true
}

// liveSession adapta session.Session (e o cliente whatsmeow dela) ao SessionContext.
type liveSession struct{ s *session.Session }

func (l liveSession) SessionID() string { return l.s.ID }
func (l liveSession) Me() types.JID     { return l.s.Me() }
func (l liveSession) Connected() bool   { return l.s.State() == session.StateConnected }
func (l liveSession) Publish(dataType string, data any) {
	l.s.Publish(dataType, data)
}

func (l liveSession) PNForLID(ctx context.Context, lid types.JID) (types.JID, bool) {
	lids := l.s.Client().Store.LIDs
	if lids == nil {
		return types.EmptyJID, false
	}
	pn, err := lids.GetPNForLID(ctx, lid.ToNonAD())
	return pn, err == nil && !pn.IsEmpty()
}

func (l liveSession) LIDForPN(ctx context.Context, pn types.JID) (types.JID, bool) {
	lids := l.s.Client().Store.LIDs
	if lids == nil {
		return types.EmptyJID, false
	}
	lid, err := lids.GetLIDForPN(ctx, pn.ToNonAD())
	return lid, err == nil && !lid.IsEmpty()
}

func (l liveSession) Contact(ctx context.Context, user types.JID) types.ContactInfo {
	contacts := l.s.Client().Store.Contacts
	if contacts == nil {
		return types.ContactInfo{}
	}
	info, err := contacts.GetContact(ctx, user.ToNonAD())
	if err != nil {
		return types.ContactInfo{}
	}
	return info
}

func (l liveSession) AllContacts(ctx context.Context) map[types.JID]types.ContactInfo {
	contacts := l.s.Client().Store.Contacts
	if contacts == nil {
		return nil
	}
	all, err := contacts.GetAllContacts(ctx)
	if err != nil {
		return nil
	}
	return all
}

func (l liveSession) ParseWebMessage(chatJID types.JID, webMsg *waWeb.WebMessageInfo) (*waEvents.Message, error) {
	return l.s.Client().ParseWebMessage(chatJID, webMsg)
}

func (l liveSession) BuildHistorySyncRequest(last *types.MessageInfo, count int) *waE2E.Message {
	return l.s.Client().BuildHistorySyncRequest(last, count)
}

func (l liveSession) SendPeerMessage(ctx context.Context, message *waE2E.Message) (whatsmeow.SendResponse, error) {
	return l.s.Client().SendPeerMessage(ctx, message)
}

func (l liveSession) GetGroupInfo(ctx context.Context, jid types.JID) (*types.GroupInfo, error) {
	return l.s.Client().GetGroupInfo(ctx, jid)
}
