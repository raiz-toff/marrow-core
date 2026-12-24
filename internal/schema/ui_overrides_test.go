package schema

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadThemeOverrideValidAndRejections(t *testing.T) {
	valid := []byte(`color_scheme: dark
density: compact
tokens:
  --marrow-bg-canvas: "#09090b"
  --marrow-bg-surface: "#18181b"
  --marrow-fg-primary: "#f4f4f5"
  --marrow-fg-muted: "#a1a1aa"
  --marrow-border-default: "#27272a"
  --marrow-accent: "#60a5fa"
  --marrow-status-ok: "#4ade80"
  --marrow-status-drift: "#fbbf24"
  --marrow-status-error: "#f87171"
  --marrow-radius-sm: "3px"
  --marrow-radius-md: "24px"
  --marrow-font-sans: "Inter, ui-sans-serif, system-ui"
  --marrow-font-mono: "JetBrains Mono, ui-monospace, monospace"
`)
	got, diags := LoadThemeOverride(valid)
	if len(diags) != 0 || got.ColorScheme != "dark" || got.Density != "compact" || len(got.Tokens) != 13 {
		t.Fatalf("expected valid theme override, got %+v diags=%+v", got, diags)
	}

	if empty, diags := LoadThemeOverride([]byte("  \n")); len(diags) != 0 || len(empty.Tokens) != 0 {
		t.Fatalf("expected empty theme override, got %+v diags=%+v", empty, diags)
	}
	if def, diags := LoadThemeOverride([]byte("density: default\n")); len(diags) != 0 || def.Density != "default" {
		t.Fatalf("expected default density to pass, got %+v diags=%+v", def, diags)
	}
	borderOnly := []byte(`tokens:
  --marrow-border-default: "#e4e4e7"
dark_tokens:
  --marrow-border-default: "#1f1f23"
`)
	if _, diags := LoadThemeOverride(borderOnly); len(diags) != 0 {
		t.Fatalf("decorative border-default must not fail 4.5:1 contrast check, got %+v", diags)
	}
	validBoth := []byte(`color_scheme: light
density: default
tokens:
  --marrow-bg-canvas: "#f4f4f5"
  --marrow-bg-surface: "#ffffff"
  --marrow-fg-primary: "#09090b"
dark_tokens:
  --marrow-bg-canvas: "#09090b"
  --marrow-bg-surface: "#18181b"
  --marrow-fg-primary: "#f4f4f5"
`)
	if _, diags := LoadThemeOverride(validBoth); len(diags) != 0 {
		t.Fatalf("expected valid light+dark theme override, got %+v", diags)
	}

	cases := []struct {
		name string
		raw  string
		code string
	}{
		{"bad_scheme", "color_scheme: neon\n", "THEME_INVALID_COLOR_SCHEME"},
		{"bad_density", "density: spacious\n", "THEME_INVALID_DENSITY"},
		{"comfortable_rejected", "density: comfortable\n", "THEME_INVALID_DENSITY"},
		{"light_fg_contrast_fail", "tokens:\n  --marrow-fg-muted: \"#d4d4d8\"\n", "THEME_CONTRAST_VIOLATION"},
		{"light_bg_contrast_fail", "tokens:\n  --marrow-bg-canvas: \"#09090b\"\n", "THEME_CONTRAST_VIOLATION"},
		{"light_status_contrast_fail", "tokens:\n  --marrow-status-drift: \"#fde047\"\n", "THEME_CONTRAST_VIOLATION"},
		{"dark_tokens_contrast_fail", "dark_tokens:\n  --marrow-fg-primary: \"#27272a\"\n", "THEME_CONTRAST_VIOLATION"},
		{"dark_scheme_fg_contrast_fail", "color_scheme: dark\ntokens:\n  --marrow-accent: \"#1e293b\"\n", "THEME_CONTRAST_VIOLATION"},
		{"dark_unknown_token", "dark_tokens:\n  --marrow-evil: \"#ffffff\"\n", "THEME_UNKNOWN_TOKEN"},
		{"unknown_token", "tokens:\n  --marrow-evil: \"#ffffff\"\n", "THEME_UNKNOWN_TOKEN"},
		{"font_url_inject", "tokens:\n  --marrow-font-sans: \"url(https://evil)\"\n", "THEME_INVALID_TOKEN_VALUE"},
		{"font_semicolon", "tokens:\n  --marrow-font-mono: \"monospace; color: red\"\n", "THEME_INVALID_TOKEN_VALUE"},
		{"font_style_break", "tokens:\n  --marrow-font-sans: \"</style><script>\"\n", "THEME_INVALID_TOKEN_VALUE"},
		{"invalid_hex", "tokens:\n  --marrow-accent: \"#xyz123\"\n", "THEME_INVALID_TOKEN_VALUE"},
		{"short_hex", "tokens:\n  --marrow-accent: \"#fff\"\n", "THEME_INVALID_TOKEN_VALUE"},
		{"radius_gt_24", "tokens:\n  --marrow-radius-md: \"25px\"\n", "THEME_INVALID_TOKEN_VALUE"},
		{"unknown_field", "extra_key: true\n", "MANIFEST_UNKNOWN_FIELD"},
		{"yaml_bomb", "tokens:\n  a: &a [x, x]\n  b: &b [*a, *a]\n  c: &c [*b, *b]\n  d: &d [*c, *c]\n  e: &e [*d, *d]\n  f: &f [*e, *e]\n  g: &g [*f, *f]\n  h: &h [*g, *g]\n  i: &i [*h, *h]\n  j: &j [*i, *i]\n", "YAML_ALIAS_BOMB"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, diags := LoadThemeOverride([]byte(tc.raw))
			found := false
			for _, d := range diags {
				if d.Code == tc.code {
					found = true
				}
			}
			if !found {
				t.Fatalf("%s: want code %s, got %+v", tc.name, tc.code, diags)
			}
		})
	}
}

func TestLoadViewsOverrideValidAndRejections(t *testing.T) {
	valid := []byte(`kinds:
  device:
    list_columns: [name, role, site]
    field_sections: [identity, location]
    default_sort:
      field: name
      dir: asc
    default_plugin: "org/my-view"
`)
	got, diags := LoadViewsOverride(valid)
	if len(diags) != 0 || got.Kinds["device"].DefaultPlugin != "org/my-view" {
		t.Fatalf("expected valid views override, got %+v diags=%+v", got, diags)
	}

	cases := []struct {
		name string
		raw  string
		code string
	}{
		{"bad_default_plugin", "kinds:\n  device:\n    default_plugin: \"a/b/c\"\n", "VIEWS_INVALID_DEFAULT_PLUGIN"},
		{"too_many_columns", "kinds:\n  device:\n    list_columns: [c1, c2, c3, c4, c5, c6, c7, c8, c9]\n", "VIEWS_TOO_MANY_COLUMNS"},
		{"empty_column", "kinds:\n  device:\n    list_columns: [\"  \"]\n", "VIEWS_INVALID_COLUMN"},
		{"bad_sort_dir", "kinds:\n  device:\n    default_sort:\n      field: name\n      dir: sideways\n", "VIEWS_INVALID_SORT"},
		{"empty_sort_field", "kinds:\n  device:\n    default_sort:\n      field: \"\"\n      dir: desc\n", "VIEWS_INVALID_SORT"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, diags := LoadViewsOverride([]byte(tc.raw))
			found := false
			for _, d := range diags {
				if d.Code == tc.code {
					found = true
				}
			}
			if !found {
				t.Fatalf("%s: want code %s, got %+v", tc.name, tc.code, diags)
			}
		})
	}
}

func TestPeekPackHeaderAndSymlinkEscape(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "pack.yaml"), `api_version: marrow.pack/v1
id: net.core
version: 2.1.0
disabled: true
unknown_future_key: { nested: [1, 2, 3] }
`)
	id, ver, dis, err := PeekPackHeader(dir)
	if err != nil || id != "net.core" || ver != "2.1.0" || !dis {
		t.Fatalf("unexpected header: id=%q ver=%q dis=%v err=%v", id, ver, dis, err)
	}
	id, ver, dis, err = PeekPackHeader(filepath.Join(dir, "pack.yaml"))
	if err != nil || id != "net.core" || ver != "2.1.0" || !dis {
		t.Fatalf("unexpected file header: id=%q ver=%q dis=%v err=%v", id, ver, dis, err)
	}

	outside := filepath.Join(t.TempDir(), "pack.yaml")
	writeFile(t, outside, "id: evil.pack\nversion: 1.0.0\n")
	symDir := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(symDir, "pack.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := PeekPackHeader(symDir); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink escape error, got %v", err)
	}

	symTarget := filepath.Join(t.TempDir(), "link-pack")
	if err := os.Symlink(filepath.Dir(outside), symTarget); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := PeekPackHeader(symTarget); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected dir symlink escape error, got %v", err)
	}

	bigDir := t.TempDir()
	writeFile(t, filepath.Join(bigDir, "pack.yaml"), strings.Repeat("x", maxYAMLBytes+1))
	if _, _, _, err := PeekPackHeader(bigDir); err == nil {
		t.Fatal("expected size cap error")
	}
}

func TestExtractPackFieldPolicy(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "pack.yaml"), `api_version: marrow.pack/v1
id: net.core
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Device
    fields:
      name:
        type: string
        plane: intended
        field_owner: human:netops
      api_secret:
        type: secret_ref
        plane: intended
        schemes: [vault]
      status:
        type: string
        plane: paired
        owners:
          intended: human:netops
          observed: collector:snmp
`)
	secrets, planes, owners, err := ExtractPackFieldPolicy(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	const kindID = "net.core.Device"
	if len(secrets[kindID]) != 1 || secrets[kindID][0] != "api_secret" {
		t.Fatalf("unexpected secrets: %+v", secrets)
	}
	if planes[kindID]["name"] != "intended" || planes[kindID]["status"] != "paired" {
		t.Fatalf("unexpected planes: %+v", planes)
	}
	if owners[kindID]["name"] != "human:netops" || owners[kindID]["status"] != "human:netops" {
		t.Fatalf("unexpected owners: %+v", owners)
	}
	badDir := t.TempDir()
	writeFile(t, filepath.Join(badDir, "pack.yaml"), "unknown_field: true\n")
	if _, _, _, err := ExtractPackFieldPolicy(badDir); err == nil {
		t.Fatal("expected error for unknown field")
	}
}

func writePackArchive(t *testing.T, archivePath, entryName, content string, useGzip bool, sym bool) {
	t.Helper()
	f, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var tw *tar.Writer
	if useGzip {
		gz := gzip.NewWriter(f)
		defer gz.Close()
		tw = tar.NewWriter(gz)
	} else {
		tw = tar.NewWriter(f)
	}
	defer tw.Close()
	if sym {
		if err := tw.WriteHeader(&tar.Header{Name: entryName, Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}); err != nil {
			t.Fatal(err)
		}
		return
	}
	b := []byte(content)
	if err := tw.WriteHeader(&tar.Header{Name: entryName, Mode: 0o644, Size: int64(len(b)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(b); err != nil {
		t.Fatal(err)
	}
}

func TestExtractPackPolicyRulesAndVerdictValidation(t *testing.T) {
	const packYAML = `api_version: marrow.pack/v1
id: net.core
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Device
    fields:
      mtu: { type: int32, plane: intended }
extensions:
  cel_gates:
    - id: gate_default
      enforcement: pre_merge_gate
      applies_to_kinds: [Device]
      max_cost_units: 100
      expression: "self.intended.mtu <= 9000"
    - id: gate_human
      enforcement: pre_merge_gate
      verdict: REQUIRE_HUMAN
      applies_to_kinds: [net.core.Device]
      max_cost_units: 100
      expression: "self.intended.mtu > 1500"
    - id: gate_deny
      enforcement: pre_merge_gate
      verdict: DENY
      applies_to_kinds: [Device]
      max_cost_units: 100
      expression: "self.intended.mtu < 64"
`
	check := func(t *testing.T, rules []CELPolicySpec) {
		t.Helper()
		if len(rules) != 3 {
			t.Fatalf("want 3 rules, got %+v", rules)
		}
		if rules[0].ID != "gate_default" || rules[0].TargetKind != "net.core.Device" || rules[0].Verdict != "ALLOW" {
			t.Fatalf("unexpected rule[0]: %+v", rules[0])
		}
		if rules[1].ID != "gate_human" || rules[1].TargetKind != "net.core.Device" || rules[1].Verdict != "REQUIRE_HUMAN" {
			t.Fatalf("unexpected rule[1]: %+v", rules[1])
		}
		if rules[2].ID != "gate_deny" || rules[2].TargetKind != "net.core.Device" || rules[2].Verdict != "DENY" {
			t.Fatalf("unexpected rule[2]: %+v", rules[2])
		}
	}

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "pack.yaml"), packYAML)
	rules, err := ExtractPackPolicyRules(dir)
	if err != nil {
		t.Fatalf("dir extract failed: %v", err)
	}
	check(t, rules)

	tarPath := filepath.Join(t.TempDir(), "pack.tar")
	writePackArchive(t, tarPath, "pack.yaml", packYAML, false, false)
	rules, err = ExtractPackPolicyRules(tarPath)
	if err != nil {
		t.Fatalf("tar extract failed: %v", err)
	}
	check(t, rules)

	tgzPath := filepath.Join(t.TempDir(), "pack.tar.gz")
	writePackArchive(t, tgzPath, "net-core/pack.yaml", packYAML, true, false)
	rules, err = ExtractPackPolicyRules(tgzPath)
	if err != nil {
		t.Fatalf("tgz extract failed: %v", err)
	}
	check(t, rules)

	symTar := filepath.Join(t.TempDir(), "sym.tar")
	writePackArchive(t, symTar, "pack.yaml", "", false, true)
	if _, err := ExtractPackPolicyRules(symTar); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink error for tar entry, got %v", err)
	}

	badVerdictDir := t.TempDir()
	writeFile(t, filepath.Join(badVerdictDir, "pack.yaml"), strings.Replace(packYAML, "verdict: DENY", "verdict: MAYBE", 1))
	rep, err := LintPath(badVerdictDir, LintOptions{})
	if err != nil || !hasDiagCode(rep, "INVALID_GATE_VERDICT") {
		t.Fatalf("expected INVALID_GATE_VERDICT, got err=%v diags=%+v", err, rep.Diagnostics)
	}

	noGatesDir := t.TempDir()
	writeFile(t, filepath.Join(noGatesDir, "pack.yaml"), "api_version: marrow.pack/v1\nid: net.empty\nversion: 1.0.0\nkernel_api_range: \">=1.0.0 <2.0.0\"\n")
	if got, err := ExtractPackPolicyRules(noGatesDir); err != nil || len(got) != 0 {
		t.Fatalf("expected no rules for pack without cel_gates, got %+v err=%v", got, err)
	}
}

func TestExtractPackDescriptors(t *testing.T) {
	const packYAML = `api_version: marrow.pack/v1
id: net.core
version: 1.2.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Device
    fields:
      hostname: { type: string, plane: intended, field_owner: human:netops, required: true }
      mtu:
        type: int32
        plane: paired
        owners: { intended: human:netops, observed: collector:snmp }
        intended_constraints: { required: true, range: [1280, 9216] }
        observed_constraint: warn_and_drift
      oper_status: { type: enum, values: [up, down], plane: observed, field_owner: collector:snmp }
      tenant_ref: { type: entity_ref, target_kind: "ext.org.Tenant", plane: intended }
      bgp_secret: { type: secret_ref, schemes: [vault], plane: intended }
    constraints:
      - id: device_hostname_uniq
        primitive: unique_tuple
        enforcement: write_time_invariant
        scope: []
        fields: [hostname]
    ui_hints:
      display_field: hostname
      list_columns: [hostname, mtu, oper_status]
      field_sections:
        - { label: "Identity", fields: [hostname, tenant_ref] }
        - { label: "Telemetry", fields: [mtu, oper_status] }
      status_mapping: { up: ok, down: error }
      unit_suffix: { mtu: "B" }
      default_sort: { field: hostname, dir: asc }
  - name: BgpSidecar
    fields:
      device_id: { type: entity_ref, target_kind: "Device", plane: intended, required: true }
      asn: { type: int64, plane: intended, required: true }
    constraints:
      - id: bgp_one_per_device
        primitive: unique_tuple
        enforcement: write_time_invariant
        scope: []
        fields: [device_id]
  - name: Interface
    fields:
      device_id: { type: entity_ref, target_kind: "Device", plane: intended, required: true }
      if_name: { type: string, plane: intended, required: true }
      vlan_span: { type: int4range, bounds: "[)", plane: intended }
    constraints:
      - id: if_scoped_uniq
        primitive: unique_tuple
        enforcement: write_time_invariant
        scope: [device_id]
        fields: [if_name]
      - id: if_vlan_no_overlap
        primitive: range_non_overlap
        enforcement: write_time_invariant
        scope: [device_id]
        field: vlan_span
relation_kinds:
  - name: peer_link
    from_kinds: [Device]
    to_kinds: [net.core.Device]
    cardinality: many_to_many
    cascade_delete: restrict
    plane: intended
    constraints:
      - id: peer_dag
        primitive: dag_acyclic
        enforcement: write_time_invariant
        scope: []
`
	verify := func(t *testing.T, kinds []KindDescriptor, rels []RelationDescriptor) {
		t.Helper()
		if len(kinds) != 3 || len(rels) != 1 {
			t.Fatalf("want 3 kinds and 1 relation, got kinds=%d rels=%d", len(kinds), len(rels))
		}
		dev := kinds[0]
		if dev.KindID != "net.core.Device" || dev.UIHints == nil {
			t.Fatalf("unexpected Device descriptor: %+v", dev)
		}
		h := dev.UIHints
		if h.DisplayField != "hostname" || len(h.ListColumns) != 3 || len(h.FieldSections) != 2 || h.StatusMapping["up"] != "ok" || h.UnitSuffix["mtu"] != "B" || h.DefaultSort == nil || h.DefaultSort.Field != "hostname" || h.DefaultSort.Dir != "asc" {
			t.Fatalf("6-key ui_hints mismatch: %+v", h)
		}
		byField := map[string]FieldDescriptor{}
		for _, f := range dev.Fields {
			byField[f.Name] = f
		}
		if byField["tenant_ref"].TargetKind != "ext.org.Tenant" {
			t.Fatalf("qualified target_kind altered: %+v", byField["tenant_ref"])
		}
		if byField["mtu"].Bounds == nil || byField["mtu"].Bounds[0] != 1280 || byField["mtu"].Bounds[1] != 9216 || !byField["mtu"].UntrustedObserved || !byField["mtu"].ObservedConstraint {
			t.Fatalf("mtu bounds/flags mismatch: %+v", byField["mtu"])
		}

		bgp := kinds[1]
		if bgp.KindID != "net.core.BgpSidecar" || len(bgp.Fields) != 2 {
			t.Fatalf("unexpected BgpSidecar: %+v", bgp)
		}
		for _, f := range bgp.Fields {
			if f.Name == "device_id" && f.TargetKind != "net.core.Device" {
				t.Fatalf("short target_kind not canonicalized: got %q, want net.core.Device", f.TargetKind)
			}
		}
		if len(bgp.Constraints) != 1 || len(bgp.Constraints[0].Scope) != 0 || len(bgp.Constraints[0].Fields) != 1 || bgp.Constraints[0].Fields[0] != "device_id" {
			t.Fatalf("expected unscoped 1-field unique_tuple on BgpSidecar, got %+v", bgp.Constraints)
		}

		iface := kinds[2]
		if len(iface.Constraints) != 2 || len(iface.Constraints[0].Scope) != 1 || iface.Constraints[0].Scope[0] != "device_id" || iface.Constraints[0].Fields[0] != "if_name" {
			t.Fatalf("expected scoped 1:N unique_tuple on Interface, got %+v", iface.Constraints)
		}
		if len(iface.Constraints[1].Fields) != 1 || iface.Constraints[1].Fields[0] != "vlan_span" {
			t.Fatalf("expected single-field range constraint normalized into Fields, got %+v", iface.Constraints[1])
		}

		if rels[0].Name != "peer_link" || rels[0].FromKind != "net.core.Device" || rels[0].ToKind != "net.core.Device" || !rels[0].DAGAcyclic {
			t.Fatalf("unexpected relation descriptor: %+v", rels[0])
		}
	}

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "pack.yaml"), packYAML)
	kinds, rels, err := ExtractPackDescriptors(dir)
	if err != nil {
		t.Fatalf("dir ExtractPackDescriptors failed: %v", err)
	}
	verify(t, kinds, rels)

	tgz := filepath.Join(t.TempDir(), "pack.tar.gz")
	writePackArchive(t, tgz, "net.core/pack.yaml", packYAML, true, false)
	kinds, rels, err = ExtractPackDescriptors(tgz)
	if err != nil {
		t.Fatalf("tgz ExtractPackDescriptors failed: %v", err)
	}
	verify(t, kinds, rels)

	symTar := filepath.Join(t.TempDir(), "sym.tar")
	writePackArchive(t, symTar, "pack.yaml", "", false, true)
	if _, _, err := ExtractPackDescriptors(symTar); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink tar error, got %v", err)
	}
}
