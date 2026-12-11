package session

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/appstate"
	waEvents "go.mau.fi/whatsmeow/types/events"
)

// Mesmo texto que apareceu em produção logo após o pareamento.
var prodLTHashErr = fmt.Errorf("failed to decode app state regular_high patches: %w",
	fmt.Errorf("failed to verify snapshot: %w",
		fmt.Errorf("failed to verify patch v194 with key 00000000A516: %w", appstate.ErrMismatchingLTHash)))

func syncErr(name appstate.WAPatchName, fullSync bool, err error) *waEvents.AppStateSyncError {
	return &waEvents.AppStateSyncError{Name: name, FullSync: fullSync, Error: err}
}

func TestAppStateRepairSnapshotMismatchAsksPhoneOnce(t *testing.T) {
	r := newAppStateRepair(30 * time.Minute)
	now := time.Unix(1_800_000_000, 0)

	if got := r.next(syncErr(appstate.WAPatchRegularHigh, true, prodLTHashErr), now); got != appStateRecovery {
		t.Fatalf("snapshot corrompido no full sync: esperava pedir recuperação ao celular, veio %v", got)
	}
	if got := r.next(syncErr(appstate.WAPatchRegularHigh, true, prodLTHashErr), now.Add(time.Minute)); got != appStateNone {
		t.Fatalf("segundo erro dentro do intervalo: esperava não fazer nada, veio %v", got)
	}
	if got := r.next(syncErr(appstate.WAPatchRegularHigh, true, prodLTHashErr), now.Add(31*time.Minute)); got != appStateRecovery {
		t.Fatalf("depois do intervalo: esperava pedir recuperação de novo, veio %v", got)
	}
}

func TestAppStateRepairPatchMismatchTriesFullSyncThenPhone(t *testing.T) {
	r := newAppStateRepair(30 * time.Minute)
	now := time.Unix(1_800_000_000, 0)
	patchErr := fmt.Errorf("failed to verify patch v10: %w", appstate.ErrMismatchingPatchMAC)

	if got := r.next(syncErr(appstate.WAPatchRegular, false, patchErr), now); got != appStateFullSync {
		t.Fatalf("patch incremental corrompido: esperava full sync, veio %v", got)
	}
	// O full sync disparado também falhou: agora o pedido vai ao celular.
	if got := r.next(syncErr(appstate.WAPatchRegular, true, prodLTHashErr), now.Add(time.Second)); got != appStateRecovery {
		t.Fatalf("full sync falhou: esperava pedir recuperação, veio %v", got)
	}
	if got := r.next(syncErr(appstate.WAPatchRegular, false, patchErr), now.Add(2*time.Second)); got != appStateNone {
		t.Fatalf("tudo já tentado: esperava não fazer nada, veio %v", got)
	}
	if got := r.next(syncErr(appstate.WAPatchRegular, false, patchErr), now.Add(31*time.Minute)); got != appStateFullSync {
		t.Fatalf("depois do intervalo: esperava full sync de novo, veio %v", got)
	}
}

func TestAppStateRepairIncrementalErrorAfterFullSyncUsedGoesToPhone(t *testing.T) {
	r := newAppStateRepair(30 * time.Minute)
	now := time.Unix(1_800_000_000, 0)
	_ = r.next(syncErr(appstate.WAPatchRegularLow, false, prodLTHashErr), now)
	if got := r.next(syncErr(appstate.WAPatchRegularLow, false, prodLTHashErr), now.Add(time.Second)); got != appStateRecovery {
		t.Fatalf("full sync já usado: esperava pedir recuperação, veio %v", got)
	}
}

func TestAppStateRepairIgnoresNonCorruptionErrors(t *testing.T) {
	r := newAppStateRepair(30 * time.Minute)
	now := time.Unix(1_800_000_000, 0)
	for _, err := range []error{
		fmt.Errorf("failed to decode: %w", appstate.ErrKeyNotFound),
		errors.New("failed to fetch app state regular_high patches: timeout"),
		nil,
	} {
		if got := r.next(syncErr(appstate.WAPatchRegularHigh, true, err), now); got != appStateNone {
			t.Fatalf("erro %v não é corrupção: esperava não fazer nada, veio %v", err, got)
		}
	}
	if got := r.next(nil, now); got != appStateNone {
		t.Fatalf("evento nil: esperava não fazer nada, veio %v", got)
	}
}

func TestAppStateRepairCollectionsAreIndependent(t *testing.T) {
	r := newAppStateRepair(30 * time.Minute)
	now := time.Unix(1_800_000_000, 0)
	if got := r.next(syncErr(appstate.WAPatchRegularHigh, true, prodLTHashErr), now); got != appStateRecovery {
		t.Fatalf("regular_high: veio %v", got)
	}
	if got := r.next(syncErr(appstate.WAPatchCriticalBlock, true, prodLTHashErr), now); got != appStateRecovery {
		t.Fatalf("critical_block não deve herdar a tentativa de regular_high: veio %v", got)
	}
}
