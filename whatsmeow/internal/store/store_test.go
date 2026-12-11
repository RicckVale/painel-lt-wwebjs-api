package store

import (
	"context"
	"path/filepath"
	"testing"

	"go.mau.fi/whatsmeow/proto/waAdv"
	"go.mau.fi/whatsmeow/types"
)

func openTemp(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "sessions", "whatsmeow.db"), nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// Valida a hipótese da seção 5.2 do contrato: o sqlstore funciona com o driver Go puro via NewWithDB.
func TestOpenMigratesWhatsmeowTablesWithPureGoDriver(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()

	devices, err := s.Container.GetAllDevices(ctx)
	if err != nil {
		t.Fatalf("GetAllDevices: %v", err)
	}
	if len(devices) != 0 {
		t.Fatalf("banco novo não deveria ter devices: %d", len(devices))
	}
	var journal string
	if err := s.DB.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal); err != nil || journal != "wal" {
		t.Errorf("journal_mode = %q (%v), esperado wal", journal, err)
	}
}

func TestSessionMapRoundTrip(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	jid := types.NewADJID("5511999990000", 0, 12)

	if _, ok, err := s.SessionJID(ctx, "s1"); err != nil || ok {
		t.Fatalf("sessão desconhecida: ok=%v err=%v", ok, err)
	}
	if err := s.SetSessionJID(ctx, "s1", jid); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.SessionJID(ctx, "s1")
	if err != nil || !ok || got != jid {
		t.Fatalf("SessionJID = %v ok=%v err=%v, esperado %v", got, ok, err, jid)
	}
	other := types.NewADJID("5511888880000", 0, 3)
	if err := s.SetSessionJID(ctx, "s1", other); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.SessionJID(ctx, "s1"); got != other {
		t.Errorf("parear de novo deveria trocar o JID: %v", got)
	}
	records, err := s.Sessions(ctx)
	if err != nil || len(records) != 1 || records[0].SessionID != "s1" {
		t.Fatalf("Sessions = %v (%v)", records, err)
	}
	if err := s.DeleteSession(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.SessionJID(ctx, "s1"); ok {
		t.Error("sessão apagada ainda aparece")
	}
}

func TestDeviceLifecycleInSqlstore(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	jid := types.NewADJID("5511999990000", 0, 12)

	if device, err := s.Device(ctx, "s1"); err != nil || device != nil {
		t.Fatalf("sem pareamento não há device: %v %v", device, err)
	}

	// O pareamento real preenche ID e Account; aqui o teste simula o que o whatsmeow grava no pair-success.
	device := s.NewDevice()
	device.ID = &jid
	device.Account = &waAdv.ADVSignedDeviceIdentity{
		Details:             []byte{1},
		AccountSignature:    make([]byte, 64),
		AccountSignatureKey: make([]byte, 32),
		DeviceSignature:     make([]byte, 64),
	}
	if err := device.Save(ctx); err != nil {
		t.Fatalf("salvar device: %v", err)
	}
	if err := s.SetSessionJID(ctx, "s1", jid); err != nil {
		t.Fatal(err)
	}

	loaded, err := s.Device(ctx, "s1")
	if err != nil || loaded == nil || loaded.ID == nil || *loaded.ID != jid {
		t.Fatalf("device pareado não voltou do banco: %v %v", loaded, err)
	}

	if err := s.RemoveSessionData(ctx, "s1"); err != nil {
		t.Fatalf("RemoveSessionData: %v", err)
	}
	if device, _ := s.Container.GetDevice(ctx, jid); device != nil {
		t.Error("device deveria ter sido apagado do sqlstore")
	}
	if _, ok, _ := s.SessionJID(ctx, "s1"); ok {
		t.Error("session_map deveria estar limpo")
	}
	if err := s.RemoveSessionData(ctx, "nao-existe"); err != nil {
		t.Errorf("remover sessão inexistente não é erro: %v", err)
	}
}

func TestDeviceClearsOrphanMapRow(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	if err := s.SetSessionJID(ctx, "orfa", types.NewADJID("5511777770000", 0, 5)); err != nil {
		t.Fatal(err)
	}
	device, err := s.Device(ctx, "orfa")
	if err != nil || device != nil {
		t.Fatalf("linha sem device no sqlstore: %v %v", device, err)
	}
	if _, ok, _ := s.SessionJID(ctx, "orfa"); ok {
		t.Error("linha órfã deveria ser removida")
	}
}
