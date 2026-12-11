package chatstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	waEvents "go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// Tabelas próprias, no mesmo SQLite do serviço (<SESSIONS_PATH>/whatsmeow.db). O prefixo floume_ evita
// colisão com as tabelas whatsmeow_* e com tabelas de outras fatias. Só CREATE ... IF NOT EXISTS:
// mudança aditiva, sem tocar no que já existe. Para voltar atrás basta apagar as duas tabelas.
const schema = `
CREATE TABLE IF NOT EXISTS floume_chats (
	session_id   TEXT    NOT NULL,
	chat_id      TEXT    NOT NULL,
	name         TEXT    NOT NULL DEFAULT '',
	unread_count INTEGER NOT NULL DEFAULT 0,
	ts           INTEGER NOT NULL DEFAULT 0,
	archived     INTEGER NOT NULL DEFAULT 0,
	pinned       INTEGER NOT NULL DEFAULT 0,
	mute_end     INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (session_id, chat_id)
);
CREATE TABLE IF NOT EXISTS floume_messages (
	session_id TEXT    NOT NULL,
	chat_id    TEXT    NOT NULL,
	msg_id     TEXT    NOT NULL,
	ts         INTEGER NOT NULL DEFAULT 0,
	from_me    INTEGER NOT NULL DEFAULT 0,
	ack        INTEGER NOT NULL DEFAULT 0,
	read_by_me INTEGER NOT NULL DEFAULT 0,
	body_lc    TEXT    NOT NULL DEFAULT '',
	info       BLOB    NOT NULL,
	raw        BLOB    NOT NULL,
	PRIMARY KEY (session_id, chat_id, msg_id)
);
CREATE INDEX IF NOT EXISTS floume_messages_chat_ts ON floume_messages (session_id, chat_id, ts);
CREATE INDEX IF NOT EXISTS floume_messages_id ON floume_messages (session_id, msg_id);
`

// querier é o que *sql.DB e *sql.Tx têm em comum.
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Chat é uma linha de floume_chats. ID está no formato whatsapp-web.js (@c.us, @g.us, @lid).
type Chat struct {
	ID          string
	Name        string
	UnreadCount int
	Timestamp   int64
	Archived    bool
	// Pinned guarda o instante (segundos) em que a conversa foi fixada; 0 = não fixada.
	Pinned int64
	// MuteEnd em segundos: -1 = silenciada para sempre; 0 = com som.
	MuteEnd int64
}

// ChatPatch altera só os campos preenchidos.
type ChatPatch struct {
	Name        *string
	UnreadCount *int
	Timestamp   *int64
	Archived    *bool
	Pinned      *int64
	MuteEnd     *int64
}

// StoredMessage é uma mensagem guardada: os metadados do whatsmeow e o proto original.
type StoredMessage struct {
	ChatID    string
	ID        string
	Timestamp int64
	FromMe    bool
	// Ack na escala do whatsapp-web.js (-1 erro, 0 pendente, 1 servidor, 2 entregue, 3 lida, 4 reproduzida).
	Ack      int
	ReadByMe bool
	Info     types.MessageInfo
	Raw      *waE2E.Message
}

func nullable[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

const chatColumns = `chat_id, name, unread_count, ts, archived, pinned, mute_end`

func scanChat(row interface{ Scan(...any) error }) (Chat, error) {
	var c Chat
	var archived int
	err := row.Scan(&c.ID, &c.Name, &c.UnreadCount, &c.Timestamp, &archived, &c.Pinned, &c.MuteEnd)
	c.Archived = archived != 0
	return c, err
}

func getChat(ctx context.Context, q querier, sessionID, chatID string) (Chat, bool, error) {
	c, err := scanChat(q.QueryRowContext(ctx,
		`SELECT `+chatColumns+` FROM floume_chats WHERE session_id = ? AND chat_id = ?`, sessionID, chatID))
	if errors.Is(err, sql.ErrNoRows) {
		return Chat{}, false, nil
	}
	return c, err == nil, err
}

// upsertChat cria a conversa se faltar e aplica o patch.
func upsertChat(ctx context.Context, q querier, sessionID, chatID string, p ChatPatch) error {
	if chatID == "" {
		return nil
	}
	if _, err := q.ExecContext(ctx,
		`INSERT INTO floume_chats (session_id, chat_id) VALUES (?, ?) ON CONFLICT (session_id, chat_id) DO NOTHING`,
		sessionID, chatID); err != nil {
		return err
	}
	var archived any
	if p.Archived != nil {
		archived = boolInt(*p.Archived)
	}
	var unread any
	if p.UnreadCount != nil {
		unread = max(0, *p.UnreadCount)
	}
	_, err := q.ExecContext(ctx, `
		UPDATE floume_chats SET
			name = COALESCE(?, name),
			unread_count = COALESCE(?, unread_count),
			ts = COALESCE(?, ts),
			archived = COALESCE(?, archived),
			pinned = COALESCE(?, pinned),
			mute_end = COALESCE(?, mute_end)
		WHERE session_id = ? AND chat_id = ?`,
		nullable(p.Name), unread, nullable(p.Timestamp), archived, nullable(p.Pinned), nullable(p.MuteEnd),
		sessionID, chatID)
	return err
}

// touchChat cria a conversa se faltar e só avança o horário (mensagem mais nova que a última conhecida).
func touchChat(ctx context.Context, q querier, sessionID, chatID string, ts int64) error {
	_, err := q.ExecContext(ctx, `
		INSERT INTO floume_chats (session_id, chat_id, ts) VALUES (?, ?, ?)
		ON CONFLICT (session_id, chat_id) DO UPDATE SET ts = MAX(ts, excluded.ts)`,
		sessionID, chatID, ts)
	return err
}

func listChats(ctx context.Context, q querier, sessionID string) ([]Chat, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+chatColumns+` FROM floume_chats WHERE session_id = ? ORDER BY ts DESC, chat_id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Chat
	for rows.Next() {
		c, err := scanChat(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func deleteChat(ctx context.Context, q querier, sessionID, chatID string) error {
	if _, err := q.ExecContext(ctx, `DELETE FROM floume_messages WHERE session_id = ? AND chat_id = ?`, sessionID, chatID); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `DELETE FROM floume_chats WHERE session_id = ? AND chat_id = ?`, sessionID, chatID)
	return err
}

func clearChatMessages(ctx context.Context, q querier, sessionID, chatID string) error {
	_, err := q.ExecContext(ctx, `DELETE FROM floume_messages WHERE session_id = ? AND chat_id = ?`, sessionID, chatID)
	return err
}

func deleteSessionRows(ctx context.Context, q querier, sessionID string) error {
	if _, err := q.ExecContext(ctx, `DELETE FROM floume_messages WHERE session_id = ?`, sessionID); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `DELETE FROM floume_chats WHERE session_id = ?`, sessionID)
	return err
}

// moveChat passa a conversa (e as mensagens) do id antigo para o novo: é o que acontece quando o LID
// de um contato ganha telefone conhecido. Se o destino já existe, as mensagens se juntam nele.
func moveChat(ctx context.Context, q querier, sessionID, fromID, toID string) error {
	if fromID == toID {
		return nil
	}
	if _, err := q.ExecContext(ctx,
		`UPDATE OR IGNORE floume_messages SET chat_id = ? WHERE session_id = ? AND chat_id = ?`, toID, sessionID, fromID); err != nil {
		return err
	}
	if _, err := q.ExecContext(ctx,
		`DELETE FROM floume_messages WHERE session_id = ? AND chat_id = ?`, sessionID, fromID); err != nil {
		return err
	}
	if _, err := q.ExecContext(ctx,
		`UPDATE OR IGNORE floume_chats SET chat_id = ? WHERE session_id = ? AND chat_id = ?`, toID, sessionID, fromID); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `DELETE FROM floume_chats WHERE session_id = ? AND chat_id = ?`, sessionID, fromID)
	return err
}

func chatExists(ctx context.Context, q querier, sessionID, chatID string) (bool, error) {
	var one int
	err := q.QueryRowContext(ctx,
		`SELECT 1 FROM floume_chats WHERE session_id = ? AND chat_id = ?`, sessionID, chatID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// ---- mensagens ----

func encodeInfo(info types.MessageInfo) ([]byte, error) {
	// O certificado de nome verificado é um proto grande que não faz falta para servir histórico.
	info.VerifiedName = nil
	return json.Marshal(info)
}

func messageExists(ctx context.Context, q querier, sessionID, chatID, msgID string) (bool, error) {
	var one int
	err := q.QueryRowContext(ctx,
		`SELECT 1 FROM floume_messages WHERE session_id = ? AND chat_id = ? AND msg_id = ?`, sessionID, chatID, msgID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// putMessage grava (ou atualiza) a mensagem. known=true quando o id já estava guardado nessa conversa.
// O ack nunca regride e o "lida por mim" é preservado.
func putMessage(ctx context.Context, q querier, sessionID, chatID string, evt *waEvents.Message, ack int, body string) (known bool, err error) {
	raw := evt.RawMessage
	if raw == nil {
		raw = evt.Message
	}
	rawBytes, err := proto.Marshal(raw)
	if err != nil {
		return false, fmt.Errorf("serializar proto da mensagem: %w", err)
	}
	infoBytes, err := encodeInfo(evt.Info)
	if err != nil {
		return false, fmt.Errorf("serializar metadados da mensagem: %w", err)
	}
	msgID := string(evt.Info.ID)
	known, err = messageExists(ctx, q, sessionID, chatID, msgID)
	if err != nil {
		return false, err
	}
	_, err = q.ExecContext(ctx, `
		INSERT INTO floume_messages (session_id, chat_id, msg_id, ts, from_me, ack, body_lc, info, raw)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (session_id, chat_id, msg_id) DO UPDATE SET
			ts = excluded.ts, body_lc = excluded.body_lc, info = excluded.info, raw = excluded.raw,
			ack = MAX(ack, excluded.ack)`,
		sessionID, chatID, msgID, evt.Info.Timestamp.Unix(), boolInt(evt.Info.IsFromMe), ack,
		strings.ToLower(body), infoBytes, rawBytes)
	return known, err
}

// pruneMessages mantém só as `keep` mensagens mais novas da conversa.
func pruneMessages(ctx context.Context, q querier, sessionID, chatID string, keep int) error {
	if keep <= 0 {
		return nil
	}
	_, err := q.ExecContext(ctx, `
		DELETE FROM floume_messages WHERE session_id = ? AND chat_id = ? AND msg_id IN (
			SELECT msg_id FROM floume_messages WHERE session_id = ? AND chat_id = ?
			ORDER BY ts DESC, rowid DESC LIMIT -1 OFFSET ?)`,
		sessionID, chatID, sessionID, chatID, keep)
	return err
}

const messageColumns = `chat_id, msg_id, ts, from_me, ack, read_by_me, info, raw`

func scanMessage(row interface{ Scan(...any) error }) (*StoredMessage, error) {
	var m StoredMessage
	var fromMe, readByMe int
	var infoBytes, rawBytes []byte
	if err := row.Scan(&m.ChatID, &m.ID, &m.Timestamp, &fromMe, &m.Ack, &readByMe, &infoBytes, &rawBytes); err != nil {
		return nil, err
	}
	m.FromMe, m.ReadByMe = fromMe != 0, readByMe != 0
	if err := json.Unmarshal(infoBytes, &m.Info); err != nil {
		return nil, fmt.Errorf("metadados da mensagem %s ilegíveis: %w", m.ID, err)
	}
	m.Raw = &waE2E.Message{}
	if err := proto.Unmarshal(rawBytes, m.Raw); err != nil {
		return nil, fmt.Errorf("proto da mensagem %s ilegível: %w", m.ID, err)
	}
	return &m, nil
}

func scanMessages(rows *sql.Rows, err error) ([]*StoredMessage, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*StoredMessage
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func getMessage(ctx context.Context, q querier, sessionID, chatID, msgID string) (*StoredMessage, error) {
	m, err := scanMessage(q.QueryRowContext(ctx,
		`SELECT `+messageColumns+` FROM floume_messages WHERE session_id = ? AND chat_id = ? AND msg_id = ?`,
		sessionID, chatID, msgID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return m, err
}

func findMessageByID(ctx context.Context, q querier, sessionID, msgID string) (*StoredMessage, error) {
	m, err := scanMessage(q.QueryRowContext(ctx,
		`SELECT `+messageColumns+` FROM floume_messages WHERE session_id = ? AND msg_id = ? ORDER BY ts DESC LIMIT 1`,
		sessionID, msgID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return m, err
}

// messageFilter são os filtros do fetchMessages. Limit > 0 devolve as mais novas.
type messageFilter struct {
	FromMe *bool
	Since  *int64
	MsgID  string
	Limit  int
}

// listMessages devolve as mensagens da conversa em ordem crescente de horário.
func listMessages(ctx context.Context, q querier, sessionID, chatID string, f messageFilter) ([]*StoredMessage, error) {
	query := `SELECT ` + messageColumns + ` FROM floume_messages WHERE session_id = ? AND chat_id = ?`
	args := []any{sessionID, chatID}
	if f.FromMe != nil {
		query += ` AND from_me = ?`
		args = append(args, boolInt(*f.FromMe))
	}
	if f.Since != nil {
		query += ` AND ts >= ?`
		args = append(args, *f.Since)
	}
	if f.MsgID != "" {
		query += ` AND msg_id = ?`
		args = append(args, f.MsgID)
	}
	query += ` ORDER BY ts DESC, rowid DESC`
	if f.Limit > 0 {
		query += ` LIMIT ?`
		args = append(args, f.Limit)
	}
	out, err := scanMessages(q.QueryContext(ctx, query, args...))
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

func countMessages(ctx context.Context, q querier, sessionID, chatID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM floume_messages WHERE session_id = ? AND chat_id = ?`, sessionID, chatID).Scan(&n)
	return n, err
}

func oldestMessage(ctx context.Context, q querier, sessionID, chatID string) (*StoredMessage, error) {
	m, err := scanMessage(q.QueryRowContext(ctx,
		`SELECT `+messageColumns+` FROM floume_messages WHERE session_id = ? AND chat_id = ? ORDER BY ts ASC, rowid ASC LIMIT 1`,
		sessionID, chatID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return m, err
}

func lastMessage(ctx context.Context, q querier, sessionID, chatID string) (*StoredMessage, error) {
	m, err := scanMessage(q.QueryRowContext(ctx,
		`SELECT `+messageColumns+` FROM floume_messages WHERE session_id = ? AND chat_id = ? ORDER BY ts DESC, rowid DESC LIMIT 1`,
		sessionID, chatID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return m, err
}

// lastMessages devolve a mensagem mais nova de cada conversa da sessão, em uma consulta só.
func lastMessages(ctx context.Context, q querier, sessionID string) (map[string]*StoredMessage, error) {
	list, err := scanMessages(q.QueryContext(ctx, `
		SELECT m.chat_id, m.msg_id, m.ts, m.from_me, m.ack, m.read_by_me, m.info, m.raw
		FROM floume_messages m
		JOIN (SELECT chat_id, MAX(ts) AS ts FROM floume_messages WHERE session_id = ? GROUP BY chat_id) last
			ON last.chat_id = m.chat_id AND last.ts = m.ts
		WHERE m.session_id = ?
		ORDER BY m.rowid`, sessionID, sessionID))
	if err != nil {
		return nil, err
	}
	out := make(map[string]*StoredMessage, len(list))
	for _, m := range list {
		out[m.ChatID] = m
	}
	return out, nil
}

func unreadMessages(ctx context.Context, q querier, sessionID, chatID string, limit int) ([]*StoredMessage, error) {
	return scanMessages(q.QueryContext(ctx, `
		SELECT `+messageColumns+` FROM floume_messages
		WHERE session_id = ? AND chat_id = ? AND from_me = 0 AND read_by_me = 0
		ORDER BY ts DESC, rowid DESC LIMIT ?`, sessionID, chatID, limit))
}

func markMessagesRead(ctx context.Context, q querier, sessionID, chatID string) error {
	_, err := q.ExecContext(ctx,
		`UPDATE floume_messages SET read_by_me = 1 WHERE session_id = ? AND chat_id = ? AND from_me = 0 AND read_by_me = 0`,
		sessionID, chatID)
	return err
}

// raiseAck sobe o ack de uma mensagem nossa (nunca desce).
func raiseAck(ctx context.Context, q querier, sessionID, chatID, msgID string, ack int) error {
	_, err := q.ExecContext(ctx,
		`UPDATE floume_messages SET ack = ? WHERE session_id = ? AND chat_id = ? AND msg_id = ? AND from_me = 1 AND ack < ?`,
		ack, sessionID, chatID, msgID, ack)
	return err
}

func deleteMessage(ctx context.Context, q querier, sessionID, chatID, msgID string) error {
	_, err := q.ExecContext(ctx,
		`DELETE FROM floume_messages WHERE session_id = ? AND chat_id = ? AND msg_id = ?`, sessionID, chatID, msgID)
	return err
}

func replaceMessageContent(ctx context.Context, q querier, sessionID, chatID, msgID string, content *waE2E.Message, body string) error {
	rawBytes, err := proto.Marshal(content)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx,
		`UPDATE floume_messages SET raw = ?, body_lc = ? WHERE session_id = ? AND chat_id = ? AND msg_id = ?`,
		rawBytes, strings.ToLower(body), sessionID, chatID, msgID)
	return err
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// searchMessages procura o texto (sem diferenciar maiúsculas) nas mensagens guardadas, das mais novas para as mais antigas.
func searchMessages(ctx context.Context, q querier, sessionID, chatID, text string, limit, offset int) ([]*StoredMessage, error) {
	query := `SELECT ` + messageColumns + ` FROM floume_messages WHERE session_id = ? AND body_lc LIKE ? ESCAPE '\'`
	args := []any{sessionID, "%" + likeEscaper.Replace(strings.ToLower(text)) + "%"}
	if chatID != "" {
		query += ` AND chat_id = ?`
		args = append(args, chatID)
	}
	query += ` ORDER BY ts DESC, rowid DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	return scanMessages(q.QueryContext(ctx, query, args...))
}
