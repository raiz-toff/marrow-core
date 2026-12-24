package schema

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const validMetaCSP = `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'nonce-abc' blob: 'wasm-unsafe-eval'; connect-src 'none'">`

func computeBundleDigest(t *testing.T, dir string) string {
	t.Helper()
	type entry struct{ rel, hex string }
	var items []entry
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		raw, rErr := os.ReadFile(path)
		if rErr != nil {
			return rErr
		}
		rel, _ := filepath.Rel(dir, path)
		sum := sha256.Sum256(raw)
		items = append(items, entry{rel: filepath.ToSlash(rel), hex: hex.EncodeToString(sum[:])})
		return nil
	})
	if err != nil {
		t.Fatalf("walk bundle %s: %v", dir, err)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].rel < items[j].rel })
	h := sha256.New()
	for _, it := range items {
		h.Write([]byte(it.rel + "\x00" + it.hex + "\n"))
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func makePlugin(t *testing.T, files map[string]string, manifestFn func(digest string) string) string {
	t.Helper()
	root := t.TempDir()
	bundle := filepath.Join(root, "dist")
	for rel, body := range files {
		writeFile(t, filepath.Join(bundle, rel), body)
	}
	digest := computeBundleDigest(t, bundle)
	writeFile(t, filepath.Join(root, "plugin.yaml"), manifestFn(digest))
	return root
}

func profile2Manifest(digest string) string {
	return fmt.Sprintf(`ui_extensions:
  - id: net.core.rack-elev
    version: 1.4.0
    sdk_protocol_range: "^1.0"
    entrypoint:
      tier: webview_iframe
      asset_bundle: "dist"
      bundle_digest: "%s"
      index: "index.html"
      sandbox: "allow-scripts allow-forms"
    slots:
      - slot_id: "entity.tab"
        label: "Rack Elevation"
        layout: { min_height_px: 360, max_height_px: 1200, resizable: true }
    network_policy:
      connect_allowlist: []
`, digest)
}

func TestVerifyPluginValidWorkerAndProfile2(t *testing.T) {
	workerDir := makePlugin(t, map[string]string{
		"worker.js": `const url = "https://example.com"; // harmless doc string
self.onmessage = () => self.postMessage({ text: url });`,
	}, func(digest string) string {
		return fmt.Sprintf(`id: net.core.status-badge
version: 1.0.0
sdk_protocol_range: "^1.0"
entrypoint:
  tier: declarative_worker
  asset_bundle: "dist"
  bundle_digest: "%s"
  index: "worker.js"
  csp: "default-src 'none'; script-src 'self'; connect-src 'none'; worker-src 'none'"
slots:
  - slot_id: "entity.badge"
network_policy:
  connect_allowlist: []
`, digest)
	})
	rep, err := VerifyPluginPath(workerDir)
	if err != nil || rep.Status != "pass" || rep.Tool != "marrow plugin verify" || rep.ElapsedMs >= 200 {
		t.Fatalf("worker failed: err=%v status=%s elapsed=%dms diags=%+v", err, rep.Status, rep.ElapsedMs, rep.Diagnostics)
	}

	webviewDir := makePlugin(t, map[string]string{
		"index.html": fmt.Sprintf(`<!doctype html><html><head>%s</head><body><script>
const docs = "https://example.com/guide";
const buf = new ArrayBuffer(4);
WebAssembly.instantiate(buf);
</script></body></html>`, validMetaCSP),
	}, profile2Manifest)
	rep, err = VerifyPluginPath(filepath.Join(webviewDir, "plugin.yaml"))
	if err != nil || rep.Status != "pass" || rep.ElapsedMs >= 200 {
		t.Fatalf("webview failed: err=%v status=%s elapsed=%dms diags=%+v", err, rep.Status, rep.ElapsedMs, rep.Diagnostics)
	}

	nonceCSP := `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'nonce-__MARROW_CSP_NONCE__' blob: 'wasm-unsafe-eval'; style-src 'unsafe-inline' blob:; connect-src 'none'">`
	nonceDir := makePlugin(t, map[string]string{
		"index.html": fmt.Sprintf(`<!doctype html><html><head>%s</head><body><script nonce="__MARROW_CSP_NONCE__">console.log("ok");</script></body></html>`, nonceCSP),
	}, profile2Manifest)
	rep, err = VerifyPluginPath(nonceDir)
	if err != nil || rep.Status != "pass" {
		t.Fatalf("nonce CSP webview failed: err=%v status=%s diags=%+v", err, rep.Status, rep.Diagnostics)
	}

	selfBlobCSP := `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'self' blob:; connect-src 'none'">`
	selfDir := makePlugin(t, map[string]string{
		"index.html": fmt.Sprintf(`<!doctype html><html><head>%s</head><body></body></html>`, selfBlobCSP),
	}, profile2Manifest)
	rep, err = VerifyPluginPath(selfDir)
	if err != nil || rep.Status != "pass" {
		t.Fatalf("self/blob CSP webview failed: err=%v status=%s diags=%+v", err, rep.Status, rep.Diagnostics)
	}
}

func TestVerifyPluginCommentedOutTokensPass(t *testing.T) {
	dir := makePlugin(t, map[string]string{
		"index.html": fmt.Sprintf(`<!doctype html><html><head>%s</head><body>
<!-- sandbox="allow-same-origin" -->
<iframe sandbox="allow-scripts allow-forms"></iframe>
<script>
const home = "https://example.com/app";
// window["localStorage"]
/* allow-same-origin
   fetch(blobUrl)
   WebAssembly.instantiateStreaming(resp) */
const tpl = `+"`https://example.com/${/* allow-same-origin */ 1}`"+`;
console.log(home, tpl);
</script></body></html>`, validMetaCSP),
		"helper.mjs": `const ref = "https://example.com/a//b"; // window["localStorage"]
/* sandbox="allow-same-origin" */
export const ok = ref;`,
	}, profile2Manifest)
	rep, err := VerifyPluginPath(dir)
	if err != nil || rep.Status != "pass" {
		t.Fatalf("expected 0 false positives, got err=%v status=%s diags=%+v", err, rep.Status, rep.Diagnostics)
	}
}

func TestVerifyPluginURLStringNotMangledAndLiveTailCaught(t *testing.T) {
	dir := makePlugin(t, map[string]string{
		"index.html": fmt.Sprintf(`<!doctype html><html><head>%s</head><body><script>
const u = "https://example.com"; window["localStorage"].getItem("k");
</script></body></html>`, validMetaCSP),
	}, profile2Manifest)
	rep, err := VerifyPluginPath(dir)
	if err != nil || rep.Status != "fail" || !hasDiagCode(rep, "PROFILE2_FORBIDDEN_API") {
		t.Fatalf("expected PROFILE2_FORBIDDEN_API after https string, got err=%v status=%s diags=%+v", err, rep.Status, rep.Diagnostics)
	}
	stripped := stripCommentsPreserveStrings(`const u = "https://example.com"; // strip me`, false)
	if !strings.Contains(stripped, `"https://example.com"`) || strings.Contains(stripped, "strip me") {
		t.Fatalf("unexpected strip output: %q", stripped)
	}
}

func TestVerifyPluginProfile2Violations(t *testing.T) {
	cases := []struct {
		name string
		html string
		js   string
		code string
	}{
		{"live_sandbox_attr", fmt.Sprintf(`<html><head>%s</head><body><iframe sandbox="allow-scripts allow-same-origin"></iframe></body></html>`, validMetaCSP), "", "PROFILE2_ALLOW_SAME_ORIGIN_FORBIDDEN"},
		{"js_allow_same_origin_string", fmt.Sprintf(`<html><head>%s</head><body></body></html>`, validMetaCSP), `const s = "allow-same-origin";`, "PROFILE2_ALLOW_SAME_ORIGIN_FORBIDDEN"},
		{"window_bracket_localStorage", fmt.Sprintf(`<html><head>%s</head><body></body></html>`, validMetaCSP), `window["localStorage"].setItem("a", "b");`, "PROFILE2_FORBIDDEN_API"},
		{"self_bracket_sessionStorage", fmt.Sprintf(`<html><head>%s</head><body></body></html>`, validMetaCSP), `self['sessionStorage'].clear();`, "PROFILE2_FORBIDDEN_API"},
		{"globalThis_tpl_indexedDB", fmt.Sprintf(`<html><head>%s</head><body></body></html>`, validMetaCSP), "globalThis[`indexedDB`].open('db');", "PROFILE2_FORBIDDEN_API"},
		{"document_bracket_cookie", fmt.Sprintf(`<html><head>%s</head><body></body></html>`, validMetaCSP), `const c = document["cookie"];`, "PROFILE2_FORBIDDEN_API"},
		{"fetch_blobUrl", fmt.Sprintf(`<html><head>%s</head><body></body></html>`, validMetaCSP), `fetch(blobUrl);`, "PROFILE2_FORBIDDEN_API"},
		{"wasm_instantiateStreaming", fmt.Sprintf(`<html><head>%s</head><body></body></html>`, validMetaCSP), `WebAssembly.instantiateStreaming(resp);`, "PROFILE2_FORBIDDEN_API"},
		{"commented_out_meta_csp", fmt.Sprintf(`<html><head><!-- %s --></head><body></body></html>`, validMetaCSP), "", "PROFILE2_MISSING_META_CSP"},
		{"bare_unsafe_inline_script_csp", `<html><head><meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'; connect-src 'none'"></head><body></body></html>`, "", "PROFILE2_MISSING_META_CSP"},
		{"unsafe_inline_with_nonce_script_csp", `<html><head><meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline' 'nonce-__MARROW_CSP_NONCE__'; connect-src 'none'"></head><body></body></html>`, "", "PROFILE2_MISSING_META_CSP"},
		{"unsafe_inline_script_src_elem_csp", `<html><head><meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src-elem 'unsafe-inline'; connect-src 'none'"></head><body></body></html>`, "", "PROFILE2_MISSING_META_CSP"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"index.html": tc.html}
			if tc.js != "" {
				files["app.js"] = tc.js
			}
			rep, err := VerifyPluginPath(makePlugin(t, files, profile2Manifest))
			if err != nil || rep.Status != "fail" || !hasDiagCode(rep, tc.code) {
				t.Fatalf("%s: want %s, got err=%v status=%s diags=%+v", tc.name, tc.code, err, rep.Status, rep.Diagnostics)
			}
		})
	}
}

func TestVerifyPluginManifestSandboxAndProfile1(t *testing.T) {
	badSandbox := makePlugin(t, map[string]string{
		"index.html": fmt.Sprintf(`<html><head>%s</head><body></body></html>`, validMetaCSP),
	}, func(digest string) string {
		return strings.Replace(profile2Manifest(digest), "allow-scripts allow-forms", "allow-scripts allow-same-origin", 1)
	})
	rep, err := VerifyPluginPath(badSandbox)
	if err != nil || !hasDiagCode(rep, "PROFILE2_ALLOW_SAME_ORIGIN_FORBIDDEN") {
		t.Fatalf("expected sandbox failure, got err=%v diags=%+v", err, rep.Diagnostics)
	}

	p1 := makePlugin(t, map[string]string{
		"index.html": `<html><body><script>localStorage.getItem("k");</script></body></html>`,
	}, func(digest string) string {
		return fmt.Sprintf(`id: net.core.p1
version: 1.0.0
sdk_protocol_range: "^1.0"
entrypoint:
  tier: webview_iframe
  profile: profile_1
  asset_bundle: "dist"
  bundle_digest: "%s"
  sandbox: "allow-scripts allow-forms allow-same-origin"
slots:
  - slot_id: "topology.canvas"
`, digest)
	})
	rep, err = VerifyPluginPath(p1)
	if err != nil || rep.Status != "pass" {
		t.Fatalf("profile_1 should pass, got err=%v diags=%+v", err, rep.Diagnostics)
	}
}

func TestVerifyPluginTraversalSymlinkSizeAndDigest(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	writeFile(t, outside, "secret")
	writeFile(t, filepath.Join(root, "plugin.yaml"), fmt.Sprintf(`id: net.core.trav
version: 1.0.0
sdk_protocol_range: "^1.0"
entrypoint:
  tier: declarative_worker
  asset_bundle: "../escape"
  bundle_digest: "%s"
`, "sha256:"+strings.Repeat("0", 64)))
	rep, err := VerifyPluginPath(root)
	if err != nil || !hasDiagCode(rep, "PLUGIN_PATH_TRAVERSAL") {
		t.Fatalf("expected traversal error, got err=%v diags=%+v", err, rep.Diagnostics)
	}

	symDir := makePlugin(t, map[string]string{"worker.js": "self.onmessage = () => {};"}, func(digest string) string {
		return fmt.Sprintf(`id: net.core.sym
version: 1.0.0
sdk_protocol_range: "^1.0"
entrypoint:
  tier: declarative_worker
  asset_bundle: "dist"
  bundle_digest: "%s"
`, digest)
	})
	if err := os.Symlink(outside, filepath.Join(symDir, "dist", "link.js")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	rep, err = VerifyPluginPath(symDir)
	if err != nil || !hasDiagCode(rep, "PLUGIN_SYMLINK_FORBIDDEN") {
		t.Fatalf("expected symlink error, got err=%v diags=%+v", err, rep.Diagnostics)
	}

	badDigest := makePlugin(t, map[string]string{"worker.js": "self.onmessage = () => {};"}, func(string) string {
		return fmt.Sprintf(`id: net.core.dig
version: 1.0.0
sdk_protocol_range: "^1.0"
entrypoint:
  tier: declarative_worker
  asset_bundle: "dist"
  bundle_digest: "%s"
`, "sha256:"+strings.Repeat("a", 64))
	})
	rep, err = VerifyPluginPath(badDigest)
	if err != nil || !hasDiagCode(rep, "PLUGIN_DIGEST_MISMATCH") {
		t.Fatalf("expected digest mismatch, got err=%v diags=%+v", err, rep.Diagnostics)
	}

	bigRoot := t.TempDir()
	bigDir := filepath.Join(bigRoot, "dist")
	if err := os.MkdirAll(bigDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bigFile := filepath.Join(bigDir, "big.bin")
	f, err := os.Create(bigFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate((8 << 20) + 1); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	writeFile(t, filepath.Join(bigRoot, "plugin.yaml"), fmt.Sprintf(`id: net.core.big
version: 1.0.0
sdk_protocol_range: "^1.0"
entrypoint:
  tier: declarative_worker
  asset_bundle: "dist"
  bundle_digest: "%s"
`, "sha256:"+strings.Repeat("b", 64)))
	rep, err = VerifyPluginPath(bigRoot)
	if err != nil || !hasDiagCode(rep, "PLUGIN_SIZE_CAP_EXCEEDED") {
		t.Fatalf("expected size cap error, got err=%v diags=%+v", err, rep.Diagnostics)
	}
}

func TestVerifyPluginTierAPolicyAndMissingTarget(t *testing.T) {
	if _, err := VerifyPluginPath(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("expected non-nil error for missing target")
	}
	badWorker := makePlugin(t, map[string]string{
		"worker.js": `fetch("https://example.com");`,
	}, func(digest string) string {
		return fmt.Sprintf(`id: net.core.badw
version: 1.0.0
sdk_protocol_range: "^1.0"
entrypoint:
  tier: declarative_worker
  asset_bundle: "dist"
  bundle_digest: "%s"
  csp: "default-src 'self'"
slots:
  - slot_id: "entity.tab"
network_policy:
  connect_allowlist: ["https://example.com"]
`, digest)
	})
	rep, err := VerifyPluginPath(badWorker)
	if err != nil || rep.Status != "fail" {
		t.Fatalf("expected fail, got err=%v status=%s", err, rep.Status)
	}
	for _, want := range []string{"PLUGIN_INVALID_SLOT", "TIERA_CONNECT_ALLOWLIST_FORBIDDEN", "TIERA_INVALID_CSP", "TIERA_FORBIDDEN_API"} {
		if !hasDiagCode(rep, want) {
			t.Fatalf("missing expected code %s in %+v", want, rep.Diagnostics)
		}
	}
}

func TestIsValidPluginIDFederatedAndRejected(t *testing.T) {
	for _, id := range []string{"org/my-worker", "org.my.view", "simple", "a_1/b-2.3"} {
		if !IsValidPluginID(id) {
			t.Fatalf("expected valid plugin ID %q", id)
		}
	}
	for _, id := range []string{"", "a/b/c", "a..b", "org/a..b", "org/..", "../org", "org%2fname", "org~name", "/leading", "trailing/"} {
		if IsValidPluginID(id) {
			t.Fatalf("expected invalid plugin ID %q", id)
		}
	}
}

func TestLoadVerifiedPluginFederatedDisabledAndMissingIndex(t *testing.T) {
	fedBody := `self.onmessage = () => self.postMessage({ ok: true });`
	fedExtra := `export const helper = 42;`
	fedDir := makePlugin(t, map[string]string{
		"index.js":      fedBody,
		"sub/helper.js": fedExtra,
	}, func(digest string) string {
		return fmt.Sprintf(`id: org/my-worker
version: 1.2.3
sdk_protocol_range: "^1.0"
entrypoint:
  tier: declarative_worker
  asset_bundle: "dist"
  bundle_digest: "%s"
slots:
  - slot_id: "entity.summary_card"
    target_kinds: ["device"]
    label: "Summary"
    layout:
      min_height_px: 180
      max_height_px: 640
      resizable: true
requested_capabilities:
  operations: ["read_entities", "propose_mutation"]
  schema_kinds: ["device"]
  planes: ["intended"]
  clipboard_write: true
`, digest)
	})
	plugins, rep, err := LoadVerifiedPlugin(fedDir)
	if err != nil || rep.Status != "pass" || len(plugins) != 1 {
		t.Fatalf("federated load failed: err=%v rep=%+v n=%d", err, rep, len(plugins))
	}
	p := plugins[0]
	if p.ID != "org/my-worker" || p.Index != "index.js" || !p.ClipboardWrite || len(p.Assets) != 2 || p.Assets["index.js"] == nil || len(p.Slots) != 1 {
		t.Fatalf("unexpected verified plugin: %+v", p)
	}
	if l := p.Slots[0].Layout; l == nil || l.MinHeightPX == nil || *l.MinHeightPX != 180 || l.MaxHeightPX == nil || *l.MaxHeightPX != 640 || !l.Resizable {
		t.Fatalf("expected preserved slot layout, got %+v", p.Slots[0].Layout)
	}
	if rc := p.RequestedCapabilities; rc == nil || !rc.ClipboardWrite || strings.Join(rc.Operations, ",") != "read_entities,propose_mutation" || strings.Join(rc.SchemaKinds, ",") != "device" || strings.Join(rc.Planes, ",") != "intended" {
		t.Fatalf("expected preserved requested_capabilities, got %+v", p.RequestedCapabilities)
	}
	wantIdxSum := sha256.Sum256([]byte(fedBody))
	wantSubSum := sha256.Sum256([]byte(fedExtra))
	if len(p.AssetDigests) != 2 ||
		p.AssetDigests["index.js"] != "sha256:"+hex.EncodeToString(wantIdxSum[:]) ||
		p.AssetDigests["sub/helper.js"] != "sha256:"+hex.EncodeToString(wantSubSum[:]) {
		t.Fatalf("unexpected asset_digests: %+v", p.AssetDigests)
	}

	disabledRoot := t.TempDir()
	writeFile(t, filepath.Join(disabledRoot, "plugin.yaml"), "id: org/my-worker\nversion: 1.2.3\ndisabled: true\n")
	plugins, rep, err = LoadVerifiedPlugin(disabledRoot)
	if err != nil || rep.Status != "pass" || len(rep.Diagnostics) != 0 || len(plugins) != 1 {
		t.Fatalf("disabled plugin failed: err=%v rep=%+v", err, rep)
	}
	if !plugins[0].Disabled || plugins[0].Assets != nil || plugins[0].ID != "org/my-worker" {
		t.Fatalf("unexpected disabled plugin: %+v", plugins[0])
	}

	multiDisabled := t.TempDir()
	writeFile(t, filepath.Join(multiDisabled, "plugin.yaml"), "ui_extensions:\n  - id: org/off\n    version: 0.1.0\n    disabled: true\n")
	plugins, rep, err = LoadVerifiedPlugin(multiDisabled)
	if err != nil || rep.Status != "pass" || len(plugins) != 1 || !plugins[0].Disabled || plugins[0].Assets != nil {
		t.Fatalf("multi disabled failed: err=%v rep=%+v plugins=%+v", err, rep, plugins)
	}

	missingIdxDir := makePlugin(t, map[string]string{
		"other.js": `self.onmessage = () => {};`,
	}, func(digest string) string {
		return fmt.Sprintf(`id: org/no-index
version: 1.0.0
sdk_protocol_range: "^1.0"
entrypoint:
  tier: declarative_worker
  asset_bundle: "dist"
  bundle_digest: "%s"
`, digest)
	})
	plugins, rep, err = LoadVerifiedPlugin(missingIdxDir)
	if err != nil || rep.Status != "fail" || !hasDiagCode(rep, "PLUGIN_MISSING_INDEX") {
		t.Fatalf("expected PLUGIN_MISSING_INDEX, got err=%v rep=%+v", err, rep)
	}
	if len(plugins) != 1 || plugins[0].Assets != nil || plugins[0].AssetDigests != nil {
		t.Fatalf("expected nil Assets and AssetDigests on failure, got %+v", plugins)
	}

	outside := filepath.Join(t.TempDir(), "escape.yaml")
	writeFile(t, outside, "id: org/esc\nversion: 1.0.0\ndisabled: true\n")
	symRoot := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(symRoot, "plugin.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadVerifiedPlugin(symRoot); err == nil {
		t.Fatal("expected symlink escape error for plugin.yaml")
	}

	bigRoot := t.TempDir()
	writeFile(t, filepath.Join(bigRoot, "plugin.yaml"), strings.Repeat("a", maxYAMLBytes+1))
	if _, _, err := LoadVerifiedPlugin(bigRoot); err == nil {
		t.Fatal("expected size limit error for plugin.yaml")
	}
}
