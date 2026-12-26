package schema

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func hasDiagCode(report LintReport, code string) bool {
	for _, d := range report.Diagnostics {
		if d.Code == code {
			return true
		}
	}
	return false
}

func TestLintNetCoreValidAndLatency(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata", "packs", "net-core-valid")
	rep, err := LintPath(dir, LintOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != "pass" || len(rep.Diagnostics) > 0 {
		t.Fatalf("expected valid pack pass, got %+v", rep.Diagnostics)
	}
	if rep.ElapsedMs >= 200 {
		t.Fatalf("lint exceeded 200 ms budget: %d ms", rep.ElapsedMs)
	}
}

func TestValidatePack_NegativeCases(t *testing.T) {
	base := `
api_version: marrow.pack/v1
id: net.bad
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Rack
    fields:
      name: { type: string, plane: intended, required: true }
      u_height: { type: int32, plane: intended, required: true }
  - name: Alloc
    fields:
      rack_id: { type: entity_ref, target_kind: "net.bad.Rack", plane: intended, required: true }
      u_span: { type: int4range, plane: intended, required: true }
`

	tests := []struct {
		name     string
		raw      string
		wantCode string
	}{
		{
			name: "seventh_illegal_ui_hint_key",
			raw: base + `
    ui_hints:
      display_field: u_span
      list_columns: [rack_id]
      custom_script: "alert(1)"
`,
			wantCode: "UNKNOWN_UI_HINT_KEY",
		},
		{
			name: "unknown_manifest_field",
			raw: base + `
extra_field: true
`,
			wantCode: "MANIFEST_UNKNOWN_FIELD",
		},
		{
			name: "yaml_alias_bomb",
			raw: `
api_version: marrow.pack/v1
a: &a ["x", "x"]
b: &b [*a, *a]
c: &c [*b, *b]
d: &d [*c, *c]
e: &e [*d, *d]
f: &f [*e, *e]
g: &g [*f, *f]
h: &h [*g, *g]
i: &i [*h, *h]
j: &j [*i, *i]
`,
			wantCode: "YAML_ALIAS_BOMB",
		},
		{
			name: "blueprint_fanout_over_256",
			raw: base + `
blueprints:
  - id: huge-chassis
    root_kind: net.bad.Rack
    emit:
      - { alias: r, kind: net.bad.Rack, intended: { name: "r1" } }
      - { repeat: { var: i, from: 1, to: 256 }, kind: net.bad.Alloc, intended: { rack_id: "$ref.r" } }
`,
			wantCode: "BLUEPRINT_FANOUT_EXCEEDED",
		},
		{
			name: "missing_reverse_dependencies",
			raw: base + `
extensions:
  cel_gates:
    - id: g1
      enforcement: pre_merge_gate
      applies_to_kinds: ["net.bad.Alloc"]
      max_cost_units: 2000
      expression: "self.intended.u_span.upper <= ref(self.intended.rack_id).intended.u_height"
`,
			wantCode: "CONSTRAINT_BUDGET_EXCEEDED",
		},
		{
			name: "wrong_reverse_dependencies_field",
			raw: base + `
extensions:
  cel_gates:
    - id: g1
      enforcement: pre_merge_gate
      applies_to_kinds: ["net.bad.Alloc"]
      reverse_dependencies:
        - { kind: "net.bad.Rack", field: "name", join_via: "field:rack_id", max_affected_rows: 100 }
      max_cost_units: 2000
      expression: "self.intended.u_span.upper <= ref(self.intended.rack_id).intended.u_height"
`,
			wantCode: "CONSTRAINT_BUDGET_EXCEEDED",
		},
		{
			name: "unknown_relation_in_cel",
			raw: base + `
extensions:
  cel_gates:
    - id: g2
      enforcement: pre_merge_gate
      applies_to_kinds: ["net.bad.Alloc"]
      reverse_dependencies:
        - { kind: "net.bad.Rack", field: "u_height", join_via: "relation:ghost_rel", max_affected_rows: 100 }
      max_cost_units: 2000
      expression: "size(incoming(self.intended.rack_id, 'ghost_rel', 10)) <= 5"
`,
			wantCode: "UNKNOWN_REFERENCE_TARGET",
		},
		{
			name: "unbounded_cel_cost",
			raw: base + `
relation_kinds:
  - name: link
    from_kinds: ["net.bad.Rack"]
    to_kinds: ["net.bad.Rack"]
    plane: intended
extensions:
  cel_gates:
    - id: g3
      enforcement: pre_merge_gate
      applies_to_kinds: ["net.bad.Rack"]
      reverse_dependencies:
        - { kind: "net.bad.Rack", field: "u_height", join_via: "relation:link", max_affected_rows: 100 }
      max_cost_units: 10000
      expression: "incoming(self.intended.name, 'link', 200).all(a, outgoing(self.intended.name, 'link', 200).all(b, a != b))"
`,
			wantCode: "CONSTRAINT_BUDGET_EXCEEDED",
		},
		{
			name: "plaintext_secret_default_on_password",
			raw: `
api_version: marrow.pack/v1
id: net.bad
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Cred
    fields:
      admin_password: { type: string, plane: intended, default: "hunter2" }
`,
			wantCode: "PLAINTEXT_SECRET_DEFAULT",
		},
		{
			name: "disallowed_secret_ref_scheme",
			raw: `
api_version: marrow.pack/v1
id: net.bad
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Cred
    fields:
      bgp_key: { type: secret_ref, plane: intended, schemes: [http] }
`,
			wantCode: "INVALID_SECRET_REF_SCHEME",
		},
		{
			name: "non_secret_token_int_fields_pass",
			raw: `
api_version: marrow.pack/v1
id: net.ok
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Shaper
    fields:
      token_bucket_burst: { type: int32, plane: intended, default: 64 }
      max_tokens: { type: int32, plane: intended, default: 128 }
`,
			wantCode: "",
		},
		{
			name: "invalid_range_constraint_operator",
			raw: base + `
    constraints:
      - id: bad_rng
        primitive: range_non_overlap
        enforcement: write_time_invariant
        scope: [rack_id]
        field: u_span
        operator: "="
`,
			wantCode: "INVALID_CONSTRAINT_BINDING",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			diags := lintPackBytes("pack.yaml", []byte(tc.raw))
			rep := LintReport{Diagnostics: diags}
			if tc.wantCode == "" {
				if len(diags) > 0 {
					t.Fatalf("expected 0 diagnostics, got %+v", diags)
				}
				return
			}
			if !hasDiagCode(rep, tc.wantCode) {
				t.Fatalf("expected %s, got %+v", tc.wantCode, diags)
			}
		})
	}
}

func TestValidateMigration_SignaturesAndObserved(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	body := `api_version: marrow.migration/v1
pack_id: net.core
from_version: "1.0.0"
to_version: "2.0.0"
rules:
  - { target: "Endpoint.mtu", plane: intended, op: clamp_range, min: 1500, max: 9000 }
`
	digest, err := CanonicalMigrationDigestYAML([]byte(body))
	if err != nil {
		t.Fatal(err)
	}

	var m migrationBundle
	if diags := decodeYAMLStrict("mig.yaml", []byte(body), &m, false); len(diags) > 0 {
		t.Fatal(diags)
	}
	payload, _, err := canonicalMigrationPayload(&m)
	if err != nil {
		t.Fatal(err)
	}
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, payload))

	signedYAML := body + "signature:\n  alg: ed25519\n  key_id: k1\n  digest: \"" + digest + "\"\n  sig: \"" + sig + "\"\n"

	t.Run("valid_signed_passes_with_pubkey", func(t *testing.T) {
		diags := lintMigrationBytes("mig.yaml", []byte(signedYAML), LintOptions{PubKeys: map[string]ed25519.PublicKey{"k1": pub}})
		if len(diags) > 0 {
			t.Fatalf("unexpected diagnostics: %+v", diags)
		}
	})

	t.Run("unsigned_clamp_range_fails", func(t *testing.T) {
		diags := lintMigrationBytes("mig.yaml", []byte(body), LintOptions{})
		if !hasDiagCode(LintReport{Diagnostics: diags}, "UNSIGNED_MIGRATION_RULE") {
			t.Fatalf("expected UNSIGNED_MIGRATION_RULE, got %+v", diags)
		}
	})

	t.Run("digest_mismatch_fails", func(t *testing.T) {
		fakeSum := sha256.Sum256([]byte("tampered"))
		bad := strings.Replace(signedYAML, digest, "sha256:"+hex.EncodeToString(fakeSum[:]), 1)
		diags := lintMigrationBytes("mig.yaml", []byte(bad), LintOptions{})
		if !hasDiagCode(LintReport{Diagnostics: diags}, "MIGRATION_DIGEST_MISMATCH") {
			t.Fatalf("expected MIGRATION_DIGEST_MISMATCH, got %+v", diags)
		}
	})

	t.Run("wrong_pubkey_fails", func(t *testing.T) {
		diags := lintMigrationBytes("mig.yaml", []byte(signedYAML), LintOptions{PubKeys: map[string]ed25519.PublicKey{"k1": otherPub}})
		if !hasDiagCode(LintReport{Diagnostics: diags}, "MIGRATION_SIGNATURE_INVALID") {
			t.Fatalf("expected MIGRATION_SIGNATURE_INVALID, got %+v", diags)
		}
	})

	t.Run("require_pubkeys_nil_fails_closed", func(t *testing.T) {
		diags := lintMigrationBytes("mig.yaml", []byte(signedYAML), LintOptions{RequirePubKeys: true})
		if !hasDiagCode(LintReport{Diagnostics: diags}, "MIGRATION_SIGNATURE_INVALID") {
			t.Fatalf("expected MIGRATION_SIGNATURE_INVALID, got %+v", diags)
		}
	})

	t.Run("require_pubkeys_empty_fails_closed", func(t *testing.T) {
		diags := lintMigrationBytes("mig.yaml", []byte(signedYAML), LintOptions{PubKeys: map[string]ed25519.PublicKey{}, RequirePubKeys: true})
		if !hasDiagCode(LintReport{Diagnostics: diags}, "MIGRATION_SIGNATURE_INVALID") {
			t.Fatalf("expected MIGRATION_SIGNATURE_INVALID, got %+v", diags)
		}
	})

	t.Run("observed_plane_mutation_fails", func(t *testing.T) {
		obs := strings.Replace(body, "plane: intended", "plane: observed", 1)
		diags := lintMigrationBytes("mig.yaml", []byte(obs), LintOptions{})
		if !hasDiagCode(LintReport{Diagnostics: diags}, "OBSERVED_PLANE_MUTATION_FORBIDDEN") {
			t.Fatalf("expected OBSERVED_PLANE_MUTATION_FORBIDDEN, got %+v", diags)
		}
	})

	t.Run("yaml_size_limit_exceeded", func(t *testing.T) {
		huge := []byte(strings.Repeat("a", maxYAMLBytes+10))
		diags := lintPackBytes("big.yaml", huge)
		if !hasDiagCode(LintReport{Diagnostics: diags}, "YAML_SIZE_LIMIT_EXCEEDED") {
			t.Fatalf("expected YAML_SIZE_LIMIT_EXCEEDED, got %+v", diags)
		}
	})
}

func TestValidatePack_FieldSensitivityAndExtract(t *testing.T) {
	validPack := `
api_version: marrow.pack/v1
id: sec.core
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Contact
    fields:
      display_name: { type: string, plane: intended }
      public_tag: { type: string, plane: intended, sensitivity: public }
      team_note: { type: string, plane: intended, sensitivity: internal }
      secret_code: { type: string, plane: intended, sensitivity: confidential }
      email: { type: string, plane: intended, sensitivity: pii }
`
	if diags := lintPackBytes("pack.yaml", []byte(validPack)); len(diags) != 0 {
		t.Fatalf("expected valid sensitivities to pass, got %+v", diags)
	}

	invalidPack := strings.Replace(validPack, "sensitivity: pii", "sensitivity: top_secret", 1)
	if diags := lintPackBytes("pack.yaml", []byte(invalidPack)); !hasDiagCode(LintReport{Diagnostics: diags}, "INVALID_FIELD_SENSITIVITY") {
		t.Fatalf("expected INVALID_FIELD_SENSITIVITY, got %+v", diags)
	}

	dir := t.TempDir()
	packPath := filepath.Join(dir, "pack.yaml")
	if err := os.WriteFile(packPath, []byte(validPack), 0o600); err != nil {
		t.Fatal(err)
	}
	kinds, _, err := ExtractPackDescriptors(dir)
	if err != nil {
		t.Fatalf("ExtractPackDescriptors: %v", err)
	}
	if len(kinds) != 1 {
		t.Fatalf("expected 1 kind, got %d", len(kinds))
	}
	gotDesc := map[string]string{}
	for _, f := range kinds[0].Fields {
		gotDesc[f.Name] = f.Sensitivity
	}
	wantDesc := map[string]string{
		"display_name": "public",
		"public_tag":   "public",
		"team_note":    "internal",
		"secret_code":  "confidential",
		"email":        "pii",
	}
	for k, want := range wantDesc {
		if gotDesc[k] != want {
			t.Fatalf("descriptor sensitivity[%s] = %q, want %q", k, gotDesc[k], want)
		}
	}

	sensMap, err := ExtractPackFieldSensitivity(dir)
	if err != nil {
		t.Fatalf("ExtractPackFieldSensitivity: %v", err)
	}
	gotMap := sensMap["sec.core.Contact"]
	if len(gotMap) != 3 || gotMap["team_note"] != "internal" || gotMap["secret_code"] != "confidential" || gotMap["email"] != "pii" {
		t.Fatalf("ExtractPackFieldSensitivity mismatch: %+v", sensMap)
	}
}
