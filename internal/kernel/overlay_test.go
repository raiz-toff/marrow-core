package kernel

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestValidateBranchSpec(t *testing.T) {
	valid := BranchSpec{
		BranchID:       10,
		Name:           "b/overlay-10",
		ParentBranchID: 0,
		HotPinTTL:      0,
	}
	if err := validateBranchSpec(valid); err != nil {
		t.Fatalf("expected valid default TTL spec, got %v", err)
	}
	valid.HotPinTTL = maxHotPinTTL
	if err := validateBranchSpec(valid); err != nil {
		t.Fatalf("expected valid 6h TTL spec, got %v", err)
	}

	cases := []struct {
		name string
		spec BranchSpec
	}{
		{"zero_branch_id", BranchSpec{BranchID: 0, Name: "main"}},
		{"negative_branch_id", BranchSpec{BranchID: -1, Name: "b/neg"}},
		{"empty_name", BranchSpec{BranchID: 1, Name: "   "}},
		{"negative_parent", BranchSpec{BranchID: 1, Name: "b/bad-parent", ParentBranchID: -2}},
		{"negative_ttl", BranchSpec{BranchID: 1, Name: "b/neg-ttl", HotPinTTL: -time.Second}},
		{"over_max_ttl", BranchSpec{BranchID: 1, Name: "b/long-ttl", HotPinTTL: maxHotPinTTL + time.Second}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateBranchSpec(tc.spec); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestNormalizeAndValidateBatch(t *testing.T) {
	t.Run("defaults_namespace_and_plane", func(t *testing.T) {
		got, err := normalizeAndValidateBatch(MutationBatch{
			BranchID:    1,
			CommitPlane: "intended",
			Entities: []EntityMutation{
				{Op: "create", KindID: "core.Node", EntityID: "01940000-0000-7000-8000-000000000001"},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got[0].NamespaceID != defaultNamespaceID {
			t.Fatalf("expected default namespace, got %q", got[0].NamespaceID)
		}
		if got[0].Plane != "intended" {
			t.Fatalf("expected plane 'intended', got %q", got[0].Plane)
		}
	})

	t.Run("rejects_invalid_inputs", func(t *testing.T) {
		bad := []MutationBatch{
			{BranchID: -1, CommitPlane: "intended"},
			{BranchID: 0, CommitPlane: "schema"},
			{BranchID: 0, CommitPlane: "intended", Entities: []EntityMutation{{Op: "upsert", KindID: "k", EntityID: "e"}}},
			{BranchID: 0, CommitPlane: "intended", Entities: []EntityMutation{{Op: "create", KindID: "", EntityID: "e"}}},
			{BranchID: 0, CommitPlane: "intended", Entities: []EntityMutation{{Op: "create", KindID: "k", EntityID: ""}}},
			{BranchID: 0, CommitPlane: "intended", Entities: []EntityMutation{{Op: "create", KindID: "k", EntityID: "e", Plane: "paired"}}},
		}
		for i, b := range bad {
			if _, err := normalizeAndValidateBatch(b); err == nil {
				t.Fatalf("case %d: expected validation error, got nil", i)
			}
		}
	})
}

func TestCommitMutation_DirectMainWriteForbidden(t *testing.T) {
	store := &PGStore{}
	_, err := store.CommitMutation(context.Background(), MutationBatch{
		BranchID:      0,
		CommitPlane:   "intended",
		PrincipalID:   "agt_01940000-0000-7000-8000-000000000001",
		PrincipalType: "agent",
	})
	var ce *ConstraintError
	if !errors.As(err, &ce) {
		t.Fatalf("expected *ConstraintError, got %T (%v)", err, err)
	}
	if ce.Code != "DIRECT_MAIN_WRITE_FORBIDDEN" {
		t.Fatalf("expected DIRECT_MAIN_WRITE_FORBIDDEN, got %q", ce.Code)
	}
}

func TestHelpers_StatusFieldsAndRefs(t *testing.T) {
	if !isTerminalBranchStatus("merged") || !isTerminalBranchStatus("aborted") || !isTerminalBranchStatus("expired_retry_limit") {
		t.Fatal("expected terminal statuses to be rejected")
	}
	if isTerminalBranchStatus("open") || isTerminalBranchStatus("pending_human_approval") {
		t.Fatal("expected active statuses to be allowed")
	}
	if err := validateFieldKeys(map[string]any{"label": "ok"}, []string{"label", "weight"}); err != nil {
		t.Fatalf("unexpected error for declared field: %v", err)
	}
	if err := validateFieldKeys(map[string]any{"undeclared": 1}, []string{"label"}); err == nil {
		t.Fatal("expected error for undeclared field")
	}
	refs := uniqueEntityRefs([]EntityMutation{
		{EntityID: "b"},
		{EntityID: "a"},
		{EntityID: "b"},
	})
	if len(refs) != 2 || refs[0] != "a" || refs[1] != "b" {
		t.Fatalf("unexpected entity refs: %v", refs)
	}
}
