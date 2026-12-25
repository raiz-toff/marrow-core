package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/mcp"
	"github.com/marrow-nsot/marrow/internal/schema"
)

var cspHeaderNonceRe = regexp.MustCompile(`'nonce-([0-9a-fA-F]{16,})'`)

func TestPG_ReferenceWorkspace_EndToEnd(t *testing.T) {
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	tempStore, ts, err := kernel.OpenTempSchemaStore(ctx, dsn)
	if err != nil {
		t.Fatalf("OpenTempSchemaStore: %v", err)
	}
	tempStore.Close()
	t.Cleanup(func() {
		_ = kernel.DropTempSchema(context.Background(), ts)
	})

	refRoot := filepath.Join("..", "..", "examples", "reference")

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := auth.NewVerifier([]auth.KeyEntry{{KID: "k1", PublicKey: pub}})
	if err != nil {
		t.Fatal(err)
	}

	mint := func(c auth.Capability, ttl time.Duration) string {
		t.Helper()
		now := time.Now().UTC().Truncate(time.Second)
		c.CapVersion = "1"
		c.IssuedAt = now.Add(-time.Second)
		c.ExpiresAt = now.Add(ttl)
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

	humanTok := mint(auth.Capability{
		TokenID:           "cap_hum_ref",
		PrincipalID:       "usr_ref_e2e",
		PrincipalType:     "human",
		AllowedNamespaces: []string{"*"},
		AllowedBranches:   []string{"*"},
		AllowedPlanes:     []string{"intended", "observed"},
		AllowedOperations: []string{"read", "write", "commit", "branch.patch", "propose", "proposal.submit"},
		SchemaScopes:      []auth.SchemaScope{{Kind: "*"}},
	}, 20*time.Minute)

	const branchName = "b/ref-e2e"
	agentTok := mint(auth.Capability{
		TokenID:           "cap_agt_ref",
		PrincipalID:       "agt_ref_e2e",
		PrincipalType:     "agent",
		AllowedNamespaces: []string{"*"},
		AllowedBranches:   []string{branchName},
		AllowedPlanes:     []string{"intended", "observed"},
		AllowedOperations: []string{"read", "branch.open", "branch.patch", "proposal.submit"},
		SchemaScopes:      []auth.SchemaScope{{Kind: "*"}},
		MaxEntitiesBatch:  50,
	}, 10*time.Minute)

	var logBuf bytes.Buffer
	readyCh := make(chan string, 1)
	srvCtx, srvCancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	scopedDSN := testDSNWithSearchPath(t, ts.DSN, ts.Name)
	go func() {
		done <- RunServe(srvCtx, ServeConfig{
			DSN:                    scopedDSN,
			Addr:                   "127.0.0.1:0",
			Verifier:               verifier,
			WorkspaceDir:           refRoot,
			SystemDir:              filepath.Join(t.TempDir(), "no-sys"),
			AllowUnlockedWorkspace: false,
			SyncDDL:                true,
			MCPEnable:              true,
			MCPBuilder:             mcp.NewHTTPHandler,
			GCInterval:             0,
			Logger:                 slog.New(slog.NewJSONHandler(&logBuf, nil)),
			OnReady:                func(addr string) { readyCh <- addr },
		})
	}()

	var stopOnce sync.Once
	var stopErr error
	stopServer := func() error {
		stopOnce.Do(func() {
			srvCancel()
			stopErr = <-done
		})
		return stopErr
	}
	t.Cleanup(func() {
		_ = stopServer()
	})

	var addr string
	select {
	case addr = <-readyCh:
	case err := <-done:
		stopOnce.Do(func() { stopErr = err })
		t.Fatalf("RunServe exited early: %v (logs=%s)", err, logBuf.String())
	case <-time.After(15 * time.Second):
		t.Fatalf("timed out waiting for RunServe OnReady (logs=%s)", logBuf.String())
	}

	client := &http.Client{Timeout: 10 * time.Second}
	base := "http://" + addr

	doHTTP := func(method, path, tok string, body any) (int, http.Header, []byte) {
		t.Helper()
		var r io.Reader
		if body != nil {
			raw, mErr := json.Marshal(body)
			if mErr != nil {
				t.Fatal(mErr)
			}
			r = bytes.NewReader(raw)
		}
		req, rErr := http.NewRequestWithContext(ctx, method, base+path, r)
		if rErr != nil {
			t.Fatal(rErr)
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, dErr := client.Do(req)
		if dErr != nil {
			t.Fatal(dErr)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header, out
	}

	callMCP := func(tok, tool string, args map[string]any) (map[string]any, bool) {
		t.Helper()
		code, _, raw := doHTTP(http.MethodPost, "/mcp", tok, map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      tool,
				"arguments": args,
			},
		})
		if code != http.StatusOK {
			t.Fatalf("MCP %s HTTP %d: %s", tool, code, raw)
		}
		var rpc struct {
			Result struct {
				IsError    bool           `json:"isError"`
				Structured map[string]any `json:"structuredContent"`
			} `json:"result"`
			Error *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if uErr := json.Unmarshal(raw, &rpc); uErr != nil {
			t.Fatalf("MCP %s decode: %v (raw=%s)", tool, uErr, raw)
		}
		if rpc.Error != nil {
			t.Fatalf("MCP %s unexpected JSON-RPC error: %+v", tool, rpc.Error)
		}
		return rpc.Result.Structured, rpc.Result.IsError
	}

	// 1. GET /v1/ui/bootstrap: verify all 5 packs, 3 plugins, views, blueprints, and 1:1 SidecarAspects.
	code, _, raw := doHTTP(http.MethodGet, "/v1/ui/bootstrap", humanTok, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/ui/bootstrap status=%d body=%s", code, raw)
	}
	var bp bootstrapPayload
	if err := json.Unmarshal(raw, &bp); err != nil {
		t.Fatalf("unmarshal bootstrap: %v", err)
	}
	if len(bp.Disabled) != 0 {
		t.Fatalf("expected 0 disabled extensions, got %+v", bp.Disabled)
	}

	gotPacks := make([]string, len(bp.Packs))
	for i, p := range bp.Packs {
		gotPacks[i] = p.ID
	}
	wantPacks := []string{"dcim.poe", "net.bgp", "net.dcim", "net.ipam", "net.topology"}
	if !slices.Equal(gotPacks, wantPacks) {
		t.Fatalf("active packs = %v, want %v", gotPacks, wantPacks)
	}

	gotPlugins := make([]string, len(bp.Plugins))
	for i, p := range bp.Plugins {
		gotPlugins[i] = p.ID
	}
	wantPlugins := []string{"marrow/dcim-rack-elevation", "marrow/ipam-prefix-inspector", "marrow/topology-canvas-lens"}
	if !slices.Equal(gotPlugins, wantPlugins) {
		t.Fatalf("active plugins = %v, want %v", gotPlugins, wantPlugins)
	}

	if got := bp.Views.Kinds["net.dcim.Rack"].DefaultPlugin; got != "marrow/dcim-rack-elevation" {
		t.Fatalf("Rack default_plugin = %q, want marrow/dcim-rack-elevation", got)
	}
	if got := bp.Views.Kinds["net.topology.Endpoint"].DefaultPlugin; got != "marrow/topology-canvas-lens" {
		t.Fatalf("Endpoint default_plugin = %q, want marrow/topology-canvas-lens", got)
	}

	bpTotals := map[string]int{}
	for _, b := range bp.Blueprints {
		bpTotals[b.ID] = b.TotalEntities
	}
	if bpTotals["switch-48p-sfp28"] != 50 || bpTotals["tor-leaf-8p"] != 10 {
		t.Fatalf("unexpected blueprint totals: %+v (full=%+v)", bpTotals, bp.Blueprints)
	}

	kindByID := make(map[string]schema.KindDescriptor, len(bp.Kinds))
	for _, kd := range bp.Kinds {
		kindByID[kd.KindID] = kd
	}
	assertSidecar := func(targetKind, aspectKind, joinField string) {
		t.Helper()
		kd, ok := kindByID[targetKind]
		if !ok {
			t.Fatalf("missing kind %s in bootstrap", targetKind)
		}
		if !slices.ContainsFunc(kd.SidecarAspects, func(sa schema.SidecarAspect) bool {
			return sa.KindID == aspectKind && sa.JoinField == joinField
		}) {
			t.Fatalf("kind %s sidecar_aspects = %+v, missing (%s via %s)", targetKind, kd.SidecarAspects, aspectKind, joinField)
		}
	}
	assertSidecar("net.dcim.Device", "net.bgp.RouterAspect", "device_ref")
	assertSidecar("net.dcim.Device", "net.dcim.RackUnitAllocation", "device_id")
	assertSidecar("net.dcim.Interface", "dcim.poe.PortAspect", "interface_ref")
	assertSidecar("net.dcim.Interface", "net.topology.Endpoint", "interface_id")

	// 2. Plugin asset serving and CSP verification for Tier A Worker and Tier B Profile 2 iframes.
	wCode, wHdr, _ := doHTTP(http.MethodGet, "/ext/worker/marrow~ipam-prefix-inspector/index.js", "", nil)
	wCSP := wHdr.Get("Content-Security-Policy")
	if wCode != http.StatusOK || !strings.Contains(wCSP, "connect-src 'none'") || !strings.Contains(wCSP, "worker-src 'none'") || strings.Contains(wCSP, "'wasm-unsafe-eval'") {
		t.Fatalf("worker plugin asset unexpected: code=%d csp=%q", wCode, wCSP)
	}

	for _, iframePath := range []string{
		"/ext/iframe/marrow~dcim-rack-elevation/index.html",
		"/ext/iframe/marrow~topology-canvas-lens/index.html",
	} {
		iCode, iHdr, iBody := doHTTP(http.MethodGet, iframePath, "", nil)
		iCSP := iHdr.Get("Content-Security-Policy")
		if iCode != http.StatusOK {
			t.Fatalf("GET %s status=%d", iframePath, iCode)
		}
		m := cspHeaderNonceRe.FindStringSubmatch(iCSP)
		if !strings.Contains(iCSP, "sandbox allow-scripts") ||
			!strings.Contains(iCSP, "connect-src 'none'") ||
			strings.Contains(iCSP, "__MARROW_CSP_NONCE__") ||
			strings.Contains(iCSP, "'wasm-unsafe-eval'") ||
			len(m) != 2 {
			t.Fatalf("GET %s unexpected CSP header: %q", iframePath, iCSP)
		}
		htmlStr := string(iBody)
		if strings.Contains(htmlStr, "__MARROW_CSP_NONCE__") || strings.Contains(htmlStr, "'wasm-unsafe-eval'") || !strings.Contains(htmlStr, `nonce="`+m[1]+`"`) {
			t.Fatalf("GET %s unexpected HTML nonce rewrite (nonce=%s): %s", iframePath, m[1], htmlStr)
		}
	}

	// 3. Live Branch + Blueprint Expansion + CEL Gate Verification.
	code, _, raw = doHTTP(http.MethodPost, "/v1/branches", humanTok, map[string]any{"name": branchName})
	if code != http.StatusCreated {
		t.Fatalf("POST /v1/branches status=%d body=%s", code, raw)
	}
	branchID := int64(decodeJSON(t, raw)["BranchID"].(float64))

	const (
		siteID     = "00000000-0000-7000-8000-000000000101"
		rackID     = "00000000-0000-7000-8000-000000000102"
		oobDevID   = "00000000-0000-7000-8000-000000000103"
		badAllocID = "00000000-0000-7000-8000-000000000104"
	)
	code, _, raw = doHTTP(http.MethodPost, fmt.Sprintf("/v1/branches/%d/mutations", branchID), humanTok, map[string]any{
		"entities": []map[string]any{
			{
				"op":        "create",
				"kind_id":   "net.dcim.Site",
				"entity_id": siteID,
				"plane":     "intended",
				"fields": map[string]any{
					"slug":          "iad01",
					"region":        "us-east",
					"facility_code": "IAD-DC1",
					"status":        "active",
				},
			},
			{
				"op":        "create",
				"kind_id":   "net.dcim.Rack",
				"entity_id": rackID,
				"plane":     "intended",
				"fields": map[string]any{
					"site_id":            siteID,
					"name":               "R01",
					"u_height":           42,
					"power_budget_watts": 1000,
				},
			},
		},
	})
	if code != http.StatusOK {
		t.Fatalf("seed Site + Rack failed: status=%d body=%s", code, raw)
	}

	code, _, raw = doHTTP(http.MethodPost, fmt.Sprintf("/v1/branches/%d/blueprints", branchID), humanTok, map[string]any{
		"blueprint_id": "switch-48p-sfp28",
		"params": map[string]any{
			"rack_id":  rackID,
			"hostname": "iad01-leaf01",
			"u_span":   "[1,3)",
		},
	})
	if code != http.StatusOK {
		t.Fatalf("expand switch-48p-sfp28 failed: status=%d body=%s", code, raw)
	}
	expResp := decodeJSON(t, raw)
	if expResp["emitted_count"] != float64(50) || expResp["template_origin_ref"] != "net.dcim@1.0.0/switch-48p-sfp28" {
		t.Fatalf("unexpected switch-48p-sfp28 receipt: %+v", expResp)
	}

	patchRes, isErr := callMCP(agentTok, "branch.patch", map[string]any{
		"branch_id": branchID,
		"entities": []map[string]any{
			{
				"Op":       "create",
				"KindID":   "net.dcim.Device",
				"EntityID": oobDevID,
				"Plane":    "intended",
				"Fields": map[string]any{
					"rack_id":         rackID,
					"hostname":        "iad01-oob01",
					"role":            "leaf",
					"admin_state":     "active",
					"allocated_watts": 200,
				},
			},
			{
				"Op":       "create",
				"KindID":   "net.dcim.RackUnitAllocation",
				"EntityID": badAllocID,
				"Plane":    "intended",
				"Fields": map[string]any{
					"rack_id":   rackID,
					"device_id": oobDevID,
					"face":      "front",
					"u_span":    "[42,45)",
				},
			},
		},
	})
	if isErr {
		t.Fatalf("MCP branch.patch failed unexpectedly: %+v", patchRes)
	}

	subRes, isErr := callMCP(agentTok, "proposal.submit", map[string]any{
		"branch_id":        branchID,
		"target_branch_id": 0,
	})
	if !isErr || subRes["code"] != "POLICY_DENIED" || !strings.Contains(fmt.Sprint(subRes["message"]), "u_span_within_rack_height") {
		t.Fatalf("expected POLICY_DENIED from u_span_within_rack_height on out-of-rack u_span [42,45), got isErr=%v res=%+v", isErr, subRes)
	}

	if err := stopServer(); err != nil {
		t.Fatalf("RunServe shutdown error: %v", err)
	}
}
