package kernel

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestPG_NamespacesCRUD(t *testing.T) {
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Default namespace is always seeded and returned.
	initial, err := store.ListNamespaces(ctx, false)
	if err != nil || len(initial) != 1 || initial[0].NamespaceID != defaultNamespaceID || initial[0].Name != "default" {
		t.Fatalf("unexpected initial namespaces: %+v err=%v", initial, err)
	}

	// Create auto-generates UUIDv7.
	alpha, err := store.CreateNamespace(ctx, NamespaceRecord{
		Name:                 "alpha-prod",
		Description:          "Primary site",
		Enforce4EyesOnAdmins: false,
	})
	if err != nil {
		t.Fatalf("CreateNamespace alpha: %v", err)
	}
	if alpha.NamespaceID == "" || alpha.Name != "alpha-prod" || alpha.Description != "Primary site" || alpha.ArchivedAt != nil {
		t.Fatalf("unexpected created namespace: %+v", alpha)
	}

	// Duplicate name returns conflict error.
	var ce *ConstraintError
	if _, err := store.CreateNamespace(ctx, NamespaceRecord{Name: "alpha-prod"}); !errors.As(err, &ce) || ce.Code != "NAMESPACE_EXISTS" {
		t.Fatalf("expected NAMESPACE_EXISTS on duplicate name, got %v", err)
	}

	// Update enforce_4eyes_on_admins and description by name.
	newDesc := "Updated site"
	strict := true
	updated, err := store.UpdateNamespace(ctx, "alpha-prod", &newDesc, &strict, nil)
	if err != nil {
		t.Fatalf("UpdateNamespace by name: %v", err)
	}
	if updated.Description != newDesc || !updated.Enforce4EyesOnAdmins || updated.ArchivedAt != nil {
		t.Fatalf("unexpected updated namespace: %+v", updated)
	}

	// Archive by UUID hides from default ListNamespaces but appears with includeArchived=true.
	archive := true
	archived, err := store.UpdateNamespace(ctx, alpha.NamespaceID, nil, nil, &archive)
	if err != nil || archived.ArchivedAt == nil {
		t.Fatalf("expected archived_at set, got %+v err=%v", archived, err)
	}
	activeList, err := store.ListNamespaces(ctx, false)
	if err != nil || len(activeList) != 1 || activeList[0].NamespaceID != defaultNamespaceID {
		t.Fatalf("expected archived namespace excluded, got %+v err=%v", activeList, err)
	}
	allList, err := store.ListNamespaces(ctx, true)
	if err != nil || len(allList) != 2 || allList[0].Name != "alpha-prod" || allList[1].Name != "default" {
		t.Fatalf("expected sorted list with archived included, got %+v err=%v", allList, err)
	}

	// Unarchive restores visibility.
	unarchive := false
	restored, err := store.UpdateNamespace(ctx, alpha.NamespaceID, nil, nil, &unarchive)
	if err != nil || restored.ArchivedAt != nil {
		t.Fatalf("expected archived_at cleared, got %+v err=%v", restored, err)
	}

	// Archiving the default namespace is forbidden by UUID or name.
	if _, err := store.UpdateNamespace(ctx, defaultNamespaceID, nil, nil, &archive); !errors.As(err, &ce) || ce.Code != "DEFAULT_NAMESPACE_PROTECTED" {
		t.Fatalf("expected DEFAULT_NAMESPACE_PROTECTED for default UUID, got %v", err)
	}
	if _, err := store.UpdateNamespace(ctx, "default", nil, nil, &archive); !errors.As(err, &ce) || ce.Code != "DEFAULT_NAMESPACE_PROTECTED" {
		t.Fatalf("expected DEFAULT_NAMESPACE_PROTECTED for default name, got %v", err)
	}

	// Missing namespace returns ErrNoRows.
	if _, err := store.UpdateNamespace(ctx, "does-not-exist", &newDesc, nil, nil); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected ErrNoRows for missing namespace, got %v", err)
	}
}
