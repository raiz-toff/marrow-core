package schema

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var referencePackDirs = []string{
	"net-dcim",
	"net-ipam",
	"net-topology",
	"net-bgp",
	"dcim-poe",
}

var expectedReferencePackIDs = []string{
	"dcim.poe",
	"net.bgp",
	"net.dcim",
	"net.ipam",
	"net.topology",
}

func referenceWorkspaceRoot(t *testing.T) string {
	t.Helper()
	refRoot := filepath.Join("..", "..", "examples", "reference")
	info, err := os.Stat(refRoot)
	if err != nil {
		t.Fatalf("stat reference workspace %s: %v", refRoot, err)
	}
	if !info.IsDir() {
		t.Fatalf("expected %s to be a directory", refRoot)
	}
	return refRoot
}

func referencePackPath(t *testing.T, refRoot, dirName string) string {
	t.Helper()
	packDir := filepath.Join(refRoot, "packs", dirName)
	info, err := os.Stat(packDir)
	if err != nil {
		t.Fatalf("stat reference pack %s: %v", packDir, err)
	}
	if !info.IsDir() {
		t.Fatalf("expected %s to be a directory", packDir)
	}
	return packDir
}

func assertSidecarJoinDescriptor(t *testing.T, kinds map[string]KindDescriptor, kindID, joinField, targetKind string) {
	t.Helper()
	kd, ok := kinds[kindID]
	if !ok {
		t.Fatalf("missing KindDescriptor for %s", kindID)
	}
	fieldIdx := slices.IndexFunc(kd.Fields, func(f FieldDescriptor) bool {
		return f.Name == joinField
	})
	if fieldIdx < 0 {
		t.Fatalf("%s missing join field %s: %+v", kindID, joinField, kd.Fields)
	}
	fd := kd.Fields[fieldIdx]
	if fd.Type != "entity_ref" || fd.TargetKind != targetKind {
		t.Fatalf("%s.%s expected entity_ref -> %s, got type=%q target=%q", kindID, joinField, targetKind, fd.Type, fd.TargetKind)
	}
	hasUnscopedUnique := slices.ContainsFunc(kd.Constraints, func(c ConstraintDescriptor) bool {
		return c.Primitive == "unique_tuple" && len(c.Scope) == 0 && slices.Equal(c.Fields, []string{joinField})
	})
	if !hasUnscopedUnique {
		t.Fatalf("%s missing unscoped single-field unique_tuple on %s: %+v", kindID, joinField, kd.Constraints)
	}
}

func TestReferencePacks_LintBundleLockfileAndCatalog(t *testing.T) {
	refRoot := referenceWorkspaceRoot(t)

	for _, dirName := range referencePackDirs {
		t.Run("lint_"+dirName, func(t *testing.T) {
			packDir := referencePackPath(t, refRoot, dirName)
			rep, err := LintPath(packDir, LintOptions{})
			if err != nil {
				t.Fatalf("LintPath(%s) error: %v", dirName, err)
			}
			if rep.Status != "pass" || len(rep.Diagnostics) != 0 {
				t.Fatalf("LintPath(%s) failed: %+v", dirName, rep)
			}
			if rep.ElapsedMs >= 200 {
				t.Fatalf("LintPath(%s) elapsed %dms exceeds 200ms budget", dirName, rep.ElapsedMs)
			}
		})
	}

	noSysDir := filepath.Join(t.TempDir(), "no-sys")
	bundle, diags, err := ResolveWorkspaceBundle(refRoot, noSysDir, nil)
	if err != nil {
		t.Fatalf("ResolveWorkspaceBundle(%s) error: %v", refRoot, err)
	}
	if len(diags) != 0 {
		t.Fatalf("ResolveWorkspaceBundle(%s) unexpected diagnostics: %+v", refRoot, diags)
	}
	resolvedIDs := slices.Clone(bundle.PackOrder)
	slices.Sort(resolvedIDs)
	if !slices.Equal(resolvedIDs, expectedReferencePackIDs) {
		t.Fatalf("resolved packs = %v, want %v", resolvedIDs, expectedReferencePackIDs)
	}
	if bundle.DDLPlan.BundleID == "" || len(bundle.DDLPlan.PackDigests) != len(expectedReferencePackIDs) {
		t.Fatalf("unexpected DDLPlan summary: bundle_id=%q digests=%v", bundle.DDLPlan.BundleID, bundle.DDLPlan.PackDigests)
	}

	lockPath := filepath.Join(refRoot, "extensions.lock.yaml")
	lf, lockDiags, err := PlanWorkspaceLockfile(bundle, lockPath, SyncLockfileOptions{CheckOnly: true})
	if err != nil {
		t.Fatalf("PlanWorkspaceLockfile(%s) error: %v", lockPath, err)
	}
	if len(lockDiags) != 0 {
		t.Fatalf("extensions.lock.yaml out of sync: %+v", lockDiags)
	}
	if lf.BundleID != bundle.DDLPlan.BundleID {
		t.Fatalf("lockfile bundle_id = %q, want %q", lf.BundleID, bundle.DDLPlan.BundleID)
	}

	kindsByID := make(map[string]KindDescriptor)
	for _, dirName := range referencePackDirs {
		packDir := referencePackPath(t, refRoot, dirName)
		kinds, _, dErr := ExtractPackDescriptors(packDir)
		if dErr != nil {
			t.Fatalf("ExtractPackDescriptors(%s) error: %v", dirName, dErr)
		}
		if len(kinds) == 0 {
			t.Fatalf("ExtractPackDescriptors(%s) returned zero Schema Kinds", dirName)
		}
		for _, kd := range kinds {
			kindsByID[kd.KindID] = kd
		}
	}

	assertSidecarJoinDescriptor(t, kindsByID, "net.bgp.RouterAspect", "device_ref", "net.dcim.Device")
	assertSidecarJoinDescriptor(t, kindsByID, "dcim.poe.PortAspect", "interface_ref", "net.dcim.Interface")

	dcimDir := referencePackPath(t, refRoot, "net-dcim")
	blueprints, err := ExtractPackBlueprints(dcimDir)
	if err != nil {
		t.Fatalf("ExtractPackBlueprints(net-dcim) error: %v", err)
	}
	bpByID := make(map[string]BlueprintDescriptor, len(blueprints))
	for _, bp := range blueprints {
		bpByID[bp.ID] = bp
	}

	sw48, ok := bpByID["switch-48p-sfp28"]
	if !ok {
		t.Fatalf("net-dcim missing blueprint switch-48p-sfp28: got %+v", blueprints)
	}
	if sw48.TotalEntities != 50 || sw48.TemplateOriginRef != "net.dcim@1.0.0/switch-48p-sfp28" {
		t.Fatalf("switch-48p-sfp28 unexpected descriptor: %+v", sw48)
	}

	tor8, ok := bpByID["tor-leaf-8p"]
	if !ok {
		t.Fatalf("net-dcim missing blueprint tor-leaf-8p: got %+v", blueprints)
	}
	if tor8.TotalEntities != 10 {
		t.Fatalf("tor-leaf-8p total_entities = %d, want 10 (%+v)", tor8.TotalEntities, tor8)
	}

	rules, err := ExtractPackPolicyRules(dcimDir)
	if err != nil {
		t.Fatalf("ExtractPackPolicyRules(net-dcim) error: %v", err)
	}
	gatesFound := make(map[string]bool)
	for _, rule := range rules {
		if strings.TrimSpace(rule.Expression) == "" {
			t.Fatalf("CEL gate %q has empty expression: %+v", rule.ID, rule)
		}
		if rule.Verdict != "ALLOW" {
			t.Fatalf("CEL gate %q verdict = %q, want ALLOW", rule.ID, rule.Verdict)
		}
		gatesFound[rule.ID] = true
	}
	for _, wantGate := range []string{"u_span_within_rack_height", "rack_power_budget"} {
		if !gatesFound[wantGate] {
			t.Fatalf("net-dcim missing expected CEL gate %q in %+v", wantGate, rules)
		}
	}
}

func TestPG_ReferencePacks_RunPackTestAllFive(t *testing.T) {
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	refRoot := referenceWorkspaceRoot(t)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	for _, dirName := range referencePackDirs {
		t.Run("workspace_"+dirName, func(t *testing.T) {
			packDir := referencePackPath(t, refRoot, dirName)
			rep, err := RunPackTest(ctx, packDir, PackTestOptions{
				DSN:          dsn,
				WorkspaceDir: refRoot,
			})
			if err != nil {
				t.Fatalf("RunPackTest(%s, workspace) error: %v", dirName, err)
			}
			if rep.Status != "pass" || len(rep.Diagnostics) != 0 {
				t.Fatalf("RunPackTest(%s, workspace) failed: %+v", dirName, rep)
			}
		})
	}

	t.Run("sibling_discovery_net_bgp", func(t *testing.T) {
		bgpDir := referencePackPath(t, refRoot, "net-bgp")
		rep, err := RunPackTest(ctx, bgpDir, PackTestOptions{
			DSN: dsn,
		})
		if err != nil {
			t.Fatalf("RunPackTest(net-bgp, sibling discovery) error: %v", err)
		}
		if rep.Status != "pass" || len(rep.Diagnostics) != 0 {
			t.Fatalf("RunPackTest(net-bgp, sibling discovery) failed: %+v", rep)
		}
	})
}
