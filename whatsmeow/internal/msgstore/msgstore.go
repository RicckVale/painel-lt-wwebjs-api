// Package msgstore guarda as mensagens que o serviço viu (ao vivo, enviadas pela API e do histórico).
// O whatsmeow não guarda mensagens; este armazenamento é o que permite saber se um id é novo, citar,
// encaminhar, editar, baixar mídia e atualizar o ack, e é a fonte do fetchMessages.
//
// Fica no mesmo SQLite do serviço (<SESSIONS_PATH>/whatsmeow.db), na tabela própria `wm_messages`.
package msgstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"

	"floume/wwebjs-whatsmeow/internal/serialize"
)

const schema = `
CREATE TABLE IF NOT EXISTS wm_messages (
	session_id TEXT    NOT NULL,
	account    TEXT    NOT NULL,
	chat_id    TEXT    NOT NULL,
	msg_id     TEXT    NOT NULL,
	from_me    INTEGER NOT NULL,
	ts         INTEGER NOT NULL,
	ack        INTEGER NOT NULL,
	read_by_me INTEGER NOT NULL DEFAULT 0,
	revoked    INTEGER NOT NULL DEFAULT 0,
	meta       TEXT    NOT NULL,
	proto      BLOB,
	PRIMARY KEY (session_id, msg_id, chat_id)
);
CREATE INDEX IF NOT EXISTS wm_messages_chat_ts ON wm_messages (session_id, chat_id, ts)`

const (
	columns = `session_id, account, chat_id, msg_id, from_me, ts, ack, read_by_me, revoked, meta, proto`
	// A cada tantas mensagens novas numa conversa, o excedente além do teto por conversa é apagado.
	pruneEvery = 50
)

// Record é uma mensagem guardada.
type Record struct {
	SessionID string
	// Account é o telefone da conta pareada: mensagens de outra conta na mesma sessão são descartadas.
	Account string
	// ChatID é o id canônico da conversa no formato whatsapp-web.js (`id.remote`).
	ChatID   string
	Source   serialize.Source
	Ack      int
	ReadByMe bool
	Revoked  bool
}

type meta struct {
	Chat         string `json:"chat"`
	Sender       string `json:"sender,omitempty"`
	SenderAlt    string `json:"senderAlt,omitempty"`
	RecipientAlt string `json:"recipientAlt,omitempty"`
	PushName     string `json:"pushName,omitempty"`
	Starred      bool   `json:"starred,omitempty"`
}

// Store acessa a tabela de mensagens.
type Store struct {
	db         *sql.DB
	maxPerChat int

	mu       sync.Mutex
	inserted map[string]int
}

// Open cria a tabela se faltar. maxPerChat é o teto de mensagens guardadas por conversa (0 = sem teto).
func Open(ctx context.Context, db *sql.DB, maxPerChat int) (*Store, error) {
	if _, err := db.ExecContext(ctx, schema); err != nil {
		return nil, fmt.Errorf("criar wm_messages: %w", err)
	}
	return &Store{db: db, maxPerChat: maxPerChat, inserted: make(map[string]int)}, nil
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func insert(ctx context.Context, db execer, rec Record) (bool, error) {
	if rec.SessionID == "" || rec.ChatID == "" || rec.Source.ID == "" {
		return false, errors.New("mensagem sem sessão, conversa ou id")
	}
	var blob []byte
	if rec.Source.Message != nil {
		var err error
		if blob, err = proto.Marshal(rec.Source.Message); err != nil {
			return false, fmt.Errorf("serializar proto: %w", err)
		}
	}
	metaJSON, err := json.Marshal(meta{
		Chat: jidText(rec.Source.Chat), Sender: jidText(rec.Source.Sender), SenderAlt: jidText(rec.Source.SenderAlt),
		RecipientAlt: jidText(rec.Source.RecipientAlt), PushName: rec.Source.PushName, Starred: rec.Source.Starred,
	})
	if err != nil {
		return false, err
	}
	res, err := db.ExecContext(ctx, `INSERT INTO wm_messages (`+columns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (session_id, msg_id, chat_id) DO NOTHING`,
		rec.SessionID, rec.Account, rec.ChatID, rec.Source.ID, rec.Source.FromMe, rec.Source.Timestamp, rec.Ack,
		rec.ReadByMe, rec.Revoked, string(metaJSON), blob)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	return affected > 0, err
}

// Insert guarda a mensagem. isNew=false quando o id já existia na conversa (nada é alterado).
func (s *Store) Insert(ctx context.Context, rec Record) (isNew bool, err error) {
	isNew, err = insert(ctx, s.db, rec)
	if err != nil || !isNew {
		return isNew, err
	}
	if s.notePruneDue(rec.SessionID, rec.ChatID, 1) {
		if err := s.Prune(ctx, rec.SessionID, rec.ChatID); err != nil {
			return true, err
		}
	}
	return true, nil
}

// InsertMany guarda um lote numa transação (histórico). Devolve, na mesma ordem, quais ids eram novos.
func (s *Store) InsertMany(ctx context.Context, recs []Record) ([]bool, error) {
	if len(recs) == 0 {
		return nil, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	fresh := make([]bool, len(recs))
	touched := make(map[[2]string]struct{})
	for i, rec := range recs {
		isNew, err := insert(ctx, tx, rec)
		if err != nil {
			return nil, err
		}
		fresh[i] = isNew
		if isNew {
			touched[[2]string{rec.SessionID, rec.ChatID}] = struct{}{}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	for key := range touched {
		if err := s.Prune(ctx, key[0], key[1]); err != nil {
			return fresh, err
		}
	}
	return fresh, nil
}

func (s *Store) notePruneDue(sessionID, chatID string, n int) bool {
	if s.maxPerChat <= 0 {
		return false
	}
	key := sessionID + "\x00" + chatID
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inserted[key] += n
	if s.inserted[key] < pruneEvery {
		return false
	}
	delete(s.inserted, key)
	return true
}

// Prune apaga as mensagens mais antigas da conversa além do teto por conversa.
func (s *Store) Prune(ctx context.Context, sessionID, chatID string) error {
	if s.maxPerChat <= 0 {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM wm_messages WHERE rowid IN (
		SELECT rowid FROM wm_messages WHERE session_id = ? AND chat_id = ?
		ORDER BY ts DESC, rowid DESC LIMIT -1 OFFSET ?)`, sessionID, chatID, s.maxPerChat)
	return err
}

// Get devolve a mensagem da conversa, ou nil se não existir.
func (s *Store) Get(ctx context.Context, sessionID, chatID, msgID string) (*Record, error) {
	return s.one(ctx, `SELECT `+columns+` FROM wm_messages WHERE session_id = ? AND msg_id = ? AND chat_id = ?`, sessionID, msgID, chatID)
}

// Find procura a mensagem pelo id em qualquer conversa da sessão, ou nil se não existir.
func (s *Store) Find(ctx context.Context, sessionID, msgID string) (*Record, error) {
	return s.one(ctx, `SELECT `+columns+` FROM wm_messages WHERE session_id = ? AND msg_id = ? ORDER BY ts DESC LIMIT 1`, sessionID, msgID)
}

// Lookup resolve o id que a API recebe: puro ou serializado, com a conversa como dica.
// Tenta a conversa do id serializado, depois a conversa informada e, por fim, só o id (a conversa pode
// ter sido gravada como @lid e chegar como @c.us).
func (s *Store) Lookup(ctx context.Context, sessionID, chatID, messageID string) (*Record, error) {
	parsed := serialize.ParseMessageID(messageID)
	if parsed.ID == "" {
		return nil, nil
	}
	for _, chat := range []string{parsed.Remote, strings.TrimSpace(chatID)} {
		if chat == "" {
			continue
		}
		rec, err := s.Get(ctx, sessionID, chat, parsed.ID)
		if err != nil || rec != nil {
			return rec, err
		}
	}
	return s.Find(ctx, sessionID, parsed.ID)
}

// List devolve as mensagens da conversa em ordem cronológica: as `limit` mais recentes (0 = todas)
// anteriores a beforeTS (0 = sem corte). É a leitura do fetchMessages.
func (s *Store) List(ctx context.Context, sessionID, chatID string, limit int, beforeTS int64) ([]Record, error) {
	query := `SELECT ` + columns + ` FROM wm_messages WHERE session_id = ? AND chat_id = ?`
	args := []any{sessionID, chatID}
	if beforeTS > 0 {
		query += ` AND ts < ?`
		args = append(args, beforeTS)
	}
	query += ` ORDER BY ts DESC, rowid DESC`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	recs, err := s.many(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(recs)-1; i < j; i, j = i+1, j-1 {
		recs[i], recs[j] = recs[j], recs[i]
	}
	return recs, nil
}

// Unread devolve as últimas `limit` mensagens recebidas da conversa que ainda não foram marcadas como lidas.
func (s *Store) Unread(ctx context.Context, sessionID, chatID string, limit int) ([]Record, error) {
	return s.many(ctx, `SELECT `+columns+` FROM wm_messages
		WHERE session_id = ? AND chat_id = ? AND from_me = 0 AND read_by_me = 0 AND revoked = 0
		ORDER BY ts DESC, rowid DESC LIMIT ?`, sessionID, chatID, limit)
}

// MarkRead marca as mensagens da conversa como lidas por nós.
func (s *Store) MarkRead(ctx context.Context, sessionID, chatID string, msgIDs []string) error {
	for _, id := range msgIDs {
		if _, err := s.db.ExecContext(ctx, `UPDATE wm_messages SET read_by_me = 1 WHERE session_id = ? AND msg_id = ? AND chat_id = ?`,
			sessionID, id, chatID); err != nil {
			return err
		}
	}
	return nil
}

// SetAck atualiza o ack da mensagem. O ack só sobe (um recibo atrasado de "entregue" não rebaixa "lido");
// o erro (-1) é sempre gravado. Devolve o ack que ficou; ok=false quando a mensagem não existe.
func (s *Store) SetAck(ctx context.Context, sessionID, msgID string, ack int) (current int, ok bool, err error) {
	if _, err := s.db.ExecContext(ctx, `UPDATE wm_messages SET ack = ? WHERE session_id = ? AND msg_id = ? AND (ack < ? OR ? < 0)`,
		ack, sessionID, msgID, ack, ack); err != nil {
		return 0, false, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT ack FROM wm_messages WHERE session_id = ? AND msg_id = ? ORDER BY ts DESC LIMIT 1`,
		sessionID, msgID).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return current, err == nil, err
}

// ReplaceContent troca o conteúdo da mensagem (edição).
func (s *Store) ReplaceContent(ctx context.Context, sessionID, chatID, msgID string, message *waE2E.Message) error {
	blob, err := proto.Marshal(message)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE wm_messages SET proto = ? WHERE session_id = ? AND msg_id = ? AND chat_id = ?`,
		blob, sessionID, msgID, chatID)
	return err
}

// MarkRevoked apaga o conteúdo da mensagem e a marca como apagada para todos.
func (s *Store) MarkRevoked(ctx context.Context, sessionID, chatID, msgID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE wm_messages SET proto = NULL, revoked = 1 WHERE session_id = ? AND msg_id = ? AND chat_id = ?`,
		sessionID, msgID, chatID)
	return err
}

// SetStarred grava a marca de favorita.
func (s *Store) SetStarred(ctx context.Context, sessionID, chatID, msgID string, starred bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE wm_messages SET meta = json_set(meta, '$.starred', json(?))
		WHERE session_id = ? AND msg_id = ? AND chat_id = ?`, boolJSON(starred), sessionID, msgID, chatID)
	return err
}

// Delete remove a mensagem do armazenamento local.
func (s *Store) Delete(ctx context.Context, sessionID, chatID, msgID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM wm_messages WHERE session_id = ? AND msg_id = ? AND chat_id = ?`, sessionID, msgID, chatID)
	return err
}

// PurgeOtherAccounts apaga as mensagens da sessão que pertencem a outra conta (sessão pareada de novo
// com outro número).
func (s *Store) PurgeOtherAccounts(ctx context.Context, sessionID, account string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM wm_messages WHERE session_id = ? AND account <> ?`, sessionID, account)
	return err
}

// DeleteSession apaga todas as mensagens da sessão.
func (s *Store) DeleteSession(ctx context.Context, sessionID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM wm_messages WHERE session_id = ?`, sessionID)
	return err
}

func (s *Store) one(ctx context.Context, query string, args ...any) (*Record, error) {
	recs, err := s.many(ctx, query, args...)
	if err != nil || len(recs) == 0 {
		return nil, err
	}
	return &recs[0], nil
}

func (s *Store) many(ctx context.Context, query string, args ...any) ([]Record, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Record
	for rows.Next() {
		var (
			rec      Record
			metaJSON string
			blob     []byte
		)
		if err := rows.Scan(&rec.SessionID, &rec.Account, &rec.ChatID, &rec.Source.ID, &rec.Source.FromMe, &rec.Source.Timestamp,
			&rec.Ack, &rec.ReadByMe, &rec.Revoked, &metaJSON, &blob); err != nil {
			return nil, err
		}
		var m meta
		if err := json.Unmarshal([]byte(metaJSON), &m); err != nil {
			return nil, fmt.Errorf("meta inválido da mensagem %s: %w", rec.Source.ID, err)
		}
		rec.Source.Chat, rec.Source.Sender = parseJID(m.Chat), parseJID(m.Sender)
		rec.Source.SenderAlt, rec.Source.RecipientAlt = parseJID(m.SenderAlt), parseJID(m.RecipientAlt)
		rec.Source.PushName, rec.Source.Starred = m.PushName, m.Starred
		if len(blob) > 0 {
			message := &waE2E.Message{}
			if err := proto.Unmarshal(blob, message); err != nil {
				return nil, fmt.Errorf("proto inválido da mensagem %s: %w", rec.Source.ID, err)
			}
			rec.Source.Message = message
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func jidText(j types.JID) string {
	if j.IsEmpty() {
		return ""
	}
	return j.String()
}

func parseJID(raw string) types.JID {
	if raw == "" {
		return types.EmptyJID
	}
	parsed, err := types.ParseJID(raw)
	if err != nil {
		return types.EmptyJID
	}
	return parsed
}

func boolJSON(v bool) string {
	if v {
		return "true"
	}
	return "false"
}
