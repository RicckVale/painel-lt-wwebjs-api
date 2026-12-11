package msgstore

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
	_ "modernc.org/sqlite"

	"floume/wwebjs-whatsmeow/internal/serialize"
)

var (
	maria    = types.NewJID("5511999990000", types.DefaultUserServer)
	mariaLID = types.NewJID("123456789012345", types.HiddenUserServer)
)

const (
	sess     = "loja"
	chat     = "5511999990000@c.us"
	otherCha = "5511777770000@c.us"
)

func openStore(t *testing.T, maxPerChat int) *Store {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "t.db")+"?_pragma=busy_timeout(5000)&_pragma=synchronous(OFF)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store, err := Open(context.Background(), db, maxPerChat)
	if err != nil {
		t.Fatal(err)
	}
	// Abrir de novo não pode falhar nem apagar nada (CREATE IF NOT EXISTS).
	if _, err := Open(context.Background(), db, maxPerChat); err != nil {
		t.Fatal(err)
	}
	return store
}

func record(id string, ts int64, fromMe bool, body string) Record {
	return Record{SessionID: sess, Account: "5511888880000", ChatID: chat, Ack: serialize.DefaultAck(fromMe), Source: serialize.Source{
		ID: id, Chat: mariaLID, Sender: mariaLID, SenderAlt: maria, FromMe: fromMe, PushName: "Maria", Timestamp: ts,
		Message: &waE2E.Message{Conversation: proto.String(body)},
	}}
}

func mustInsert(t *testing.T, s *Store, rec Record) bool {
	t.Helper()
	isNew, err := s.Insert(context.Background(), rec)
	if err != nil {
		t.Fatal(err)
	}
	return isNew
}

func TestInsertIsNewOnlyOnce(t *testing.T) {
	s := openStore(t, 0)
	ctx := context.Background()
	if !mustInsert(t, s, record("A1", 100, false, "primeira")) {
		t.Fatal("primeira gravação deveria ser nova")
	}
	if mustInsert(t, s, record("A1", 999, false, "repetida")) {
		t.Fatal("id repetido não é novo")
	}
	got, err := s.Get(ctx, sess, chat, "A1")
	if err != nil || got == nil {
		t.Fatalf("Get = %v, %v", got, err)
	}
	src := got.Source
	if src.Message.GetConversation() != "primeira" || src.Timestamp != 100 || src.PushName != "Maria" || src.FromMe ||
		src.Chat != mariaLID || src.Sender != mariaLID || src.SenderAlt != maria || !src.RecipientAlt.IsEmpty() || got.Ack != 0 {
		t.Errorf("registro = %+v", got)
	}

	// O mesmo id em outra sessão é outra mensagem.
	other := record("A1", 100, false, "outra sessão")
	other.SessionID = "filial"
	if !mustInsert(t, s, other) {
		t.Error("mesmo id em outra sessão deveria ser novo")
	}
	if _, err := s.Insert(ctx, Record{SessionID: sess, ChatID: chat}); err == nil {
		t.Error("mensagem sem id deveria falhar")
	}
}

func TestInsertManyReportsFresh(t *testing.T) {
	s := openStore(t, 0)
	mustInsert(t, s, record("A2", 20, false, "já existe"))
	fresh, err := s.InsertMany(context.Background(), []Record{record("A1", 10, false, "a"), record("A2", 20, false, "b"), record("A3", 30, true, "c"), record("A1", 10, false, "dup")})
	if err != nil {
		t.Fatal(err)
	}
	want := []bool{true, false, true, false}
	for i := range want {
		if fresh[i] != want[i] {
			t.Errorf("fresh[%d] = %v, quero %v", i, fresh[i], want[i])
		}
	}
	if got, _ := s.InsertMany(context.Background(), nil); got != nil {
		t.Error("lote vazio")
	}
}

func TestLookup(t *testing.T) {
	s := openStore(t, 0)
	ctx := context.Background()
	mustInsert(t, s, record("A1", 100, true, "oi"))
	tests := []struct {
		name, chatID, messageID string
		found                   bool
	}{
		{"id puro com a conversa certa", chat, "A1", true},
		{"id serializado", "", "true_5511999990000@c.us_A1", true},
		{"id puro sem conversa", "", "A1", true},
		{"conversa diferente da gravada ainda acha pelo id", "123456789012345@lid", "A1", true},
		{"id serializado de grupo com participante", "", "false_120363@g.us_A1_5511@c.us", true},
		{"id inexistente", chat, "ZZ", false},
		{"id vazio", chat, "  ", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := s.Lookup(ctx, sess, tt.chatID, tt.messageID)
			if err != nil {
				t.Fatal(err)
			}
			if (got != nil) != tt.found {
				t.Errorf("achou = %v, quero %v", got != nil, tt.found)
			}
		})
	}
	if got, _ := s.Lookup(ctx, "outra-sessao", chat, "A1"); got != nil {
		t.Error("não pode achar mensagem de outra sessão")
	}
}

func TestSetAckOnlyRises(t *testing.T) {
	s := openStore(t, 0)
	ctx := context.Background()
	mustInsert(t, s, record("A1", 100, true, "oi"))
	steps := []struct{ set, want int }{{2, 2}, {3, 3}, {2, 3}, {4, 4}, {1, 4}, {-1, -1}}
	for _, step := range steps {
		got, ok, err := s.SetAck(ctx, sess, "A1", step.set)
		if err != nil || !ok || got != step.want {
			t.Errorf("SetAck(%d) = %d ok=%v err=%v, quero %d", step.set, got, ok, err, step.want)
		}
	}
	if _, ok, err := s.SetAck(ctx, sess, "NAO-EXISTE", 3); ok || err != nil {
		t.Errorf("mensagem inexistente: ok=%v err=%v", ok, err)
	}
}

func TestListOrderLimitAndBefore(t *testing.T) {
	s := openStore(t, 0)
	ctx := context.Background()
	for i := 1; i <= 5; i++ {
		mustInsert(t, s, record(fmt.Sprintf("M%d", i), int64(i*10), i%2 == 0, "m"))
	}
	other := record("X1", 999, false, "outra conversa")
	other.ChatID = otherCha
	mustInsert(t, s, other)

	ids := func(recs []Record) string {
		out := ""
		for _, r := range recs {
			out += r.Source.ID + " "
		}
		return out
	}
	tests := []struct {
		limit  int
		before int64
		want   string
	}{
		{0, 0, "M1 M2 M3 M4 M5 "},
		{2, 0, "M4 M5 "},
		{2, 40, "M2 M3 "},
		{10, 10, ""},
	}
	for _, tt := range tests {
		recs, err := s.List(ctx, sess, chat, tt.limit, tt.before)
		if err != nil {
			t.Fatal(err)
		}
		if got := ids(recs); got != tt.want {
			t.Errorf("List(limit=%d, before=%d) = %q, quero %q", tt.limit, tt.before, got, tt.want)
		}
	}
}

func TestUnreadAndMarkRead(t *testing.T) {
	s := openStore(t, 0)
	ctx := context.Background()
	mustInsert(t, s, record("IN1", 10, false, "a"))
	mustInsert(t, s, record("OUT1", 20, true, "b"))
	mustInsert(t, s, record("IN2", 30, false, "c"))
	mustInsert(t, s, record("IN3", 40, false, "d"))

	unread, err := s.Unread(ctx, sess, chat, 2)
	if err != nil || len(unread) != 2 || unread[0].Source.ID != "IN3" || unread[1].Source.ID != "IN2" {
		t.Fatalf("Unread = %+v err=%v", unread, err)
	}
	if err := s.MarkRead(ctx, sess, chat, []string{"IN3", "IN2"}); err != nil {
		t.Fatal(err)
	}
	unread, _ = s.Unread(ctx, sess, chat, 20)
	if len(unread) != 1 || unread[0].Source.ID != "IN1" {
		t.Errorf("depois de marcar: %+v", unread)
	}
}

func TestReplaceRevokeStarDelete(t *testing.T) {
	s := openStore(t, 0)
	ctx := context.Background()
	mustInsert(t, s, record("A1", 100, true, "antes"))

	if err := s.ReplaceContent(ctx, sess, chat, "A1", &waE2E.Message{Conversation: proto.String("depois")}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStarred(ctx, sess, chat, "A1", true); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, sess, chat, "A1")
	if got.Source.Message.GetConversation() != "depois" || !got.Source.Starred || got.Source.PushName != "Maria" {
		t.Errorf("depois da edição: %+v", got)
	}
	_ = s.SetStarred(ctx, sess, chat, "A1", false)
	if got, _ = s.Get(ctx, sess, chat, "A1"); got.Source.Starred {
		t.Error("favorita não foi desmarcada")
	}

	if err := s.MarkRevoked(ctx, sess, chat, "A1"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(ctx, sess, chat, "A1")
	if !got.Revoked || got.Source.Message != nil {
		t.Errorf("depois de revogar: %+v", got)
	}
	// Mensagem revogada continua contando como id conhecido.
	if mustInsert(t, s, record("A1", 100, true, "de novo")) {
		t.Error("id revogado não é novo")
	}

	if err := s.Delete(ctx, sess, chat, "A1"); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.Get(ctx, sess, chat, "A1"); got != nil {
		t.Error("mensagem não foi apagada")
	}
}

func TestPruneKeepsNewestPerChat(t *testing.T) {
	s := openStore(t, 3)
	ctx := context.Background()
	other := record("X1", 1, false, "outra conversa")
	other.ChatID = otherCha
	mustInsert(t, s, other)
	for i := 1; i <= pruneEvery; i++ {
		mustInsert(t, s, record(fmt.Sprintf("M%02d", i), int64(i), false, "m"))
	}
	recs, _ := s.List(ctx, sess, chat, 0, 0)
	if len(recs) != 3 || recs[0].Source.ID != "M48" || recs[2].Source.ID != "M50" {
		t.Errorf("depois da poda: %d mensagens, primeira %v", len(recs), recs)
	}
	if kept, _ := s.Get(ctx, sess, otherCha, "X1"); kept == nil {
		t.Error("a poda não pode mexer em outra conversa")
	}

	// O lote do histórico poda no fim.
	batch := []Record{record("H1", 1000, false, "h"), record("H2", 1001, false, "h"), record("H3", 1002, false, "h"), record("H4", 1003, false, "h")}
	if _, err := s.InsertMany(ctx, batch); err != nil {
		t.Fatal(err)
	}
	recs, _ = s.List(ctx, sess, chat, 0, 0)
	if len(recs) != 3 || recs[0].Source.ID != "H2" {
		t.Errorf("depois do lote: %v", recs)
	}
}

func TestPurgeOtherAccountsAndDeleteSession(t *testing.T) {
	s := openStore(t, 0)
	ctx := context.Background()
	mustInsert(t, s, record("A1", 1, false, "conta atual"))
	old := record("OLD1", 1, false, "conta antiga")
	old.Account = "5511000000000"
	mustInsert(t, s, old)
	filial := record("F1", 1, false, "outra sessão")
	filial.SessionID, filial.Account = "filial", "5511000000000"
	mustInsert(t, s, filial)

	if err := s.PurgeOtherAccounts(ctx, sess, "5511888880000"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Find(ctx, sess, "OLD1"); got != nil {
		t.Error("mensagem da conta antiga deveria ter saído")
	}
	if got, _ := s.Find(ctx, sess, "A1"); got == nil {
		t.Error("mensagem da conta atual deveria ficar")
	}
	if got, _ := s.Find(ctx, "filial", "F1"); got == nil {
		t.Error("outra sessão não pode ser afetada")
	}
	if err := s.DeleteSession(ctx, sess); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Find(ctx, sess, "A1"); got != nil {
		t.Error("DeleteSession não apagou")
	}
	if got, _ := s.Find(ctx, "filial", "F1"); got == nil {
		t.Error("DeleteSession apagou outra sessão")
	}
}
