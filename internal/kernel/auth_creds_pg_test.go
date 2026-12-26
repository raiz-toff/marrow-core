package kernel

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestPG_AuthCredentialsAndNamespace4Eyes(t *testing.T) {
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	const pid = "rcn_01950000-0000-7000-8000-000000000001"
	if err := store.UpsertAuthPrincipal(ctx, AuthPrincipalRecord{
		PrincipalID:   pid,
		PrincipalType: "reconciler",
		DisplayName:   "NetBox Reconciler",
	}); err != nil {
		t.Fatalf("UpsertAuthPrincipal: %v", err)
	}

	pubKey := bytes.Repeat([]byte{0x42}, 32)
	if err := store.UpsertAuthCredential(ctx, AuthCredentialRecord{
		CredentialID:    "cred_bot_1",
		PrincipalID:     pid,
		AdapterKind:     "bot-keypair",
		PublicKeyOrHash: pubKey,
		Metadata:        map[string]any{"label": "primary"},
	}); err != nil {
		t.Fatalf("UpsertAuthCredential: %v", err)
	}
	list, err := store.ListAuthCredentials(ctx, pid, "bot-keypair")
	if err != nil || len(list) != 1 || !bytes.Equal(list[0].PublicKeyOrHash, pubKey) || list[0].DisabledAt != nil {
		t.Fatalf("unexpected ListAuthCredentials: list=%+v err=%v", list, err)
	}
	if list[0].Metadata["label"] != "primary" {
		t.Fatalf("unexpected metadata: %+v", list[0].Metadata)
	}

	if err := store.DisableAuthCredential(ctx, "cred_bot_1"); err != nil {
		t.Fatalf("DisableAuthCredential: %v", err)
	}
	after, err := store.ListAuthCredentials(ctx, pid, "")
	if err != nil || len(after) != 1 || after[0].DisabledAt == nil {
		t.Fatalf("expected DisabledAt set, list=%+v err=%v", after, err)
	}
	if err := store.DisableAuthCredential(ctx, "cred_missing"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected ErrNoRows for missing credential, got %v", err)
	}

	// GetNamespace4Eyes returns false for default/absent namespace and true when enabled.
	if enforce, err := store.GetNamespace4Eyes(ctx, defaultNamespaceID); err != nil || enforce {
		t.Fatalf("expected default namespace enforce=false, got %v err=%v", enforce, err)
	}
	if enforce, err := store.GetNamespace4Eyes(ctx, "missing-ns"); err != nil || enforce {
		t.Fatalf("expected missing namespace enforce=false, got %v err=%v", enforce, err)
	}
	strictNS, _ := newUUIDv7String()
	if _, err := store.pool.Exec(ctx, `
		INSERT INTO namespaces (namespace_id, name, enforce_4eyes_on_admins)
		VALUES ($1::uuid, 'strict-prod', true)`, strictNS); err != nil {
		t.Fatalf("insert strict namespace: %v", err)
	}
	if enforce, err := store.GetNamespace4Eyes(ctx, strictNS); err != nil || !enforce {
		t.Fatalf("expected strict namespace UUID enforce=true, got %v err=%v", enforce, err)
	}
	if enforce, err := store.GetNamespace4Eyes(ctx, "strict-prod"); err != nil || !enforce {
		t.Fatalf("expected strict namespace name enforce=true, got %v err=%v", enforce, err)
	}
}
