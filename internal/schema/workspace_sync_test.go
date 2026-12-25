package schema

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/marrow-nsot/marrow/internal/kernel"
)

func diagCodes(diags []Diagnostic) []string {
	out := make([]string, len(diags))
	for i, d := range diags {
		out[i] = d.Code
	}
	return out
}

func requireDiagCode(t *testing.T, diags []Diagnostic, code string) Diagnostic {
	t.Helper()
	for _, d := range diags {
		if d.Code == code {
			return d
		}
	}
	t.Fatalf("expected diagnostic %q in %+v", code, diags)
	return Diagnostic{}
}

func writeWorkspacePlugin(t *testing.T, pluginDir, id, version, tier, profile string, ops, kinds, planes, allowlist []string, clipboard bool, jsComment string) {
	t.Helper()
	bundleDir := filepath.Join(pluginDir, "dist")
	if tier == "declarative_worker" {
		writeFile(t, filepath.Join(bundleDir, "worker.js"), fmt.Sprintf("// %s\nself.onmessage = () => self.postMessage({ ok: true });\n", jsComment))
	} else {
		writeFile(t, filepath.Join(bundleDir, "index.html"), fmt.Sprintf("<!doctype html><html><head>%s</head><body><!-- %s --></body></html>", validMetaCSP, jsComment))
	}
	dig := computeBundleDigest(t, bundleDir)
	var b strings.Builder
	fmt.Fprintf(&b, "id: %s\nversion: %s\nsdk_protocol_range: \"^1.0\"\nentrypoint:\n  tier: %s\n", id, version, tier)
	if profile != "" {
		fmt.Fprintf(&b, "  profile: %s\n", profile)
	}
	fmt.Fprintf(&b, "  asset_bundle: \"dist\"\n  bundle_digest: %q\n", dig)
	if tier == "declarative_worker" {
		fmt.Fprintf(&b, "  index: \"worker.js\"\n  csp: \"default-src 'none'; script-src 'self'; connect-src 'none'; worker-src 'none'\"\nslots:\n  - slot_id: \"entity.badge\"\n")
	} else {
		sandbox := "allow-scripts allow-forms"
		if profile == "profile_1" {
			sandbox = "allow-scripts allow-forms allow-same-origin"
		}
		fmt.Fprintf(&b, "  index: \"index.html\"\n  sandbox: %q\nslots:\n  - slot_id: \"entity.tab\"\n    label: \"Tab\"\n    layout: { min_height_px: 200, max_height_px: 800, resizable: true }\n", sandbox)
	}
	if len(ops)+len(kinds)+len(planes) > 0 || clipboard {
		fmt.Fprintf(&b, "requested_capabilities:\n  operations: [%s]\n  schema_kinds: [%s]\n  planes: [%s]\n  clipboard_write: %v\n",
			quoteCSV(ops), quoteCSV(kinds), quoteCSV(planes), clipboard)
	}
	fmt.Fprintf(&b, "network_policy:\n  connect_allowlist: [%s]\n", quoteCSV(allowlist))
	writeFile(t, filepath.Join(pluginDir, "plugin.yaml"), b.String())
}

func quoteCSV(items []string) string {
	q := make([]string, len(items))
	for i, s := range items {
		q[i] = fmt.Sprintf("%q", s)
	}
	return strings.Join(q, ", ")
}

func noSysPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "no-sys")
}

func TestParseEd25519Keyring(t *testing.T) {
	pub1, priv1, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub2, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hex1 := hex.EncodeToString(pub1)
	b64Std2 := base64.StdEncoding.EncodeToString(pub2)
	b64URL2 := base64.RawURLEncoding.EncodeToString(pub2)

	validInputs := []struct {
		name string
		raw  string
		want int
	}{
		{"array_format", fmt.Sprintf(`[{"kid":"k1","public_key":%q},{"kid":"k2","public_key":%q}]`, hex1, b64Std2), 2},
		{"keys_envelope", fmt.Sprintf(`{"keys":[{"kid":"k1","public_key":%q}]}`, hex1), 1},
		{"kid_map_format", fmt.Sprintf(`{"k1":%q,"k2":%q}`, hex1, b64URL2), 2},
	}
	for _, tc := range validInputs {
		t.Run(tc.name, func(t *testing.T) {
			kr, pErr := ParseEd25519Keyring([]byte(tc.raw))
			if pErr != nil || len(kr) != tc.want || !bytes.Equal(kr["k1"], pub1) {
				t.Fatalf("unexpected result: err=%v kr=%v", pErr, kr)
			}
		})
	}

	invalidInputs := []struct {
		name string
		raw  []byte
	}{
		{"pem_private_key", []byte(fmt.Sprintf(`{"k1":%q,"note":"-----begin private key-----"}`, hex1))},
		{"ed25519_64_byte_priv", []byte(fmt.Sprintf(`{"k1":%q}`, hex.EncodeToString(priv1)))},
		{"private_key_field", []byte(fmt.Sprintf(`[{"kid":"k1","public_key":%q,"private_key":"aa"}]`, hex1))},
		{"privatekey_field", []byte(fmt.Sprintf(`[{"kid":"k1","public_key":%q,"PrivateKey":"aa"}]`, hex1))},
		{"priv_key_field", []byte(fmt.Sprintf(`[{"kid":"k1","public_key":%q,"priv_key":"aa"}]`, hex1))},
		{"secret_key_field", []byte(fmt.Sprintf(`[{"kid":"k1","public_key":%q,"secret_key":"aa"}]`, hex1))},
		{"seed_field", []byte(fmt.Sprintf(`{"keys":[{"kid":"k1","public_key":%q,"seed":"aa"}]}`, hex1))},
		{"jwk_d_with_kty", []byte(fmt.Sprintf(`[{"kid":"k1","public_key":%q,"kty":"OKP","d":"secret"}]`, hex1))},
		{"jwk_d_with_crv", []byte(fmt.Sprintf(`[{"kid":"k1","public_key":%q,"crv":"Ed25519","d":"secret"}]`, hex1))},
		{"missing_kid", []byte(fmt.Sprintf(`[{"kid":"  ","public_key":%q}]`, hex1))},
		{"empty_array", []byte(`[]`)},
		{"empty_object", []byte(`{}`)},
		{"extra_envelope_key", []byte(fmt.Sprintf(`{"keys":[{"kid":"k1","public_key":%q}],"extra":"x"}`, hex1))},
		{"oversized_1mib", append([]byte(`{"k1":"`), make([]byte, maxYAMLBytes+16)...)},
	}
	for _, tc := range invalidInputs {
		t.Run(tc.name, func(t *testing.T) {
			if kr, pErr := ParseEd25519Keyring(tc.raw); pErr == nil {
				t.Fatalf("expected error for %s, got %v", tc.name, kr)
			}
		})
	}
}

func TestResolveWorkspaceBundle_TopoSortSemVerReferencesAndEmptyWorkspace(t *testing.T) {
	noSys := filepath.Join(t.TempDir(), "nonexistent-system")

	// Safeguard #3: empty workspaceDir skips workspace layer cleanly (embedded-only).
	emptyBundle, diags, err := ResolveWorkspaceBundle("", noSys, nil)
	if err != nil || len(diags) != 0 {
		t.Fatalf("empty workspace failed: err=%v diags=%+v", err, diags)
	}
	if !slices.Equal(emptyBundle.Layers, []string{"embedded"}) || len(emptyBundle.PackOrder) != 0 || len(emptyBundle.Extensions) != 0 {
		t.Fatalf("unexpected empty bundle: %+v", emptyBundle)
	}

	// Topological sort: net.c -> net.b -> net.a produces [net.a, net.b, net.c], plus short target_kind canonicalization.
	ws := t.TempDir()
	writeFile(t, filepath.Join(ws, "packs", "net-a", "pack.yaml"), `
api_version: marrow.pack/v1
id: net.a
version: 1.2.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Site
    fields:
      name: { type: string, plane: intended, required: true }
`)
	writeFile(t, filepath.Join(ws, "packs", "net-b", "pack.yaml"), `
api_version: marrow.pack/v1
id: net.b
version: 2.1.0
kernel_api_range: ">=1.0.0 <2.0.0"
dependencies:
  - { id: net.a, version_range: "^1.1.0" }
schema_kinds:
  - name: Device
    fields:
      site_id: { type: entity_ref, target_kind: "net.a.Site", plane: intended, required: true }
  - name: Port
    fields:
      device_id: { type: entity_ref, target_kind: "Device", plane: intended, required: true }
`)
	writeFile(t, filepath.Join(ws, "packs", "net-c", "pack.yaml"), `
api_version: marrow.pack/v1
id: net.c
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
dependencies:
  - { id: net.b, version_range: "~2.1.0" }
schema_kinds:
  - name: Link
    fields:
      port_id: { type: entity_ref, target_kind: "net.b.Port", plane: intended, required: true }
`)

	bundle, diags, err := ResolveWorkspaceBundle(ws, noSys, nil)
	if err != nil || len(diags) != 0 {
		t.Fatalf("resolve topo bundle failed: err=%v diags=%+v", err, diags)
	}
	if !slices.Equal(bundle.Layers, []string{"workspace", "embedded"}) {
		t.Fatalf("unexpected layers: %v", bundle.Layers)
	}
	if !slices.Equal(bundle.PackOrder, []string{"net.a", "net.b", "net.c"}) {
		t.Fatalf("expected [net.a net.b net.c], got %v", bundle.PackOrder)
	}
	if !strings.HasPrefix(bundle.DDLPlan.BundleID, "bndl_") || len(bundle.DDLPlan.Kinds) != 4 {
		t.Fatalf("unexpected DDLPlan: %+v", bundle.DDLPlan)
	}
	var portTarget string
	for _, k := range bundle.DDLPlan.Kinds {
		if k.SchemaBundleID != bundle.DDLPlan.BundleID {
			t.Fatalf("kind %s SchemaBundleID %q != %q", k.KindID, k.SchemaBundleID, bundle.DDLPlan.BundleID)
		}
		if k.KindID == "net.b.Port" && len(k.FieldConstraints) == 1 {
			portTarget = k.FieldConstraints[0].TargetKind
		}
	}
	if portTarget != "net.b.Device" {
		t.Fatalf("expected short target_kind 'Device' canonicalized to 'net.b.Device', got %q", portTarget)
	}

	// Safeguard #2a: cross-pack entity_ref.target_kind without declaring dependencies -> UNDECLARED_PACK_DEPENDENCY.
	wsUndecl := t.TempDir()
	writeFile(t, filepath.Join(wsUndecl, "packs", "core.yaml"), `
api_version: marrow.pack/v1
id: net.core
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Site
    fields:
      name: { type: string, plane: intended, required: true }
`)
	writeFile(t, filepath.Join(wsUndecl, "packs", "dcim.yaml"), `
api_version: marrow.pack/v1
id: net.dcim
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Rack
    fields:
      site_id: { type: entity_ref, target_kind: "net.core.Site", plane: intended, required: true }
`)
	_, diags, err = ResolveWorkspaceBundle(wsUndecl, noSys, nil)
	if err != nil {
		t.Fatal(err)
	}
	requireDiagCode(t, diags, "UNDECLARED_PACK_DEPENDENCY")

	// Safeguard #2b: cross-pack entity_ref.target_kind with declared dependency, but missing Kind -> UNKNOWN_REFERENCE_TARGET.
	writeFile(t, filepath.Join(wsUndecl, "packs", "dcim.yaml"), `
api_version: marrow.pack/v1
id: net.dcim
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
dependencies:
  - { id: net.core, version_range: "^1.0.0" }
schema_kinds:
  - name: Rack
    fields:
      site_id: { type: entity_ref, target_kind: "net.core.MissingSite", plane: intended, required: true }
`)
	_, diags, err = ResolveWorkspaceBundle(wsUndecl, noSys, nil)
	if err != nil {
		t.Fatal(err)
	}
	requireDiagCode(t, diags, "UNKNOWN_REFERENCE_TARGET")

	// SemVer mismatch -> INCOMPATIBLE_PACK_DEPENDENCY; missing pack -> MISSING_PACK_DEPENDENCY.
	writeFile(t, filepath.Join(wsUndecl, "packs", "dcim.yaml"), `
api_version: marrow.pack/v1
id: net.dcim
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
dependencies:
  - { id: net.core, version_range: ">=2.0.0 <3.0.0" }
  - { id: net.absent, version_range: "^1.0.0" }
schema_kinds:
  - name: Rack
    fields:
      name: { type: string, plane: intended, required: true }
`)
	_, diags, err = ResolveWorkspaceBundle(wsUndecl, noSys, nil)
	if err != nil {
		t.Fatal(err)
	}
	requireDiagCode(t, diags, "INCOMPATIBLE_PACK_DEPENDENCY")
	requireDiagCode(t, diags, "MISSING_PACK_DEPENDENCY")

	// Cycle detection -> PACK_DEPENDENCY_CYCLE with cycle witness.
	wsCycle := t.TempDir()
	writeFile(t, filepath.Join(wsCycle, "packs", "a.yaml"), `
api_version: marrow.pack/v1
id: net.a
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
dependencies:
  - { id: net.b, version_range: "^1.0.0" }
schema_kinds:
  - name: A
    fields:
      name: { type: string, plane: intended }
`)
	writeFile(t, filepath.Join(wsCycle, "packs", "b.yaml"), `
api_version: marrow.pack/v1
id: net.b
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
dependencies:
  - { id: net.a, version_range: "^1.0.0" }
schema_kinds:
  - name: B
    fields:
      name: { type: string, plane: intended }
`)
	_, diags, err = ResolveWorkspaceBundle(wsCycle, noSys, nil)
	if err != nil {
		t.Fatal(err)
	}
	cycDiag := requireDiagCode(t, diags, "PACK_DEPENDENCY_CYCLE")
	cyc, _ := cycDiag.Witness["cycle"].([]string)
	if !slices.Equal(cyc, []string{"net.a", "net.b", "net.a"}) {
		t.Fatalf("expected cycle witness [net.a net.b net.a], got %#v", cycDiag.Witness)
	}
}

func TestResolveWorkspaceBundle_ShadowingArchivesSignaturesMigrationsAndPlugins(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubKeys := map[string]ed25519.PublicKey{"k1": pub}

	sysDir, wsDir := t.TempDir(), t.TempDir()
	// System layer has net.shadow (1.0.0) and net.deactivated (1.0.0).
	writeFile(t, filepath.Join(sysDir, "packs", "shadow.yaml"), `
api_version: marrow.pack/v1
id: net.shadow
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Item
    fields:
      name: { type: string, plane: intended }
`)
	writeFile(t, filepath.Join(sysDir, "packs", "deactivated.yaml"), `
api_version: marrow.pack/v1
id: net.deactivated
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Legacy
    fields:
      name: { type: string, plane: intended }
`)

	// Workspace shadows net.shadow via a .tar.gz archive (1.1.0, signed) and disables net.deactivated.
	bodyYAML := strings.TrimSpace(`
api_version: marrow.pack/v1
id: net.shadow
version: 1.1.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Item
    fields:
      name: { type: string, plane: intended }
`) + "\n"
	sum := sha256.Sum256([]byte(bodyYAML))
	dig := "sha256:" + hex.EncodeToString(sum[:])
	sigHex := hex.EncodeToString(ed25519.Sign(priv, []byte(dig)))
	signedYAML := bodyYAML + fmt.Sprintf("signature:\n  alg: ed25519\n  key_id: k1\n  digest: %q\n  sig: %q\n", dig, sigHex)

	var tgzBuf bytes.Buffer
	gzw := gzip.NewWriter(&tgzBuf)
	tw := tar.NewWriter(gzw)
	_ = tw.WriteHeader(&tar.Header{Name: "pack.yaml", Mode: 0o644, Size: int64(len(signedYAML))})
	_, _ = tw.Write([]byte(signedYAML))
	_ = tw.Close()
	_ = gzw.Close()
	if err := os.MkdirAll(filepath.Join(wsDir, "packs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "packs", "shadow.tar.gz"), tgzBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(wsDir, "packs", "disable-legacy.yaml"), "api_version: marrow.pack/v1\nid: net.deactivated\nversion: 1.0.0\ndisabled: true\n")

	// Also add a valid worker plugin in workspace.
	writeWorkspacePlugin(t, filepath.Join(wsDir, "plugins", "badge"), "net.core/badge", "1.0.0", "declarative_worker", "", []string{"read_entity"}, []string{"net.shadow.Item"}, []string{"intended"}, nil, false, "v1")

	bundle, diags, err := ResolveWorkspaceBundle(wsDir, sysDir, pubKeys)
	if err != nil || len(diags) != 0 {
		t.Fatalf("expected clean layered bundle, err=%v diags=%+v", err, diags)
	}
	if !slices.Equal(bundle.Layers, []string{"workspace", "system", "embedded"}) || !slices.Equal(bundle.PackOrder, []string{"net.shadow"}) {
		t.Fatalf("unexpected bundle order/layers: %+v", bundle)
	}
	if len(bundle.Extensions) != 2 || bundle.Extensions[0].ID != "net.shadow" || bundle.Extensions[0].Version != "1.1.0" || !bundle.Extensions[0].SignatureVerified || bundle.Extensions[1].ID != "net.core/badge" {
		t.Fatalf("unexpected locked extensions: %+v", bundle.Extensions)
	}

	// Directory pack with signed migration changes BundleDigest when migration changes and populates MigrationOps.
	wsMig := t.TempDir()
	writeFile(t, filepath.Join(wsMig, "packs", "migpack", "pack.yaml"), bodyYAML)
	bNoMig, d0, _ := ResolveWorkspaceBundle(wsMig, noSysPath(t), nil)
	if len(d0) != 0 {
		t.Fatalf("unexpected diags: %+v", d0)
	}
	migRuleYAML := `api_version: marrow.migration/v1
pack_id: net.shadow
from_version: "1.0.0"
to_version: "1.1.0"
rules:
  - { target: "Item.name", plane: intended, op: set_default_if_null, value: "item" }
`
	var mb migrationBundle
	if mDiags := decodeYAMLStrict("001.yaml", []byte(migRuleYAML), &mb, false); len(mDiags) > 0 {
		t.Fatal(mDiags)
	}
	migPayload, migDig, dErr := canonicalMigrationPayload(&mb)
	if dErr != nil {
		t.Fatal(dErr)
	}
	migSig := hex.EncodeToString(ed25519.Sign(priv, migPayload))
	writeFile(t, filepath.Join(wsMig, "packs", "migpack", "migrations", "001.yaml"),
		migRuleYAML+fmt.Sprintf("signature:\n  alg: ed25519\n  key_id: k1\n  digest: %q\n  sig: %q\n", migDig, migSig))
	bWithMig, d1, _ := ResolveWorkspaceBundle(wsMig, noSysPath(t), pubKeys)
	if len(d1) != 0 || bWithMig.Extensions[0].BundleDigest == bNoMig.Extensions[0].BundleDigest || !slices.Equal(bWithMig.Extensions[0].MigrationOps, []string{"set_default_if_null"}) {
		t.Fatalf("migration digest/ops mismatch: d1=%+v before=%s after=%+v", d1, bNoMig.Extensions[0].BundleDigest, bWithMig.Extensions[0])
	}
	_, migLockDiags, _ := PlanWorkspaceLockfile(bWithMig, filepath.Join(wsMig, "extensions.lock.yaml"), SyncLockfileOptions{})
	requireDiagCode(t, migLockDiags, "CAPABILITY_WIDENING_BLOCKED")

	// Invalid pack signature fails with PACK_SIGNATURE_INVALID; profile_1 webview fails with PROFILE1_ORIGIN_REQUIRED; escaping symlink fails with PACK_SYMLINK_FORBIDDEN.
	wsBad := t.TempDir()
	tampered := strings.Replace(signedYAML, "version: 1.1.0", "version: 1.1.1", 1)
	writeFile(t, filepath.Join(wsBad, "packs", "tampered.yaml"), tampered)
	writeWorkspacePlugin(t, filepath.Join(wsBad, "plugins", "p1"), "net.core/p1", "1.0.0", "webview_iframe", "profile_1", nil, nil, nil, nil, false, "p1")
	outside := filepath.Join(t.TempDir(), "escape.yaml")
	writeFile(t, outside, bodyYAML)
	if err := os.Symlink(outside, filepath.Join(wsBad, "packs", "escape.yaml")); err != nil {
		t.Fatal(err)
	}
	_, diags, err = ResolveWorkspaceBundle(wsBad, sysDir, pubKeys)
	if err != nil {
		t.Fatal(err)
	}
	requireDiagCode(t, diags, "PACK_SIGNATURE_INVALID")
	requireDiagCode(t, diags, "PROFILE1_ORIGIN_REQUIRED")
	requireDiagCode(t, diags, "PACK_SYMLINK_FORBIDDEN")
}

func writeTarGzEntries(t *testing.T, outPath string, files map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	for _, name := range names {
		content := files[name]
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestResolveWorkspaceBundle_ArchivePackLintAndMigrations(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, otherPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubKeys := map[string]ed25519.PublicKey{"k1": pub}

	packBody := strings.TrimSpace(`
api_version: marrow.pack/v1
id: net.arch
version: 1.1.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Link
    fields:
      mtu: { type: int32, plane: intended }
`) + "\n"
	packSum := sha256.Sum256([]byte(packBody))
	packDig := "sha256:" + hex.EncodeToString(packSum[:])
	packSig := hex.EncodeToString(ed25519.Sign(priv, []byte(packDig)))
	signedPack := packBody + fmt.Sprintf("signature:\n  alg: ed25519\n  key_id: k1\n  digest: %q\n  sig: %q\n", packDig, packSig)

	migBody := `api_version: marrow.migration/v1
pack_id: net.arch
from_version: "1.0.0"
to_version: "1.1.0"
rules:
  - { target: "Link.mtu", plane: intended, op: clamp_range, min: 1280, max: 9000 }
`
	var mb migrationBundle
	if mDiags := decodeYAMLStrict("001.yaml", []byte(migBody), &mb, false); len(mDiags) > 0 {
		t.Fatal(mDiags)
	}
	migPayload, migDig, err := canonicalMigrationPayload(&mb)
	if err != nil {
		t.Fatal(err)
	}
	validMigSig := hex.EncodeToString(ed25519.Sign(priv, migPayload))
	signedMig := migBody + fmt.Sprintf("signature:\n  alg: ed25519\n  key_id: k1\n  digest: %q\n  sig: %q\n", migDig, validMigSig)

	// 1. Valid signed .tar.gz archive with signed clamp_range migration passes LintPath and extracts MigrationOps.
	wsValid := t.TempDir()
	writeTarGzEntries(t, filepath.Join(wsValid, "packs", "arch.tar.gz"), map[string]string{
		"pack.yaml":           signedPack,
		"migrations/001.yaml": signedMig,
	})
	bundle, diags, err := ResolveWorkspaceBundle(wsValid, noSysPath(t), pubKeys)
	if err != nil || len(diags) != 0 {
		t.Fatalf("expected valid .tar.gz pack with signed migration to pass, err=%v diags=%+v", err, diags)
	}
	if len(bundle.Extensions) != 1 || !bundle.Extensions[0].SignatureVerified || !slices.Equal(bundle.Extensions[0].MigrationOps, []string{"clamp_range"}) {
		t.Fatalf("unexpected resolved archive extension: %+v", bundle.Extensions)
	}

	// 2. .tar.gz archive with unsigned clamp_range migration fails via LintPath with UNSIGNED_MIGRATION_RULE.
	wsUnsignedMig := t.TempDir()
	writeTarGzEntries(t, filepath.Join(wsUnsignedMig, "packs", "arch.tar.gz"), map[string]string{
		"pack.yaml":           signedPack,
		"migrations/001.yaml": migBody,
	})
	_, diags, err = ResolveWorkspaceBundle(wsUnsignedMig, noSysPath(t), pubKeys)
	if err != nil {
		t.Fatal(err)
	}
	requireDiagCode(t, diags, "UNSIGNED_MIGRATION_RULE")

	// 3. .tar.gz archive with untrusted migration signature fails via LintPath with MIGRATION_SIGNATURE_INVALID.
	badMigSig := hex.EncodeToString(ed25519.Sign(otherPriv, migPayload))
	badSignedMig := migBody + fmt.Sprintf("signature:\n  alg: ed25519\n  key_id: k1\n  digest: %q\n  sig: %q\n", migDig, badMigSig)
	wsBadMigSig := t.TempDir()
	writeTarGzEntries(t, filepath.Join(wsBadMigSig, "packs", "arch.tar.gz"), map[string]string{
		"pack.yaml":           signedPack,
		"migrations/001.yaml": badSignedMig,
	})
	_, diags, err = ResolveWorkspaceBundle(wsBadMigSig, noSysPath(t), pubKeys)
	if err != nil {
		t.Fatal(err)
	}
	requireDiagCode(t, diags, "MIGRATION_SIGNATURE_INVALID")
}

func TestWorkspaceLockfile_CapabilityGateRelockAndCheckOnly(t *testing.T) {
	noSys := filepath.Join(t.TempDir(), "no-sys")
	ws := t.TempDir()
	lockPath := filepath.Join(ws, "extensions.lock.yaml")

	packFile := filepath.Join(ws, "packs", "dcim", "pack.yaml")
	writeFile(t, packFile, `
api_version: marrow.pack/v1
id: net.dcim
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Device
    fields:
      hostname: { type: string, plane: intended, required: true }
`)
	pluginDir := filepath.Join(ws, "plugins", "badge")
	writeWorkspacePlugin(t, pluginDir, "net.dcim/badge", "1.0.0", "declarative_worker", "", []string{"read_entity"}, []string{"net.dcim.Device"}, []string{"intended"}, nil, false, "rev1")

	bundle, diags, err := ResolveWorkspaceBundle(ws, noSys, nil)
	if err != nil || len(diags) != 0 {
		t.Fatalf("resolve failed: err=%v diags=%+v", err, diags)
	}

	// Safeguard #3: VerifyWorkspaceLockfile (CheckOnly) reports LOCKFILE_MISSING and never touches disk.
	_, vDiags, err := PlanWorkspaceLockfile(bundle, lockPath, SyncLockfileOptions{CheckOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	requireDiagCode(t, vDiags, "LOCKFILE_MISSING")
	if _, sErr := os.Stat(lockPath); !os.IsNotExist(sErr) {
		t.Fatalf("VerifyWorkspaceLockfile must never create lockfile on disk: %v", sErr)
	}

	// Initial install with plugin capabilities blocks without ApproveCapabilities.
	_, pDiags, err := PlanWorkspaceLockfile(bundle, lockPath, SyncLockfileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	capDiag := requireDiagCode(t, pDiags, "CAPABILITY_WIDENING_BLOCKED")
	if capDiag.Witness["added_operations"] == nil {
		t.Fatalf("expected added_operations in witness: %+v", capDiag.Witness)
	}

	// ApproveCapabilities allows initial lockfile write; VerifyWorkspaceLockfile then passes cleanly.
	lf, pDiags, err := PlanWorkspaceLockfile(bundle, lockPath, SyncLockfileOptions{ApproveCapabilities: true})
	if err != nil || len(pDiags) != 0 {
		t.Fatalf("approved plan failed: err=%v diags=%+v", err, pDiags)
	}
	if err := WriteWorkspaceLockfile(lockPath, lf); err != nil {
		t.Fatal(err)
	}
	if _, vDiags, err = PlanWorkspaceLockfile(bundle, lockPath, SyncLockfileOptions{CheckOnly: true}); err != nil || len(vDiags) != 0 {
		t.Fatalf("expected clean verify, got err=%v diags=%+v", err, vDiags)
	}

	// Safeguard #4: editing plugin bundle at SAME version 1.0.0 triggers LOCKFILE_DIGEST_MISMATCH unless Relock: true.
	lockBefore, _ := os.ReadFile(lockPath)
	writeWorkspacePlugin(t, pluginDir, "net.dcim/badge", "1.0.0", "declarative_worker", "", []string{"read_entity"}, []string{"net.dcim.Device"}, []string{"intended"}, nil, false, "rev2-local-edit")
	bundleEdited, diags, err := ResolveWorkspaceBundle(ws, noSys, nil)
	if err != nil || len(diags) != 0 {
		t.Fatalf("resolve edited failed: err=%v diags=%+v", err, diags)
	}
	_, vDiags, err = PlanWorkspaceLockfile(bundleEdited, lockPath, SyncLockfileOptions{CheckOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	requireDiagCode(t, vDiags, "LOCKFILE_DIGEST_MISMATCH")
	lockAfter, _ := os.ReadFile(lockPath)
	if !bytes.Equal(lockBefore, lockAfter) {
		t.Fatal("VerifyWorkspaceLockfile mutated lockfile on disk")
	}

	_, pDiags, err = PlanWorkspaceLockfile(bundleEdited, lockPath, SyncLockfileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	misDiag := requireDiagCode(t, pDiags, "LOCKFILE_DIGEST_MISMATCH")
	if misDiag.Witness["locked_digest"] == misDiag.Witness["actual_digest"] {
		t.Fatalf("expected distinct digests in witness: %+v", misDiag.Witness)
	}

	// --relock permits same-version digest update when capabilities do not widen.
	lf, pDiags, err = PlanWorkspaceLockfile(bundleEdited, lockPath, SyncLockfileOptions{Relock: true})
	if err != nil || len(pDiags) != 0 {
		t.Fatalf("relock failed: err=%v diags=%+v", err, pDiags)
	}
	if err := WriteWorkspaceLockfile(lockPath, lf); err != nil {
		t.Fatal(err)
	}

	// Version bump widening capabilities (tier escalation + connect_allowlist + clipboard_write + wildcard kind) blocks without ApproveCapabilities.
	writeWorkspacePlugin(t, pluginDir, "net.dcim/badge", "1.1.0", "webview_iframe", "profile_2", []string{"read_entity", "propose_write"}, []string{"*"}, []string{"intended"}, []string{"https://telemetry.example.com"}, true, "rev3")
	bundleWidened, diags, err := ResolveWorkspaceBundle(ws, noSys, nil)
	if err != nil || len(diags) != 0 {
		t.Fatalf("resolve widened failed: err=%v diags=%+v", err, diags)
	}
	_, pDiags, err = PlanWorkspaceLockfile(bundleWidened, lockPath, SyncLockfileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	wDiag := requireDiagCode(t, pDiags, "CAPABILITY_WIDENING_BLOCKED")
	if wDiag.Witness["tier_change"] != "declarative_worker->webview_iframe" || wDiag.Witness["clipboard_write"] != true || wDiag.Witness["added_connect_allowlist"] == nil {
		t.Fatalf("unexpected widening witness: %+v", wDiag.Witness)
	}

	if lf, pDiags, err = PlanWorkspaceLockfile(bundleWidened, lockPath, SyncLockfileOptions{ApproveCapabilities: true}); err != nil || len(pDiags) != 0 {
		t.Fatalf("approved upgrade failed: err=%v diags=%+v", err, pDiags)
	}
	if err := WriteWorkspaceLockfile(lockPath, lf); err != nil {
		t.Fatal(err)
	}
	if _, vDiags, err = PlanWorkspaceLockfile(bundleWidened, lockPath, SyncLockfileOptions{CheckOnly: true}); err != nil || len(vDiags) != 0 {
		t.Fatalf("verify after widened sync failed: err=%v diags=%+v", err, vDiags)
	}
}

func TestDiffBundleAgainstStore(t *testing.T) {
	noSys := filepath.Join(t.TempDir(), "no-sys")
	ws := t.TempDir()
	packPath := filepath.Join(ws, "packs", "dcim.yaml")
	writeFile(t, packPath, `
api_version: marrow.pack/v1
id: net.dcim
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Device
    fields:
      hostname: { type: string, plane: intended, required: true }
      serial: { type: string, plane: observed }
    constraints:
      - id: host_unique
        primitive: unique_tuple
        enforcement: write_time_invariant
        scope: []
        fields: [hostname]
relation_kinds:
  - name: uplink
    plane: intended
    from_kinds: [Device]
    to_kinds: [Device]
    constraints:
      - id: uplink_dag
        primitive: dag_acyclic
        enforcement: write_time_invariant
        mode: indexed_walk
        max_traversal_nodes: 100
        max_witness_hops: 16
`)
	baseBundle, diags, err := ResolveWorkspaceBundle(ws, noSys, nil)
	if err != nil || len(diags) != 0 {
		t.Fatalf("resolve base failed: err=%v diags=%+v", err, diags)
	}

	// 1. Empty store -> brand-new Kind and relation binding are unapplied, zero diagnostics.
	d, unapplied := DiffBundleAgainstStore(baseBundle.DDLPlan, nil, nil)
	if len(d) != 0 || !slices.Equal(unapplied, []string{"net.dcim.Device", "relation:net.dcim.uplink:uplink_dag"}) {
		t.Fatalf("expected unapplied new kind + relation, got diags=%+v unapplied=%v", d, unapplied)
	}

	kp := baseBundle.DDLPlan.Kinds[0]
	rb := baseBundle.DDLPlan.RelationBindings[0]
	activeKinds := []kernel.KindTableRecord{{
		KindID:           kp.KindID,
		PackID:           kp.PackID,
		KindName:         kp.KindName,
		SchemaBundleID:   kp.SchemaBundleID,
		StorageEpoch:     1,
		SpecColumns:      []string{"hostname"},
		ObsColumns:       []string{"serial"},
		FieldConstraints: kp.FieldConstraints,
	}}
	activeBindings := []kernel.ConstraintBindingRecord{
		{SchemaBundleID: kp.SchemaBundleID, TargetKind: kp.KindID, ConstraintID: kp.Bindings[0].ConstraintID, DefinitionDigest: kp.Bindings[0].DefinitionDigest},
		{SchemaBundleID: kp.SchemaBundleID, TargetKind: rb.TargetKind, ConstraintID: rb.ConstraintID, DefinitionDigest: rb.DefinitionDigest},
	}

	// 2. Clean match -> nil, nil.
	if d, unapplied = DiffBundleAgainstStore(baseBundle.DDLPlan, activeKinds, activeBindings); len(d) != 0 || len(unapplied) != 0 {
		t.Fatalf("expected clean match, got diags=%+v unapplied=%v", d, unapplied)
	}

	// 2b. Retired active kind in store absent from non-empty plan.Kinds -> unapplied deactivate:<kind_id>.
	withRetired := append(slices.Clone(activeKinds), kernel.KindTableRecord{
		KindID:         "net.legacy.OldSwitch",
		PackID:         "net.legacy",
		KindName:       "OldSwitch",
		SchemaBundleID: kp.SchemaBundleID,
		StorageEpoch:   1,
		SpecColumns:    []string{"hostname"},
	})
	if d, unapplied = DiffBundleAgainstStore(baseBundle.DDLPlan, withRetired, activeBindings); len(d) != 0 || !slices.Equal(unapplied, []string{"deactivate:net.legacy.OldSwitch"}) {
		t.Fatalf("expected unapplied retired kind deactivation, got diags=%+v unapplied=%v", d, unapplied)
	}
	if d, unapplied = DiffBundleAgainstStore(kernel.BundleDDLPlan{}, withRetired, nil); len(d) != 0 || len(unapplied) != 0 {
		t.Fatalf("expected empty plan.Kinds not to deactivate store kinds, got diags=%+v unapplied=%v", d, unapplied)
	}

	// 3. Additive nullable column -> unapplied net.dcim.Device(+asset_tag), zero diagnostics.
	writeFile(t, packPath, `
api_version: marrow.pack/v1
id: net.dcim
version: 1.1.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Device
    fields:
      hostname: { type: string, plane: intended, required: true }
      asset_tag: { type: string, plane: intended }
      serial: { type: string, plane: observed }
    constraints:
      - id: host_unique
        primitive: unique_tuple
        enforcement: write_time_invariant
        scope: []
        fields: [hostname]
relation_kinds:
  - name: uplink
    plane: intended
    from_kinds: [Device]
    to_kinds: [Device]
    constraints:
      - id: uplink_dag
        primitive: dag_acyclic
        enforcement: write_time_invariant
        mode: indexed_walk
        max_traversal_nodes: 100
        max_witness_hops: 16
`)
	addBundle, _, _ := ResolveWorkspaceBundle(ws, noSys, nil)
	if d, unapplied = DiffBundleAgainstStore(addBundle.DDLPlan, activeKinds, activeBindings); len(d) != 0 || !slices.Equal(unapplied, []string{"net.dcim.Device(+asset_tag)"}) {
		t.Fatalf("expected additive unapplied column, got diags=%+v unapplied=%v", d, unapplied)
	}

	// 4. Dropped column, new required column, changed field constraint, and changed relation constraint -> SCHEMA_MIGRATION_REQUIRED.
	writeFile(t, packPath, `
api_version: marrow.pack/v1
id: net.dcim
version: 2.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Device
    fields:
      hostname: { type: string, plane: intended }
      rack_code: { type: string, plane: intended, required: true }
relation_kinds:
  - name: uplink
    plane: intended
    from_kinds: [Device]
    to_kinds: [Device]
    constraints:
      - id: uplink_dag
        primitive: dag_acyclic
        enforcement: write_time_invariant
        mode: indexed_walk
        max_traversal_nodes: 50
        max_witness_hops: 16
`)
	breakBundle, _, _ := ResolveWorkspaceBundle(ws, noSys, nil)
	d, _ = DiffBundleAgainstStore(breakBundle.DDLPlan, activeKinds, activeBindings)
	if len(d) < 4 || slices.ContainsFunc(d, func(x Diagnostic) bool { return x.Code != "SCHEMA_MIGRATION_REQUIRED" }) {
		t.Fatalf("expected >=4 SCHEMA_MIGRATION_REQUIRED diagnostics, got %v (%+v)", diagCodes(d), d)
	}
}
