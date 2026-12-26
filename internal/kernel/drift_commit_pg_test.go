package kernel

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPG_CommitMutationReconcilesDriftAndMasksSecretRef(t *testing.T) {
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	plan := BundleDDLPlan{
		BundleID:           "bndl_fr13_drift_commit",
		CompatibilityClass: "additive_compatible",
		PackDigests:        map[string]string{"net.test": "sha256:fr13"},
		Kinds: []KindDDLPlan{{
			KindID:       "net.test.Port",
			PackID:       "net.test",
			KindName:     "Port",
			StorageEpoch: 1,
			SpecTable:    "kind_net_test_port_e1_spec",
			ObsTable:     "kind_net_test_port_e1_obs",
			SpecColumns: []ColumnDef{
				{Name: "mtu", SQLType: "integer"},
				{Name: "auth_ref", SQLType: "text"},
			},
			ObsColumns: []ColumnDef{
				{Name: "mtu", SQLType: "integer"},
				{Name: "auth_ref", SQLType: "text"},
			},
		}},
	}
	if err := store.ApplyBundleDDL(ctx, plan); err != nil {
		t.Fatalf("ApplyBundleDDL: %v", err)
	}
	secrets := map[string][]string{"net.test.Port": {"auth_ref"}}
	const portID = "01950000-0000-7000-8000-00000000f001"
	const branchPortID = "01950000-0000-7000-8000-00000000f002"

	// 1. main (branch_id=0): intended then divergent observed -> synchronous open Drift + secret_ref masking.
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "usr_ops", PrincipalType: "human", CausalRequestID: "req-1",
		SecretFields: secrets,
		Entities: []EntityMutation{{
			Op: "create", KindID: "net.test.Port", EntityID: portID, Plane: "intended",
			Fields: map[string]any{"mtu": int32(9000), "auth_ref": "vault://netops/port/intended-key"},
		}},
	}); err != nil {
		t.Fatalf("commit main intended: %v", err)
	}
	obsRcpt, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "observed", PrincipalID: "rcn_lldp", PrincipalType: "reconciler", CausalRequestID: "req-2",
		SecretFields: secrets,
		Entities: []EntityMutation{{
			Op: "update", KindID: "net.test.Port", EntityID: portID, Plane: "observed",
			Fields: map[string]any{"mtu": int32(1500), "auth_ref": "vault://netops/port/observed-key"},
		}},
	})
	if err != nil {
		t.Fatalf("commit main observed: %v", err)
	}
	if len(obsRcpt.DriftIDs) != 2 {
		t.Fatalf("expected 2 drift_ids (mtu, auth_ref), got %v", obsRcpt.DriftIDs)
	}
	openMain, err := store.ListOpenDrift(ctx, 0)
	if err != nil {
		t.Fatalf("ListOpenDrift(0): %v", err)
	}
	if len(openMain) != 2 {
		t.Fatalf("expected 2 open drift rows on main, got %d", len(openMain))
	}
	for _, d := range openMain {
		if d.FieldName == "auth_ref" {
			iv, _ := d.IntendedValue.(string)
			ov, _ := d.ObservedValue.(string)
			if strings.Contains(iv, "netops/port/intended-key") || strings.Contains(ov, "netops/port/observed-key") {
				t.Fatalf("secret_ref leaked unmasked into drift_records: intended=%q observed=%q", iv, ov)
			}
			if !strings.Contains(iv, "vault://\u2026/") || !strings.Contains(ov, "vault://\u2026/") {
				t.Fatalf("expected masked vault://…/ secret_ref, got intended=%q observed=%q", iv, ov)
			}
		}
	}

	// Converging observed values resolves both Drift records synchronously.
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "observed", PrincipalID: "rcn_lldp", PrincipalType: "reconciler", CausalRequestID: "req-3",
		SecretFields: secrets,
		Entities: []EntityMutation{{
			Op: "update", KindID: "net.test.Port", EntityID: portID, Plane: "observed",
			Fields: map[string]any{"mtu": int32(9000), "auth_ref": "vault://netops/port/intended-key"},
		}},
	}); err != nil {
		t.Fatalf("commit main converge: %v", err)
	}
	if rem, err := store.ListOpenDrift(ctx, 0); err != nil || len(rem) != 0 {
		t.Fatalf("expected 0 open drift after convergence, got %d err=%v", len(rem), err)
	}
	var resolvedCount int
	if err := store.pool.QueryRow(ctx, `SELECT count(*) FROM drift_records WHERE branch_id=0 AND entity_id=$1::uuid AND status='resolved'`, portID).Scan(&resolvedCount); err != nil {
		t.Fatalf("count resolved drift: %v", err)
	}
	if resolvedCount != 2 {
		t.Fatalf("expected 2 resolved drift rows, got %d", resolvedCount)
	}

	// 2. Non-main Branch (branch_id > 0) also reconciles Drift synchronously.
	if _, err := store.CreateBranch(ctx, BranchSpec{BranchID: 77, Name: "b/fr13-drift", ParentBranchID: 0}); err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 77, CommitPlane: "intended", PrincipalID: "usr_ops", PrincipalType: "human", CausalRequestID: "req-4",
		SecretFields: secrets,
		Entities: []EntityMutation{{
			Op: "create", KindID: "net.test.Port", EntityID: branchPortID, Plane: "intended",
			Fields: map[string]any{"mtu": int32(9000), "auth_ref": "vault://netops/b77/k"},
		}},
	}); err != nil {
		t.Fatalf("commit branch intended: %v", err)
	}
	bRcpt, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 77, CommitPlane: "observed", PrincipalID: "usr_ops", PrincipalType: "human", CausalRequestID: "req-5",
		SecretFields: secrets,
		Entities: []EntityMutation{{
			Op: "update", KindID: "net.test.Port", EntityID: branchPortID, Plane: "observed",
			Fields: map[string]any{"mtu": int32(1500), "auth_ref": "vault://netops/b77/k"},
		}},
	})
	if err != nil {
		t.Fatalf("commit branch observed: %v", err)
	}
	if len(bRcpt.DriftIDs) != 1 {
		t.Fatalf("expected 1 drift_id on branch 77, got %v", bRcpt.DriftIDs)
	}
	openB, err := store.ListOpenDrift(ctx, 77)
	if err != nil || len(openB) != 1 || openB[0].FieldName != "mtu" {
		t.Fatalf("expected 1 open mtu drift on branch 77, got %+v err=%v", openB, err)
	}
}
