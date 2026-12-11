// Package chatstoretest tem os fakes para testar o chatstore e os handlers que dependem dele sem WhatsApp:
// uma sessão de mentira (contatos, mapa LID, grupos, pedidos de histórico) e um Service sobre SQLite temporário.
package chatstoretest

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	waEvents "go.mau.fi/whatsmeow/types/events"
	_ "modernc.org/sqlite" // driver "sqlite"

	"floume/wwebjs-whatsmeow/internal/chatstore"
	"floume/wwebjs-whatsmeow/internal/config"
)

// Published é um evento que a sessão publicaria no webhook.
type Published struct {
	DataType string
	Data     any
}

// JSON devolve o payload como mapa, do jeito que o CRM o leria.
func (p Published) JSON(t testing.TB) map[string]any {
	t.Helper()
	raw, err := json.Marshal(p.Data)
	if err != nil {
		t.Fatalf("payload de %s não serializa: %v", p.DataType, err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("payload de %s não é objeto: %v", p.DataType, err)
	}
	return out
}

// Session é uma sessão de mentira: implementa chatstore.SessionContext.
type Session struct {
	ID          string
	MeJID       types.JID
	IsConnected bool

	mu           sync.Mutex
	published    []Published
	LIDToPN      map[types.JID]types.JID
	ContactsMap  map[types.JID]types.ContactInfo
	Groups       map[types.JID]*types.GroupInfo
	GroupErr     error
	GroupCalls   int
	peerRequests []*waE2E.Message
	// PeerErr faz o pedido de histórico falhar. OnPeer roda depois de cada pedido aceito (simula o celular).
	PeerErr error
	PeerID  types.MessageID
	OnPeer  func(request *waE2E.Message)
}

// NewSession cria uma sessão conectada com o número 5511888880000.
func NewSession(id string) *Session {
	return &Session{
		ID:          id,
		MeJID:       types.NewJID("5511888880000", types.DefaultUserServer),
		IsConnected: true,
		LIDToPN:     map[types.JID]types.JID{},
		ContactsMap: map[types.JID]types.ContactInfo{},
		Groups:      map[types.JID]*types.GroupInfo{},
		PeerID:      "REQ1",
	}
}

func (s *Session) SessionID() string { return s.ID }
func (s *Session) Me() types.JID     { return s.MeJID }
func (s *Session) Connected() bool   { return s.IsConnected }

func (s *Session) Publish(dataType string, data any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.published = append(s.published, Published{DataType: dataType, Data: data})
}

// Events devolve os eventos publicados com o dataType informado ("" = todos).
func (s *Session) Events(dataType string) []Published {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Published
	for _, p := range s.published {
		if dataType == "" || p.DataType == dataType {
			out = append(out, p)
		}
	}
	return out
}

// ResetEvents esquece os eventos publicados até aqui.
func (s *Session) ResetEvents() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.published = nil
}

// PeerRequests devolve os pedidos de histórico enviados ao celular.
func (s *Session) PeerRequests() []*waE2E.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*waE2E.Message(nil), s.peerRequests...)
}

// MapLID registra que o LID pertence ao telefone.
func (s *Session) MapLID(lid, pn types.JID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.LIDToPN[lid] = pn
}

func (s *Session) PNForLID(_ context.Context, lid types.JID) (types.JID, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pn, ok := s.LIDToPN[lid.ToNonAD()]
	return pn, ok
}

func (s *Session) LIDForPN(_ context.Context, pn types.JID) (types.JID, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for lid, mapped := range s.LIDToPN {
		if mapped == pn.ToNonAD() {
			return lid, true
		}
	}
	return types.EmptyJID, false
}

func (s *Session) Contact(_ context.Context, user types.JID) types.ContactInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ContactsMap[user.ToNonAD()]
}

func (s *Session) AllContacts(context.Context) map[types.JID]types.ContactInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[types.JID]types.ContactInfo, len(s.ContactsMap))
	for k, v := range s.ContactsMap {
		out[k] = v
	}
	return out
}

// ParseWebMessage segue a regra do whatsmeow: o remetente vem da conversa (1:1) ou do participante (grupo).
func (s *Session) ParseWebMessage(chatJID types.JID, web *waWeb.WebMessageInfo) (*waEvents.Message, error) {
	info := types.MessageInfo{
		MessageSource: types.MessageSource{
			Chat:     chatJID,
			IsFromMe: web.GetKey().GetFromMe(),
			IsGroup:  chatJID.Server == types.GroupServer,
		},
		ID:        web.GetKey().GetID(),
		PushName:  web.GetPushName(),
		Timestamp: time.Unix(int64(web.GetMessageTimestamp()), 0),
	}
	switch {
	case info.IsFromMe:
		info.Sender = s.MeJID.ToNonAD()
	case chatJID.Server == types.DefaultUserServer || chatJID.Server == types.HiddenUserServer:
		info.Sender = chatJID
	case web.GetParticipant() != "":
		sender, err := types.ParseJID(web.GetParticipant())
		if err != nil {
			return nil, err
		}
		info.Sender = sender
	case web.GetKey().GetParticipant() != "":
		sender, err := types.ParseJID(web.GetKey().GetParticipant())
		if err != nil {
			return nil, err
		}
		info.Sender = sender
	default:
		return nil, errors.New("mensagem de grupo sem remetente")
	}
	evt := &waEvents.Message{RawMessage: web.GetMessage(), SourceWebMsg: web, Info: info}
	evt.UnwrapRaw()
	return evt, nil
}

func (s *Session) BuildHistorySyncRequest(last *types.MessageInfo, count int) *waE2E.Message {
	return (&whatsmeow.Client{}).BuildHistorySyncRequest(last, count)
}

func (s *Session) SendPeerMessage(_ context.Context, message *waE2E.Message) (whatsmeow.SendResponse, error) {
	s.mu.Lock()
	if s.PeerErr != nil {
		err := s.PeerErr
		s.mu.Unlock()
		return whatsmeow.SendResponse{}, err
	}
	s.peerRequests = append(s.peerRequests, message)
	onPeer, id := s.OnPeer, s.PeerID
	s.mu.Unlock()
	if onPeer != nil {
		onPeer(message)
	}
	return whatsmeow.SendResponse{ID: id}, nil
}

func (s *Session) GetGroupInfo(_ context.Context, group types.JID) (*types.GroupInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.GroupCalls++
	if s.GroupErr != nil {
		return nil, s.GroupErr
	}
	info, ok := s.Groups[group.ToNonAD()]
	if !ok {
		return nil, whatsmeow.ErrGroupNotFound
	}
	return info, nil
}

// Sessions é o conjunto de sessões em memória do teste.
type Sessions struct {
	mu   sync.Mutex
	byID map[string]*Session
}

// Add registra a sessão.
func (s *Sessions) Add(session *Session) *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byID[session.ID] = session
	return session
}

// Remove tira a sessão da memória (sessão parada).
func (s *Sessions) Remove(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.byID, id)
}

func (s *Sessions) Lookup(id string) (chatstore.SessionContext, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.byID[id]
	if !ok {
		return nil, false
	}
	return session, true
}

// Env monta a configuração do teste a partir de pares de variáveis de ambiente.
func Env(vars map[string]string) *config.Config {
	return config.FromEnv(func(key string) string { return vars[key] })
}

// New abre um SQLite temporário (mesmo DSN do serviço) e devolve o Service com um conjunto de sessões vazio.
func New(t testing.TB, cfg *config.Config) (*chatstore.Service, *Sessions) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "whatsmeow.db")
	db, err := sql.Open("sqlite", "file:"+path+
		"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(10000)&_pragma=synchronous(NORMAL)&_txlock=immediate")
	if err != nil {
		t.Fatalf("abrir banco: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if cfg == nil {
		cfg = Env(nil)
	}
	sessions := &Sessions{byID: map[string]*Session{}}
	svc, err := chatstore.New(context.Background(), db, cfg, zerolog.Nop(), sessions)
	if err != nil {
		t.Fatalf("criar chatstore: %v", err)
	}
	return svc, sessions
}
