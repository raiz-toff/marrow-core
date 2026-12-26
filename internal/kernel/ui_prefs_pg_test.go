package kernel

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestPG_PrincipalUIPrefsCRUDAndBounds(t *testing.T) {
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	const alice = "usr_alice"
	const bob = "usr_bob"

	// Absent principal returns empty JSON object.
	got, err := store.GetPrincipalUIPrefs(ctx, alice)
	if err != nil || string(got) != "{}" {
		t.Fatalf("expected {} for absent principal, got %q err=%v", got, err)
	}

	// Upsert, read, overwrite, and verify isolation between principals.
	p1 := []byte(`{"theme_id":"zinc","density":"compact"}`)
	if err := store.PutPrincipalUIPrefs(ctx, alice, p1); err != nil {
		t.Fatalf("PutPrincipalUIPrefs alice 1: %v", err)
	}
	pBob := []byte(`{"theme_id":"slate","density":"default"}`)
	if err := store.PutPrincipalUIPrefs(ctx, bob, pBob); err != nil {
		t.Fatalf("PutPrincipalUIPrefs bob: %v", err)
	}
	p2 := []byte(`{"theme_id":"blueprint","density":"default"}`)
	if err := store.PutPrincipalUIPrefs(ctx, alice, p2); err != nil {
		t.Fatalf("PutPrincipalUIPrefs alice 2: %v", err)
	}

	aliceRaw, err := store.GetPrincipalUIPrefs(ctx, alice)
	if err != nil {
		t.Fatalf("GetPrincipalUIPrefs alice: %v", err)
	}
	var aliceMap map[string]any
	if err := json.Unmarshal(aliceRaw, &aliceMap); err != nil || aliceMap["theme_id"] != "blueprint" {
		t.Fatalf("unexpected alice prefs: %s err=%v", aliceRaw, err)
	}
	bobRaw, err := store.GetPrincipalUIPrefs(ctx, bob)
	if err != nil {
		t.Fatalf("GetPrincipalUIPrefs bob: %v", err)
	}
	var bobMap map[string]any
	if err := json.Unmarshal(bobRaw, &bobMap); err != nil || bobMap["theme_id"] != "slate" {
		t.Fatalf("unexpected bob prefs: %s err=%v", bobRaw, err)
	}

	// Reject non-object, invalid JSON, and trailing bytes.
	var ce *ConstraintError
	for _, bad := range []string{"", "[]", "null", `"str"`, `{bad`, `{"a":1}{"b":2}`} {
		if err := store.PutPrincipalUIPrefs(ctx, alice, []byte(bad)); !errors.As(err, &ce) || ce.Code != "INVALID_REQUEST" {
			t.Fatalf("expected INVALID_REQUEST for %q, got %v", bad, err)
		}
	}

	// Reject > 16 KiB payload.
	oversized := []byte(`{"blob":"` + strings.Repeat("a", maxPrincipalUIPrefsBytes) + `"}`)
	if err := store.PutPrincipalUIPrefs(ctx, alice, oversized); !errors.As(err, &ce) || ce.Code != "PREFS_TOO_LARGE" {
		t.Fatalf("expected PREFS_TOO_LARGE, got %v", err)
	}
}
