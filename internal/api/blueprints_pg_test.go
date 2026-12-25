package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/schema"
)

func blueprintTestPackYAML() string {
	return `api_version: marrow.pack/v1
id: net.dcim
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Rack
    fields:
      name: { type: string, plane: intended, required: true }
      u_height: { type: int32, plane: intended, required: true }
  - name: Device
    fields:
      hostname: { type: string, plane: intended, required: true }
  - name: RackUnitAllocation
    fields:
      rack_id: { type: entity_ref, target_kind: net.dcim.Rack, plane: intended, required: true }
      device_id: { type: entity_ref, target_kind: net.dcim.Device, plane: intended, required: true }
      u_span: { type: int4range, plane: intended, required: true }
    constraints:
      - id: rack_u_no_overlap
        primitive: range_non_overlap
        enforcement: write_time_invariant
        scope: [rack_id]
        field: u_span
        operator: "&&"
  - name: Interface
    fields:
      device_id: { type: entity_ref, target_kind: net.dcim.Device, plane: intended, required: true }
      name: { type: string, plane: intended, required: true }
blueprints:
  - id: rack-42u
    root_kind: net.dcim.Rack
    params:
      name: string
    emit:
      - alias: rack
        kind: net.dcim.Rack
        intended:
          name: "$params.name"
          u_height: 42
  - id: switch-8p
    root_kind: net.dcim.Device
    params:
      rack_id: entity_ref
      hostname: string
      u_span: int4range
    emit:
      - alias: dev
        kind: net.dcim.Device
        intended:
          hostname: "$params.hostname"
      - alias: u_alloc
        kind: net.dcim.RackUnitAllocation
        intended:
          rack_id: "$params.rack_id"
          device_id: "$ref.dev"
          u_span: "$params.u_span"
      - repeat: { var: i, from: 1, to: 8 }
        kind: net.dcim.Interface
        intended:
          device_id: "$ref.dev"
          name: "et-0/0/$i"
`
}

func TestOverlay_BlueprintsCatalogAndExpand_Offline(t *testing.T) {
	wsDir := t.TempDir()
	noSys := filepath.Join(wsDir, "no-sys")
	mustWriteFile(t, filepath.Join(wsDir, "packs", "dcim", "pack.yaml"), blueprintTestPackYAML())

	ov, err := LoadOverlay(wsDir, noSys, nil)
	if err != nil {
		t.Fatalf("LoadOverlay: %v", err)
	}
	if len(ov.blueprints) != 2 {
		t.Fatalf("expected 2 loaded blueprints, got %d (disabled=%+v)", len(ov.blueprints), ov.bootstrapPayload().Disabled)
	}
	if ov.blueprints[1].ID != "switch-8p" || ov.blueprints[1].TotalEntities != 10 {
		t.Fatalf("unexpected switch-8p descriptor: %+v", ov.blueprints[1])
	}

	res, found, err := ov.ExpandBlueprint(schema.BlueprintExpandRequest{
		BlueprintID: "switch-8p",
		NamespaceID: defaultNamespaceID,
		Params: map[string]any{
			"rack_id":  "00000000-0000-7000-8000-000000000101",
			"hostname": "tor-01",
			"u_span":   "[1,3)",
		},
	})
	if !found || err != nil {
		t.Fatalf("ExpandBlueprint(switch-8p): found=%v err=%v", found, err)
	}
	if len(res.Entities) != 10 || res.TemplateOriginRef != "net.dcim@1.0.0/switch-8p" || res.RootKind != "net.dcim.Device" || res.RootEntityID == "" {
		t.Fatalf("unexpected ExpandBlueprint result: %+v", res)
	}

	// Qualified lookup succeeds; unknown blueprint returns found=false.
	if _, qFound, qErr := ov.ExpandBlueprint(schema.BlueprintExpandRequest{
		BlueprintID: "net.dcim/rack-42u",
		Params:      map[string]any{"name": "R01"},
	}); !qFound || qErr != nil {
		t.Fatalf("ExpandBlueprint(net.dcim/rack-42u): found=%v err=%v", qFound, qErr)
	}
	if _, uFound, _ := ov.ExpandBlueprint(schema.BlueprintExpandRequest{BlueprintID: "net.dcim/missing"}); uFound {
		t.Fatalf("expected found=false for net.dcim/missing")
	}

	// Ambiguous unqualified blueprint ID across two active packs requires <pack_id>/<blueprint_id>.
	mustWriteFile(t, filepath.Join(wsDir, "packs", "dcim2", "pack.yaml"), `api_version: marrow.pack/v1
id: net.dcim2
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Rack
    fields:
      name: { type: string, plane: intended, required: true }
blueprints:
  - id: rack-42u
    root_kind: net.dcim2.Rack
    params:
      name: string
    emit:
      - alias: rack
        kind: net.dcim2.Rack
        intended:
          name: "$params.name"
`)
	ov2, err := LoadOverlay(wsDir, noSys, nil)
	if err != nil {
		t.Fatalf("LoadOverlay(ambiguous): %v", err)
	}
	if _, aFound, aErr := ov2.ExpandBlueprint(schema.BlueprintExpandRequest{
		BlueprintID: "rack-42u",
		Params:      map[string]any{"name": "R01"},
	}); !aFound || aErr == nil {
		t.Fatalf("expected ambiguity error for unqualified rack-42u, got found=%v err=%v", aFound, aErr)
	}
}

func TestPG_API_Blueprints_BootstrapRBACAtomicityRangeRollbackFilterAndMerge(t *testing.T) {
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	store, ts, err := kernel.OpenTempSchemaStore(ctx, dsn)
	if err != nil {
		t.Fatalf("OpenTempSchemaStore: %v", err)
	}
	t.Cleanup(func() {
		store.Close()
		_ = kernel.DropTempSchema(context.Background(), ts)
	})
	if err := store.Bootstrap(ctx); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}

	wsDir := t.TempDir()
	noSys := filepath.Join(wsDir, "no-sys")
	mustWriteFile(t, filepath.Join(wsDir, "packs", "dcim", "pack.yaml"), blueprintTestPackYAML())

	ov, err := LoadOverlay(wsDir, noSys, nil)
	if err != nil {
		t.Fatalf("LoadOverlay: %v", err)
	}
	if len(ov.blueprints) != 2 {
		t.Fatalf("expected 2 loaded blueprints, got %d (disabled=%+v)", len(ov.blueprints), ov.bootstrapPayload().Disabled)
	}
	if err := store.ApplyBundleDDL(ctx, ov.ddlPlan); err != nil {
		t.Fatalf("ApplyBundleDDL: %v", err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := auth.NewVerifier([]auth.KeyEntry{{KID: "k1", PublicKey: pub}})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewServer(Config{
		Store:        store,
		Verifier:     verifier,
		Overlay:      ov,
		SecretFields: ov.SecretFields,
		FieldRules:   ov.FieldRules,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	mint := func(c auth.Capability) string {
		t.Helper()
		now := time.Now().UTC().Truncate(time.Second)
		c.CapVersion = "1"
		c.IssuedAt = now.Add(-time.Second)
		c.ExpiresAt = now.Add(10 * time.Minute)
		if len(c.AllowedNamespaces) == 0 {
			c.AllowedNamespaces = []string{"*"}
		}
		if len(c.AllowedBranches) == 0 {
			c.AllowedBranches = []string{"*"}
		}
		if len(c.AllowedPlanes) == 0 {
			c.AllowedPlanes = []string{"intended", "observed"}
		}
		if len(c.AllowedOperations) == 0 {
			c.AllowedOperations = []string{"*"}
		}
		payload, mErr := json.Marshal(c)
		if mErr != nil {
			t.Fatal(mErr)
		}
		tok, sErr := auth.SignToken(priv, []byte(`{"kid":"k1"}`), payload, nil)
		if sErr != nil {
			t.Fatal(sErr)
		}
		return tok
	}

	do := func(method, path, tok string, body any) (int, []byte) {
		t.Helper()
		var r io.Reader
		if body != nil {
			raw, mErr := json.Marshal(body)
			if mErr != nil {
				t.Fatal(mErr)
			}
			r = bytes.NewReader(raw)
		}
		req, rErr := http.NewRequest(method, srv.URL+path, r)
		if rErr != nil {
			t.Fatal(rErr)
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, dErr := http.DefaultClient.Do(req)
		if dErr != nil {
			t.Fatal(dErr)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, out
	}

	fullTok := mint(auth.Capability{
		PrincipalID:   "usr_full",
		PrincipalType: "human",
		SchemaScopes:  []auth.SchemaScope{{Kind: "*"}},
	})
	noIfaceTok := mint(auth.Capability{
		PrincipalID:   "usr_device_only",
		PrincipalType: "human",
		SchemaScopes: []auth.SchemaScope{
			{Kind: "net.dcim.Rack"},
			{Kind: "net.dcim.Device"},
			{Kind: "net.dcim.RackUnitAllocation"},
		},
	})
	deviceOnlyTok := mint(auth.Capability{
		PrincipalID:       "agt_device_only",
		PrincipalType:     "agent",
		AllowedBranches:   []string{"b/dcim-blueprint"},
		AllowedOperations: []string{"read", "write"},
		SchemaScopes:      []auth.SchemaScope{{Kind: "net.dcim.Device"}},
	})
	lowBatchTok := mint(auth.Capability{
		PrincipalID:      "usr_batch_cap5",
		PrincipalType:    "human",
		SchemaScopes:     []auth.SchemaScope{{Kind: "*"}},
		MaxEntitiesBatch: 5,
	})

	// (a) GET /v1/ui/bootstrap lists RBAC-filtered blueprints (hiding switch-8p when caller lacks Interface scope).
	code, raw := do("GET", "/v1/ui/bootstrap", fullTok, nil)
	if code != 200 {
		t.Fatalf("full bootstrap got %d: %s", code, raw)
	}
	var fullBP bootstrapPayload
	if err := json.Unmarshal(raw, &fullBP); err != nil {
		t.Fatalf("unmarshal full bootstrap: %v", err)
	}
	if len(fullBP.Blueprints) != 2 || fullBP.Blueprints[0].ID != "rack-42u" || fullBP.Blueprints[1].ID != "switch-8p" {
		t.Fatalf("expected [rack-42u, switch-8p] in full bootstrap, got %+v", fullBP.Blueprints)
	}
	if fullBP.Blueprints[1].TotalEntities != 10 || fullBP.Blueprints[1].TemplateOriginRef != "net.dcim@1.0.0/switch-8p" {
		t.Fatalf("unexpected switch-8p descriptor: %+v", fullBP.Blueprints[1])
	}

	code, raw = do("GET", "/v1/ui/bootstrap", noIfaceTok, nil)
	if code != 200 {
		t.Fatalf("scoped bootstrap got %d: %s", code, raw)
	}
	var scopedBP bootstrapPayload
	if err := json.Unmarshal(raw, &scopedBP); err != nil {
		t.Fatalf("unmarshal scoped bootstrap: %v", err)
	}
	if len(scopedBP.Blueprints) != 1 || scopedBP.Blueprints[0].ID != "rack-42u" {
		t.Fatalf("expected switch-8p hidden when Interface scope is missing, got %+v", scopedBP.Blueprints)
	}

	code, raw = do("GET", "/v1/ui/bootstrap", deviceOnlyTok, nil)
	if code != 200 {
		t.Fatalf("device-only bootstrap got %d: %s", code, raw)
	}
	var devOnlyBP bootstrapPayload
	if err := json.Unmarshal(raw, &devOnlyBP); err != nil {
		t.Fatalf("unmarshal device-only bootstrap: %v", err)
	}
	if len(devOnlyBP.Blueprints) != 0 {
		t.Fatalf("expected 0 visible blueprints for Device-only principal, got %+v", devOnlyBP.Blueprints)
	}

	// (b) POST /v1/branches/0/blueprints fails 403 DIRECT_MAIN_WRITE_FORBIDDEN.
	code, raw = do("POST", "/v1/branches/0/blueprints", fullTok, map[string]any{
		"blueprint_id": "rack-42u",
		"params":       map[string]any{"name": "R01"},
	})
	if code != 403 || decodeJSON(t, raw)["code"] != "DIRECT_MAIN_WRITE_FORBIDDEN" {
		t.Fatalf("POST /v1/branches/0/blueprints got %d %s, want 403 DIRECT_MAIN_WRITE_FORBIDDEN", code, raw)
	}

	// Open an isolated Branch for blueprint expansion tests.
	code, raw = do("POST", "/v1/branches", fullTok, map[string]any{"name": "b/dcim-blueprint"})
	if code != 201 {
		t.Fatalf("create branch got %d: %s", code, raw)
	}
	branchID := int64(decodeJSON(t, raw)["BranchID"].(float64))

	// Expand rack-42u to create a live Rack entity on the branch.
	code, raw = do("POST", fmt.Sprintf("/v1/branches/%d/blueprints", branchID), fullTok, map[string]any{
		"blueprint_id": "rack-42u",
		"params":       map[string]any{"name": "R01"},
	})
	if code != 200 {
		t.Fatalf("expand rack-42u got %d: %s", code, raw)
	}
	rackResp := decodeJSON(t, raw)
	rackID, _ := rackResp["root_entity_id"].(string)
	if rackID == "" || rackResp["template_origin_ref"] != "net.dcim@1.0.0/rack-42u" {
		t.Fatalf("unexpected rack-42u response: %+v", rackResp)
	}

	// Unknown blueprint -> 404 BLUEPRINT_NOT_FOUND; bad params -> 400 INVALID_BLUEPRINT_PARAMS.
	code, raw = do("POST", fmt.Sprintf("/v1/branches/%d/blueprints", branchID), fullTok, map[string]any{
		"blueprint_id": "does-not-exist",
		"params":       map[string]any{},
	})
	if code != 404 || decodeJSON(t, raw)["code"] != "BLUEPRINT_NOT_FOUND" {
		t.Fatalf("unknown blueprint got %d %s, want 404 BLUEPRINT_NOT_FOUND", code, raw)
	}
	code, raw = do("POST", fmt.Sprintf("/v1/branches/%d/blueprints", branchID), fullTok, map[string]any{
		"blueprint_id": "switch-8p",
		"params":       map[string]any{"hostname": "missing-rack-and-span"},
	})
	if code != 400 || decodeJSON(t, raw)["code"] != "INVALID_BLUEPRINT_PARAMS" {
		t.Fatalf("missing params got %d %s, want 400 INVALID_BLUEPRINT_PARAMS", code, raw)
	}

	// (c) Fan-out RBAC bypass blocked (Device-only caller cannot expand switch-8p) & MaxEntitiesBatch=5 rejects 10-entity blueprint.
	code, raw = do("POST", fmt.Sprintf("/v1/branches/%d/blueprints", branchID), deviceOnlyTok, map[string]any{
		"blueprint_id": "switch-8p",
		"params": map[string]any{
			"rack_id":  rackID,
			"hostname": "tor-unauthorized",
			"u_span":   "[1,3)",
		},
	})
	if code != 403 {
		t.Fatalf("Device-only expand switch-8p got %d %s, want 403", code, raw)
	}

	code, raw = do("POST", fmt.Sprintf("/v1/branches/%d/blueprints", branchID), lowBatchTok, map[string]any{
		"blueprint_id": "switch-8p",
		"params": map[string]any{
			"rack_id":  rackID,
			"hostname": "tor-over-batch-cap",
			"u_span":   "[1,3)",
		},
	})
	if code != 403 || decodeJSON(t, raw)["code"] != "CAPABILITY_LIMIT_EXCEEDED" {
		t.Fatalf("MaxEntitiesBatch=5 expand switch-8p got %d %s, want 403 CAPABILITY_LIMIT_EXCEEDED", code, raw)
	}

	// Verify 0 Devices committed after the two 403 rejections.
	code, raw = do("GET", fmt.Sprintf("/v1/branches/%d/entities?kind=net.dcim.Device", branchID), fullTok, nil)
	if code != 200 || len(decodeJSON(t, raw)["items"].([]any)) != 0 {
		t.Fatalf("expected 0 Device entities after 403 rejections, got %d %s", code, raw)
	}

	// (d) Valid POST /v1/branches/{id}/blueprints expands 1 Device + 1 RackUnitAllocation + 8 Interfaces atomically.
	code, raw = do("POST", fmt.Sprintf("/v1/branches/%d/blueprints", branchID), fullTok, map[string]any{
		"blueprint_id": "net.dcim/switch-8p",
		"params": map[string]any{
			"rack_id":  rackID,
			"hostname": "tor-01",
			"u_span":   "[1,3)",
		},
	})
	if code != 200 {
		t.Fatalf("valid switch-8p expand got %d: %s", code, raw)
	}
	swResp := decodeJSON(t, raw)
	wantOrigin := "net.dcim@1.0.0/switch-8p"
	devID, _ := swResp["root_entity_id"].(string)
	aliases, _ := swResp["aliases"].(map[string]any)
	if swResp["emitted_count"] != float64(10) || swResp["template_origin_ref"] != wantOrigin || swResp["root_kind"] != "net.dcim.Device" || devID == "" || aliases["dev"] != devID || aliases["u_alloc"] == "" {
		t.Fatalf("unexpected switch-8p expand receipt: %+v", swResp)
	}

	// Verify single-entity GET stamps template_origin_ref.
	code, raw = do("GET", fmt.Sprintf("/v1/branches/%d/entities/net.dcim.Device/%s", branchID, devID), fullTok, nil)
	if code != 200 || decodeJSON(t, raw)["template_origin_ref"] != wantOrigin {
		t.Fatalf("GET Device missing template_origin_ref: %d %s", code, raw)
	}

	// Verify branch diff exposes template_origin_ref on emitted mutations.
	code, raw = do("GET", fmt.Sprintf("/v1/branches/%d/diff", branchID), fullTok, nil)
	if code != 200 {
		t.Fatalf("GET diff failed: %d %s", code, raw)
	}
	swDiffCount := 0
	for _, item := range decodeJSON(t, raw)["mutations"].([]any) {
		m := item.(map[string]any)
		if m["template_origin_ref"] == wantOrigin {
			swDiffCount++
		}
	}
	if swDiffCount != 10 {
		t.Fatalf("expected 10 diff mutations with template_origin_ref=%q, got %d", wantOrigin, swDiffCount)
	}

	// Verify range_non_overlap rollback: overlapping u_span [2,4) on same rack_id rolls back ALL 10 entities!
	code, raw = do("POST", fmt.Sprintf("/v1/branches/%d/blueprints", branchID), fullTok, map[string]any{
		"blueprint_id": "switch-8p",
		"params": map[string]any{
			"rack_id":  rackID,
			"hostname": "tor-overlap",
			"u_span":   "[2,4)",
		},
	})
	if code != 422 {
		t.Fatalf("overlapping u_span expand got %d %s, want 422 range_non_overlap", code, raw)
	}
	for kind, wantCount := range map[string]int{
		"net.dcim.Device":             1,
		"net.dcim.RackUnitAllocation": 1,
		"net.dcim.Interface":          8,
	} {
		c, r := do("GET", fmt.Sprintf("/v1/branches/%d/entities?kind=%s", branchID, kind), fullTok, nil)
		if c != 200 {
			t.Fatalf("list %s got %d: %s", kind, c, r)
		}
		items := decodeJSON(t, r)["items"].([]any)
		if len(items) != wantCount {
			t.Fatalf("after overlap rollback, kind %s count = %d, want %d", kind, len(items), wantCount)
		}
		for _, it := range items {
			if it.(map[string]any)["template_origin_ref"] != wantOrigin {
				t.Fatalf("kind %s item missing template_origin_ref: %+v", kind, it)
			}
		}
	}

	// Stage a manual Device (no template_origin_ref) and verify ?eq.template_origin_ref=... isolates blueprint entities.
	manualDevID := "00000000-0000-7000-8000-000000009901"
	code, raw = do("POST", fmt.Sprintf("/v1/branches/%d/mutations", branchID), fullTok, map[string]any{
		"entities": []map[string]any{{
			"op":        "create",
			"kind_id":   "net.dcim.Device",
			"entity_id": manualDevID,
			"plane":     "intended",
			"fields":    map[string]any{"hostname": "manual-edge-01"},
		}},
	})
	if code != 200 {
		t.Fatalf("manual Device mutation failed: %d %s", code, raw)
	}

	code, raw = do("GET", fmt.Sprintf("/v1/branches/%d/entities?kind=net.dcim.Device", branchID), fullTok, nil)
	if code != 200 || len(decodeJSON(t, raw)["items"].([]any)) != 2 {
		t.Fatalf("expected 2 total Devices on branch, got %d %s", code, raw)
	}

	filterQ := "/v1/branches/%d/entities?kind=%s&eq.template_origin_ref=%s"
	escapedOrigin := url.QueryEscape(wantOrigin)
	code, raw = do("GET", fmt.Sprintf(filterQ, branchID, "net.dcim.Device", escapedOrigin), fullTok, nil)
	if code != 200 {
		t.Fatalf("eq.template_origin_ref query failed: %d %s", code, raw)
	}
	filteredDevs := decodeJSON(t, raw)["items"].([]any)
	if len(filteredDevs) != 1 || filteredDevs[0].(map[string]any)["entity_id"] != devID {
		t.Fatalf("expected eq.template_origin_ref to return only %s, got %+v", devID, filteredDevs)
	}

	// Merge branch to main (branch_id=0) and verify template_origin_ref is preserved on main!
	code, raw = do("POST", fmt.Sprintf("/v1/branches/%d/merge", branchID), fullTok, map[string]any{"target_branch_id": 0})
	if code != 200 {
		t.Fatalf("merge to main failed: %d %s", code, raw)
	}

	code, raw = do("GET", fmt.Sprintf("/v1/branches/0/entities/net.dcim.Device/%s", devID), fullTok, nil)
	if code != 200 || decodeJSON(t, raw)["template_origin_ref"] != wantOrigin {
		t.Fatalf("main GET Device lost template_origin_ref after merge: %d %s", code, raw)
	}
	for kind, wantCount := range map[string]int{
		"net.dcim.Device":             1,
		"net.dcim.RackUnitAllocation": 1,
		"net.dcim.Interface":          8,
	} {
		c, r := do("GET", fmt.Sprintf(filterQ, 0, kind, escapedOrigin), fullTok, nil)
		if c != 200 {
			t.Fatalf("main filtered list %s failed: %d %s", kind, c, r)
		}
		items := decodeJSON(t, r)["items"].([]any)
		if len(items) != wantCount {
			t.Fatalf("main kind %s filtered by template_origin_ref count = %d, want %d", kind, len(items), wantCount)
		}
	}
}
