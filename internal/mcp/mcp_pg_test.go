package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/cel"
	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/ownership"
	"github.com/marrow-nsot/marrow/internal/schema"
)

type toggleStore struct {
	*kernel.PGStore
	mu          sync.Mutex
	revoked     bool
	dryRunErr   string
	managedLock map[string]string
}

func (t *toggleStore) IsPrincipalRevoked(ctx context.Context, pid string, iat time.Time) (bool, error) {
	t.mu.Lock()
	r := t.revoked
	t.mu.Unlock()
	if r {
		return true, nil
	}
	return t.PGStore.IsPrincipalRevoked(ctx, pid, iat)
}
func (t *toggleStore) DryRunMerge(ctx context.Context, req kernel.MergeRequest) (kernel.MergeResult, error) {
	t.mu.Lock()
	code := t.dryRunErr
	t.mu.Unlock()
	if code != "" {
		return kernel.MergeResult{HTTPStatus: 429, ErrorCode: code, Message: "busy", FixHint: "retry"}, nil
	}
	return t.PGStore.DryRunMerge(ctx, req)
}
func (t *toggleStore) LoadManagedOwners(ctx context.Context, kindID string, ids []string) (map[string]string, error) {
	t.mu.Lock()
	ml := t.managedLock
	t.mu.Unlock()
	if len(ml) > 0 {
		return ml, nil
	}
	return t.PGStore.LoadManagedOwners(ctx, kindID, ids)
}

func callHTTP(t *testing.T, srv *Server, tok, tool string, args map[string]any) (map[string]any, bool) {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	rw := httptest.NewRecorder()
	srv.ServeHTTP(rw, req)
	if rw.Code != http.StatusOK {
		t.Fatalf("%s HTTP %d: %s", tool, rw.Code, rw.Body.String())
	}
	var resp struct {
		Result struct {
			IsError    bool           `json:"isError"`
			Structured map[string]any `json:"structuredContent"`
		} `json:"result"`
		Error *rpcErrorObj `json:"error"`
	}
	if err := json.Unmarshal(rw.Body.Bytes(), &resp); err != nil {
		t.Fatalf("%s decode: %v", tool, err)
	}
	if resp.Error != nil {
		t.Fatalf("%s unexpected RPC error: %+v", tool, resp.Error)
	}
	return resp.Result.Structured, resp.Result.IsError
}

func TestPG_All13MCPToolsAndSafetyGuards(t *testing.T) {
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pg, ts, err := kernel.OpenTempSchemaStore(ctx, dsn)
	if err != nil {
		t.Fatalf("OpenTempSchemaStore: %v", err)
	}
	defer func() {
		pg.Close()
		_ = kernel.DropTempSchema(context.Background(), ts)
	}()
	if err := pg.Bootstrap(ctx); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	kindID := "mcp.node"
	if err := pg.ApplyKindDDL(ctx, kernel.KindDDLPlan{
		PackID: "mcp", KindName: "node", KindID: kindID,
		SchemaBundleID: "bndl_0000000000000000", StorageEpoch: 1,
		SpecTable: kernel.BuildIdentifier("kind_", "mcp\x00node", "mcp_node", "_e1_spec"),
		ObsTable:  kernel.BuildIdentifier("kind_", "mcp\x00node", "mcp_node", "_e1_obs"),
		SpecColumns: []kernel.ColumnDef{
			{Name: "label", SQLType: "text"}, {Name: "mtu", SQLType: "integer"},
			{Name: "cidr_txt", SQLType: "text"}, {Name: "secret_ref", SQLType: "text"},
		},
		ObsColumns: []kernel.ColumnDef{{Name: "label", SQLType: "text"}, {Name: "mtu", SQLType: "integer"}},
	}); err != nil {
		t.Fatalf("ApplyKindDDL: %v", err)
	}

	const (
		e1 = "01940000-0000-7000-8000-000000000001"
		e2 = "01940000-0000-7000-8000-000000000002"
		r1 = "01940000-0000-7000-8000-000000000101"
		r2 = "01940000-0000-7000-8000-000000000102"
		e3 = "01940000-0000-7000-8000-000000000003"
	)
	if _, err := pg.CommitMutation(ctx, kernel.MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "hum_1", PrincipalType: "human",
		Entities: []kernel.EntityMutation{
			{Op: "create", KindID: kindID, EntityID: e1, Plane: "intended", Fields: map[string]any{"label": "alpha", "mtu": 1500, "secret_ref": "vault://p/k1"}},
			{Op: "create", KindID: kindID, EntityID: e2, Plane: "intended", Fields: map[string]any{"label": "beta", "mtu": 1500}},
			{Op: "create", KindID: kindID, EntityID: e3, Plane: "intended", Fields: map[string]any{"label": "gamma", "mtu": 1500}},
		},
	}); err != nil {
		t.Fatalf("seed intended: %v", err)
	}
	if _, err := pg.MergeBranch(ctx, kernel.MergeRequest{
		TargetBranchID: 0, PrincipalID: "rec_1", PrincipalType: "reconciler",
		DirectEntities: []kernel.EntityMutation{
			{Op: "create", KindID: kindID, EntityID: e1, Plane: "observed", Fields: map[string]any{"label": "PROMPT_INJECTION", "mtu": 1400}},
		},
	}); err != nil {
		t.Fatalf("seed observed: %v", err)
	}
	if _, err := pg.StageRelations(ctx, 0, "intended", []kernel.RelationEdge{
		{Op: "create", RelationID: r1, RelationKind: "links", Plane: "intended", SrcID: e1, DstID: e2},
		{Op: "create", RelationID: r2, RelationKind: "links", Plane: "intended", SrcID: e2, DstID: e3},
	}); err != nil {
		t.Fatalf("StageRelations: %v", err)
	}

	now := time.Now().UTC()
	v, priv := newTestSigner(t)
	eval, err := cel.NewEvaluator()
	if err != nil {
		t.Fatal(err)
	}
	pol, err := NewCELPolicyEvaluator(eval, pg, []PolicyRule{
		{ID: "r_human", Expression: `self.mtu >= 9000`, Verdict: "REQUIRE_HUMAN"},
		{ID: "r_deny", Expression: `self.mtu < 100`, Verdict: "DENY"},
	}, 50*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	store := &toggleStore{PGStore: pg}
	srv, err := NewServer(Config{
		Store: store, Verifier: v, Policy: pol,
		SecretFields: map[string][]string{kindID: {"secret_ref"}},
		FieldRules:   map[string]map[string]ownership.FieldRule{kindID: {"label": {Plane: "paired", Owner: "netops"}}},
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	agentCap := auth.Capability{
		CapVersion: "1.0", TokenID: "cap_agt", PrincipalID: "agt_1", PrincipalType: "agent",
		IssuedAt: now.Add(-time.Second), ExpiresAt: now.Add(10 * time.Minute),
		AllowedNamespaces: []string{"00000000-0000-0000-0000-000000000000"},
		AllowedBranches:   []string{"b/mcp-1", "b/mcp-2", "b/mcp-3", "b/mcp-deny"},
		AllowedPlanes:     []string{"intended", "observed"},
		AllowedOperations: []string{"read", "branch.open", "branch.patch", "proposal.submit", "rebase_branch", "branch.abort", "proposal.revert"},
		SchemaScopes:      []auth.SchemaScope{{Kind: kindID}},
		MaxEntitiesBatch:  50,
	}
	agentPayload, _ := json.Marshal(agentCap)
	agentTok, err := auth.SignToken(priv, []byte(`{"kid":"k1"}`), agentPayload, nil)
	if err != nil {
		t.Fatal(err)
	}
	agentReadCap := auth.Capability{
		CapVersion: "1.0", TokenID: "cap_agt_r", PrincipalID: "agt_1", PrincipalType: "agent",
		IssuedAt: now.Add(-time.Second), ExpiresAt: now.Add(10 * time.Minute),
		AllowedNamespaces: []string{"00000000-0000-0000-0000-000000000000"},
		AllowedBranches:   []string{"main", "b/mcp-1", "b/mcp-2", "b/mcp-3", "b/mcp-deny"},
		AllowedPlanes:     []string{"intended", "observed"},
		AllowedOperations: []string{"read"},
		SchemaScopes:      []auth.SchemaScope{{Kind: kindID}},
		MaxEntitiesBatch:  50,
	}
	agentReadPayload, _ := json.Marshal(agentReadCap)
	agentReadTok, err := auth.SignToken(priv, []byte(`{"kid":"k1"}`), agentReadPayload, nil)
	if err != nil {
		t.Fatal(err)
	}
	humanTok := mintCapToken(t, priv, now, "human", "hum_1", []string{"read", "write", "revert:force", "read:untrusted_text"}, []string{"*"})

	// 1-2. schema.digest (<2KiB) and schema.describe (1..5 kinds) over ServeStdio.
	var out bytes.Buffer
	stdioIn := fmt.Sprintf(
		"{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"schema.digest\",\"arguments\":{},\"_meta\":{\"capability_token\":%q}}}\n{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/call\",\"params\":{\"name\":\"schema.describe\",\"arguments\":{\"kinds\":[%q]},\"_meta\":{\"capability_token\":%q}}}\n",
		agentTok, kindID, agentTok,
	)
	if err := srv.ServeStdio(ctx, strings.NewReader(stdioIn), &out); err != nil {
		t.Fatalf("ServeStdio: %v", err)
	}
	stdioLines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(stdioLines) != 2 || len(stdioLines[0]) >= 2048 {
		t.Fatalf("schema.digest size/count invalid: len=%d bytes=%d", len(stdioLines), len(stdioLines[0]))
	}
	if bad, isErr := callHTTP(t, srv, agentTok, "schema.describe", map[string]any{"kinds": []string{"a", "b", "c", "d", "e", "f"}}); !isErr || bad["code"] != "INVALID_REQUEST" {
		t.Fatalf("expected INVALID_REQUEST for 6 kinds, got %+v", bad)
	}

	// Write token without main branch permission cannot read main directly.
	if bad, isErr := callHTTP(t, srv, agentTok, "entity.query", map[string]any{"kind_id": kindID}); !isErr || bad["code"] != "FIELD_OWNER_VIOLATION" {
		t.Fatalf("expected FIELD_OWNER_VIOLATION for agent without main branch on entity.query, got %+v", bad)
	}

	// 3. entity.query: keyset cursor pagination, offset rejected, 0-match max_scan_rows truncated: true, strip_and_mark.
	q1, isErr := callHTTP(t, srv, agentReadTok, "entity.query", map[string]any{"kind_id": kindID, "include_intended": true, "include_observed": true, "limit": 1})
	if isErr || q1["truncated"] != true || q1["next_cursor"] == "" {
		t.Fatalf("entity.query page1 invalid: err=%v %+v", isErr, q1)
	}
	firstItem := q1["items"].([]any)[0].(map[string]any)
	if firstItem["observed"].(map[string]any)["label"] != redactedUntrustedObserved {
		t.Fatalf("observed string not stripped: %+v", firstItem)
	}
	if strings.Contains(firstItem["intended"].(map[string]any)["secret_ref"].(string), "p/k1") {
		t.Fatalf("secret_ref leaked: %+v", firstItem)
	}
	q2, isErr := callHTTP(t, srv, agentReadTok, "entity.query", map[string]any{"kind_id": kindID, "include_intended": true, "include_observed": true, "limit": 1, "cursor": q1["next_cursor"]})
	if isErr || len(q2["items"].([]any)) != 1 {
		t.Fatalf("entity.query page2 invalid: err=%v %+v", isErr, q2)
	}
	if bad, isErr := callHTTP(t, srv, agentReadTok, "entity.query", map[string]any{"kind_id": kindID, "offset": 1}); !isErr || bad["code"] != "CURSOR_INVALID" {
		t.Fatalf("expected CURSOR_INVALID for offset>0, got %+v", bad)
	}
	z, isErr := callHTTP(t, srv, agentReadTok, "entity.query", map[string]any{"kind_id": kindID, "equals": map[string]any{"label": "nope"}, "allow_bounded_scan": true, "max_scan_rows": 1})
	if isErr || z["truncated"] != true || len(z["items"].([]any)) != 0 {
		t.Fatalf("expected truncated:true on 0-match scan, got err=%v %+v", isErr, z)
	}

	// 4. graph.neighborhood: negative bound rejected, hop=1 paginatable, hop=2 rejects cursor.
	if bad, isErr := callHTTP(t, srv, agentReadTok, "graph.neighborhood", map[string]any{"seed_ids": []string{e1}, "max_hops": -1}); !isErr || bad["code"] != "INVALID_REQUEST" {
		t.Fatalf("expected INVALID_REQUEST for negative max_hops, got %+v", bad)
	}
	nb1, isErr := callHTTP(t, srv, agentReadTok, "graph.neighborhood", map[string]any{"seed_ids": []string{e1}, "max_hops": 1, "max_relations": 1})
	if isErr || nb1["paginatable"] != true {
		t.Fatalf("hop=1 invalid: err=%v %+v", isErr, nb1)
	}
	if bad, isErr := callHTTP(t, srv, agentReadTok, "graph.neighborhood", map[string]any{"seed_ids": []string{e1}, "max_hops": 2, "cursor": r1}); !isErr || bad["code"] != "CURSOR_INVALID" {
		t.Fatalf("hop=2 cursor should fail, got %+v", bad)
	}
	intOnlyCap := agentReadCap
	intOnlyCap.AllowedPlanes = []string{"intended"}
	intOnlyRaw, _ := json.Marshal(intOnlyCap)
	intOnlyTok, _ := auth.SignToken(priv, []byte(`{"kid":"k1"}`), intOnlyRaw, nil)
	if bad, isErr := callHTTP(t, srv, intOnlyTok, "graph.neighborhood", map[string]any{"seed_ids": []string{e1}, "plane": "observed"}); !isErr || bad["code"] != "FIELD_OWNER_VIOLATION" {
		t.Fatalf("expected FIELD_OWNER_VIOLATION for disallowed plane, got %+v", bad)
	}
	nb2, isErr := callHTTP(t, srv, agentReadTok, "graph.neighborhood", map[string]any{"seed_ids": []string{e1}, "max_hops": 2, "max_entities": 2})
	if isErr || nb2["paginatable"] != false {
		t.Fatalf("hop=2 expected paginatable=false, got err=%v %+v", isErr, nb2)
	}

	// 5. drift.list: strips observed_value.
	dr, isErr := callHTTP(t, srv, agentReadTok, "drift.list", map[string]any{"branch_id": 0})
	if isErr || len(dr["items"].([]any)) < 1 {
		t.Fatalf("drift.list invalid: err=%v %+v", isErr, dr)
	}
	dItem := dr["items"].([]any)[0].(map[string]any)
	if dItem["field_name"] == "label" && dItem["observed_value"] != redactedUntrustedObserved {
		t.Fatalf("drift observed_value leaked: %+v", dItem)
	}

	// 6-7. branch.open + branch.patch (inline pool_allocations + managed_fields + DRY_RUN_BUSY).
	if bad, isErr := callHTTP(t, srv, agentTok, "branch.open", map[string]any{"name": "b/mcp-1", "hot_pin_ttl_seconds": 99999}); !isErr || bad["code"] != "INVALID_REQUEST" {
		t.Fatalf("expected TTL cap rejection, got %+v", bad)
	}
	bo, isErr := callHTTP(t, srv, agentTok, "branch.open", map[string]any{"name": "b/mcp-1", "create_proposal": true, "rationale_ref": "change mtu"})
	if isErr {
		t.Fatalf("branch.open: %+v", bo)
	}
	bid1, pid1 := int64(bo["branch_id"].(float64)), bo["proposal_id"].(string)
	patched, isErr := callHTTP(t, srv, agentTok, "branch.patch", map[string]any{
		"branch_id": bid1,
		"pool_allocations": []map[string]any{{
			"binding_id": 77, "supernet_cidr": "10.90.0.0/22", "prefix_len": 24,
			"target_entity_id": e1, "target_field": "cidr_txt",
		}},
		"entities": []map[string]any{{"Op": "update", "KindID": kindID, "EntityID": e1, "Plane": "intended", "Fields": map[string]any{"mtu": 1600}}},
	})
	if isErr || len(patched["pool_leases"].([]any)) != 1 {
		t.Fatalf("branch.patch pool_allocations failed: err=%v %+v", isErr, patched)
	}
	ev, found, _ := pg.ReadEntity(ctx, bid1, int64(patched["snapshot_seq"].(float64)), kindID, e1)
	if !found || ev.Intended["cidr_txt"] != "10.90.0.0/24" {
		t.Fatalf("expected injected cidr_txt 10.90.0.0/24, got found=%v %+v", found, ev.Intended)
	}
	store.mu.Lock()
	store.managedLock = map[string]string{e1 + ":intended:mtu": "other_owner"}
	store.mu.Unlock()
	if bad, isErr := callHTTP(t, srv, agentTok, "branch.patch", map[string]any{
		"branch_id":        bid1,
		"pool_allocations": []map[string]any{{"binding_id": 77, "supernet_cidr": "10.90.0.0/22", "prefix_len": 24}},
		"entities":         []map[string]any{{"Op": "update", "KindID": kindID, "EntityID": e1, "Plane": "intended", "Fields": map[string]any{"mtu": 1700}}},
	}); !isErr || bad["code"] != "FIELD_OWNER_VIOLATION" {
		t.Fatalf("expected managed_fields rejection, got %+v", bad)
	}
	// Verify rejected patch released its newly allocated lease (next free CIDR is still .1.0/24).
	nextLease, lErr := pg.AllocateFromPool(ctx, kernel.PoolAllocRequest{BranchID: bid1, BindingID: 77, SupernetCIDR: "10.90.0.0/22", PrefixLen: 24})
	if lErr != nil || nextLease.LeasedCIDR != "10.90.1.0/24" {
		t.Fatalf("expected leaked lease to be released (10.90.1.0/24), got lease=%+v err=%v", nextLease, lErr)
	}
	_ = pg.ReleasePoolLease(ctx, bid1, nextLease.LeaseID)
	store.mu.Lock()
	store.managedLock = nil
	store.dryRunErr = "DRY_RUN_BUSY"
	store.mu.Unlock()
	if bad, isErr := callHTTP(t, srv, agentTok, "branch.patch", map[string]any{"branch_id": bid1, "dry_run": true, "entities": []map[string]any{{"Op": "update", "KindID": kindID, "EntityID": e1, "Plane": "intended", "Fields": map[string]any{"mtu": 1700}}}}); !isErr || bad["code"] != "DRY_RUN_BUSY" {
		t.Fatalf("expected DRY_RUN_BUSY, got %+v", bad)
	}
	store.mu.Lock()
	store.dryRunErr = ""
	store.mu.Unlock()

	// 8-10. branch.diff, branch.rebase_preview, rebase_branch.
	if diff, isErr := callHTTP(t, srv, agentReadTok, "branch.diff", map[string]any{"source_branch_id": bid1, "target_branch_id": 0}); isErr || len(diff["mutations"].([]any)) == 0 {
		t.Fatalf("branch.diff invalid: err=%v %+v", isErr, diff)
	}
	if prev, isErr := callHTTP(t, srv, agentReadTok, "branch.rebase_preview", map[string]any{"branch_id": bid1}); isErr || prev["would_succeed"] != true {
		t.Fatalf("branch.rebase_preview invalid: err=%v %+v", isErr, prev)
	}
	if bad, isErr := callHTTP(t, srv, agentTok, "rebase_branch", map[string]any{"branch_id": bid1, "target_branch_id": 99}); !isErr || bad["code"] != "INVALID_REQUEST" {
		t.Fatalf("expected INVALID_REQUEST for non-zero target_branch_id, got %+v", bad)
	}
	if rb, isErr := callHTTP(t, srv, agentTok, "rebase_branch", map[string]any{"branch_id": bid1}); isErr || rb["status"] != "open" {
		t.Fatalf("rebase_branch invalid: err=%v %+v", isErr, rb)
	}

	// 12. proposal.submit ALLOW + idempotent replay + IDEMPOTENCY_KEY_REUSED.
	sub1, isErr := callHTTP(t, srv, agentTok, "proposal.submit", map[string]any{"branch_id": bid1, "proposal_id": pid1, "idempotency_key": "idem-1", "rationale_ref": "ok"})
	if isErr || sub1["status"] != "merged" {
		t.Fatalf("proposal.submit ALLOW failed: err=%v %+v", isErr, sub1)
	}
	provID := sub1["provenance_id"].(string)

	// REQUIRE_HUMAN path (zero main write).
	bo2, _ := callHTTP(t, srv, agentTok, "branch.open", map[string]any{"name": "b/mcp-2", "create_proposal": true})
	bid2, pid2 := int64(bo2["branch_id"].(float64)), bo2["proposal_id"].(string)
	_, _ = callHTTP(t, srv, agentTok, "branch.patch", map[string]any{"branch_id": bid2, "entities": []map[string]any{{"Op": "update", "KindID": kindID, "EntityID": e2, "Plane": "intended", "Fields": map[string]any{"mtu": 9000}}}})
	sub2, isErr := callHTTP(t, srv, agentTok, "proposal.submit", map[string]any{"branch_id": bid2, "proposal_id": pid2})
	if isErr || sub2["status"] != "pending_human_approval" {
		t.Fatalf("proposal.submit REQUIRE_HUMAN failed: err=%v %+v", isErr, sub2)
	}
	if bad, isErr := callHTTP(t, srv, agentTok, "branch.abort", map[string]any{"branch_id": bid2}); isErr || bad["status"] != "aborted" {
		t.Fatalf("branch.abort failed: err=%v %+v", isErr, bad)
	}

	// DENY + 16-slot DUPLICATE_FAILED_STATE + RETRY_LIMIT_EXCEEDED.
	bo3, _ := callHTTP(t, srv, agentTok, "branch.open", map[string]any{"name": "b/mcp-deny", "create_proposal": true})
	bid3, pid3 := int64(bo3["branch_id"].(float64)), bo3["proposal_id"].(string)
	_, _ = callHTTP(t, srv, agentTok, "branch.patch", map[string]any{"branch_id": bid3, "entities": []map[string]any{{"Op": "update", "KindID": kindID, "EntityID": e3, "Plane": "intended", "Fields": map[string]any{"mtu": 50}}}})
	if bad, isErr := callHTTP(t, srv, agentTok, "proposal.submit", map[string]any{"branch_id": bid3, "proposal_id": pid3}); !isErr || bad["code"] != "POLICY_DENIED" {
		t.Fatalf("expected POLICY_DENIED, got %+v", bad)
	}
	if dup, isErr := callHTTP(t, srv, agentTok, "proposal.submit", map[string]any{"branch_id": bid3, "proposal_id": pid3}); !isErr || dup["code"] != "DUPLICATE_FAILED_STATE" {
		t.Fatalf("expected DUPLICATE_FAILED_STATE, got %+v", dup)
	}
	for i := 0; i < 4; i++ {
		_, _ = callHTTP(t, srv, agentTok, "branch.patch", map[string]any{"branch_id": bid3, "entities": []map[string]any{{"Op": "update", "KindID": kindID, "EntityID": e3, "Plane": "intended", "Fields": map[string]any{"mtu": 51 + i}}}})
		res, isErr := callHTTP(t, srv, agentTok, "proposal.submit", map[string]any{"branch_id": bid3, "proposal_id": pid3})
		if i == 3 && (!isErr || res["code"] != "RETRY_LIMIT_EXCEEDED") {
			t.Fatalf("expected RETRY_LIMIT_EXCEEDED on attempt 5, got %+v", res)
		}
	}

	// IDEMPOTENCY_KEY_REUSED check via second branch with same key.
	bo4, _ := callHTTP(t, srv, agentTok, "branch.open", map[string]any{"name": "b/mcp-3", "create_proposal": true})
	bid4 := int64(bo4["branch_id"].(float64))
	_, _ = callHTTP(t, srv, agentTok, "branch.patch", map[string]any{"branch_id": bid4, "entities": []map[string]any{{"Op": "update", "KindID": kindID, "EntityID": e2, "Plane": "intended", "Fields": map[string]any{"mtu": 1550}}}})
	if bad, isErr := callHTTP(t, srv, agentTok, "proposal.submit", map[string]any{"branch_id": bid4, "idempotency_key": "idem-1"}); !isErr || bad["code"] != "IDEMPOTENCY_KEY_REUSED" {
		t.Fatalf("expected IDEMPOTENCY_KEY_REUSED, got %+v", bad)
	}

	// 13. proposal.revert: conflicting edit on main -> agent force rejected, human revert:force succeeds.
	if _, err := pg.CommitMutation(ctx, kernel.MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "hum_1", PrincipalType: "human",
		Entities: []kernel.EntityMutation{{Op: "update", KindID: kindID, EntityID: e1, Plane: "intended", Fields: map[string]any{"mtu": 1800}}},
	}); err != nil {
		t.Fatalf("human conflict write: %v", err)
	}
	if bad, isErr := callHTTP(t, srv, agentTok, "proposal.revert", map[string]any{"provenance_id": provID, "force_pre_image": true}); !isErr || bad["code"] != "FIELD_OWNER_VIOLATION" {
		t.Fatalf("agent force revert should fail FIELD_OWNER_VIOLATION, got %+v", bad)
	}
	if rev, isErr := callHTTP(t, srv, humanTok, "proposal.revert", map[string]any{"provenance_id": provID, "force_pre_image": true}); isErr || rev["forced"] != true {
		t.Fatalf("human force revert failed: err=%v %+v", isErr, rev)
	}

	// Live principal revocation check.
	store.mu.Lock()
	store.revoked = true
	store.mu.Unlock()
	if bad, isErr := callHTTP(t, srv, agentTok, "schema.digest", map[string]any{}); !isErr || bad["code"] != "TOKEN_REVOKED" {
		t.Fatalf("expected TOKEN_REVOKED, got %+v", bad)
	}
}

func TestPG_NewHTTPHandler_CELPolicySharedCursorKeysAndReadScopes(t *testing.T) {
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pg, ts, err := kernel.OpenTempSchemaStore(ctx, dsn)
	if err != nil {
		t.Fatalf("OpenTempSchemaStore: %v", err)
	}
	defer func() {
		pg.Close()
		_ = kernel.DropTempSchema(context.Background(), ts)
	}()
	if err := pg.Bootstrap(ctx); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	const kindID = "mcp.pol"
	if err := pg.ApplyKindDDL(ctx, kernel.KindDDLPlan{
		PackID: "mcp", KindName: "pol", KindID: kindID,
		SchemaBundleID: "bndl_0000000000000001", StorageEpoch: 1,
		SpecTable:   kernel.BuildIdentifier("kind_", "mcp\x00pol", "mcp_pol", "_e1_spec"),
		ObsTable:    kernel.BuildIdentifier("kind_", "mcp\x00pol", "mcp_pol", "_e1_obs"),
		SpecColumns: []kernel.ColumnDef{{Name: "label", SQLType: "text"}, {Name: "mtu", SQLType: "integer"}, {Name: "secret_note", SQLType: "text"}},
		ObsColumns:  []kernel.ColumnDef{{Name: "label", SQLType: "text"}},
	}); err != nil {
		t.Fatalf("ApplyKindDDL: %v", err)
	}
	const (
		e1 = "01940000-0000-7000-8000-000000000201"
		e2 = "01940000-0000-7000-8000-000000000202"
	)
	if _, err := pg.CommitMutation(ctx, kernel.MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "hum_1", PrincipalType: "human",
		Entities: []kernel.EntityMutation{
			{Op: "create", KindID: kindID, EntityID: e1, Plane: "intended", Fields: map[string]any{"label": "one", "mtu": 1500, "secret_note": "s1"}},
			{Op: "create", KindID: kindID, EntityID: e2, Plane: "intended", Fields: map[string]any{"label": "two", "mtu": 1500, "secret_note": "s2"}},
		},
	}); err != nil {
		t.Fatalf("seed entities: %v", err)
	}

	now := time.Now().UTC()
	v, priv := newTestSigner(t)
	sharedKey := kernel.CursorKey{KID: "shared-pg-1", Secret: bytes.Repeat([]byte{0x7a}, 32)}
	specs := []schema.CELPolicySpec{
		{ID: "allow_mtu", TargetKind: kindID, Expression: `self.mtu >= 1000`, Verdict: "ALLOW"},
		{ID: "human_jumbo", TargetKind: kindID, Expression: `self.mtu >= 9000`, Verdict: "REQUIRE_HUMAN"},
		{ID: "deny_magic", TargetKind: kindID, Expression: `self.mtu == 1337`, Verdict: "DENY"},
	}
	activeView := map[string]any{
		"branch_id":            int64(0),
		"snapshot_id":          "0@1",
		"kind_id":              kindID,
		"selected_entity_id":   e1,
		"secret_ref":           "vault://prod/pg/secret1",
		"filter_expr":          "label == 'UNTRUSTED_FILTER'",
		"plugin_model_context": map[string]any{"raw_note": "PROMPT_INJECTION", "hop": 1},
	}
	hPol, err := NewHTTPHandlerWithActiveView(pg, v, map[string][]string{kindID: {"secret_note"}}, nil, []kernel.CursorKey{sharedKey}, specs, func(string) (map[string]any, bool) {
		return activeView, true
	}, nil)
	if err != nil {
		t.Fatalf("NewHTTPHandlerWithActiveView(policy): %v", err)
	}
	hNoPol, err := NewHTTPHandler(pg, v, nil, nil, []kernel.CursorKey{sharedKey}, nil, nil)
	if err != nil {
		t.Fatalf("NewHTTPHandler(no policy): %v", err)
	}

	readTok := signCap(t, priv, auth.Capability{
		CapVersion: "1.0", TokenID: "pg_r", PrincipalID: "agt_r", PrincipalType: "agent",
		IssuedAt: now.Add(-time.Second), ExpiresAt: now.Add(10 * time.Minute),
		AllowedNamespaces: []string{defaultNS}, AllowedBranches: []string{"main", "b/pol-allow", "b/pol-allow-2", "b/pol-human", "b/pol-deny"},
		AllowedPlanes: []string{"intended"}, AllowedOperations: []string{"read"},
		SchemaScopes: []auth.SchemaScope{{Kind: kindID, FieldMask: []string{"label", "mtu"}}},
	})
	otherNSTok := signCap(t, priv, auth.Capability{
		CapVersion: "1.0", TokenID: "pg_ns", PrincipalID: "agt_ns", PrincipalType: "agent",
		IssuedAt: now.Add(-time.Second), ExpiresAt: now.Add(10 * time.Minute),
		AllowedNamespaces: []string{"11111111-1111-1111-1111-111111111111"}, AllowedBranches: []string{"main"},
		AllowedPlanes: []string{"intended"}, AllowedOperations: []string{"read"},
	})
	writeTok := signCap(t, priv, auth.Capability{
		CapVersion: "1.0", TokenID: "pg_w", PrincipalID: "agt_w", PrincipalType: "agent",
		IssuedAt: now.Add(-time.Second), ExpiresAt: now.Add(10 * time.Minute),
		AllowedNamespaces: []string{defaultNS}, AllowedBranches: []string{"b/pol-allow", "b/pol-allow-2", "b/pol-human", "b/pol-human-auto", "b/pol-deny"},
		AllowedPlanes: []string{"intended"}, AllowedOperations: []string{"branch.open", "branch.patch", "proposal.submit"},
		SchemaScopes: []auth.SchemaScope{{Kind: kindID}}, MaxEntitiesBatch: 10,
	})
	humanUntrustedTok := mintCapToken(t, priv, now, "human", "hum_pg", []string{"read", "read:untrusted_text"}, []string{"*"})

	// Shared CursorKeys cross-compatibility with direct kernel.QueryOverlay.
	directPage, err := pg.QueryOverlay(ctx, kernel.OverlayQuery{
		BranchID: 0, NamespaceID: defaultNS, KindID: kindID, IncludeIntended: true,
		Limit: 1, SigningKeyID: sharedKey.KID, CursorKeys: []kernel.CursorKey{sharedKey}, Now: now,
	})
	if err != nil || directPage.NextCursor == "" {
		t.Fatalf("direct QueryOverlay page1 failed: err=%v cursor=%q", err, directPage.NextCursor)
	}
	page2, isErr := invokeHandlerTool(t, hPol, readTok, "entity.query", map[string]any{"kind_id": kindID, "limit": 1, "cursor": directPage.NextCursor})
	if isErr || len(page2["items"].([]any)) != 1 {
		t.Fatalf("shared cursor pagination failed: isErr=%v res=%+v", isErr, page2)
	}
	if _, leaked := page2["items"].([]any)[0].(map[string]any)["intended"].(map[string]any)["secret_note"]; leaked {
		t.Fatalf("FieldMask leaked secret_note on entity.query: %+v", page2)
	}
	if res, isErr := invokeHandlerTool(t, hPol, otherNSTok, "entity.query", map[string]any{"kind_id": kindID}); !isErr || res["code"] != "FIELD_OWNER_VIOLATION" {
		t.Fatalf("expected FIELD_OWNER_VIOLATION for omitted default namespace, got isErr=%v res=%+v", isErr, res)
	}

	// Open branch, patch mtu=1600 + secret_note, verify FieldMask on branch.diff, fail closed without policy, succeed with ALLOW policy.
	bo, isErr := invokeHandlerTool(t, hPol, writeTok, "branch.open", map[string]any{"name": "b/pol-allow", "create_proposal": true})
	if isErr {
		t.Fatalf("branch.open: %+v", bo)
	}
	bid, pid := int64(bo["branch_id"].(float64)), bo["proposal_id"].(string)
	if res, isErr := invokeHandlerTool(t, hPol, writeTok, "branch.patch", map[string]any{
		"branch_id": bid, "entities": []map[string]any{{"Op": "update", "KindID": kindID, "EntityID": e1, "Plane": "intended", "Fields": map[string]any{"mtu": 1600, "secret_note": "vault://prod/pg/branch-secret"}}},
	}); isErr {
		t.Fatalf("branch.patch: %+v", res)
	}
	diffRes, isErr := invokeHandlerTool(t, hPol, readTok, "branch.diff", map[string]any{"source_branch_id": bid, "target_branch_id": 0})
	if isErr || len(diffRes["mutations"].([]any)) != 1 {
		t.Fatalf("branch.diff: isErr=%v res=%+v", isErr, diffRes)
	}
	if _, leaked := diffRes["mutations"].([]any)[0].(map[string]any)["fields"].(map[string]any)["secret_note"]; leaked {
		t.Fatalf("FieldMask leaked secret_note on branch.diff: %+v", diffRes)
	}
	if res, isErr := invokeHandlerTool(t, hNoPol, writeTok, "proposal.submit", map[string]any{"branch_id": bid, "proposal_id": pid}); !isErr || res["code"] != "POLICY_DENIED" {
		t.Fatalf("no-policy handler must fail closed POLICY_DENIED, got isErr=%v res=%+v", isErr, res)
	}
	boA, isErr := invokeHandlerTool(t, hPol, writeTok, "branch.open", map[string]any{"name": "b/pol-allow-2", "create_proposal": true})
	if isErr {
		t.Fatalf("branch.open b/pol-allow-2: %+v", boA)
	}
	bidA, pidA := int64(boA["branch_id"].(float64)), boA["proposal_id"].(string)
	if res, isErr := invokeHandlerTool(t, hPol, writeTok, "branch.patch", map[string]any{
		"branch_id": bidA, "entities": []map[string]any{{"Op": "update", "KindID": kindID, "EntityID": e1, "Plane": "intended", "Fields": map[string]any{"mtu": 1600}}},
	}); isErr {
		t.Fatalf("branch.patch b/pol-allow-2: %+v", res)
	}
	if res, isErr := invokeHandlerTool(t, hPol, writeTok, "proposal.submit", map[string]any{"branch_id": bidA, "proposal_id": pidA}); isErr || res["status"] != "merged" {
		t.Fatalf("ALLOW policy proposal.submit failed: isErr=%v res=%+v", isErr, res)
	}

	// REQUIRE_HUMAN and DENY via live NewHTTPHandler CELPolicySpec.
	boH, isErr := invokeHandlerTool(t, hPol, writeTok, "branch.open", map[string]any{"name": "b/pol-human", "create_proposal": true})
	if isErr {
		t.Fatalf("branch.open b/pol-human: %+v", boH)
	}
	bidH, pidH := int64(boH["branch_id"].(float64)), boH["proposal_id"].(string)
	if res, isErr := invokeHandlerTool(t, hPol, writeTok, "branch.patch", map[string]any{
		"branch_id": bidH, "entities": []map[string]any{{"Op": "update", "KindID": kindID, "EntityID": e2, "Plane": "intended", "Fields": map[string]any{"mtu": 9000}}},
	}); isErr {
		t.Fatalf("branch.patch b/pol-human: %+v", res)
	}
	if res, isErr := invokeHandlerTool(t, hPol, writeTok, "proposal.submit", map[string]any{"branch_id": bidH, "proposal_id": pidH}); isErr || res["status"] != "pending_human_approval" {
		t.Fatalf("REQUIRE_HUMAN failed: isErr=%v res=%+v", isErr, res)
	}

	// REQUIRE_HUMAN without pre-created proposal or proposal_id durably creates pending_human_approval row in PostgreSQL.
	boAuto, isErr := invokeHandlerTool(t, hPol, writeTok, "branch.open", map[string]any{"name": "b/pol-human-auto", "create_proposal": false})
	if isErr {
		t.Fatalf("branch.open b/pol-human-auto: %+v", boAuto)
	}
	bidAuto := int64(boAuto["branch_id"].(float64))
	if res, isErr := invokeHandlerTool(t, hPol, writeTok, "branch.patch", map[string]any{
		"branch_id": bidAuto, "entities": []map[string]any{{"Op": "update", "KindID": kindID, "EntityID": e2, "Plane": "intended", "Fields": map[string]any{"mtu": 9000}}},
	}); isErr {
		t.Fatalf("branch.patch b/pol-human-auto: %+v", res)
	}
	subAuto, isErr := invokeHandlerTool(t, hPol, writeTok, "proposal.submit", map[string]any{"branch_id": bidAuto, "rationale_ref": "jumbo mtu upgrade"})
	if isErr || subAuto["status"] != "pending_human_approval" {
		t.Fatalf("REQUIRE_HUMAN auto-create failed: isErr=%v res=%+v", isErr, subAuto)
	}
	autoPID, _ := subAuto["proposal_id"].(string)
	if !strings.HasPrefix(autoPID, "prop_") {
		t.Fatalf("expected non-empty prop_ ID, got %q (%+v)", autoPID, subAuto)
	}
	persistedProp, found, pErr := pg.GetBranchProposal(ctx, bidAuto)
	if pErr != nil || !found || persistedProp.ProposalID != autoPID || persistedProp.Status != "pending_human_approval" || len(persistedProp.PolicyEvalDigest) != 32 {
		t.Fatalf("expected persisted pending_human_approval proposal in PG, got found=%v prop=%+v err=%v", found, persistedProp, pErr)
	}

	// Co-browsing MCP resources (resources/list + resources/read on active-view and schema/digest).
	resList, rpcErr := invokeRawRPC(t, hPol, readTok, "resources/list", map[string]any{})
	if rpcErr != nil || len(resList["resources"].([]any)) != 2 {
		t.Fatalf("PG resources/list failed: err=%+v res=%+v", rpcErr, resList)
	}
	avAgent, rpcErr := invokeRawRPC(t, hPol, readTok, "resources/read", map[string]any{"uri": "workbench://context/active-view"})
	if rpcErr != nil {
		t.Fatalf("PG resources/read active-view (agent) failed: %+v", rpcErr)
	}
	var avAgentObj map[string]any
	if err := json.Unmarshal([]byte(avAgent["contents"].([]any)[0].(map[string]any)["text"].(string)), &avAgentObj); err != nil {
		t.Fatal(err)
	}
	if avAgentObj["filter_expr"] != redactedUntrustedObserved || strings.Contains(avAgentObj["secret_ref"].(string), "prod/pg/secret1") || avAgentObj["plugin_model_context"].(map[string]any)["raw_note"] != redactedUntrustedObserved {
		t.Fatalf("PG agent active-view redaction failed: %+v", avAgentObj)
	}
	avHuman, rpcErr := invokeRawRPC(t, hPol, humanUntrustedTok, "resources/read", map[string]any{"uri": "workbench://context/active-view"})
	if rpcErr != nil {
		t.Fatalf("PG resources/read active-view (human) failed: %+v", rpcErr)
	}
	var avHumanObj map[string]any
	if err := json.Unmarshal([]byte(avHuman["contents"].([]any)[0].(map[string]any)["text"].(string)), &avHumanObj); err != nil {
		t.Fatal(err)
	}
	if avHumanObj["filter_expr"] != "label == 'UNTRUSTED_FILTER'" || strings.Contains(avHumanObj["secret_ref"].(string), "prod/pg/secret1") {
		t.Fatalf("PG human active-view redaction mismatch: %+v", avHumanObj)
	}
	digRes, rpcErr := invokeRawRPC(t, hPol, readTok, "resources/read", map[string]any{"uri": "marrow://schema/digest"})
	if rpcErr != nil {
		t.Fatalf("PG resources/read schema/digest failed: %+v", rpcErr)
	}
	var digObj map[string]any
	if err := json.Unmarshal([]byte(digRes["contents"].([]any)[0].(map[string]any)["text"].(string)), &digObj); err != nil || digObj["active_kind_count"] != float64(1) {
		t.Fatalf("PG schema/digest mismatch: err=%v obj=%+v", err, digObj)
	}
	boD, isErr := invokeHandlerTool(t, hPol, writeTok, "branch.open", map[string]any{"name": "b/pol-deny", "create_proposal": true})
	if isErr {
		t.Fatalf("branch.open b/pol-deny: %+v", boD)
	}
	bidD, pidD := int64(boD["branch_id"].(float64)), boD["proposal_id"].(string)
	if res, isErr := invokeHandlerTool(t, hPol, writeTok, "branch.patch", map[string]any{
		"branch_id": bidD, "entities": []map[string]any{{"Op": "update", "KindID": kindID, "EntityID": e2, "Plane": "intended", "Fields": map[string]any{"mtu": 1337}}},
	}); isErr {
		t.Fatalf("branch.patch b/pol-deny: %+v", res)
	}
	if res, isErr := invokeHandlerTool(t, hPol, writeTok, "proposal.submit", map[string]any{"branch_id": bidD, "proposal_id": pidD}); !isErr || res["code"] != "POLICY_DENIED" {
		t.Fatalf("DENY failed: isErr=%v res=%+v", isErr, res)
	}
}

func TestPG_NetCoreRackUnitAllocationCELGate(t *testing.T) {
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pg, ts, err := kernel.OpenTempSchemaStore(ctx, dsn)
	if err != nil {
		t.Fatalf("OpenTempSchemaStore: %v", err)
	}
	defer func() {
		pg.Close()
		_ = kernel.DropTempSchema(context.Background(), ts)
	}()
	if err := pg.Bootstrap(ctx); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}

	const (
		rackKind  = "net.core.Rack"
		devKind   = "net.core.Device"
		allocKind = "net.core.RackUnitAllocation"
		bundleID  = "bndl_0000000000000000"
	)
	for _, plan := range []kernel.KindDDLPlan{
		{
			PackID: "net.core", KindName: "Rack", KindID: rackKind, SchemaBundleID: bundleID, StorageEpoch: 1,
			SpecTable:   kernel.BuildIdentifier("kind_", "net.core\x00Rack", "net_core_rack", "_e1_spec"),
			ObsTable:    kernel.BuildIdentifier("kind_", "net.core\x00Rack", "net_core_rack", "_e1_obs"),
			SpecColumns: []kernel.ColumnDef{{Name: "name", SQLType: "text"}, {Name: "site", SQLType: "text"}, {Name: "u_height", SQLType: "integer"}},
		},
		{
			PackID: "net.core", KindName: "Device", KindID: devKind, SchemaBundleID: bundleID, StorageEpoch: 1,
			SpecTable:   kernel.BuildIdentifier("kind_", "net.core\x00Device", "net_core_device", "_e1_spec"),
			ObsTable:    kernel.BuildIdentifier("kind_", "net.core\x00Device", "net_core_device", "_e1_obs"),
			SpecColumns: []kernel.ColumnDef{{Name: "hostname", SQLType: "text"}, {Name: "role", SQLType: "text"}, {Name: "admin_state", SQLType: "text"}},
			ObsColumns:  []kernel.ColumnDef{{Name: "oper_status", SQLType: "text"}},
		},
		{
			PackID: "net.core", KindName: "RackUnitAllocation", KindID: allocKind, SchemaBundleID: bundleID, StorageEpoch: 1,
			SpecTable: kernel.BuildIdentifier("kind_", "net.core\x00RackUnitAllocation", "net_core_rua", "_e1_spec"),
			ObsTable:  kernel.BuildIdentifier("kind_", "net.core\x00RackUnitAllocation", "net_core_rua", "_e1_obs"),
			SpecColumns: []kernel.ColumnDef{
				{Name: "rack_id", SQLType: "uuid"},
				{Name: "device_id", SQLType: "uuid"},
				{Name: "face", SQLType: "text"},
				{Name: "u_span", SQLType: "int4range"},
			},
		},
	} {
		if err := pg.ApplyKindDDL(ctx, plan); err != nil {
			t.Fatalf("ApplyKindDDL(%s): %v", plan.KindID, err)
		}
	}

	const (
		rackID      = "01940000-0000-7000-8000-000000000401"
		devID       = "01940000-0000-7000-8000-000000000402"
		allocPassID = "01940000-0000-7000-8000-000000000411"
		allocDenyID = "01940000-0000-7000-8000-000000000412"
	)
	seedRec, err := pg.CommitMutation(ctx, kernel.MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "hum_1", PrincipalType: "human",
		Entities: []kernel.EntityMutation{
			{Op: "create", KindID: rackKind, EntityID: rackID, Plane: "intended", Fields: map[string]any{"name": "R01", "site": "dc1", "u_height": 42}},
			{Op: "create", KindID: devKind, EntityID: devID, Plane: "intended", Fields: map[string]any{"hostname": "leaf-01", "role": "leaf", "admin_state": "active"}},
		},
	})
	if err != nil || seedRec.SnapshotID != "0@1" {
		t.Fatalf("seed main (0@1) failed: rec=%+v err=%v", seedRec, err)
	}

	specs, err := schema.ExtractPackPolicyRules(filepath.Join("..", "..", "workspace", "packs", "net-core"))
	if err != nil || len(specs) == 0 {
		t.Fatalf("ExtractPackPolicyRules(net-core): specs=%+v err=%v", specs, err)
	}
	now := time.Now().UTC()
	v, priv := newTestSigner(t)
	h, err := NewHTTPHandler(pg, v, nil, nil, nil, specs, nil)
	if err != nil {
		t.Fatalf("NewHTTPHandler: %v", err)
	}
	writeTok := signCap(t, priv, auth.Capability{
		CapVersion: "1.0", TokenID: "pg_rua_w", PrincipalID: "agt_rua", PrincipalType: "agent",
		IssuedAt: now.Add(-time.Second), ExpiresAt: now.Add(10 * time.Minute),
		AllowedNamespaces: []string{defaultNS},
		AllowedBranches:   []string{"b/rack-pass", "b/rack-deny", "b/rack-partial"},
		AllowedPlanes:     []string{"intended"},
		AllowedOperations: []string{"branch.open", "branch.patch", "proposal.submit"},
		SchemaScopes:      []auth.SchemaScope{{Kind: allocKind}},
		MaxEntitiesBatch:  10,
	})

	// 1. Valid allocation [1,43) fits 42U Rack committed on main (0@1) -> proposal.submit merges.
	boPass, isErr := invokeHandlerTool(t, h, writeTok, "branch.open", map[string]any{"name": "b/rack-pass", "create_proposal": true})
	if isErr {
		t.Fatalf("branch.open b/rack-pass: %+v", boPass)
	}
	bidPass, pidPass := int64(boPass["branch_id"].(float64)), boPass["proposal_id"].(string)
	if res, isErr := invokeHandlerTool(t, h, writeTok, "branch.patch", map[string]any{
		"branch_id": bidPass,
		"entities": []map[string]any{{
			"Op": "create", "KindID": allocKind, "EntityID": allocPassID, "Plane": "intended",
			"Fields": map[string]any{"rack_id": rackID, "device_id": devID, "face": "front", "u_span": "[1,43)"},
		}},
	}); isErr {
		t.Fatalf("branch.patch b/rack-pass: %+v", res)
	}
	subPass, isErr := invokeHandlerTool(t, h, writeTok, "proposal.submit", map[string]any{"branch_id": bidPass, "proposal_id": pidPass})
	if isErr || subPass["status"] != "merged" {
		t.Fatalf("expected proposal.submit ALLOW merge for u_span [1,43) on 42U rack, got isErr=%v res=%+v", isErr, subPass)
	}
	if mergedEV, found, rErr := pg.ReadEntity(ctx, 0, 2, allocKind, allocPassID); rErr != nil || !found || mergedEV.Intended["u_span"] != "[1,43)" {
		t.Fatalf("expected merged RackUnitAllocation on main 0@2, got found=%v ev=%+v err=%v", found, mergedEV, rErr)
	}

	// 2. Out-of-bounds allocation [40,45) exceeds 42U Rack (45 > 42 + 1) -> proposal.submit returns POLICY_DENIED.
	boDeny, isErr := invokeHandlerTool(t, h, writeTok, "branch.open", map[string]any{"name": "b/rack-deny", "create_proposal": true})
	if isErr {
		t.Fatalf("branch.open b/rack-deny: %+v", boDeny)
	}
	bidDeny, pidDeny := int64(boDeny["branch_id"].(float64)), boDeny["proposal_id"].(string)
	if res, isErr := invokeHandlerTool(t, h, writeTok, "branch.patch", map[string]any{
		"branch_id": bidDeny,
		"entities": []map[string]any{{
			"Op": "create", "KindID": allocKind, "EntityID": allocDenyID, "Plane": "intended",
			"Fields": map[string]any{"rack_id": rackID, "device_id": devID, "face": "rear", "u_span": "[40,45)"},
		}},
	}); isErr {
		t.Fatalf("branch.patch b/rack-deny: %+v", res)
	}
	subDeny, isErr := invokeHandlerTool(t, h, writeTok, "proposal.submit", map[string]any{"branch_id": bidDeny, "proposal_id": pidDeny})
	if !isErr || subDeny["code"] != "POLICY_DENIED" {
		t.Fatalf("expected POLICY_DENIED for u_span [40,45) on 42U rack, got isErr=%v res=%+v", isErr, subDeny)
	}
	if _, found, _ := pg.ReadEntity(ctx, 0, 2, allocKind, allocDenyID); found {
		t.Fatal("denied RackUnitAllocation must not exist on main")
	}

	// 3. Partial update modifying only u_span (inheriting rack_id from main overlay) with closed [10,20] -> merges as [10,21).
	boPart, isErr := invokeHandlerTool(t, h, writeTok, "branch.open", map[string]any{"name": "b/rack-partial", "create_proposal": true})
	if isErr {
		t.Fatalf("branch.open b/rack-partial: %+v", boPart)
	}
	bidPart, pidPart := int64(boPart["branch_id"].(float64)), boPart["proposal_id"].(string)
	if res, isErr := invokeHandlerTool(t, h, writeTok, "branch.patch", map[string]any{
		"branch_id": bidPart,
		"entities": []map[string]any{{
			"Op": "update", "KindID": allocKind, "EntityID": allocPassID, "Plane": "intended",
			"Fields": map[string]any{"u_span": "[10,20]"},
		}},
	}); isErr {
		t.Fatalf("branch.patch b/rack-partial: %+v", res)
	}
	subPart, isErr := invokeHandlerTool(t, h, writeTok, "proposal.submit", map[string]any{"branch_id": bidPart, "proposal_id": pidPart})
	if isErr || subPart["status"] != "merged" {
		t.Fatalf("expected partial update ALLOW merge for [10,20], got isErr=%v res=%+v", isErr, subPart)
	}
}
