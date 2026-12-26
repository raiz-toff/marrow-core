package mcp

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
)

type rlStubStore struct {
	*stubStore
}

func (s *rlStubStore) LoadManagedOwners(context.Context, string, []string) (map[string]string, error) {
	return map[string]string{}, nil
}

func (s *rlStubStore) CommitMutation(_ context.Context, b kernel.MutationBatch) (kernel.CommitReceipt, error) {
	return kernel.CommitReceipt{BranchID: b.BranchID, SnapshotSeq: 2, SnapshotID: "7@2"}, nil
}

func (s *rlStubStore) DryRunMerge(context.Context, kernel.MergeRequest) (kernel.MergeResult, error) {
	return kernel.MergeResult{HTTPStatus: 200, BranchID: 7, SnapshotID: "7@1"}, nil
}

func TestMCP_ToolBranchPatchRateLimit(t *testing.T) {
	st := &rlStubStore{
		stubStore: &stubStore{
			branch: kernel.BranchRecord{BranchID: 7, Name: "b/rl", Status: "open", LastSnapshotSeq: 1},
		},
	}
	v, _ := newTestSigner(t)
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	srv, err := NewServer(Config{Store: st, Verifier: v, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	cap := auth.Capability{
		PrincipalID: "agt_rl", PrincipalType: "agent",
		AllowedNamespaces: []string{defaultNS}, AllowedBranches: []string{"*"},
		AllowedPlanes: []string{"intended"}, AllowedOperations: []string{"write", "branch.patch"},
		SchemaScopes:          []auth.SchemaScope{{Kind: "*"}},
		MaxMutationsPerMinute: 1,
	}
	ent := []kernel.EntityMutation{{Op: "create", KindID: "core.node", EntityID: "00000000-0000-7000-8000-000000000001", Plane: "intended", Fields: map[string]any{"name": "n1"}}}
	dryRaw, _ := json.Marshal(map[string]any{"branch_id": 7, "commit_plane": "intended", "batch_mode": "strict_atomic", "dry_run": true, "entities": ent})
	raw, _ := json.Marshal(map[string]any{"branch_id": 7, "commit_plane": "intended", "batch_mode": "strict_atomic", "entities": ent})

	if _, te := srv.toolBranchPatch(context.Background(), cap, dryRaw); te != nil {
		t.Fatalf("dry_run failed unexpectedly: %+v", te)
	}
	if _, te := srv.toolBranchPatch(context.Background(), cap, raw); te != nil {
		t.Fatalf("first live call failed unexpectedly: %+v", te)
	}
	if _, te := srv.toolBranchPatch(context.Background(), cap, raw); te == nil || te.Code != "RATE_LIMIT_EXCEEDED" || !te.Retryable {
		t.Fatalf("expected retryable RATE_LIMIT_EXCEEDED, got %+v", te)
	}
}
