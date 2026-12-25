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
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/ownership"
	"github.com/marrow-nsot/marrow/internal/schema"
)

type cutoverStubStore struct {
	*apiStubStore
	owners           map[string]string
	loadOwnersCalls  int
	stageRelsCalls   int
	lastMergeReq     kernel.MergeRequest
	mergeRes         kernel.MergeResult
	lastCutoverReq   kernel.OwnershipCutoverRequest
	cutoverRes       kernel.OwnershipCutoverResult
	cutoverErr       error
	cutoverCallCount int
}

func (s *cutoverStubStore) LoadManagedOwners(_ context.Context, _ string, _ []string) (map[string]string, error) {
	s.loadOwnersCalls++
	out := make(map[string]string, len(s.owners))
	for k, v := range s.owners {
		out[k] = v
	}
	return out, nil
}

func (s *cutoverStubStore) MergeBranch(_ context.Context, req kernel.MergeRequest) (kernel.MergeResult, error) {
	s.mergeCalled = true
	s.lastMergeReq = req
	if s.mergeRes.HTTPStatus != 0 {
		return s.mergeRes, nil
	}
	status := 200
	if req.PartialRejected > 0 {
		status = 207
	}
	return kernel.MergeResult{HTTPStatus: status, BranchID: req.TargetBranchID, SnapshotSeq: 5, SnapshotID: fmt.Sprintf("%d@5", req.TargetBranchID), ProvenanceID: "prov_ing"}, nil
}

func (s *cutoverStubStore) StageRelations(context.Context, int64, string, []kernel.RelationEdge) (int64, error) {
	s.stageRelsCalls++
	return 99, nil
}

func (s *cutoverStubStore) CutoverManagedFields(_ context.Context, req kernel.OwnershipCutoverRequest) (kernel.OwnershipCutoverResult, error) {
	s.cutoverCallCount++
	s.lastCutoverReq = req
	if s.cutoverErr != nil {
		return kernel.OwnershipCutoverResult{}, s.cutoverErr
	}
	if s.cutoverRes.HTTPStatus != 0 || s.cutoverRes.ErrorCode != "" {
		return s.cutoverRes, nil
	}
	seq := int64(6)
	return kernel.OwnershipCutoverResult{
		HTTPStatus:       200,
		Mode:             req.Mode,
		KindID:           req.KindID,
		FromPrincipalID:  req.FromPrincipalID,
		ToPrincipalID:    req.ToPrincipalID,
		AffectedEntities: 2,
		AffectedFields:   2,
		SnapshotSeq:      seq,
		SnapshotID:       "0@6",
		ProvenanceID:     "prov_cut_1",
		OutboxSeq:        &seq,
	}, nil
}

func TestOwnershipCutoverAndIngestHardening_Offline(t *testing.T) {
	const (
		kindID = "net.dcim.Device"
		relK   = "net.topology.uplinks_to"
		siteA  = "00000000-0000-7000-8000-000000000a01"
		siteB  = "00000000-0000-7000-8000-000000000b02"
		devA   = "00000000-0000-7000-8000-000000000101"
		devB   = "00000000-0000-7000-8000-000000000102"
		devNew = "00000000-0000-7000-8000-000000000103"
		relID  = "00000000-0000-7000-8000-000000000901"
	)

	parentSeq := int64(5)
	base := &apiStubStore{
		branches: map[int64]kernel.BranchRecord{
			0: {BranchID: 0, Name: "main", Status: "open", LastSnapshotSeq: 4, PinnedSchemaBundleID: "bndl_1"},
			7: {BranchID: 7, Name: "b/site-a", Status: "open", BaseSnapshotSeq: 4, LastSnapshotSeq: 4, PinnedSchemaBundleID: "bndl_1"},
		},
		kinds: []kernel.KindTableRecord{{
			KindID: kindID, PackID: "net.dcim", KindName: "Device", SchemaBundleID: "bndl_1", StorageEpoch: 1,
			SpecColumns: []string{"hostname", "site_id", "mtu", "peer_secret_ref"},
			ObsColumns:  []string{"oper_status", "mtu"},
			FieldConstraints: []kernel.FieldConstraintSpec{
				{KindID: kindID, Field: "peer_secret_ref", Plane: "intended", IsSecretRef: true},
			},
		}},
		bindings: []kernel.ConstraintBindingRecord{
			{BindingID: 11, PackID: "net.dcim", TargetKind: kindID, ConstraintID: "uniq_host", Primitive: "unique_tuple", Plane: "intended", TargetFields: []string{"hostname"}, SchemaBundleID: "bndl_1"},
			{BindingID: 22, PackID: "net.topology", TargetKind: relK, ConstraintID: "dag_uplink", Primitive: "dag_acyclic", Plane: "intended", SchemaBundleID: "bndl_1"},
		},
		entities: map[string]kernel.EntityView{
			kindID + "\x00" + devA: {
				BranchID: 0, SnapshotSeq: 4, KindID: kindID, EntityID: devA,
				Intended: map[string]any{"hostname": "iad-leaf-01", "site_id": siteA, "mtu": int64(1500)},
				Observed: map[string]any{"oper_status": "up"},
			},
			kindID + "\x00" + devB: {
				BranchID: 0, SnapshotSeq: 4, KindID: kindID, EntityID: devB,
				Intended: map[string]any{"hostname": "ord-leaf-01", "site_id": siteB, "mtu": int64(1500)},
				Observed: map[string]any{"oper_status": "up"},
			},
		},
		provenance: map[string]kernel.ProvenanceRecord{
			"prov_cut_1": {
				ProvenanceID: "prov_cut_1", BranchID: 0, SnapshotSeq: 6, ParentSnapshotSeq: &parentSeq,
				PrincipalID: "usr_ops", PrincipalType: "human", SchemaBundleID: "bndl_1",
				DiffSummary: map[string]any{"op": "ownership.cutover", "kind_id": kindID, "to_principal": "@marrow"},
			},
		},
	}
	stub := &cutoverStubStore{
		apiStubStore: base,
		owners: map[string]string{
			devA + ":intended:hostname":    "rcn_netbox",
			devA + ":intended:mtu":         "rcn_netbox",
			devA + ":observed:oper_status": "rcn_poller",
			devB + ":intended:*":           "rcn_wildcard",
		},
	}
	ov := &Overlay{
		SecretFields: map[string][]string{kindID: {"peer_secret_ref"}},
		FieldRules: map[string]map[string]ownership.FieldRule{
			kindID: {
				"hostname":    {Plane: "intended"},
				"site_id":     {Plane: "intended"},
				"mtu":         {Plane: "paired"},
				"oper_status": {Plane: "observed"},
			},
		},
		kinds: []schema.KindDescriptor{{
			PackID: "net.dcim", Name: "Device", KindID: kindID,
			Fields: []schema.FieldDescriptor{
				{Name: "hostname", Type: "string", Plane: "intended"},
				{Name: "site_id", Type: "uuid", Plane: "intended"},
				{Name: "mtu", Type: "int32", Plane: "paired"},
				{Name: "oper_status", Type: "string", Plane: "observed"},
			},
		}},
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := auth.NewVerifier([]auth.KeyEntry{{KID: "k1", PublicKey: pub}})
	if err != nil {
		t.Fatal(err)
	}
	srvHandler, err := NewServer(Config{
		Store:        stub,
		Verifier:     verifier,
		Overlay:      ov,
		SecretFields: ov.SecretFields,
		FieldRules:   ov.FieldRules,
		Logger:       slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srvHandler)
	t.Cleanup(ts.Close)

	mint := func(c auth.Capability) string {
		t.Helper()
		now := time.Now().UTC().Truncate(time.Second)
		c.CapVersion = "1"
		c.IssuedAt = now.Add(-time.Second)
		c.ExpiresAt = now.Add(10 * time.Minute)
		if len(c.AllowedNamespaces) == 0 {
			c.AllowedNamespaces = []string{"*"}
		}
		if len(c.SchemaScopes) == 0 {
			c.SchemaScopes = []auth.SchemaScope{{Kind: "*"}}
		}
		raw, mErr := json.Marshal(c)
		if mErr != nil {
			t.Fatal(mErr)
		}
		tok, sErr := auth.SignToken(priv, []byte(`{"kid":"k1"}`), raw, nil)
		if sErr != nil {
			t.Fatal(sErr)
		}
		return tok
	}

	doReq := func(method, path, tok string, body any, hdrs map[string]string) (int, map[string]any) {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			b, mErr := json.Marshal(body)
			if mErr != nil {
				t.Fatal(mErr)
			}
			rdr = bytes.NewReader(b)
		}
		req, rErr := http.NewRequest(method, ts.URL+path, rdr)
		if rErr != nil {
			t.Fatal(rErr)
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range hdrs {
			req.Header.Set(k, v)
		}
		resp, dErr := http.DefaultClient.Do(req)
		if dErr != nil {
			t.Fatal(dErr)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, decodeJSON(t, raw)
	}

	recTok := mint(auth.Capability{
		PrincipalID:       "rcn_netbox",
		PrincipalType:     "reconciler",
		AllowedBranches:   []string{"*"},
		AllowedPlanes:     []string{"intended", "observed"},
		AllowedOperations: []string{"*"},
	})
	humanAllTok := mint(auth.Capability{
		PrincipalID:       "usr_ops",
		PrincipalType:     "human",
		AllowedBranches:   []string{"*"},
		AllowedPlanes:     []string{"intended", "observed"},
		AllowedOperations: []string{"*"},
	})
	humanMaskedReadTok := mint(auth.Capability{
		PrincipalID:       "usr_masked",
		PrincipalType:     "human",
		AllowedBranches:   []string{"*"},
		AllowedPlanes:     []string{"intended"},
		AllowedOperations: []string{"read", "ownership.cutover"},
		SchemaScopes:      []auth.SchemaScope{{Kind: kindID, FieldMask: []string{"hostname"}}},
	})
	agentBranchTok := mint(auth.Capability{
		PrincipalID:       "agt_site_a",
		PrincipalType:     "agent",
		AllowedBranches:   []string{"b/site-a"},
		AllowedPlanes:     []string{"intended"},
		AllowedOperations: []string{"read", "branch.patch"},
		SchemaScopes:      []auth.SchemaScope{{Kind: kindID, EntityFilter: "site_id == '" + siteA + "'"}},
	})

	// 1. POST /v1/ingest synthesizes Intended unique_tuple slots + relation dag_acyclic edges + DirectRelations atomically.
	code, resp := doReq("POST", "/v1/ingest", recTok, map[string]any{
		"branch_id":             0,
		"batch_mode":            "strict_atomic",
		"update_managed_fields": true,
		"entities": []map[string]any{
			{"op": "create", "kind_id": kindID, "entity_id": devNew, "plane": "intended", "fields": map[string]any{"hostname": "iad-leaf-02", "site_id": siteA, "mtu": 1500}},
			{"op": "create", "kind_id": kindID, "entity_id": devNew, "plane": "observed", "fields": map[string]any{"oper_status": "up"}},
		},
		"relations": []map[string]any{
			{"op": "create", "relation_id": relID, "relation_kind": relK, "plane": "intended", "src_id": devA, "dst_id": devNew, "attrs": map[string]any{"speed": "25G"}},
		},
	}, nil)
	if code != 200 || resp["snapshot_id"] != "0@5" {
		t.Fatalf("expected 200 atomic ingest, got %d %+v", code, resp)
	}
	if stub.stageRelsCalls != 0 {
		t.Fatalf("expected 0 separate StageRelations calls, got %d", stub.stageRelsCalls)
	}
	if len(stub.lastMergeReq.DirectRelations) != 1 || stub.lastMergeReq.DirectRelations[0].RelationID != relID {
		t.Fatalf("expected DirectRelations on MergeRequest, got %+v", stub.lastMergeReq.DirectRelations)
	}
	if len(stub.lastMergeReq.DirectDAGEdges) != 1 || stub.lastMergeReq.DirectDAGEdges[0].BindingID != 22 {
		t.Fatalf("expected relation dag_acyclic edge synthesized, got %+v", stub.lastMergeReq.DirectDAGEdges)
	}
	var gotIntendedSlots, gotObsSlots int
	for _, ent := range stub.lastMergeReq.DirectEntities {
		if ent.Plane == "intended" {
			gotIntendedSlots = len(ent.Slots)
		} else {
			gotObsSlots = len(ent.Slots)
		}
	}
	if gotIntendedSlots != 1 || gotObsSlots != 0 {
		t.Fatalf("expected 1 synthesized slot on intended and 0 on observed, got intended=%d obs=%d", gotIntendedSlots, gotObsSlots)
	}

	// 2. GET entity & list entities project bare Intended managed_fields keys (and expand "*" across Overlay).
	stub.loadOwnersCalls = 0
	code, getA := doReq("GET", fmt.Sprintf("/v1/branches/0/entities/%s/%s", kindID, devA), humanMaskedReadTok, nil, nil)
	if code != 200 {
		t.Fatalf("GET entity devA got %d %+v", code, getA)
	}
	mfA, _ := getA["managed_fields"].(map[string]any)
	if len(mfA) != 1 || mfA["hostname"] != "rcn_netbox" {
		t.Fatalf("expected bare field-masked managed_fields={hostname:rcn_netbox}, got %+v", getA["managed_fields"])
	}

	stub.loadOwnersCalls = 0
	code, listAll := doReq("GET", "/v1/branches/0/entities?kind="+kindID, humanAllTok, nil, nil)
	if code != 200 || stub.loadOwnersCalls != 1 {
		t.Fatalf("expected 200 with 1 batched LoadManagedOwners call, got code=%d calls=%d", code, stub.loadOwnersCalls)
	}
	byID := map[string]map[string]any{}
	for _, rawIt := range listAll["items"].([]any) {
		it := rawIt.(map[string]any)
		if mf, ok := it["managed_fields"].(map[string]any); ok {
			byID[it["entity_id"].(string)] = mf
		}
	}
	if byID[devA]["hostname"] != "rcn_netbox" || byID[devA]["mtu"] != "rcn_netbox" || byID[devA]["oper_status"] != nil {
		t.Fatalf("unexpected devA managed_fields in list: %+v", byID[devA])
	}
	if byID[devB]["hostname"] != "rcn_wildcard" || byID[devB]["site_id"] != "rcn_wildcard" || byID[devB]["mtu"] != "rcn_wildcard" || byID[devB]["oper_status"] != nil {
		t.Fatalf("expected wildcard '*' expanded across Intended/Paired fields only, got %+v", byID[devB])
	}

	// 3. SchemaScope.EntityFilter checks live entity, incoming create fields, and blocks cross-site move.
	stub.owners = map[string]string{}
	if c, r := doReq("POST", "/v1/branches/7/mutations", agentBranchTok, map[string]any{
		"entities": []map[string]any{{"op": "create", "kind_id": kindID, "entity_id": devNew, "plane": "intended", "fields": map[string]any{"hostname": "a-new", "site_id": siteA}}},
	}, nil); c != 200 {
		t.Fatalf("expected siteA create allowed by entity_filter, got %d %+v", c, r)
	}
	if c, r := doReq("POST", "/v1/branches/7/mutations", agentBranchTok, map[string]any{
		"entities": []map[string]any{{"op": "create", "kind_id": kindID, "entity_id": devNew, "plane": "intended", "fields": map[string]any{"hostname": "b-new", "site_id": siteB}}},
	}, nil); c != 403 || r["code"] != "FIELD_OWNER_VIOLATION" {
		t.Fatalf("expected siteB create denied by entity_filter, got %d %+v", c, r)
	}
	if c, r := doReq("POST", "/v1/branches/7/mutations", agentBranchTok, map[string]any{
		"entities": []map[string]any{{"op": "update", "kind_id": kindID, "entity_id": devA, "plane": "intended", "fields": map[string]any{"site_id": siteB}}},
	}, nil); c != 403 || r["code"] != "FIELD_OWNER_VIOLATION" {
		t.Fatalf("expected cross-site move out of siteA denied by entity_filter, got %d %+v", c, r)
	}

	// 4. POST /v1/ownership/cutover authorization, secret_ref filter rejection, field_mask guard, and provenance op.
	for _, badTok := range []string{recTok, agentBranchTok} {
		if c, r := doReq("POST", "/v1/ownership/cutover", badTok, map[string]any{"kind_id": kindID, "from_principal": "rcn_netbox"}, nil); c != 403 || r["code"] != "DIRECT_MAIN_WRITE_FORBIDDEN" {
			t.Fatalf("expected 403 DIRECT_MAIN_WRITE_FORBIDDEN, got %d %+v", c, r)
		}
	}
	readOnlyHuman := mint(auth.Capability{
		PrincipalID: "usr_ro", PrincipalType: "human", AllowedBranches: []string{"*"},
		AllowedPlanes: []string{"intended"}, AllowedOperations: []string{"read"},
	})
	if c, r := doReq("POST", "/v1/ownership/cutover", readOnlyHuman, map[string]any{"kind_id": kindID, "from_principal": "rcn_netbox"}, nil); c != 403 || r["code"] != "OPERATION_FORBIDDEN" {
		t.Fatalf("expected 403 OPERATION_FORBIDDEN, got %d %+v", c, r)
	}
	if c, r := doReq("POST", "/v1/ownership/cutover", humanMaskedReadTok, map[string]any{"kind_id": kindID, "from_principal": "rcn_netbox"}, nil); c != 403 || r["code"] != "SCOPE_FORBIDDEN" {
		t.Fatalf("expected 403 SCOPE_FORBIDDEN for omitted fields under restricted field_mask, got %d %+v", c, r)
	}
	if c, r := doReq("POST", "/v1/ownership/cutover", humanMaskedReadTok, map[string]any{"kind_id": kindID, "from_principal": "rcn_netbox", "fields": []string{"mtu"}}, nil); c != 403 || r["code"] != "SCOPE_FORBIDDEN" {
		t.Fatalf("expected 403 SCOPE_FORBIDDEN for field outside field_mask, got %d %+v", c, r)
	}
	if c, r := doReq("POST", "/v1/ownership/cutover", humanAllTok, map[string]any{
		"kind_id": kindID, "from_principal": "rcn_netbox",
		"equals_filters": map[string]any{"peer_secret_ref": "env://prod/token"},
	}, nil); c != 400 || r["code"] != "INVALID_REQUEST" {
		t.Fatalf("expected 400 INVALID_REQUEST on secret_ref equals_filters, got %d %+v", c, r)
	}
	code, cutResp := doReq("POST", "/v1/ownership/cutover", humanMaskedReadTok, map[string]any{
		"kind_id":        kindID,
		"from_principal": "rcn_netbox",
		"fields":         []string{"hostname"},
		"rationale":      "Site A brownfield handoff",
	}, map[string]string{"Idempotency-Key": "cut-hdr-1"})
	if code != 200 || cutResp["to_principal"] != "@marrow" || stub.lastCutoverReq.IdempotencyKey != "cut-hdr-1" {
		t.Fatalf("expected 200 cutover with default @marrow and header Idempotency-Key, got %d %+v req=%+v", code, cutResp, stub.lastCutoverReq)
	}

	code, provResp := doReq("GET", "/v1/provenance/prov_cut_1", humanAllTok, nil, nil)
	if code != 200 || provResp["operation"] != "ownership.cutover" {
		t.Fatalf("expected provenance operation=ownership.cutover, got %d %+v", code, provResp)
	}
}

func TestPG_OwnershipCutoverAndIngestHardening(t *testing.T) {
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	store, tsSchema, err := kernel.OpenTempSchemaStore(ctx, dsn)
	if err != nil {
		t.Fatalf("OpenTempSchemaStore: %v", err)
	}
	t.Cleanup(func() {
		store.Close()
		_ = kernel.DropTempSchema(context.Background(), tsSchema)
	})
	if err := store.Bootstrap(ctx); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}

	const (
		devKind = "net.dcim.Device"
		relKind = "net.topology.connects_to"
		siteA   = "00000000-0000-7000-8000-000000000a01"
		siteB   = "00000000-0000-7000-8000-000000000b02"
		devA    = "00000000-0000-7000-8000-000000000101"
		devB    = "00000000-0000-7000-8000-000000000102"
		devDup  = "00000000-0000-7000-8000-000000000103"
		relAB   = "00000000-0000-7000-8000-000000000901"
		relDup  = "00000000-0000-7000-8000-000000000902"
	)

	if err := store.ApplyKindDDL(ctx, kernel.KindDDLPlan{
		PackID:         "net.dcim",
		KindName:       "Device",
		KindID:         devKind,
		SchemaBundleID: "bndl_0000000000000000",
		StorageEpoch:   1,
		SpecTable:      kernel.BuildIdentifier("kind_", "net.dcim\x00Device", "net_dcim_device", "_e1_spec"),
		ObsTable:       kernel.BuildIdentifier("kind_", "net.dcim\x00Device", "net_dcim_device", "_e1_obs"),
		SpecColumns: []kernel.ColumnDef{
			{Name: "hostname", SQLType: "text"},
			{Name: "site_id", SQLType: "text"},
			{Name: "mtu", SQLType: "integer"},
			{Name: "peer_secret_ref", SQLType: "text"},
		},
		ObsColumns: []kernel.ColumnDef{
			{Name: "mtu", SQLType: "integer"},
			{Name: "oper_status", SQLType: "text"},
		},
		FieldConstraints: []kernel.FieldConstraintSpec{
			{KindID: devKind, Field: "peer_secret_ref", Plane: "intended", IsSecretRef: true},
		},
		Bindings: []kernel.ConstraintBindingSpec{
			{
				PackID: "net.dcim", TargetKind: devKind, ConstraintID: "uniq_device_hostname",
				Primitive: "unique_tuple", Plane: "intended", TargetFields: []string{"hostname"},
				ConfigJSON: []byte(`{"null_semantics":"nulls_distinct"}`), DefinitionDigest: "dig_dev_uniq_host",
			},
		},
	}); err != nil {
		t.Fatalf("ApplyKindDDL: %v", err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := auth.NewVerifier([]auth.KeyEntry{{KID: "k1", PublicKey: pub}})
	if err != nil {
		t.Fatal(err)
	}
	srvHandler, err := NewServer(Config{
		Store:        store,
		Verifier:     verifier,
		SecretFields: map[string][]string{devKind: {"peer_secret_ref"}},
		FieldRules: map[string]map[string]ownership.FieldRule{
			devKind: {
				"hostname":        {Plane: "intended"},
				"site_id":         {Plane: "intended"},
				"mtu":             {Plane: "paired"},
				"peer_secret_ref": {Plane: "intended"},
				"oper_status":     {Plane: "observed"},
			},
		},
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv := httptest.NewServer(srvHandler)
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
		if len(c.SchemaScopes) == 0 {
			c.SchemaScopes = []auth.SchemaScope{{Kind: "*"}}
		}
		raw, mErr := json.Marshal(c)
		if mErr != nil {
			t.Fatal(mErr)
		}
		tok, sErr := auth.SignToken(priv, []byte(`{"kid":"k1"}`), raw, nil)
		if sErr != nil {
			t.Fatal(sErr)
		}
		return tok
	}

	doJSON := func(method, path, tok string, body any, hdrs map[string]string) (int, []byte) {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			b, mErr := json.Marshal(body)
			if mErr != nil {
				t.Fatal(mErr)
			}
			rdr = bytes.NewReader(b)
		}
		req, rErr := http.NewRequestWithContext(ctx, method, srv.URL+path, rdr)
		if rErr != nil {
			t.Fatal(rErr)
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range hdrs {
			req.Header.Set(k, v)
		}
		resp, dErr := http.DefaultClient.Do(req)
		if dErr != nil {
			t.Fatal(dErr)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, out
	}

	recTok := mint(auth.Capability{
		TokenID:           "cap_rcn_netbox",
		PrincipalID:       "rcn_netbox",
		PrincipalType:     "reconciler",
		AllowedBranches:   []string{"*"},
		AllowedPlanes:     []string{"intended", "observed"},
		AllowedOperations: []string{"*"},
	})
	humanTok := mint(auth.Capability{
		TokenID:           "cap_usr_ops",
		PrincipalID:       "usr_ops",
		PrincipalType:     "human",
		AllowedBranches:   []string{"*"},
		AllowedPlanes:     []string{"intended", "observed"},
		AllowedOperations: []string{"*"},
	})
	siteAHumanTok := mint(auth.Capability{
		TokenID:           "cap_usr_site_a",
		PrincipalID:       "usr_site_a",
		PrincipalType:     "human",
		AllowedBranches:   []string{"*"},
		AllowedPlanes:     []string{"intended", "observed"},
		AllowedOperations: []string{"*"},
		SchemaScopes:      []auth.SchemaScope{{Kind: devKind, EntityFilter: "site_id=" + siteA}},
	})
	agentTok := mint(auth.Capability{
		TokenID:           "cap_agt_1",
		PrincipalID:       "agt_planner",
		PrincipalType:     "agent",
		AllowedBranches:   []string{"b/agent-check"},
		AllowedPlanes:     []string{"intended"},
		AllowedOperations: []string{"read", "branch.open", "branch.patch"},
	})

	// (a) Brownfield ingest by rcn_netbox with update_managed_fields=true commits entities + DirectRelations atomically in 1 snapshot and synthesizes Tier 0 unique_tuple slots.
	code, raw := doJSON("POST", "/v1/ingest", recTok, map[string]any{
		"branch_id":             0,
		"batch_mode":            "strict_atomic",
		"update_managed_fields": true,
		"entities": []map[string]any{
			{"op": "create", "kind_id": devKind, "entity_id": devA, "plane": "intended", "fields": map[string]any{"hostname": "iad01-leaf01", "site_id": siteA, "mtu": 1500}},
			{"op": "create", "kind_id": devKind, "entity_id": devA, "plane": "observed", "fields": map[string]any{"oper_status": "down", "mtu": 1500}},
			{"op": "create", "kind_id": devKind, "entity_id": devB, "plane": "intended", "fields": map[string]any{"hostname": "ord01-leaf01", "site_id": siteB, "mtu": 1500}},
		},
		"relations": []map[string]any{
			{"op": "create", "relation_id": relAB, "relation_kind": relKind, "plane": "intended", "src_id": devA, "dst_id": devB, "attrs": map[string]any{"cable": "dac-1"}},
		},
	}, map[string]string{"Idempotency-Key": "ing-seed-1"})
	if code != 200 {
		t.Fatalf("seed ingest got %d %s", code, raw)
	}
	seedRes := decodeJSON(t, raw)
	if seedRes["snapshot_seq"] != float64(1) || seedRes["snapshot_id"] != "0@1" {
		t.Fatalf("expected atomic single-snapshot ingest at 0@1, got %s", raw)
	}
	code, brRaw := doJSON("GET", "/v1/branches/0", humanTok, nil, nil)
	if code != 200 || decodeJSON(t, brRaw)["LastSnapshotSeq"] != float64(1) {
		t.Fatalf("expected main LastSnapshotSeq=1 (no second StageRelations snapshot), got %d %s", code, brRaw)
	}
	code, nbRaw := doJSON("GET", fmt.Sprintf("/v1/branches/0/neighborhood?seed_ids=%s&max_hops=1", devA), humanTok, nil, nil)
	if code != 200 || len(decodeJSON(t, nbRaw)["relations"].([]any)) != 1 {
		t.Fatalf("expected atomic relation committed at 0@1, got %d %s", code, nbRaw)
	}

	// Duplicate hostname on /v1/ingest fails 422 CONSTRAINT_VIOLATION and rolls back accompanying relation atomically.
	code, dupRaw := doJSON("POST", "/v1/ingest", recTok, map[string]any{
		"branch_id":  0,
		"batch_mode": "strict_atomic",
		"entities": []map[string]any{
			{"op": "create", "kind_id": devKind, "entity_id": devDup, "plane": "intended", "fields": map[string]any{"hostname": "iad01-leaf01", "site_id": siteA, "mtu": 1500}},
		},
		"relations": []map[string]any{
			{"op": "create", "relation_id": relDup, "relation_kind": relKind, "plane": "intended", "src_id": devA, "dst_id": devB},
		},
	}, nil)
	if code != 422 || decodeJSON(t, dupRaw)["code"] != "CONSTRAINT_VIOLATION" {
		t.Fatalf("expected 422 CONSTRAINT_VIOLATION on duplicate hostname ingest, got %d %s", code, dupRaw)
	}
	code, nbAfterDup := doJSON("GET", fmt.Sprintf("/v1/branches/0/neighborhood?seed_ids=%s&max_hops=1", devA), humanTok, nil, nil)
	if code != 200 || len(decodeJSON(t, nbAfterDup)["relations"].([]any)) != 1 {
		t.Fatalf("failed ingest leaked relation: %d %s", code, nbAfterDup)
	}

	// (b) Both GET list and GET single entity return managed_fields keyed by bare field names.
	code, listRaw := doJSON("GET", "/v1/branches/0/entities?kind="+devKind, humanTok, nil, nil)
	if code != 200 {
		t.Fatalf("GET list entities got %d %s", code, listRaw)
	}
	items := decodeJSON(t, listRaw)["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("expected 2 devices, got %s", listRaw)
	}
	for _, rawIt := range items {
		it := rawIt.(map[string]any)
		mf, ok := it["managed_fields"].(map[string]any)
		if !ok || mf["hostname"] != "rcn_netbox" || mf["site_id"] != "rcn_netbox" || mf["mtu"] != "rcn_netbox" || mf["oper_status"] != nil {
			t.Fatalf("expected bare Intended managed_fields on list item %v, got %+v", it["entity_id"], it["managed_fields"])
		}
	}
	code, getARaw := doJSON("GET", fmt.Sprintf("/v1/branches/0/entities/%s/%s", devKind, devA), humanTok, nil, nil)
	if code != 200 {
		t.Fatalf("GET single entity devA got %d %s", code, getARaw)
	}
	mfSingle, _ := decodeJSON(t, getARaw)["managed_fields"].(map[string]any)
	if mfSingle["hostname"] != "rcn_netbox" || mfSingle["site_id"] != "rcn_netbox" || mfSingle["mtu"] != "rcn_netbox" {
		t.Fatalf("expected bare managed_fields on single GET, got %s", getARaw)
	}

	// (c) Human branch edit on rcn_netbox-locked field fails 403 FIELD_OWNER_VIOLATION; agent & reconciler cutover fail 403.
	code, b1Raw := doJSON("POST", "/v1/branches", humanTok, map[string]any{"name": "b/pre-cutover"}, nil)
	if code != 201 {
		t.Fatalf("create branch got %d %s", code, b1Raw)
	}
	b1ID := int64(decodeJSON(t, b1Raw)["BranchID"].(float64))
	code, preEditRaw := doJSON("POST", fmt.Sprintf("/v1/branches/%d/mutations", b1ID), humanTok, map[string]any{
		"entities": []map[string]any{
			{"op": "update", "kind_id": devKind, "entity_id": devA, "plane": "intended", "fields": map[string]any{"hostname": "iad01-leaf01-human"}},
		},
	}, nil)
	if code != 403 || decodeJSON(t, preEditRaw)["code"] != "FIELD_OWNER_VIOLATION" {
		t.Fatalf("expected 403 FIELD_OWNER_VIOLATION before cutover, got %d %s", code, preEditRaw)
	}
	for _, forbiddenTok := range []string{agentTok, recTok} {
		c, r := doJSON("POST", "/v1/ownership/cutover", forbiddenTok, map[string]any{
			"kind_id":        devKind,
			"from_principal": "rcn_netbox",
			"to_principal":   "@marrow",
		}, nil)
		if c != 403 || decodeJSON(t, r)["code"] != "DIRECT_MAIN_WRITE_FORBIDDEN" {
			t.Fatalf("expected 403 DIRECT_MAIN_WRITE_FORBIDDEN on agent/reconciler cutover, got %d %s", c, r)
		}
	}

	// (d) Human operator cuts over siteA's hostname from rcn_netbox to @marrow.
	cutBody := map[string]any{
		"kind_id":        devKind,
		"equals_filters": map[string]any{"site_id": siteA},
		"fields":         []string{"hostname"},
		"from_principal": "rcn_netbox",
		"to_principal":   "@marrow",
		"rationale":      "Cut over IAD01 device hostnames to Marrow",
	}
	code, cutRaw := doJSON("POST", "/v1/ownership/cutover", siteAHumanTok, cutBody, map[string]string{"Idempotency-Key": "cut-site-a-1"})
	if code != 200 {
		t.Fatalf("POST /v1/ownership/cutover got %d %s", code, cutRaw)
	}
	cutRes := decodeJSON(t, cutRaw)
	if cutRes["mode"] != "transfer" || cutRes["to_principal"] != "@marrow" || cutRes["affected_entities"] != float64(1) || cutRes["affected_fields"] != float64(1) || cutRes["replayed"] != false {
		t.Fatalf("unexpected cutover receipt: %s", cutRaw)
	}
	// Replay with same Idempotency-Key returns replayed=true without bumping snapshot_seq.
	code, replayRaw := doJSON("POST", "/v1/ownership/cutover", siteAHumanTok, cutBody, map[string]string{"Idempotency-Key": "cut-site-a-1"})
	if code != 200 || decodeJSON(t, replayRaw)["replayed"] != true || decodeJSON(t, replayRaw)["snapshot_seq"] != cutRes["snapshot_seq"] {
		t.Fatalf("expected idempotent cutover replay, got %d %s", code, replayRaw)
	}

	// Verify bare managed_fields after cutover: devA.hostname="@marrow", devA.mtu="rcn_netbox", devB.hostname="rcn_netbox".
	code, getAAfter := doJSON("GET", fmt.Sprintf("/v1/branches/0/entities/%s/%s", devKind, devA), humanTok, nil, nil)
	if code != 200 {
		t.Fatalf("GET devA after cutover: %d %s", code, getAAfter)
	}
	mfAAfter := decodeJSON(t, getAAfter)["managed_fields"].(map[string]any)
	if mfAAfter["hostname"] != "@marrow" || mfAAfter["mtu"] != "rcn_netbox" {
		t.Fatalf("expected devA hostname=@marrow and mtu=rcn_netbox, got %+v", mfAAfter)
	}
	code, getBAfter := doJSON("GET", fmt.Sprintf("/v1/branches/0/entities/%s/%s", devKind, devB), humanTok, nil, nil)
	if code != 200 || decodeJSON(t, getBAfter)["managed_fields"].(map[string]any)["hostname"] != "rcn_netbox" {
		t.Fatalf("expected siteB devB hostname still owned by rcn_netbox, got %d %s", code, getBAfter)
	}

	// Verify ownership.cutover event emitted on GET /v1/outbox.
	code, outboxRaw := doJSON("GET", "/v1/outbox", humanTok, nil, nil)
	if code != 200 {
		t.Fatalf("GET /v1/outbox got %d %s", code, outboxRaw)
	}
	foundCutoverEvent := false
	for _, rawEv := range decodeJSON(t, outboxRaw)["events"].([]any) {
		ev := rawEv.(map[string]any)
		if ev["event_type"] == "ownership.cutover" && ev["outbox_seq"] != nil {
			foundCutoverEvent = true
			break
		}
	}
	if !foundCutoverEvent {
		t.Fatalf("expected ownership.cutover event on GET /v1/outbox, got %s", outboxRaw)
	}

	// Subsequent rcn_netbox per_plane_partial /v1/ingest returns 207 Multi-Status: Intended hostname rejected (owner=@marrow), Observed oper_status="up" committed!
	code, partialRaw := doJSON("POST", "/v1/ingest", recTok, map[string]any{
		"branch_id":             0,
		"batch_mode":            "per_plane_partial",
		"update_managed_fields": true,
		"entities": []map[string]any{
			{"op": "update", "kind_id": devKind, "entity_id": devA, "plane": "intended", "fields": map[string]any{"hostname": "netbox-stale-overwrite"}},
			{"op": "update", "kind_id": devKind, "entity_id": devA, "plane": "observed", "fields": map[string]any{"oper_status": "up"}},
		},
	}, nil)
	if code != 207 {
		t.Fatalf("expected 207 Multi-Status on reconciler partial ingest after cutover, got %d %s", code, partialRaw)
	}
	partialRes := decodeJSON(t, partialRaw)
	rejs, _ := partialRes["rejected"].([]any)
	if len(rejs) != 1 || rejs[0].(map[string]any)["field"] != "hostname" || rejs[0].(map[string]any)["owner"] != "@marrow" {
		t.Fatalf("expected rejected hostname with owner=@marrow, got %s", partialRaw)
	}
	code, devACheckRaw := doJSON("GET", fmt.Sprintf("/v1/branches/0/entities/%s/%s", devKind, devA), humanTok, nil, nil)
	if code != 200 {
		t.Fatalf("GET devA after 207 ingest: %d %s", code, devACheckRaw)
	}
	devACheck := decodeJSON(t, devACheckRaw)
	if devACheck["intended"].(map[string]any)["hostname"] != "iad01-leaf01" || devACheck["observed"].(map[string]any)["oper_status"] != "up" {
		t.Fatalf("expected intended hostname preserved and observed oper_status=up committed, got %s", devACheckRaw)
	}

	// Human operator mutates siteA's hostname on a branch (EntityFilter denies siteB!) and merges onto main.
	code, b2Raw := doJSON("POST", "/v1/branches", siteAHumanTok, map[string]any{"name": "b/post-cutover"}, nil)
	if code != 201 {
		t.Fatalf("create post-cutover branch: %d %s", code, b2Raw)
	}
	b2ID := int64(decodeJSON(t, b2Raw)["BranchID"].(float64))
	// siteAHumanTok has EntityFilter site_id=siteA, so touching devB (siteB) fails 403 FIELD_OWNER_VIOLATION (owner=entity_filter).
	if c, r := doJSON("POST", fmt.Sprintf("/v1/branches/%d/mutations", b2ID), siteAHumanTok, map[string]any{
		"entities": []map[string]any{
			{"op": "update", "kind_id": devKind, "entity_id": devB, "plane": "intended", "fields": map[string]any{"hostname": "ord01-unauthorized"}},
		},
	}, nil); c != 403 || decodeJSON(t, r)["code"] != "FIELD_OWNER_VIOLATION" {
		t.Fatalf("expected 403 entity_filter rejection on siteB, got %d %s", c, r)
	}
	// Editing devA (siteA) hostname succeeds and merges cleanly onto main!
	if c, r := doJSON("POST", fmt.Sprintf("/v1/branches/%d/mutations", b2ID), siteAHumanTok, map[string]any{
		"entities": []map[string]any{
			{"op": "update", "kind_id": devKind, "entity_id": devA, "plane": "intended", "fields": map[string]any{"hostname": "iad01-leaf01-marrow"}},
		},
	}, nil); c != 200 {
		t.Fatalf("expected 200 human branch edit on @marrow hostname, got %d %s", c, r)
	}
	if c, r := doJSON("POST", fmt.Sprintf("/v1/branches/%d/merge", b2ID), siteAHumanTok, map[string]any{"target_branch_id": 0}, nil); c != 200 {
		t.Fatalf("expected 200 merge onto main for @marrow hostname, got %d %s", c, r)
	}
	code, finalARaw := doJSON("GET", fmt.Sprintf("/v1/branches/0/entities/%s/%s", devKind, devA), humanTok, nil, nil)
	if code != 200 || decodeJSON(t, finalARaw)["intended"].(map[string]any)["hostname"] != "iad01-leaf01-marrow" {
		t.Fatalf("expected merged hostname=iad01-leaf01-marrow on main, got %d %s", code, finalARaw)
	}
}
