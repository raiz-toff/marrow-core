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
