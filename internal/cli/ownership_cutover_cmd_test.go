package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/marrow-nsot/marrow/internal/kernel"
)

func TestOwnershipCutoverCLI_OfflineRequiredFlagsAndConflicts(t *testing.T) {
	t.Setenv("MARROW_DSN", "")

	cases := []struct {
		name       string
		args       []string
		wantSubstr string
	}{
		{
			name:       "missing_dsn",
			args:       []string{"--kind", "net.dcim.Device", "--from", "rcn_netbox"},
			wantSubstr: "--dsn (or MARROW_DSN) is required",
		},
		{
			name:       "missing_kind",
			args:       []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--from", "rcn_netbox"},
			wantSubstr: "--kind is required",
		},
		{
			name:       "missing_from",
			args:       []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--kind", "net.dcim.Device"},
			wantSubstr: "--from is required",
		},
		{
			name:       "conflict_release_and_to",
			args:       []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--kind", "net.dcim.Device", "--from", "rcn_netbox", "--release", "--to", "@marrow"},
			wantSubstr: "--release cannot be combined with --to",
		},
		{
			name:       "conflict_release_and_custom_to",
			args:       []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--kind", "net.dcim.Device", "--from", "rcn_netbox", "--release", "--to=usr_neteng"},
			wantSubstr: "--release cannot be combined with --to",
		},
		{
			name:       "empty_explicit_to",
			args:       []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--kind", "net.dcim.Device", "--from", "rcn_netbox", "--to", ""},
			wantSubstr: "--to must not be empty",
		},
		{
			name:       "malformed_eq_missing_equals",
			args:       []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--kind", "net.dcim.Device", "--from", "rcn_netbox", "--eq", "site_id"},
			wantSubstr: "expected field=value",
		},
		{
			name:       "duplicate_eq_field",
			args:       []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--kind", "net.dcim.Device", "--from", "rcn_netbox", "--eq", "vlan=10", "--eq", "vlan=20"},
			wantSubstr: "duplicate --eq filter",
		},
		{
			name:       "empty_fields",
			args:       []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--kind", "net.dcim.Device", "--from", "rcn_netbox", "--fields", "hostname,,mtu"},
			wantSubstr: "--fields contains an empty field name",
		},
		{
			name:       "invalid_entity_id_uuid",
			args:       []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--kind", "net.dcim.Device", "--from", "rcn_netbox", "--entity-id", "not-a-uuid"},
			wantSubstr: "invalid --entity-id UUID",
		},
		{
			name:       "unknown_flag",
			args:       []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--kind", "net.dcim.Device", "--from", "rcn_netbox", "--bogus"},
			wantSubstr: "unknown flag",
		},
		{
			name:       "unexpected_positional_arg",
			args:       []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--kind", "net.dcim.Device", "--from", "rcn_netbox", "extra"},
			wantSubstr: "unexpected positional argument",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errBuf bytes.Buffer
			code := RunOwnershipCutover(tc.args, &out, &errBuf)
			if code != 2 {
				t.Fatalf("expected exit 2, got %d (stdout=%q stderr=%q)", code, out.String(), errBuf.String())
			}
			if !strings.Contains(errBuf.String(), tc.wantSubstr) {
				t.Fatalf("stderr %q does not contain %q", errBuf.String(), tc.wantSubstr)
			}
		})
	}
}

func TestOwnershipCutoverCLI_OfflineEqFieldsAndEnvParsing(t *testing.T) {
	const (
		nsUUID   = "0195a3e0-0000-7000-8000-0000000000aa"
		siteUUID = "0195a3e0-1234-7000-8000-0000000000bb"
		ent1UUID = "0195a3e0-0000-7000-8000-000000000001"
		ent2UUID = "0195a3e0-0000-7000-8000-000000000002"
		ent3UUID = "0195a3e0-0000-7000-8000-000000000003"
	)

	getenv := func(k string) string {
		if k == "MARROW_DSN" {
			return "postgres://marrow:pw@127.0.0.1:5432/marrow?sslmode=disable"
		}
		return ""
	}

	dsn, req, asJSON, err := buildOwnershipCutoverRequest([]string{
		"--kind", "net.dcim.Device",
		"--from", "rcn_netbox",
		"--namespace", nsUUID,
		"--entity-id", ent1UUID + "," + ent2UUID,
		"--entity-id", ent3UUID,
		"--eq", "site_id=" + siteUUID,
		"--eq", "active=true",
		"--eq", "retired=false",
		"--eq", "asn=65001",
		"--eq", "temp_offset=-12",
		"--eq", "rack_code=0195",
		"--eq", "role=leaf-switch",
		"--fields", "hostname, mtu ,site_id",
		"--rationale", "cutover leaf rack to Marrow",
		"--idempotency-key", "idem-cutover-01",
		"--json",
	}, getenv)
	if err != nil {
		t.Fatalf("buildOwnershipCutoverRequest failed: %v", err)
	}
	if !asJSON {
		t.Fatal("expected asJSON=true")
	}
	if dsn != "postgres://marrow:pw@127.0.0.1:5432/marrow?sslmode=disable" {
		t.Fatalf("unexpected dsn from MARROW_DSN fallback: %q", dsn)
	}
	if req.Mode != "transfer" || req.ToPrincipalID != kernel.MarrowLocalOwnerSentinel {
		t.Fatalf("expected transfer to %q, got mode=%q to=%q", kernel.MarrowLocalOwnerSentinel, req.Mode, req.ToPrincipalID)
	}
	if req.PrincipalID != "cli:operator" || req.Plane != "intended" {
		t.Fatalf("unexpected defaults: principal=%q plane=%q", req.PrincipalID, req.Plane)
	}
	if req.NamespaceID != nsUUID || req.RationaleRef != "cutover leaf rack to Marrow" || req.IdempotencyKey != "idem-cutover-01" {
		t.Fatalf("unexpected metadata fields: %+v", req)
	}

	wantIDs := []string{ent1UUID, ent2UUID, ent3UUID}
	if !reflect.DeepEqual(req.EntityIDs, wantIDs) {
		t.Fatalf("EntityIDs = %v, want %v", req.EntityIDs, wantIDs)
	}
	wantFields := []string{"hostname", "mtu", "site_id"}
	if !reflect.DeepEqual(req.Fields, wantFields) {
		t.Fatalf("Fields = %v, want %v", req.Fields, wantFields)
	}

	wantEq := map[string]any{
		"site_id":     siteUUID,
		"active":      true,
		"retired":     false,
		"asn":         int64(65001),
		"temp_offset": int64(-12),
		"rack_code":   "0195",
		"role":        "leaf-switch",
	}
	for k, wantVal := range wantEq {
		gotVal, ok := req.EqualsFilters[k]
		if !ok || !reflect.DeepEqual(gotVal, wantVal) {
			t.Fatalf("EqualsFilters[%q] = %#v (%T), want %#v (%T)", k, gotVal, gotVal, wantVal, wantVal)
		}
	}

	// Verify --release mode with explicit --principal.
	_, relReq, _, err := buildOwnershipCutoverRequest([]string{
		"--dsn", "postgres://127.0.0.1:5432/marrow",
		"--kind", "net.dcim.Device",
		"--from", "rcn_netbox",
		"--release",
		"--principal", "usr_ops",
	}, nil)
	if err != nil {
		t.Fatalf("release request failed: %v", err)
	}
	if relReq.Mode != "release" || relReq.ToPrincipalID != "" || relReq.PrincipalID != "usr_ops" {
		t.Fatalf("unexpected release request: %+v", relReq)
	}
}

func TestOwnershipCutoverCLI_OfflineJSONErrorFormattingAndRedaction(t *testing.T) {
	t.Setenv("MARROW_DSN", "")

	// 1. Validation error (exit 2) with trailing --json still emits deterministic JSON error envelope.
	var out, errBuf bytes.Buffer
	code := RunOwnershipCutover([]string{
		"--dsn", "postgres://127.0.0.1:5432/marrow",
		"--kind", "net.dcim.Device",
		"--from", "rcn_netbox",
		"--release",
		"--to", "@marrow",
		"--json",
	}, &out, &errBuf)
	if code != 2 {
		t.Fatalf("expected exit 2, got %d", code)
	}
	if errBuf.Len() != 0 {
		t.Fatalf("expected empty stderr in --json mode, got %q", errBuf.String())
	}
	var rep ownershipCutoverReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("decode JSON error report: %v\nraw=%s", err, out.String())
	}
	if rep.Tool != "marrow ownership cutover" || rep.Status != "fail" || rep.ErrorCode != "INVALID_ARGUMENTS" {
		t.Fatalf("unexpected JSON validation error report: %+v", rep)
	}
	if !strings.Contains(rep.Message, "--release cannot be combined with --to") || len(rep.Diagnostics) != 1 {
		t.Fatalf("unexpected diagnostics in JSON error report: %+v", rep)
	}

	// 2. Runtime store failure (exit 1) masks DSN password in JSON output.
	out.Reset()
	errBuf.Reset()
	code = RunOwnershipCutover([]string{
		"--dsn", "postgres://marrow:superSecretCutoverPW!@127.0.0.1:1/marrow?sslmode=disable&connect_timeout=1",
		"--kind", "net.dcim.Device",
		"--from", "rcn_netbox",
		"--json",
	}, &out, &errBuf)
	if code != 1 {
		t.Fatalf("expected exit 1 on runtime connection failure, got %d (out=%s err=%s)", code, out.String(), errBuf.String())
	}
	if strings.Contains(out.String(), "superSecretCutoverPW") || strings.Contains(errBuf.String(), "superSecretCutoverPW") {
		t.Fatalf("DSN password leaked: stdout=%s stderr=%s", out.String(), errBuf.String())
	}
	var connRep ownershipCutoverReport
	if err := json.Unmarshal(out.Bytes(), &connRep); err != nil {
		t.Fatalf("decode runtime JSON error report: %v\nraw=%s", err, out.String())
	}
	if connRep.Status != "fail" || len(connRep.Diagnostics) != 1 {
		t.Fatalf("unexpected runtime error report: %+v", connRep)
	}
}

func TestPG_OwnershipCutoverCLI_TransferToMarrowAndRelease(t *testing.T) {
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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
	scopedDSN := scopedTestDSN(t, ts.DSN, ts.Name)

	const (
		packID   = "net.dcim"
		kindName = "Device"
		kindID   = "net.dcim.Device"
		siteID   = "0195a3e0-0000-7000-8000-000000000099"
		entA     = "0195a3e0-0000-7000-8000-000000000001"
		entB     = "0195a3e0-0000-7000-8000-000000000002"
	)
	specTbl := kernel.BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_device", "_e1_spec")
	obsTbl := kernel.BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_device", "_e1_obs")
	if err := store.ApplyKindDDL(ctx, kernel.KindDDLPlan{
		PackID:         packID,
		KindName:       kindName,
		KindID:         kindID,
		SchemaBundleID: "bndl_0000000000000000",
		StorageEpoch:   1,
		SpecTable:      specTbl,
		ObsTable:       obsTbl,
		SpecColumns: []kernel.ColumnDef{
			{Name: "hostname", SQLType: "text"},
			{Name: "site_id", SQLType: "text"},
			{Name: "mtu", SQLType: "integer"},
		},
		FieldConstraints: []kernel.FieldConstraintSpec{
			{KindID: kindID, Field: "hostname", Plane: "intended", Required: true},
			{KindID: kindID, Field: "site_id", Plane: "intended"},
			{KindID: kindID, Field: "mtu", Plane: "intended"},
		},
	}); err != nil {
		t.Fatalf("ApplyKindDDL: %v", err)
	}

	seedRes, err := store.MergeBranch(ctx, kernel.MergeRequest{
		SourceBranchID:      0,
		TargetBranchID:      0,
		PrincipalID:         "rcn_netbox",
		PrincipalType:       "reconciler",
		CausalRequestID:     "req_seed_cutover_cli",
		UpdateManagedFields: true,
		DirectEntities: []kernel.EntityMutation{
			{
				Op: "create", KindID: kindID, EntityID: entA, Plane: "intended",
				Fields: map[string]any{"hostname": "leaf-01", "site_id": siteID, "mtu": 9000},
			},
			{
				Op: "create", KindID: kindID, EntityID: entB, Plane: "intended",
				Fields: map[string]any{"hostname": "leaf-02", "site_id": siteID, "mtu": 1500},
			},
		},
	})
	if err != nil || seedRes.HTTPStatus != 200 {
		t.Fatalf("seed MergeBranch failed: res=%+v err=%v", seedRes, err)
	}

	// 1. Transfer entA from rcn_netbox to @marrow with --json.
	var out1, err1 bytes.Buffer
	code1 := RunOwnershipCutover([]string{
		"--dsn", scopedDSN,
		"--kind", kindID,
		"--from", "rcn_netbox",
		"--to", "@marrow",
		"--entity-id", entA,
		"--eq", "site_id=" + siteID,
		"--rationale", "brownfield DCIM cutover",
		"--idempotency-key", "cli-cutover-ent-a",
		"--json",
	}, &out1, &err1)
	if code1 != 0 {
		t.Fatalf("transfer cutover failed: code=%d stdout=%s stderr=%s", code1, out1.String(), err1.String())
	}
	var rep1 ownershipCutoverReport
	if err := json.Unmarshal(out1.Bytes(), &rep1); err != nil {
		t.Fatalf("decode transfer JSON: %v\nraw=%s", err, out1.String())
	}
	if rep1.Status != "pass" || rep1.HTTPStatus != 200 || rep1.Mode != "transfer" || rep1.ToPrincipalID != "@marrow" {
		t.Fatalf("unexpected transfer report: %+v", rep1)
	}
	if rep1.AffectedEntities != 1 || rep1.AffectedFields != 3 || rep1.SnapshotSeq <= seedRes.SnapshotSeq {
		t.Fatalf("unexpected transfer counts/snapshot: %+v (seedSeq=%d)", rep1, seedRes.SnapshotSeq)
	}

	ownersAfterTransfer, err := store.LoadManagedOwners(ctx, kindID, []string{entA, entB})
	if err != nil {
		t.Fatalf("LoadManagedOwners after transfer: %v", err)
	}
	for _, f := range []string{"hostname", "site_id", "mtu"} {
		if got := ownersAfterTransfer[entA+":intended:"+f]; got != "@marrow" {
			t.Fatalf("entA field %s owner = %q, want @marrow", f, got)
		}
		if got := ownersAfterTransfer[entB+":intended:"+f]; got != "rcn_netbox" {
			t.Fatalf("entB field %s owner = %q, want rcn_netbox", f, got)
		}
	}

	// 2. Release entB hostname & mtu locks via MARROW_DSN fallback and --release --json.
	t.Setenv("MARROW_DSN", scopedDSN)
	var out2, err2 bytes.Buffer
	code2 := RunOwnershipCutover([]string{
		"--kind", kindID,
		"--from", "rcn_netbox",
		"--release",
		"--entity-id", entB,
		"--fields", "hostname,mtu",
		"--json",
	}, &out2, &err2)
	if code2 != 0 {
		t.Fatalf("release cutover failed: code=%d stdout=%s stderr=%s", code2, out2.String(), err2.String())
	}
	var rep2 ownershipCutoverReport
	if err := json.Unmarshal(out2.Bytes(), &rep2); err != nil {
		t.Fatalf("decode release JSON: %v\nraw=%s", err, out2.String())
	}
	if rep2.Status != "pass" || rep2.HTTPStatus != 200 || rep2.Mode != "release" {
		t.Fatalf("unexpected release report: %+v", rep2)
	}
	if rep2.AffectedEntities != 1 || rep2.AffectedFields != 2 {
		t.Fatalf("unexpected release counts: %+v", rep2)
	}

	ownersAfterRelease, err := store.LoadManagedOwners(ctx, kindID, []string{entB})
	if err != nil {
		t.Fatalf("LoadManagedOwners after release: %v", err)
	}
	if got := ownersAfterRelease[entB+":intended:hostname"]; got != "" {
		t.Fatalf("expected hostname lock released, got %q", got)
	}
	if got := ownersAfterRelease[entB+":intended:mtu"]; got != "" {
		t.Fatalf("expected mtu lock released, got %q", got)
	}
	if got := ownersAfterRelease[entB+":intended:site_id"]; got != "rcn_netbox" {
		t.Fatalf("expected site_id lock retained by rcn_netbox, got %q", got)
	}
}
