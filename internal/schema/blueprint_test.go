package schema

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestReservedTemplateOriginRefColumn(t *testing.T) {
	dir := t.TempDir()
	packYAML := `api_version: marrow.pack/v1
id: net.reserved
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Device
    fields:
      template_origin_ref: { type: string, plane: intended }
`
	if err := os.WriteFile(filepath.Join(dir, "pack.yaml"), []byte(packYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	_, diags, err := CompilePackDDL(dir, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !hasDiagCode(LintReport{Diagnostics: diags}, "INVALID_FIELD_NAME") {
		t.Fatalf("expected INVALID_FIELD_NAME for reserved template_origin_ref, got %+v", diags)
	}
}

func TestValidateBlueprints_StaticDiagnostics(t *testing.T) {
	base := `api_version: marrow.pack/v1
id: net.bp
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Device
    fields:
      hostname: { type: string, plane: intended, required: true }
      serial: { type: string, plane: observed }
  - name: Port
    fields:
      device_id: { type: entity_ref, target_kind: "net.bp.Device", plane: intended, required: true }
      name: { type: string, plane: intended, required: true }
`

	tests := []struct {
		name     string
		bpYAML   string
		wantCode string
	}{
		{
			name: "empty_emit",
			bpYAML: `
blueprints:
  - id: empty-bp
    root_kind: Device
    emit: []
`,
			wantCode: "EMPTY_BLUEPRINT_EMIT",
		},
		{
			name: "invalid_param_name",
			bpYAML: `
blueprints:
  - id: bad-param-name
    root_kind: Device
    params: { "BadName": string }
    emit:
      - { kind: Device, intended: { hostname: "sw1" } }
`,
			wantCode: "INVALID_FIELD_NAME",
		},
		{
			name: "invalid_param_type",
			bpYAML: `
blueprints:
  - id: bad-param-type
    root_kind: Device
    params: { hostname: "json_blob" }
    emit:
      - { kind: Device, intended: { hostname: "$params.hostname" } }
`,
			wantCode: "INVALID_FIELD_TYPE",
		},
		{
			name: "unknown_blueprint_param",
			bpYAML: `
blueprints:
  - id: missing-param
    root_kind: Device
    params: { hostname: string }
    emit:
      - { kind: Device, intended: { hostname: "${params.undeclared}" } }
`,
			wantCode: "UNKNOWN_BLUEPRINT_PARAM",
		},
		{
			name: "forward_ref_rejected",
			bpYAML: `
blueprints:
  - id: forward-ref
    root_kind: Device
    emit:
      - { kind: Port, intended: { device_id: "$ref.dev", name: "xe-0" } }
      - { alias: dev, kind: Device, intended: { hostname: "sw1" } }
`,
			wantCode: "UNKNOWN_BLUEPRINT_REF",
		},
		{
			name: "self_ref_rejected",
			bpYAML: `
blueprints:
  - id: self-ref
    root_kind: Device
    emit:
      - { alias: dev, kind: Device, intended: { hostname: "$ref.dev" } }
`,
			wantCode: "UNKNOWN_BLUEPRINT_REF",
		},
		{
			name: "alias_on_repeat_forbidden",
			bpYAML: `
blueprints:
  - id: repeat-alias
    root_kind: Device
    emit:
      - { alias: dev, kind: Device, intended: { hostname: "sw1" } }
      - { alias: p, repeat: { var: i, from: 1, to: 4 }, kind: Port, intended: { device_id: "$ref.dev", name: "et-$i" } }
`,
			wantCode: "INVALID_BLUEPRINT_ALIAS",
		},
		{
			name: "duplicate_alias_rejected",
			bpYAML: `
blueprints:
  - id: dup-alias
    root_kind: Device
    emit:
      - { alias: dev, kind: Device, intended: { hostname: "sw1" } }
      - { alias: dev, kind: Device, intended: { hostname: "sw2" } }
`,
			wantCode: "DUPLICATE_BLUEPRINT_ALIAS",
		},
		{
			name: "invalid_repeat_var",
			bpYAML: `
blueprints:
  - id: bad-repeat-var
    root_kind: Device
    emit:
      - { alias: dev, kind: Device, intended: { hostname: "sw1" } }
      - { repeat: { var: "1bad", from: 1, to: 2 }, kind: Port, intended: { device_id: "$ref.dev", name: "et-1" } }
`,
			wantCode: "INVALID_BLUEPRINT_REPEAT",
		},
		{
			name: "repeat_from_greater_than_to",
			bpYAML: `
blueprints:
  - id: reverse-repeat
    root_kind: Device
    emit:
      - { alias: dev, kind: Device, intended: { hostname: "sw1" } }
      - { repeat: { var: i, from: 5, to: 2 }, kind: Port, intended: { device_id: "$ref.dev", name: "et-$i" } }
`,
			wantCode: "INVALID_BLUEPRINT_REPEAT",
		},
		{
			name: "fanout_exceeds_256",
			bpYAML: `
blueprints:
  - id: too-many-ports
    root_kind: Device
    emit:
      - { alias: dev, kind: Device, intended: { hostname: "sw1" } }
      - { repeat: { var: i, from: 1, to: 256 }, kind: Port, intended: { device_id: "$ref.dev", name: "et-$i" } }
`,
			wantCode: "BLUEPRINT_FANOUT_EXCEEDED",
		},
		{
			name: "unknown_local_field",
			bpYAML: `
blueprints:
  - id: unknown-field
    root_kind: Device
    emit:
      - { kind: Device, intended: { nonexistent: "x" } }
`,
			wantCode: "UNKNOWN_FIELD",
		},
		{
			name: "observed_plane_field_forbidden",
			bpYAML: `
blueprints:
  - id: observed-field
    root_kind: Device
    emit:
      - { kind: Device, intended: { hostname: "sw1", serial: "SN123" } }
`,
			wantCode: "INVALID_PLANE",
		},
		{
			name: "boundary_var_ip_not_matched_by_i",
			bpYAML: `
blueprints:
  - id: var-boundary
    root_kind: Device
    emit:
      - { alias: dev, kind: Device, intended: { hostname: "sw1" } }
      - { repeat: { var: i, from: 1, to: 2 }, kind: Port, intended: { device_id: "$ref.dev", name: "et-0/0/$i-$ip" } }
`,
			wantCode: "UNKNOWN_BLUEPRINT_VAR",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			diags := lintPackBytes("pack.yaml", []byte(base+tc.bpYAML))
			if !hasDiagCode(LintReport{Diagnostics: diags}, tc.wantCode) {
				t.Fatalf("expected %s, got %+v", tc.wantCode, diags)
			}
		})
	}

	t.Run("overflow_safe_int64_repeat_span", func(t *testing.T) {
		p := &packManifest{
			APIVersion:     "marrow.pack/v1",
			ID:             "net.bp",
			Version:        "1.0.0",
			KernelAPIRange: ">=1.0.0 <2.0.0",
			SchemaKinds:    []schemaKindSpec{{Name: "Device", Fields: map[string]fieldSpec{"hostname": {Type: "string", Plane: "intended"}}}},
			Blueprints: []blueprintSpec{{
				ID:       "overflow-bp",
				RootKind: "Device",
				Emit: []blueprintEmitSpec{{
					Kind:     "Device",
					Repeat:   &blueprintRepeatSpec{Var: "i", From: math.MinInt, To: math.MaxInt},
					Intended: map[string]any{"hostname": "sw-$i"},
				}},
			}},
		}
		diags := validatePack("pack.yaml", p)
		if !hasDiagCode(LintReport{Diagnostics: diags}, "BLUEPRINT_FANOUT_EXCEEDED") {
			t.Fatalf("expected BLUEPRINT_FANOUT_EXCEEDED on MinInt..MaxInt repeat, got %+v", diags)
		}
	})
}

func TestExtractAndExpandNetCoreValidBlueprint(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata", "packs", "net-core-valid")

	descs, err := ExtractPackBlueprints(dir)
	if err != nil {
		t.Fatalf("ExtractPackBlueprints: %v", err)
	}
	if len(descs) != 1 {
		t.Fatalf("expected 1 blueprint descriptor, got %+v", descs)
	}
	bd := descs[0]
	if bd.ID != "switch-48p-sfp28" || bd.PackID != "net.core" || bd.PackVersion != "2.0.0" {
		t.Fatalf("unexpected header metadata: %+v", bd)
	}
	if bd.TemplateOriginRef != "net.core@2.0.0/switch-48p-sfp28" {
		t.Fatalf("expected TemplateOriginRef net.core@2.0.0/switch-48p-sfp28, got %q", bd.TemplateOriginRef)
	}
	if bd.RootKind != "net.core.Device" || bd.TotalEntities != 50 {
		t.Fatalf("unexpected RootKind/TotalEntities: %+v", bd)
	}
	wantParams := []BlueprintParamDescriptor{
		{Name: "hostname", Type: "string"},
		{Name: "rack_id", Type: "entity_ref", TargetKind: "net.core.Rack"},
		{Name: "u_span", Type: "int4range"},
	}
	if !slices.EqualFunc(bd.Params, wantParams, func(a, b BlueprintParamDescriptor) bool {
		return a.Name == b.Name && a.Type == b.Type && a.TargetKind == b.TargetKind
	}) {
		t.Fatalf("expected sorted enriched params %+v, got %+v", wantParams, bd.Params)
	}
	wantKinds := []BlueprintEmitSummary{
		{KindID: "net.core.Device", Count: 1},
		{KindID: "net.core.RackUnitAllocation", Count: 1},
		{KindID: "net.core.Interface", Count: 48},
	}
	if !slices.Equal(bd.EmittedKinds, wantKinds) {
		t.Fatalf("expected emitted_kinds %+v, got %+v", wantKinds, bd.EmittedKinds)
	}

	rackUUID := "01950000-0000-7000-8000-0000000000aa"
	nsUUID := "01950000-0000-7000-8000-0000000000bb"
	res, err := ExpandPackBlueprint(dir, BlueprintExpandRequest{
		BlueprintID: "net.core/switch-48p-sfp28",
		NamespaceID: nsUUID,
		Params: map[string]any{
			"rack_id":  rackUUID,
			"hostname": "tor-sw-01",
			"u_span":   "[1,3)",
		},
	})
	if err != nil {
		t.Fatalf("ExpandPackBlueprint: %v", err)
	}
	if res.BlueprintID != "switch-48p-sfp28" || res.TemplateOriginRef != "net.core@2.0.0/switch-48p-sfp28" || res.RootKind != "net.core.Device" {
		t.Fatalf("unexpected expand metadata: %+v", res)
	}
	if len(res.Entities) != 50 {
		t.Fatalf("expected 50 expanded entities, got %d", len(res.Entities))
	}
	devID := res.Aliases["dev"]
	allocID := res.Aliases["u_alloc"]
	if !isCanonicalUUID(devID) || !isCanonicalUUID(allocID) || devID == allocID {
		t.Fatalf("expected distinct canonical UUIDv7 aliases, got %+v", res.Aliases)
	}
	if res.RootEntityID != devID {
		t.Fatalf("expected RootEntityID %q == Aliases[dev] %q", res.RootEntityID, devID)
	}

	seenIDs := make(map[string]bool, 50)
	for i, ent := range res.Entities {
		if ent.Op != "create" || ent.Plane != "intended" || ent.NamespaceID != nsUUID || ent.TemplateOriginRef != "net.core@2.0.0/switch-48p-sfp28" {
			t.Fatalf("entity[%d] unexpected envelope: %+v", i, ent)
		}
		if !isCanonicalUUID(ent.EntityID) || ent.EntityID[14] != '7' || seenIDs[ent.EntityID] {
			t.Fatalf("entity[%d] invalid or duplicate UUIDv7 %q", i, ent.EntityID)
		}
		seenIDs[ent.EntityID] = true
	}

	if res.Entities[0].KindID != "net.core.Device" || res.Entities[0].Fields["hostname"] != "tor-sw-01" {
		t.Fatalf("unexpected root device mutation: %+v", res.Entities[0])
	}
	if res.Entities[1].KindID != "net.core.RackUnitAllocation" ||
		res.Entities[1].Fields["device_id"] != devID ||
		res.Entities[1].Fields["rack_id"] != rackUUID ||
		res.Entities[1].Fields["u_span"] != "[1,3)" {
		t.Fatalf("unexpected RackUnitAllocation mutation: %+v", res.Entities[1])
	}
	for port := 1; port <= 48; port++ {
		iface := res.Entities[1+port]
		wantName := "et-0/0/" + strconv.Itoa(port)
		if iface.KindID != "net.core.Interface" || iface.Fields["device_id"] != devID || iface.Fields["name"] != wantName {
			t.Fatalf("interface[%d] mismatch: %+v", port, iface)
		}
	}
}

func TestExpandPackBlueprint_TypedScalarsDefaultsBoundariesAndValidation(t *testing.T) {
	packYAML := `api_version: marrow.pack/v1
id: net.typed
version: 1.4.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: BGPNode
    fields:
      name: { type: string, plane: intended, required: true }
      asn: { type: int64, plane: intended, required: true }
      mtu: { type: int32, plane: intended, default: 9000 }
      weight: { type: float64, plane: intended, required: true }
      enabled: { type: bool, plane: intended, required: true }
      role: { type: enum, values: [spine, leaf], plane: intended, required: true }
      prefix: { type: cidr, plane: intended, required: true }
      auth_ref: { type: secret_ref, schemes: [vault, sops], plane: intended, required: true }
      tags: { type: list<string>, plane: intended, required: true }
      oper_note: { type: string, plane: observed }
  - name: Port
    fields:
      node_id: { type: entity_ref, target_kind: BGPNode, plane: intended, required: true }
      index: { type: int32, plane: intended, required: true }
      label: { type: string, plane: intended, required: true }
blueprints:
  - id: bgp-node-kit
    root_kind: BGPNode
    params:
      i: int32
      ip: string
      asn: int64
      weight: float64
      enabled: bool
      role: enum
      prefix: cidr
      auth_ref: secret_ref
      tags: list<string>
    emit:
      - alias: node
        kind: BGPNode
        intended:
          name: "node-$params.i-$params.ip"
          asn: "$params.asn"
          weight: "${params.weight}"
          enabled: "$params.enabled"
          role: "$params.role"
          prefix: "$params.prefix"
          auth_ref: "$params.auth_ref"
          tags: "$params.tags"
      - repeat: { var: p, from: 1, to: 2 }
        kind: Port
        intended:
          node_id: "${ref.node}"
          index: "$p"
          label: "p$p-$params.ip-${params.i}"
`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pack.yaml"), []byte(packYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	if rep, err := LintPath(dir, LintOptions{}); err != nil || rep.Status != "pass" {
		t.Fatalf("expected clean lint, err=%v rep=%+v", err, rep)
	}

	descs, err := ExtractPackBlueprints(dir)
	if err != nil || len(descs) != 1 {
		t.Fatalf("ExtractPackBlueprints: err=%v descs=%+v", err, descs)
	}
	for _, p := range descs[0].Params {
		if p.Name == "auth_ref" && !slices.Equal(p.Schemes, []string{"vault", "sops"}) {
			t.Fatalf("expected auth_ref schemes [vault sops], got %+v", p)
		}
		if p.Name == "role" && !slices.Equal(p.Values, []string{"spine", "leaf"}) {
			t.Fatalf("expected role values [spine leaf], got %+v", p)
		}
	}

	validParams := func() map[string]any {
		return map[string]any{
			"i":        7,
			"ip":       "10.0.0.7",
			"asn":      int64(65001),
			"weight":   1.75,
			"enabled":  true,
			"role":     "spine",
			"prefix":   "10.0.0.0/24",
			"auth_ref": "vault://neteng/bgp-key",
			"tags":     []any{"prod", "core"},
		}
	}

	res, err := ExpandPackBlueprint(dir, BlueprintExpandRequest{
		BlueprintID: "bgp-node-kit",
		Params:      validParams(),
	})
	if err != nil {
		t.Fatalf("ExpandPackBlueprint valid: %v", err)
	}
	if len(res.Entities) != 3 {
		t.Fatalf("expected 3 entities, got %d", len(res.Entities))
	}
	nf := res.Entities[0].Fields
	if nf["name"] != "node-7-10.0.0.7" {
		t.Fatalf("boundary param interpolation corrupted $params.ip: %v", nf["name"])
	}
	if asn, ok := nf["asn"].(int64); !ok || asn != 65001 {
		t.Fatalf("expected int64(65001), got %T %v", nf["asn"], nf["asn"])
	}
	if mtu, ok := nf["mtu"].(int64); !ok || mtu != 9000 {
		t.Fatalf("expected default mtu int64(9000), got %T %v", nf["mtu"], nf["mtu"])
	}
	if w, ok := nf["weight"].(float64); !ok || w != 1.75 {
		t.Fatalf("expected float64(1.75), got %T %v", nf["weight"], nf["weight"])
	}
	if en, ok := nf["enabled"].(bool); !ok || !en {
		t.Fatalf("expected bool(true), got %T %v", nf["enabled"], nf["enabled"])
	}
	if tags, ok := nf["tags"].([]string); !ok || !slices.Equal(tags, []string{"prod", "core"}) {
		t.Fatalf("expected []string{prod, core}, got %T %v", nf["tags"], nf["tags"])
	}
	if _, hasObs := nf["oper_note"]; hasObs {
		t.Fatalf("observed field must not be present on intended mutation: %+v", nf)
	}

	// Verify repeat variable $p did not corrupt $params.ip and typed int32 standalone $p produced int64.
	if idx1, ok := res.Entities[1].Fields["index"].(int64); !ok || idx1 != 1 {
		t.Fatalf("expected port 1 index int64(1), got %T %v", res.Entities[1].Fields["index"], res.Entities[1].Fields["index"])
	}
	if res.Entities[1].Fields["label"] != "p1-10.0.0.7-7" || res.Entities[2].Fields["label"] != "p2-10.0.0.7-7" {
		t.Fatalf("unexpected port labels: %v, %v", res.Entities[1].Fields["label"], res.Entities[2].Fields["label"])
	}

	// Direct boundary check: $i must never corrupt $ip in interpolateBlueprintString.
	if _, bErr := interpolateBlueprintString("et-0/0/$i/$ip", nil, nil, true, "i", 1); bErr == nil || !strings.Contains(bErr.Error(), "UNKNOWN_BLUEPRINT_VAR") {
		t.Fatalf("expected unbound $ip to be rejected rather than corrupted by $i, got err=%v", bErr)
	}

	negCases := []struct {
		name    string
		mutate  func(m map[string]any)
		bpID    string
		wantSub string
	}{
		{
			name:    "unknown_blueprint_id",
			bpID:    "does-not-exist",
			mutate:  func(map[string]any) {},
			wantSub: "UNKNOWN_BLUEPRINT",
		},
		{
			name: "missing_param",
			mutate: func(m map[string]any) {
				delete(m, "asn")
			},
			wantSub: "MISSING_BLUEPRINT_PARAM",
		},
		{
			name: "extra_undeclared_param",
			mutate: func(m map[string]any) {
				m["surprise"] = "x"
			},
			wantSub: "UNKNOWN_BLUEPRINT_PARAM",
		},
		{
			name: "plaintext_secret_ref_rejected",
			mutate: func(m map[string]any) {
				m["auth_ref"] = "plaintext-secret-value"
			},
			wantSub: "INVALID_SECRET_REF",
		},
		{
			name: "disallowed_secret_ref_scheme_rejected",
			mutate: func(m map[string]any) {
				// auth_ref field allows only [vault, sops], so env:// must be rejected!
				m["auth_ref"] = "env://BGP_KEY"
			},
			wantSub: "INVALID_SECRET_REF",
		},
		{
			name: "invalid_enum_value",
			mutate: func(m map[string]any) {
				m["role"] = "core"
			},
			wantSub: "INVALID_ENUM_VALUE",
		},
		{
			name: "invalid_cidr",
			mutate: func(m map[string]any) {
				m["prefix"] = "not-a-cidr"
			},
			wantSub: "INVALID_BLUEPRINT_PARAM",
		},
		{
			name: "int32_overflow",
			mutate: func(m map[string]any) {
				m["i"] = int64(math.MaxInt32) + 10
			},
			wantSub: "INVALID_BLUEPRINT_PARAM",
		},
	}

	for _, tc := range negCases {
		t.Run(tc.name, func(t *testing.T) {
			p := validParams()
			tc.mutate(p)
			id := tc.bpID
			if id == "" {
				id = "bgp-node-kit"
			}
			_, err := ExpandPackBlueprint(dir, BlueprintExpandRequest{BlueprintID: id, Params: p})
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("expected error containing %q, got %v", tc.wantSub, err)
			}
		})
	}
}

func TestPG_RunPackTest_BlueprintFixtures(t *testing.T) {
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	packYAML := `api_version: marrow.pack/v1
id: net.rackbp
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
    constraints:
      - id: device_hostname_unique
        primitive: unique_tuple
        enforcement: write_time_invariant
        scope: []
        fields: [hostname]
        null_semantics: nulls_not_distinct
  - name: RackUnitAllocation
    fields:
      rack_id: { type: entity_ref, target_kind: Rack, plane: intended, required: true }
      device_id: { type: entity_ref, target_kind: Device, plane: intended, required: true }
      face: { type: enum, values: [front, rear], plane: intended, required: true, default: "front" }
      u_span: { type: int4range, plane: intended, required: true }
    constraints:
      - id: rack_u_no_overlap
        primitive: range_non_overlap
        enforcement: write_time_invariant
        scope: [rack_id, face]
        field: u_span
        operator: "&&"
  - name: Interface
    fields:
      device_id: { type: entity_ref, target_kind: Device, plane: intended, required: true }
      name: { type: string, plane: intended, required: true }
blueprints:
  - id: switch-8p
    root_kind: Device
    params: { rack_id: entity_ref, hostname: string, u_span: int4range }
    emit:
      - { alias: dev, kind: Device, intended: { hostname: "$params.hostname" } }
      - { alias: u_alloc, kind: RackUnitAllocation, intended: { rack_id: "$params.rack_id", u_span: "$params.u_span", device_id: "$ref.dev" } }
      - { repeat: { var: i, from: 1, to: 8 }, kind: Interface, intended: { device_id: "$ref.dev", name: "et-0/0/$i" } }
`

	goodFixtures := `valid_entities:
  - kind: Rack
    entity_id: "01950000-0000-7000-8000-000000000301"
    fields: { name: "R01", u_height: 42 }
valid_blueprints:
  - blueprint_id: switch-8p
    params:
      rack_id: "01950000-0000-7000-8000-000000000301"
      hostname: "tor-01"
      u_span: "[1,3)"
  - blueprint_id: net.rackbp/switch-8p
    params:
      rack_id: "01950000-0000-7000-8000-000000000301"
      hostname: "tor-02"
      u_span: "[3,5)"
invalid_blueprints:
  - blueprint_id: switch-8p
    params:
      rack_id: "01950000-0000-7000-8000-000000000301"
      hostname: "tor-overlap"
      u_span: "[2,4)"
    expected_error_code: range_non_overlap
  - blueprint_id: switch-8p
    params:
      rack_id: "01950000-0000-7000-8000-000000000301"
      hostname: "tor-01"
      u_span: "[10,12)"
    expected_error_code: unique_tuple
  - blueprint_id: switch-8p
    params:
      rack_id: "01950000-0000-7000-8000-000000009999"
      hostname: "tor-orphan"
      u_span: "[20,22)"
    expected_error_code: missing_entity_ref
  - blueprint_id: switch-8p
    params:
      rack_id: "01950000-0000-7000-8000-000000000301"
      hostname: "tor-missing-span"
    expected_error_code: MISSING_BLUEPRINT_PARAM
`
	goodDir := writeTempPack(t, packYAML, goodFixtures)
	rep, err := RunPackTest(ctx, goodDir, PackTestOptions{DSN: dsn})
	if err != nil {
		t.Fatalf("RunPackTest(valid blueprint fixtures) err: %v", err)
	}
	if rep.Status != "pass" || len(rep.Diagnostics) != 0 {
		t.Fatalf("expected blueprint fixtures to pass, got %+v", rep)
	}

	badFixtures := `valid_entities:
  - kind: Rack
    entity_id: "01950000-0000-7000-8000-000000000401"
    fields: { name: "R02", u_height: 42 }
valid_blueprints:
  - blueprint_id: switch-8p
    params:
      rack_id: "01950000-0000-7000-8000-000000009999"
      hostname: "tor-broken"
      u_span: "[1,3)"
invalid_blueprints:
  - blueprint_id: switch-8p
    params:
      rack_id: "01950000-0000-7000-8000-000000000401"
      hostname: "tor-accepted"
      u_span: "[1,3)"
    expected_error_code: range_non_overlap
  - blueprint_id: switch-8p
    params:
      rack_id: "01950000-0000-7000-8000-000000009999"
      hostname: "tor-wrong-code"
      u_span: "[5,7)"
    expected_error_code: RANGE_VIOLATION
`
	badDir := writeTempPack(t, packYAML, badFixtures)
	badRep, err := RunPackTest(ctx, badDir, PackTestOptions{DSN: dsn})
	if err != nil {
		t.Fatalf("RunPackTest(bad blueprint fixtures) err: %v", err)
	}
	if badRep.Status != "fail" ||
		!hasDiagCode(badRep, "FIXTURE_VALID_BLUEPRINT_FAILED") ||
		!hasDiagCode(badRep, "FIXTURE_INVALID_BLUEPRINT_ACCEPTED") ||
		!hasDiagCode(badRep, "FIXTURE_ERROR_CODE_MISMATCH") {
		t.Fatalf("expected all 3 blueprint fixture failure diagnostics, got %+v", badRep)
	}
}
