// Package store abre o SQLite único do serviço (<SESSIONS_PATH>/whatsmeow.db): o sqlstore do whatsmeow
// (um device por sessão) e a tabela própria session_map, que liga o sessionId do Floume ao JID do device.
//
// O driver é o modernc.org/sqlite (Go puro, sem CGO), entregue ao sqlstore por NewWithDB com o dialeto
// "sqlite3". As tabelas de chats, mensagens e contatos entram nas próximas fatias, neste mesmo arquivo de banco.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	wastore "go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	waLog "go.mau.fi/whatsmeow/util/log"
	_ "modernc.org/sqlite" // driver "sqlite"
)

// Store reúne a conexão, o container do whatsmeow e o session_map.
type Store struct {
	DB        *sql.DB
	Container *sqlstore.Container
}

// SessionRecord é uma linha do session_map.
type SessionRecord struct {
	SessionID string
	JID       types.JID
}

const schema = `
CREATE TABLE IF NOT EXISTS session_map (
	session_id TEXT PRIMARY KEY,
	jid        TEXT,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
)`

// Open cria a pasta se faltar, abre o banco e aplica as migrações do whatsmeow e a tabela própria.
func Open(ctx context.Context, path string, log waLog.Logger) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("criar pasta de sessões: %w", err)
	}
	// foreign_keys é exigido pelo Upgrade do sqlstore. WAL + busy_timeout para leitura e escrita concorrentes;
	// _txlock=immediate evita o SQLITE_BUSY de transação que começa lendo e depois escreve.
	dsn := "file:" + path +
		"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(10000)&_pragma=synchronous(NORMAL)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("abrir banco: %w", err)
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("abrir banco: %w", err)
	}
	// O arquivo guarda as chaves das sessões: só o dono lê.
	_ = os.Chmod(path, 0o600)

	container := sqlstore.NewWithDB(db, "sqlite3", log)
	// NewWithDB não migra sozinho.
	if err := container.Upgrade(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrar tabelas do whatsmeow: %w", err)
	}
	if _, err := db.ExecContext(ctx, schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("criar session_map: %w", err)
	}
	return &Store{DB: db, Container: container}, nil
}

// Close fecha o banco.
func (s *Store) Close() error {
	return s.DB.Close()
}

// SessionJID devolve o JID pareado da sessão; ok=false se a sessão não tem device salvo.
func (s *Store) SessionJID(ctx context.Context, sessionID string) (jid types.JID, ok bool, err error) {
	var raw sql.NullString
	err = s.DB.QueryRowContext(ctx, `SELECT jid FROM session_map WHERE session_id = ?`, sessionID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return types.EmptyJID, false, nil
	}
	if err != nil {
		return types.EmptyJID, false, err
	}
	if !raw.Valid || raw.String == "" {
		return types.EmptyJID, false, nil
	}
	jid, err = types.ParseJID(raw.String)
	if err != nil {
		return types.EmptyJID, false, fmt.Errorf("jid inválido no session_map: %w", err)
	}
	return jid, true, nil
}

// SetSessionJID grava (ou troca) o JID do device da sessão. Chamado no pareamento.
func (s *Store) SetSessionJID(ctx context.Context, sessionID string, jid types.JID) error {
	now := time.Now().Unix()
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO session_map (session_id, jid, created_at, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (session_id) DO UPDATE SET jid = excluded.jid, updated_at = excluded.updated_at`,
		sessionID, jid.String(), now, now)
	return err
}

// DeleteSession remove a linha da sessão no session_map (não apaga o device do whatsmeow).
func (s *Store) DeleteSession(ctx context.Context, sessionID string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM session_map WHERE session_id = ?`, sessionID)
	return err
}

// Sessions lista as sessões com device pareado, em ordem de id.
func (s *Store) Sessions(ctx context.Context) ([]SessionRecord, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT session_id, jid FROM session_map WHERE jid IS NOT NULL AND jid <> '' ORDER BY session_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionRecord
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		jid, err := types.ParseJID(raw)
		if err != nil {
			continue
		}
		out = append(out, SessionRecord{SessionID: id, JID: jid})
	}
	return out, rows.Err()
}

// Device devolve o device pareado da sessão, ou nil se não houver. Linha órfã (device apagado) é limpa.
func (s *Store) Device(ctx context.Context, sessionID string) (*wastore.Device, error) {
	jid, ok, err := s.SessionJID(ctx, sessionID)
	if err != nil || !ok {
		return nil, err
	}
	device, err := s.Container.GetDevice(ctx, jid)
	if err != nil {
		return nil, err
	}
	if device == nil {
		return nil, s.DeleteSession(ctx, sessionID)
	}
	return device, nil
}

// NewDevice cria um device em memória; ele só vai para o banco quando o pareamento conclui.
func (s *Store) NewDevice() *wastore.Device {
	return s.Container.NewDevice()
}

// RemoveSessionData apaga o device pareado (se existir) e a linha do session_map, sem falar com o WhatsApp.
// É o equivalente ao removeAuthDir do Node: o próximo start pede QR novo.
func (s *Store) RemoveSessionData(ctx context.Context, sessionID string) error {
	device, err := s.Device(ctx, sessionID)
	if err != nil {
		return err
	}
	if device != nil {
		if err := device.Delete(ctx); err != nil {
			return err
		}
	}
	return s.DeleteSession(ctx, sessionID)
}
