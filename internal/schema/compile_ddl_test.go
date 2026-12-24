package schema

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/marrow-nsot/marrow/internal/kernel"
)

func TestCompilePackDDL_NetCoreValid(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata", "packs", "net-core-valid")
	plan, diags, err := CompilePackDDL(dir, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) > 0 {
		t.Fatalf("unexpected lint diagnostics: %+v", diags)
	}
	if len(plan.Kinds) != 7 {
		t.Fatalf("expected 7 compiled kinds, got %d", len(plan.Kinds))
	}
	if len(plan.RelationBindings) != 1 || plan.RelationBindings[0].Primitive != "dag_acyclic" {
		t.Fatalf("expected 1 dag_acyclic relation binding, got %+v", plan.RelationBindings)
	}

	var endpoint *kernel.KindDDLPlan
	for i := range plan.Kinds {
		k := &plan.Kinds[i]
		if len(k.SpecTable) > 63 || len(k.ObsTable) > 63 {
			t.Fatalf("table name exceeds 63 bytes for %s: spec=%q obs=%q", k.KindID, k.SpecTable, k.ObsTable)
		}
		if k.KindName == "Endpoint" {
			endpoint = k
		}
	}
	if endpoint == nil {
		t.Fatal("Endpoint kind missing from compiled plan")
	}

	colType := func(cols []kernel.ColumnDef, name string) (string, bool) {
		for _, c := range cols {
			if c.Name == name {
				return c.SQLType, true
			}
		}
		return "", false
	}

	if got, ok := colType(endpoint.SpecColumns, "mtu"); !ok || got != "integer" {
		t.Fatalf("expected Endpoint spec mtu integer, got %q (ok=%v)", got, ok)
	}
	if got, ok := colType(endpoint.ObsColumns, "mtu"); !ok || got != "integer" {
		t.Fatalf("expected Endpoint obs mtu integer, got %q (ok=%v)", got, ok)
	}
	if got, ok := colType(endpoint.SpecColumns, "admin_state"); !ok || got != "text" {
		t.Fatalf("expected enum admin_state mapped to text, got %q (ok=%v)", got, ok)
	}
	if got, ok := colType(endpoint.ObsColumns, "oper_status"); !ok || got != "text" {
		t.Fatalf("expected enum oper_status mapped to text, got %q (ok=%v)", got, ok)
	}
	if got, ok := colType(endpoint.SpecColumns, "bgp_auth_ref"); !ok || got != "text" {
		t.Fatalf("expected secret_ref bgp_auth_ref mapped to text, got %q (ok=%v)", got, ok)
	}
}

func TestClassifyKindDelta_Tiers(t *testing.T) {
	base := kernel.KindDDLPlan{
		PackID:       "net.core",
		KindName:     "Endpoint",
		KindID:       "net.core.Endpoint",
		StorageEpoch: 1,
		SpecColumns: []kernel.ColumnDef{
			{Name: "name", SQLType: "text"},
			{Name: "mtu", SQLType: "integer"},
		},
		ObsColumns: []kernel.ColumnDef{
			{Name: "mtu", SQLType: "integer"},
		},
	}

	t.Run("tier1_none", func(t *testing.T) {
		same := base
		delta := ClassifyKindDelta(base, same)
		if delta.Tier != "none" {
			t.Fatalf("expected tier none, got %+v", delta)
		}
	})

	t.Run("tier2_add_column", func(t *testing.T) {
		next := base
		next.SpecColumns = append(slices.Clone(base.SpecColumns), kernel.ColumnDef{Name: "note", SQLType: "text"})
		delta := ClassifyKindDelta(base, next)
		if delta.Tier != "add_column" || len(delta.AddSpec) != 1 || delta.AddSpec[0].Name != "note" {
			t.Fatalf("expected tier add_column for note, got %+v", delta)
		}
	})

	t.Run("tier3_bump_epoch", func(t *testing.T) {
		next := base
		next.SpecColumns = []kernel.ColumnDef{
			{Name: "name", SQLType: "text"},
			{Name: "mtu", SQLType: "text"},
		}
		delta := ClassifyKindDelta(base, next)
		if delta.Tier != "bump_epoch" || delta.NextPlan == nil {
			t.Fatalf("expected tier bump_epoch, got %+v", delta)
		}
		if delta.NextPlan.StorageEpoch != 2 {
			t.Fatalf("expected next storage_epoch 2, got %d", delta.NextPlan.StorageEpoch)
		}
		if delta.NextPlan.SpecTable == base.SpecTable {
			t.Fatalf("expected new spec table name on epoch bump")
		}
	})
}
