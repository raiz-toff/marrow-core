package ownership

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
)

func testCap() auth.Capability {
	return auth.Capability{
		PrincipalID:       "rcn_reconciler-lldp",
		PrincipalType:     "reconciler",
		AllowedNamespaces: []string{"ns-01"},
		AllowedPlanes:     []string{"observed"},
		SchemaScopes: []auth.SchemaScope{
			{
				PackID:    "net.core",
				Kind:      "Endpoint",
				FieldMask: []string{"mtu", "oper_status", "admin_state"},
			},
		},
	}
}

func endpointRules() map[string]map[string]FieldRule {
	return map[string]map[string]FieldRule{
		"net.core.Endpoint": {
			"admin_state": {Plane: "intended", Owner: "intended"},
			"mtu":         {Plane: "paired", Owner: "paired"},
			"oper_status": {Plane: "observed", Owner: "observed"},
		},
	}
}

func TestTraceBPerPlanePartial207(t *testing.T) {
	cap := testCap()
	cap.AllowedPlanes = []string{"intended", "observed"}
	muts := []kernel.EntityMutation{
		{
			Op:          "update",
			NamespaceID: "ns-01",
			KindID:      "net.core.Endpoint",
			EntityID:    "ent-1",
			Plane:       "observed",
			Fields: map[string]any{
				"oper_status": "up",
				"admin_state": "active",
				"mtu":         1500,
			},
		},
	}

	dec, err := EvaluateBatch(cap, "per_plane_partial", muts, endpointRules(), nil, nil)
	if err != nil {
		t.Fatalf("evaluate batch: %v", err)
	}
	if dec.HTTPStatus != http.StatusMultiStatus {
		t.Fatalf("got HTTP %d, want 207", dec.HTTPStatus)
	}
	if len(dec.Accepted) != 1 {
		t.Fatalf("got %d accepted mutations, want 1", len(dec.Accepted))
	}
	if _, ok := dec.Accepted[0].Fields["oper_status"]; !ok {
		t.Fatal("expected oper_status in accepted fields")
	}
	if _, ok := dec.Accepted[0].Fields["mtu"]; !ok {
		t.Fatal("expected mtu in accepted fields")
	}
	if _, ok := dec.Accepted[0].Fields["admin_state"]; ok {
		t.Fatal("admin_state must be stripped from accepted fields")
	}
	if len(dec.Rejected) != 1 {
		t.Fatalf("got %d rejected fields, want 1", len(dec.Rejected))
	}
	r := dec.Rejected[0]
	if r.Field != "admin_state" || r.Code != "FIELD_OWNER_VIOLATION" || r.Owner != "intended" || r.Retryable {
		t.Fatalf("unexpected rejection: %+v", r)
	}
	wantMsg := "FIELD_OWNER_VIOLATION: intended owns admin_state. Request an ownership handoff to edit."
	if r.Message != wantMsg {
		t.Fatalf("got message %q, want %q", r.Message, wantMsg)
	}
	// Ensure caller input map was not mutated.
	if len(muts[0].Fields) != 3 {
		t.Fatal("EvaluateBatch mutated input Fields map")
	}
}

func TestStrictAtomic403(t *testing.T) {
	cap := testCap()
	muts := []kernel.EntityMutation{
		{
			Op:          "update",
			NamespaceID: "ns-01",
			KindID:      "net.core.Endpoint",
			EntityID:    "ent-1",
			Plane:       "observed",
			Fields:      map[string]any{"oper_status": "up", "admin_state": "drained"},
		},
	}

	dec, err := EvaluateBatch(cap, "strict_atomic", muts, endpointRules(), nil, nil)
	if err != nil {
		t.Fatalf("evaluate batch: %v", err)
	}
	if dec.HTTPStatus != http.StatusForbidden {
		t.Fatalf("got HTTP %d, want 403", dec.HTTPStatus)
	}
	if dec.Accepted != nil {
		t.Fatalf("expected nil Accepted on strict_atomic failure, got %v", dec.Accepted)
	}
	if len(dec.Rejected) != 1 || dec.Rejected[0].Field != "admin_state" {
		t.Fatalf("unexpected rejections: %+v", dec.Rejected)
	}
}

func TestBrownfieldManagedOwnersLock(t *testing.T) {
	cap := testCap()
	managed := map[string]string{
		"ent-1:observed:mtu": "team-neteng",
	}
	muts := []kernel.EntityMutation{
		{
			Op:          "update",
			NamespaceID: "ns-01",
			KindID:      "net.core.Endpoint",
			EntityID:    "ent-1",
			Plane:       "observed",
			Fields:      map[string]any{"mtu": 9000, "oper_status": "up"},
		},
	}

	dec, err := EvaluateBatch(cap, "per_plane_partial", muts, endpointRules(), managed, nil)
	if err != nil {
		t.Fatalf("evaluate batch: %v", err)
	}
	if dec.HTTPStatus != http.StatusMultiStatus {
		t.Fatalf("got HTTP %d, want 207", dec.HTTPStatus)
	}
	if len(dec.Rejected) != 1 {
		t.Fatalf("got %d rejected, want 1", len(dec.Rejected))
	}
	r := dec.Rejected[0]
	wantMsg := "FIELD_OWNER_VIOLATION: team-neteng owns mtu. Request an ownership handoff to edit."
	if r.Owner != "team-neteng" || r.Message != wantMsg || r.Retryable {
		t.Fatalf("unexpected brownfield rejection: %+v", r)
	}

	// Same owner succeeds with HTTP 200.
	managed["ent-1:observed:mtu"] = cap.PrincipalID
	decOK, err := EvaluateBatch(cap, "per_plane_partial", muts, endpointRules(), managed, nil)
	if err != nil || decOK.HTTPStatus != http.StatusOK || len(decOK.Rejected) != 0 {
		t.Fatalf("expected 200 for matching owner, got dec=%+v err=%v", decOK, err)
	}
}

func TestNamespacePlaneAndEntityFilterDenial(t *testing.T) {
	cap := testCap()
	mutNS := []kernel.EntityMutation{
		{Op: "update", NamespaceID: "ns-other", KindID: "net.core.Endpoint", EntityID: "ent-1", Plane: "observed", Fields: map[string]any{"oper_status": "up"}},
	}
	decNS, err := EvaluateBatch(cap, "per_plane_partial", mutNS, endpointRules(), nil, nil)
	if err != nil || decNS.HTTPStatus != http.StatusForbidden || len(decNS.Accepted) != 0 {
		t.Fatalf("expected 403 namespace denial, got dec=%+v err=%v", decNS, err)
	}
	if !strings.Contains(decNS.Rejected[0].Message, "FIELD_OWNER_VIOLATION") {
		t.Fatalf("unexpected message: %q", decNS.Rejected[0].Message)
	}

	mutPlane := []kernel.EntityMutation{
		{Op: "update", NamespaceID: "ns-01", KindID: "net.core.Endpoint", EntityID: "ent-1", Plane: "intended", Fields: map[string]any{"admin_state": "active"}},
	}
	decPlane, err := EvaluateBatch(cap, "per_plane_partial", mutPlane, endpointRules(), nil, nil)
	if err != nil || decPlane.HTTPStatus != http.StatusForbidden || len(decPlane.Accepted) != 0 {
		t.Fatalf("expected 403 plane denial, got dec=%+v err=%v", decPlane, err)
	}

	mutFilter := []kernel.EntityMutation{
		{Op: "update", NamespaceID: "ns-01", KindID: "net.core.Endpoint", EntityID: "ent-allow", Plane: "observed", Fields: map[string]any{"oper_status": "up"}},
		{Op: "update", NamespaceID: "ns-01", KindID: "net.core.Endpoint", EntityID: "ent-deny", Plane: "observed", Fields: map[string]any{"oper_status": "down"}},
	}
	filter := func(kindID, entityID string) (bool, error) {
		return entityID == "ent-allow", nil
	}
	decFilter, err := EvaluateBatch(cap, "per_plane_partial", mutFilter, endpointRules(), nil, filter)
	if err != nil || decFilter.HTTPStatus != http.StatusMultiStatus {
		t.Fatalf("expected 207 on partial filter denial, got dec=%+v err=%v", decFilter, err)
	}
	if len(decFilter.Accepted) != 1 || decFilter.Accepted[0].EntityID != "ent-allow" {
		t.Fatalf("unexpected accepted: %+v", decFilter.Accepted)
	}
	if len(decFilter.Rejected) != 1 || decFilter.Rejected[0].EntityID != "ent-deny" || decFilter.Rejected[0].Owner != "entity_filter" {
		t.Fatalf("unexpected rejected: %+v", decFilter.Rejected)
	}

	// Filter error bubbles up.
	boom := errors.New("filter boom")
	if _, err := EvaluateBatch(cap, "per_plane_partial", mutFilter[:1], endpointRules(), nil, func(string, string) (bool, error) {
		return false, boom
	}); !errors.Is(err, boom) {
		t.Fatalf("expected filter error, got %v", err)
	}
}

func TestInvalidBatchModeAndKindScope(t *testing.T) {
	cap := testCap()
	if _, err := EvaluateBatch(cap, "bad_mode", nil, nil, nil, nil); err == nil {
		t.Fatal("expected error for invalid batch mode")
	}

	// Kind-only scope match (no PackID).
	cap.SchemaScopes = []auth.SchemaScope{{Kind: "Endpoint", FieldMask: []string{"oper_status"}}}
	muts := []kernel.EntityMutation{
		{Op: "update", NamespaceID: "ns-01", KindID: "Endpoint", EntityID: "ent-1", Plane: "observed", Fields: map[string]any{"oper_status": "up", "mtu": 1500}},
	}
	dec, err := EvaluateBatch(cap, "per_plane_partial", muts, nil, nil, nil)
	if err != nil || dec.HTTPStatus != http.StatusMultiStatus || len(dec.Rejected) != 1 || dec.Rejected[0].Field != "mtu" {
		t.Fatalf("expected field mask rejection on mtu, got dec=%+v err=%v", dec, err)
	}
}

func TestAllowsReadScopeAndFilterReadMap(t *testing.T) {
	emptyCap := auth.Capability{}
	if !AllowsReadScope(emptyCap, "net.core.Endpoint") {
		t.Fatal("empty SchemaScopes must allow read scope")
	}
	raw := map[string]any{"mtu": 1500, "oper_status": "up", "secret_note": "x"}
	if got := FilterReadMap(emptyCap, "net.core.Endpoint", raw); len(got) != 3 {
		t.Fatalf("empty SchemaScopes must return fields unchanged, got %v", got)
	}
	if got := FilterReadMap(testCap(), "net.core.Endpoint", nil); got != nil {
		t.Fatalf("nil fields must return nil, got %v", got)
	}

	wildCap := auth.Capability{
		SchemaScopes: []auth.SchemaScope{{PackID: "*", Kind: "*", FieldMask: []string{"*"}}},
	}
	if !AllowsReadScope(wildCap, "any.pack.Thing") {
		t.Fatal("wildcard scope must match any kind")
	}
	if got := FilterReadMap(wildCap, "any.pack.Thing", raw); len(got) != 3 {
		t.Fatalf("wildcard field mask must keep all keys, got %v", got)
	}

	scopedCap := auth.Capability{
		SchemaScopes: []auth.SchemaScope{
			{PackID: "net.core", Kind: "Endpoint", FieldMask: []string{"mtu", "oper_status"}},
			{PackID: "net.core", Kind: "Device", FieldMask: []string{"hostname"}},
		},
	}
	if !AllowsReadScope(scopedCap, "net.core.Endpoint") || !AllowsReadScope(scopedCap, "net.core.Device") {
		t.Fatal("expected matching scoped kinds to be allowed")
	}
	if AllowsReadScope(scopedCap, "net.core.Circuit") {
		t.Fatal("expected unmatched kind to be denied")
	}

	filtered := FilterReadMap(scopedCap, "net.core.Endpoint", raw)
	if len(filtered) != 2 || filtered["mtu"] != 1500 || filtered["oper_status"] != "up" {
		t.Fatalf("unexpected filtered Endpoint map: %v", filtered)
	}
	if _, ok := filtered["secret_note"]; ok {
		t.Fatal("secret_note must be filtered out")
	}
	if len(raw) != 3 {
		t.Fatal("FilterReadMap mutated caller map")
	}

	if other := FilterReadMap(scopedCap, "net.core.Circuit", raw); len(other) != 0 {
		t.Fatalf("expected empty map for unmatched kind, got %v", other)
	}

	packWild := auth.Capability{
		SchemaScopes: []auth.SchemaScope{{PackID: "net.core", Kind: "*"}},
	}
	if !AllowsReadScope(packWild, "net.core.Circuit") || AllowsReadScope(packWild, "other.pack.Circuit") {
		t.Fatal("pack wildcard scope check mismatch")
	}
	if got := FilterReadMap(packWild, "net.core.Circuit", raw); len(got) != 3 {
		t.Fatalf("empty FieldMask on matching pack wildcard must retain all fields, got %v", got)
	}
}

func deviceRules() map[string]map[string]FieldRule {
	return map[string]map[string]FieldRule{
		"net.core.Device": {
			"hostname": {Plane: "intended", Owner: "intended"},
			"role":     {Plane: "intended", Owner: "intended"},
			"serial":   {Plane: "observed", Owner: "observed"},
		},
	}
}

func deviceCap(principalID, principalType string, fields ...string) auth.Capability {
	if len(fields) == 0 {
		fields = []string{"hostname", "role", "serial"}
	}
	return auth.Capability{
		PrincipalID:       principalID,
		PrincipalType:     principalType,
		AllowedNamespaces: []string{"ns-01"},
		AllowedPlanes:     []string{"intended", "observed"},
		SchemaScopes: []auth.SchemaScope{
			{
				PackID:    "net.core",
				Kind:      "Device",
				FieldMask: fields,
			},
		},
	}
}

func TestMarrowLocalSentinelReconcilerPerPlanePartialAndStrictAtomic(t *testing.T) {
	rcnCap := deviceCap("rcn_netbox", "reconciler")
	managed := map[string]string{
		"dev-1:intended:hostname": kernel.MarrowLocalOwnerSentinel,
		"dev-1:intended:role":     "rcn_netbox",
	}
	muts := []kernel.EntityMutation{
		{
			Op:          "update",
			NamespaceID: "ns-01",
			KindID:      "net.core.Device",
			EntityID:    "dev-1",
			Plane:       "intended",
			Fields: map[string]any{
				"hostname": "leaf-01-from-netbox",
				"role":     "leaf",
			},
		},
		{
			Op:          "update",
			NamespaceID: "ns-01",
			KindID:      "net.core.Device",
			EntityID:    "dev-1",
			Plane:       "observed",
			Fields: map[string]any{
				"serial": "SN-9001",
			},
		},
	}

	dec, err := EvaluateBatch(rcnCap, "per_plane_partial", muts, deviceRules(), managed, nil)
	if err != nil {
		t.Fatalf("evaluate per_plane_partial: %v", err)
	}
	if dec.HTTPStatus != http.StatusMultiStatus {
		t.Fatalf("got HTTP %d, want 207", dec.HTTPStatus)
	}
	if len(dec.Accepted) != 2 {
		t.Fatalf("got %d accepted mutations, want 2: %+v", len(dec.Accepted), dec.Accepted)
	}
	if _, ok := dec.Accepted[0].Fields["hostname"]; ok {
		t.Fatal("cut-over hostname must be stripped from reconciler Intended mutation")
	}
	if dec.Accepted[0].Fields["role"] != "leaf" {
		t.Fatalf("expected un-cut-over role=leaf to be accepted, got %+v", dec.Accepted[0].Fields)
	}
	if dec.Accepted[1].Plane != "observed" || dec.Accepted[1].Fields["serial"] != "SN-9001" {
		t.Fatalf("expected Observed serial telemetry to be accepted, got %+v", dec.Accepted[1])
	}
	if len(dec.Rejected) != 1 {
		t.Fatalf("got %d rejected fields, want 1: %+v", len(dec.Rejected), dec.Rejected)
	}
	r := dec.Rejected[0]
	wantMsg := "Field net.core.Device.hostname has been cut over to local Marrow authority (@marrow); external reconciler rcn_netbox cannot overwrite it."
	wantHint := "Stop syncing cut-over Intended fields from the external reconciler."
	if r.Field != "hostname" || r.Code != "FIELD_OWNER_VIOLATION" || r.Owner != kernel.MarrowLocalOwnerSentinel || r.Retryable {
		t.Fatalf("unexpected cutover rejection metadata: %+v", r)
	}
	if r.Message != wantMsg || r.FixHint != wantHint {
		t.Fatalf("unexpected cutover message/hint: got msg=%q hint=%q", r.Message, r.FixHint)
	}

	// strict_atomic rejects the entire batch when any @marrow field is touched by a reconciler.
	decStrict, err := EvaluateBatch(rcnCap, "strict_atomic", muts, deviceRules(), managed, nil)
	if err != nil {
		t.Fatalf("evaluate strict_atomic: %v", err)
	}
	if decStrict.HTTPStatus != http.StatusForbidden || decStrict.Accepted != nil || len(decStrict.Rejected) != 1 {
		t.Fatalf("expected 403 nil Accepted in strict_atomic, got %+v", decStrict)
	}
	if decStrict.Rejected[0].Owner != kernel.MarrowLocalOwnerSentinel || decStrict.Rejected[0].Field != "hostname" || decStrict.Rejected[0].Retryable {
		t.Fatalf("unexpected strict_atomic rejection: %+v", decStrict.Rejected[0])
	}
}

func TestMarrowLocalSentinelDeleteAndEmptyFieldProtection(t *testing.T) {
	rcnCap := deviceCap("rcn_netbox", "reconciler")
	managed := map[string]string{
		"dev-1:intended:hostname": kernel.MarrowLocalOwnerSentinel,
		"dev-1:intended:role":     "rcn_netbox",
	}

	// Reconciler cannot delete Intended entity once any field is cut over to @marrow.
	delIntended := []kernel.EntityMutation{
		{
			Op:          "delete",
			NamespaceID: "ns-01",
			KindID:      "net.core.Device",
			EntityID:    "dev-1",
			Plane:       "intended",
		},
	}
	decDel, err := EvaluateBatch(rcnCap, "per_plane_partial", delIntended, deviceRules(), managed, nil)
	if err != nil {
		t.Fatalf("evaluate delete: %v", err)
	}
	if decDel.HTTPStatus != http.StatusForbidden || len(decDel.Accepted) != 0 || len(decDel.Rejected) != 1 {
		t.Fatalf("expected 403 on reconciler Intended delete of @marrow entity, got %+v", decDel)
	}
	if decDel.Rejected[0].Code != "FIELD_OWNER_VIOLATION" || decDel.Rejected[0].Owner != kernel.MarrowLocalOwnerSentinel || decDel.Rejected[0].Field != "hostname" || decDel.Rejected[0].Retryable {
		t.Fatalf("unexpected delete rejection: %+v", decDel.Rejected[0])
	}

	// Reconciler cannot bypass delete lock by attaching owned fields to a delete mutation or sending empty fields.
	for _, mut := range []kernel.EntityMutation{
		{Op: "delete", NamespaceID: "ns-01", KindID: "net.core.Device", EntityID: "dev-1", Plane: "intended", Fields: map[string]any{"role": "leaf"}},
		{Op: "update", NamespaceID: "ns-01", KindID: "net.core.Device", EntityID: "dev-1", Plane: "intended"},
	} {
		dec, err := EvaluateBatch(rcnCap, "strict_atomic", []kernel.EntityMutation{mut}, deviceRules(), managed, nil)
		if err != nil || dec.HTTPStatus != http.StatusForbidden || len(dec.Rejected) != 1 || dec.Rejected[0].Owner != kernel.MarrowLocalOwnerSentinel {
			t.Fatalf("expected 403 @marrow rejection for op=%s, got dec=%+v err=%v", mut.Op, dec, err)
		}
	}

	// Observed plane delete on the same entity is unaffected by Intended @marrow lock.
	delObserved := []kernel.EntityMutation{
		{Op: "delete", NamespaceID: "ns-01", KindID: "net.core.Device", EntityID: "dev-1", Plane: "observed"},
	}
	decObs, err := EvaluateBatch(rcnCap, "strict_atomic", delObserved, deviceRules(), managed, nil)
	if err != nil || decObs.HTTPStatus != http.StatusOK || len(decObs.Accepted) != 1 {
		t.Fatalf("expected Observed delete to succeed, got dec=%+v err=%v", decObs, err)
	}
}

func TestMarrowLocalSentinelAllowsOperatorsAndPreservesUncutoverLocks(t *testing.T) {
	managed := map[string]string{
		"dev-1:intended:hostname": kernel.MarrowLocalOwnerSentinel,
		"dev-1:intended:role":     "rcn_netbox",
	}

	// Human operators (usr_alice, usr_bob), agents (agt_planner), and system principals can update @marrow fields.
	for _, tc := range []struct {
		id, ptype string
	}{
		{"usr_alice", "human"},
		{"usr_bob", "human"},
		{"agt_planner", "agent"},
		{"sys_cutover", "system"},
	} {
		cap := deviceCap(tc.id, tc.ptype)
		muts := []kernel.EntityMutation{
			{
				Op:          "update",
				NamespaceID: "ns-01",
				KindID:      "net.core.Device",
				EntityID:    "dev-1",
				Plane:       "intended",
				Fields:      map[string]any{"hostname": "leaf-01-" + tc.id},
			},
		}
		dec, err := EvaluateBatch(cap, "strict_atomic", muts, deviceRules(), managed, nil)
		if err != nil || dec.HTTPStatus != http.StatusOK || len(dec.Accepted) != 1 || len(dec.Rejected) != 0 {
			t.Fatalf("expected %s (%s) to update @marrow field, got dec=%+v err=%v", tc.id, tc.ptype, dec, err)
		}
	}

	// Normal capability field_mask limits still apply to @marrow-owned fields.
	limitedAgent := deviceCap("agt_planner", "agent", "role")
	decMask, err := EvaluateBatch(limitedAgent, "strict_atomic", []kernel.EntityMutation{
		{
			Op:          "update",
			NamespaceID: "ns-01",
			KindID:      "net.core.Device",
			EntityID:    "dev-1",
			Plane:       "intended",
			Fields:      map[string]any{"hostname": "blocked-by-mask"},
		},
	}, deviceRules(), managed, nil)
	if err != nil || decMask.HTTPStatus != http.StatusForbidden || len(decMask.Rejected) != 1 || decMask.Rejected[0].Owner != "capability" {
		t.Fatalf("expected capability field_mask denial on @marrow field, got dec=%+v err=%v", decMask, err)
	}

	// usr_alice attempting to update rcn_netbox-owned field before cutover is still rejected with Owner == "rcn_netbox".
	aliceCap := deviceCap("usr_alice", "human")
	decLocked, err := EvaluateBatch(aliceCap, "strict_atomic", []kernel.EntityMutation{
		{
			Op:          "update",
			NamespaceID: "ns-01",
			KindID:      "net.core.Device",
			EntityID:    "dev-1",
			Plane:       "intended",
			Fields:      map[string]any{"role": "spine"},
		},
	}, deviceRules(), managed, nil)
	if err != nil || decLocked.HTTPStatus != http.StatusForbidden || decLocked.Accepted != nil || len(decLocked.Rejected) != 1 {
		t.Fatalf("expected 403 when usr_alice edits rcn_netbox-owned role, got dec=%+v err=%v", decLocked, err)
	}
	if decLocked.Rejected[0].Code != "FIELD_OWNER_VIOLATION" || decLocked.Rejected[0].Owner != "rcn_netbox" || decLocked.Rejected[0].Field != "role" || decLocked.Rejected[0].Retryable {
		t.Fatalf("unexpected pre-cutover rejection: %+v", decLocked.Rejected[0])
	}

	// Once all Intended fields on dev-2 are cut over to @marrow, human delete is allowed.
	fullyCutOver := map[string]string{
		"dev-2:intended:hostname": kernel.MarrowLocalOwnerSentinel,
		"dev-2:intended:role":     kernel.MarrowLocalOwnerSentinel,
	}
	decHumanDel, err := EvaluateBatch(aliceCap, "strict_atomic", []kernel.EntityMutation{
		{Op: "delete", NamespaceID: "ns-01", KindID: "net.core.Device", EntityID: "dev-2", Plane: "intended"},
	}, deviceRules(), fullyCutOver, nil)
	if err != nil || decHumanDel.HTTPStatus != http.StatusOK || len(decHumanDel.Accepted) != 1 {
		t.Fatalf("expected human delete on fully @marrow entity to succeed, got dec=%+v err=%v", decHumanDel, err)
	}
}
