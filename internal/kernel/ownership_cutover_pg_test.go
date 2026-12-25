package kernel

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestOwnershipCutover_ValidateAndDigestOffline(t *testing.T) {
	var zeroStore PGStore
	ctx := context.Background()

	for _, pType := range []string{"agent", "reconciler"} {
		res, err := zeroStore.CutoverManagedFields(ctx, OwnershipCutoverRequest{
			KindID:          "net.Device",
			FromPrincipalID: "rcn_netbox",
			PrincipalID:     "p_1",
			PrincipalType:   pType,
		})
		if err != nil || res.HTTPStatus != 403 || res.ErrorCode != "DIRECT_MAIN_WRITE_FORBIDDEN" {
			t.Fatalf("principal_type=%q: got res=%+v err=%v, want 403 DIRECT_MAIN_WRITE_FORBIDDEN", pType, res, err)
		}
	}

	badCases := []struct {
		name string
		req  OwnershipCutoverRequest
	}{
		{
			name: "missing kind",
			req:  OwnershipCutoverRequest{FromPrincipalID: "rcn_netbox"},
		},
		{
			name: "missing from_principal",
			req:  OwnershipCutoverRequest{KindID: "net.Device"},
		},
		{
			name: "same from and to principal",
			req:  OwnershipCutoverRequest{KindID: "net.Device", FromPrincipalID: "rcn_netbox", ToPrincipalID: "rcn_netbox"},
		},
		{
			name: "invalid plane",
			req:  OwnershipCutoverRequest{KindID: "net.Device", FromPrincipalID: "rcn_netbox", Plane: "schema"},
		},
		{
			name: "invalid mode",
			req:  OwnershipCutoverRequest{KindID: "net.Device", FromPrincipalID: "rcn_netbox", Mode: "steal"},
		},
		{
			name: "invalid namespace uuid",
			req:  OwnershipCutoverRequest{NamespaceID: "not-a-uuid", KindID: "net.Device", FromPrincipalID: "rcn_netbox"},
		},
		{
			name: "invalid entity uuid",
			req:  OwnershipCutoverRequest{KindID: "net.Device", FromPrincipalID: "rcn_netbox", EntityIDs: []string{"bad-uuid"}},
		},
		{
			name: "oversized idempotency key",
			req:  OwnershipCutoverRequest{KindID: "net.Device", FromPrincipalID: "rcn_netbox", IdempotencyKey: strings.Repeat("k", 257)},
		},
		{
			name: "oversized rationale ref",
			req:  OwnershipCutoverRequest{KindID: "net.Device", FromPrincipalID: "rcn_netbox", RationaleRef: strings.Repeat("r", maxRationaleRefBytes+1)},
		},
	}
	for _, tc := range badCases {
		res, err := zeroStore.CutoverManagedFields(ctx, tc.req)
		if err != nil || res.HTTPStatus != 400 || res.ErrorCode != "INVALID_REQUEST" {
			t.Fatalf("%s: got res=%+v err=%v, want 400 INVALID_REQUEST", tc.name, res, err)
		}
	}

	id1 := "018f0000-0000-7000-8000-000000000001"
	id2 := "018f0000-0000-7000-8000-000000000002"
	n1, _, ok1 := normalizeCutoverRequest(OwnershipCutoverRequest{
		KindID:          " net.Device ",
		EntityIDs:       []string{id2, id1, id2},
		EqualsFilters:   map[string]any{"site_id": id1, "role": "leaf"},
		Fields:          []string{"role", "hostname", "role"},
		FromPrincipalID: "rcn_netbox",
	})
	n2, _, ok2 := normalizeCutoverRequest(OwnershipCutoverRequest{
		NamespaceID:     defaultNamespaceID,
		KindID:          "net.Device",
		EntityIDs:       []string{strings.ToUpper(id1), id2},
		EqualsFilters:   map[string]any{"role": "leaf", "site_id": id1},
		Fields:          []string{"hostname", "role"},
		Plane:           "intended",
		Mode:            "transfer",
		FromPrincipalID: "rcn_netbox",
		ToPrincipalID:   MarrowLocalOwnerSentinel,
	})
	if !ok1 || !ok2 {
		t.Fatalf("expected valid normalized requests: ok1=%v ok2=%v", ok1, ok2)
	}
	if n1.principalID != "system" || n1.principalType != "system" || n1.toPrincipal != MarrowLocalOwnerSentinel {
		t.Fatalf("unexpected defaults: %+v", n1)
	}
	if !bytes.Equal(computeCutoverDigest(n1), computeCutoverDigest(n2)) {
		t.Fatal("expected canonical request digests to match across permutation and defaults")
	}
}

func registerCutoverTestKinds(t *testing.T, ctx context.Context, store *PGStore) (string, string) {
	t.Helper()
	packID := "brownfield.dcim"
	siteKind := packID + ".Site"
	devKind := packID + ".Device"

	if err := store.ApplyKindDDL(ctx, KindDDLPlan{
		PackID:         packID,
		KindName:       "Site",
		KindID:         siteKind,
		SchemaBundleID: defaultBundleID,
		StorageEpoch:   1,
		SpecTable:      BuildIdentifier("kind_", packID+"\x00Site", packID+"_Site", "_e1_spec"),
		ObsTable:       BuildIdentifier("kind_", packID+"\x00Site", packID+"_Site", "_e1_obs"),
		SpecColumns:    []ColumnDef{{Name: "name", SQLType: "text"}},
		ObsColumns:     []ColumnDef{{Name: "status", SQLType: "text"}},
	}); err != nil {
		t.Fatalf("ApplyKindDDL(Site): %v", err)
	}

	if err := store.ApplyKindDDL(ctx, KindDDLPlan{
		PackID:         packID,
		KindName:       "Device",
		KindID:         devKind,
		SchemaBundleID: defaultBundleID,
		StorageEpoch:   1,
		SpecTable:      BuildIdentifier("kind_", packID+"\x00Device", packID+"_Device", "_e1_spec"),
		ObsTable:       BuildIdentifier("kind_", packID+"\x00Device", packID+"_Device", "_e1_obs"),
		SpecColumns: []ColumnDef{
			{Name: "site_id", SQLType: "uuid"},
			{Name: "hostname", SQLType: "text"},
			{Name: "role", SQLType: "text"},
		},
		ObsColumns: []ColumnDef{
			{Name: "oper_status", SQLType: "text"},
		},
	}); err != nil {
		t.Fatalf("ApplyKindDDL(Device): %v", err)
	}

	return siteKind, devKind
}

func TestPG_OwnershipCutover_SiteFieldTransferIdempotencyAndRelease(t *testing.T) {
	if os.Getenv("MARROW_TEST_PG_DSN") == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	siteKind, devKind := registerCutoverTestKinds(t, ctx, store)

	siteA, err := newUUIDv7String()
	if err != nil {
		t.Fatal(err)
	}
	siteB, err := newUUIDv7String()
	if err != nil {
		t.Fatal(err)
	}
	devA1, err := newUUIDv7String()
	if err != nil {
		t.Fatal(err)
	}
	devA2, err := newUUIDv7String()
	if err != nil {
		t.Fatal(err)
	}
	devB1, err := newUUIDv7String()
	if err != nil {
		t.Fatal(err)
	}

	// 1. Shadow-sync two Sites and three Devices owned by rcn_netbox.
	syncRes, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID:      0,
		TargetBranchID:      0,
		PrincipalID:         "rcn_netbox",
		PrincipalType:       "reconciler",
		CausalRequestID:     "shadow-sync-1",
		UpdateManagedFields: true,
		DirectEntities: []EntityMutation{
			{Op: "create", KindID: siteKind, EntityID: siteA, Plane: "intended", Fields: map[string]any{"name": "ord1"}},
			{Op: "create", KindID: siteKind, EntityID: siteB, Plane: "intended", Fields: map[string]any{"name": "iad1"}},
			{Op: "create", KindID: devKind, EntityID: devA1, Plane: "intended", Fields: map[string]any{"site_id": siteA, "hostname": "ord1-leaf1", "role": "leaf"}},
			{Op: "create", KindID: devKind, EntityID: devA2, Plane: "intended", Fields: map[string]any{"site_id": siteA, "hostname": "ord1-spine1", "role": "spine"}},
			{Op: "create", KindID: devKind, EntityID: devB1, Plane: "intended", Fields: map[string]any{"site_id": siteB, "hostname": "iad1-leaf1", "role": "leaf"}},
		},
	})
	if err != nil || syncRes.HTTPStatus != 200 {
		t.Fatalf("shadow sync failed: res=%+v err=%v", syncRes, err)
	}

	// 2. Per-Site (siteA) and per-Field (hostname) transfer to default "@marrow".
	transferReq := OwnershipCutoverRequest{
		KindID:          devKind,
		EqualsFilters:   map[string]any{"site_id": siteA},
		Fields:          []string{"hostname"},
		FromPrincipalID: "rcn_netbox",
		PrincipalID:     "usr_neteng",
		PrincipalType:   "human",
		CausalRequestID: "cutover-ord1-hostname",
		IdempotencyKey:  "idem-cutover-ord1-hostname",
		RationaleRef:    "ticket://NET-4102",
	}
	res1, err := store.CutoverManagedFields(ctx, transferReq)
	if err != nil || res1.HTTPStatus != 200 {
		t.Fatalf("CutoverManagedFields transfer failed: res=%+v err=%v", res1, err)
	}
	if res1.Replayed || res1.Mode != "transfer" || res1.ToPrincipalID != MarrowLocalOwnerSentinel {
		t.Fatalf("unexpected cutover metadata: %+v", res1)
	}
	if res1.AffectedEntities != 2 || res1.AffectedFields != 2 {
		t.Fatalf("got affected entities=%d fields=%d, want 2 and 2", res1.AffectedEntities, res1.AffectedFields)
	}
	if res1.SnapshotSeq != syncRes.SnapshotSeq+1 || !strings.HasPrefix(res1.ProvenanceID, "prov_") || res1.OutboxSeq == nil {
		t.Fatalf("unexpected snapshot/provenance/outbox result: %+v", res1)
	}
	if *res1.OutboxSeq != *syncRes.OutboxSeq+1 {
		t.Fatalf("expected gapless outbox_seq=%d, got %d", *syncRes.OutboxSeq+1, *res1.OutboxSeq)
	}

	owners, err := store.LoadManagedOwners(ctx, devKind, []string{devA1, devA2, devB1})
	if err != nil {
		t.Fatalf("LoadManagedOwners: %v", err)
	}
	wantOwners := map[string]string{
		devA1 + ":intended:hostname": MarrowLocalOwnerSentinel,
		devA2 + ":intended:hostname": MarrowLocalOwnerSentinel,
		devA1 + ":intended:role":     "rcn_netbox",
		devA2 + ":intended:role":     "rcn_netbox",
		devA1 + ":intended:site_id":  "rcn_netbox",
		devA2 + ":intended:site_id":  "rcn_netbox",
		devB1 + ":intended:hostname": "rcn_netbox",
		devB1 + ":intended:role":     "rcn_netbox",
		devB1 + ":intended:site_id":  "rcn_netbox",
	}
	for k, want := range wantOwners {
		if got := owners[k]; got != want {
			t.Fatalf("owner[%s] = %q, want %q", k, got, want)
		}
	}

	// 3. Verify provenance_records and gapless outbox_events entry.
	prov, found, err := store.GetProvenance(ctx, res1.ProvenanceID)
	if err != nil || !found {
		t.Fatalf("GetProvenance(%s): found=%v err=%v", res1.ProvenanceID, found, err)
	}
	if prov.DiffSummary["op"] != "ownership.cutover" || prov.DiffSummary["kind_id"] != devKind || prov.DiffSummary["to_principal"] != MarrowLocalOwnerSentinel {
		t.Fatalf("unexpected provenance diff_summary: %+v", prov.DiffSummary)
	}
	if prov.RationaleRef != "ticket://NET-4102" {
		t.Fatalf("rationale_ref = %q, want ticket://NET-4102", prov.RationaleRef)
	}

	events, _, err := store.PollOutbox(ctx, "", 20)
	if err != nil {
		t.Fatalf("PollOutbox: %v", err)
	}
	var cutoverEv *OutboxEvent
	for i := range events {
		if events[i].OutboxSeq != nil && *events[i].OutboxSeq == *res1.OutboxSeq {
			cutoverEv = &events[i]
			break
		}
	}
	if cutoverEv == nil || cutoverEv.EventType != "ownership.cutover" {
		t.Fatalf("expected ownership.cutover outbox event at seq %d, events=%+v", *res1.OutboxSeq, events)
	}
	if cutoverEv.Payload["mode"] != "transfer" || cutoverEv.Payload["from_principal"] != "rcn_netbox" || cutoverEv.Payload["to_principal"] != MarrowLocalOwnerSentinel {
		t.Fatalf("unexpected outbox payload: %+v", cutoverEv.Payload)
	}

	// 4. Idempotency replay returns Replayed=true without advancing main snapshot; mismatched reuse returns 409.
	replayRes, err := store.CutoverManagedFields(ctx, transferReq)
	if err != nil || replayRes.HTTPStatus != 200 || !replayRes.Replayed {
		t.Fatalf("expected idempotent replay 200 Replayed=true, got res=%+v err=%v", replayRes, err)
	}
	if replayRes.SnapshotSeq != res1.SnapshotSeq || replayRes.ProvenanceID != res1.ProvenanceID || *replayRes.OutboxSeq != *res1.OutboxSeq {
		t.Fatalf("replay drifted from original result: got %+v, want %+v", replayRes, res1)
	}

	mismatchReq := transferReq
	mismatchReq.Fields = []string{"role"}
	mismatchRes, err := store.CutoverManagedFields(ctx, mismatchReq)
	if err != nil || mismatchRes.HTTPStatus != 409 || mismatchRes.ErrorCode != "IDEMPOTENCY_KEY_REUSED" {
		t.Fatalf("expected 409 IDEMPOTENCY_KEY_REUSED, got res=%+v err=%v", mismatchRes, err)
	}

	// 5. Zero-match cutover returns 200 without creating an empty snapshot.
	noopRes, err := store.CutoverManagedFields(ctx, OwnershipCutoverRequest{
		KindID:          devKind,
		EqualsFilters:   map[string]any{"site_id": siteA},
		Fields:          []string{"hostname"},
		FromPrincipalID: "rcn_netbox",
		PrincipalID:     "usr_neteng",
		PrincipalType:   "human",
	})
	if err != nil || noopRes.HTTPStatus != 200 || noopRes.AffectedFields != 0 || noopRes.SnapshotSeq != res1.SnapshotSeq {
		t.Fatalf("expected zero-match cutover to preserve snapshot_seq=%d, got res=%+v err=%v", res1.SnapshotSeq, noopRes, err)
	}

	// 6. Release mode deletes managed_fields rows for matched entities and fields.
	releaseRes, err := store.CutoverManagedFields(ctx, OwnershipCutoverRequest{
		KindID:          devKind,
		EntityIDs:       []string{devB1},
		Fields:          []string{"role"},
		Mode:            "release",
		FromPrincipalID: "rcn_netbox",
		PrincipalID:     "usr_neteng",
		PrincipalType:   "human",
		CausalRequestID: "release-iad1-role",
	})
	if err != nil || releaseRes.HTTPStatus != 200 || releaseRes.Mode != "release" || releaseRes.ToPrincipalID != "" {
		t.Fatalf("release cutover failed: res=%+v err=%v", releaseRes, err)
	}
	if releaseRes.AffectedEntities != 1 || releaseRes.AffectedFields != 1 || releaseRes.SnapshotSeq != res1.SnapshotSeq+1 {
		t.Fatalf("unexpected release counts/seq: %+v", releaseRes)
	}

	ownersAfterRelease, err := store.LoadManagedOwners(ctx, devKind, []string{devB1})
	if err != nil {
		t.Fatalf("LoadManagedOwners after release: %v", err)
	}
	if _, exists := ownersAfterRelease[devB1+":intended:role"]; exists {
		t.Fatalf("expected released field %s:intended:role to be deleted, owners=%+v", devB1, ownersAfterRelease)
	}
	if got := ownersAfterRelease[devB1+":intended:hostname"]; got != "rcn_netbox" {
		t.Fatalf("expected %s:intended:hostname to remain rcn_netbox, got %q", devB1, got)
	}
}
