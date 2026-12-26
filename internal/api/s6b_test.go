package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/marrow-nsot/marrow/internal/kernel"
)

type upgradeTestStore struct {
	*authTestStore
	cutoverErr error
	violations []kernel.UpgradeViolation
}

func (s *upgradeTestStore) StartSchemaUpgrade(_ context.Context, spec kernel.UpgradeSpec) (kernel.UpgradeRecord, error) {
	return kernel.UpgradeRecord{UpgradeID: "upg_1", FromBundleID: spec.FromBundleID, ToBundleID: spec.ToBundlePlan.BundleID, Status: "backfilling"}, nil
}

func (s *upgradeTestStore) RunUpgradeBackfillBatch(_ context.Context, id string, _ int) (kernel.UpgradeRecord, int, error) {
	return kernel.UpgradeRecord{UpgradeID: id, FromBundleID: "b1", ToBundleID: "b2", Status: "backfilling"}, 0, nil
}

func (s *upgradeTestStore) CutoverSchemaUpgrade(_ context.Context, id string) (kernel.UpgradeRecord, error) {
	if s.cutoverErr != nil {
		return kernel.UpgradeRecord{}, s.cutoverErr
	}
	return kernel.UpgradeRecord{UpgradeID: id, FromBundleID: "b1", ToBundleID: "b2", Status: "complete"}, nil
}

func (s *upgradeTestStore) ListUpgradeViolations(_ context.Context, _ string) ([]kernel.UpgradeViolation, error) {
	return s.violations, nil
}

func TestS6B_SandboxOriginAndSchemaUpgradesHTTP(t *testing.T) {
	if err := validatePluginSandboxOrigin("https://plugins.example.com"); err != nil {
		t.Fatalf("expected valid https origin: %v", err)
	}
	if err := validatePluginSandboxOrigin("http://127.0.0.1:9000"); err != nil {
		t.Fatalf("expected valid loopback origin: %v", err)
	}
	if err := validatePluginSandboxOrigin("http://evil.example.com"); err == nil {
		t.Fatal("expected insecure remote http origin rejected")
	}

	baseSrv, baseStore, priv := newAuthTestServer(t, standardACLYAML, true)
	store := &upgradeTestStore{
		authTestStore: baseStore,
		violations:    []kernel.UpgradeViolation{{UpgradeID: "upg_1", EntityID: "ent_1", FieldOrRelation: "vlan", ErrorCode: "RANGE_ERROR"}},
	}
	srv, err := NewServer(Config{
		Store:               store,
		Verifier:            baseSrv.verifier,
		ACLStore:            baseSrv.aclStore,
		PluginSandboxOrigin: "https://plugins.example.com",
		Now:                 baseSrv.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	adminCap, _ := baseSrv.buildIssuedCapability("usr_admin", "human", "", 0, baseSrv.now().UTC())
	adminTok, _ := signCapToken(priv, "k1", adminCap)
	opCap, _ := baseSrv.buildIssuedCapability("usr_alice", "human", "", 0, baseSrv.now().UTC())
	opTok, _ := signCapToken(priv, "k1", opCap)

	// Non-admin cannot start schema upgrade.
	if r := doJSONReq(srv, http.MethodPost, "/v1/schema-upgrades", opTok, map[string]any{"action": "start", "from_bundle_id": "b1", "bundle_plan": map[string]any{"BundleID": "b2"}}); r.Code != 403 {
		t.Fatalf("operator start upgrade status=%d want=403", r.Code)
	}
	// Admin start -> list -> get -> backfill -> cutover blocked (409) -> cutover pass (200).
	if r := doJSONReq(srv, http.MethodPost, "/v1/schema-upgrades", adminTok, map[string]any{"action": "start", "from_bundle_id": "b1", "bundle_plan": map[string]any{"BundleID": "b2"}}); r.Code != 201 {
		t.Fatalf("start upgrade status=%d body=%s", r.Code, r.Body.String())
	}
	if r := doJSONReq(srv, http.MethodGet, "/v1/schema-upgrades", adminTok, nil); r.Code != 200 || !strings.Contains(r.Body.String(), "upg_1") {
		t.Fatalf("list upgrades status=%d body=%s", r.Code, r.Body.String())
	}
	if r := doJSONReq(srv, http.MethodGet, "/v1/schema-upgrades/upg_1", adminTok, nil); r.Code != 200 || !strings.Contains(r.Body.String(), "RANGE_ERROR") {
		t.Fatalf("get upgrade status=%d body=%s", r.Code, r.Body.String())
	}
	if r := doJSONReq(srv, http.MethodPost, "/v1/schema-upgrades", adminTok, map[string]any{"action": "backfill", "upgrade_id": "upg_1", "batch_size": 100}); r.Code != 200 {
		t.Fatalf("backfill status=%d body=%s", r.Code, r.Body.String())
	}
	store.cutoverErr = &kernel.ConstraintError{Code: "UPGRADE_VIOLATIONS_PENDING", Message: "Violations remain."}
	if r := doJSONReq(srv, http.MethodPost, "/v1/schema-upgrades", adminTok, map[string]any{"action": "cutover", "upgrade_id": "upg_1"}); r.Code != 409 || !strings.Contains(r.Body.String(), "RANGE_ERROR") {
		t.Fatalf("blocked cutover status=%d body=%s", r.Code, r.Body.String())
	}
	store.cutoverErr = nil
	if r := doJSONReq(srv, http.MethodPost, "/v1/schema-upgrades", adminTok, map[string]any{"action": "cutover", "upgrade_id": "upg_1"}); r.Code != 200 {
		t.Fatalf("cutover status=%d body=%s", r.Code, r.Body.String())
	}
	if !baseStore.hasAudit("schema_upgrade_start") || !baseStore.hasAudit("schema_upgrade_cutover") {
		t.Fatalf("missing upgrade audit events: %+v", baseStore.auditEntries)
	}
}
