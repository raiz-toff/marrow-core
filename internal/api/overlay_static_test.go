package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/mcp"
	"github.com/marrow-nsot/marrow/internal/schema"
)

const testMetaCSP = `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'nonce-__MARROW_CSP_NONCE__' blob: 'wasm-unsafe-eval'; connect-src 'none'">`

func mustWriteFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", p, err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}

func testBundleDigest(t *testing.T, dir string) string {
	t.Helper()
	type item struct{ rel, sum string }
	var items []item
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, rErr := os.ReadFile(p)
		if rErr != nil {
			return rErr
		}
		rel, _ := filepath.Rel(dir, p)
		s := sha256.Sum256(raw)
		items = append(items, item{rel: filepath.ToSlash(rel), sum: hex.EncodeToString(s[:])})
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].rel < items[j].rel })
	h := sha256.New()
	for _, it := range items {
		h.Write([]byte(it.rel + "\x00" + it.sum + "\n"))
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func writeWorkerPlugin(t *testing.T, dir, id, version string, extraFiles map[string]string) {
	t.Helper()
	bundle := filepath.Join(dir, "dist")
	if _, ok := extraFiles["index.js"]; !ok {
		mustWriteFile(t, filepath.Join(bundle, "index.js"), "self.onmessage = () => {};")
	}
	for rel, body := range extraFiles {
		mustWriteFile(t, filepath.Join(bundle, rel), body)
	}
	digest := testBundleDigest(t, bundle)
	mustWriteFile(t, filepath.Join(dir, "plugin.yaml"), fmt.Sprintf(`id: %s
version: %s
sdk_protocol_range: "^1.0"
entrypoint:
  tier: declarative_worker
  asset_bundle: "dist"
  bundle_digest: "%s"
  index: "index.js"
  csp: "default-src 'none'; script-src 'self'; connect-src 'none'; worker-src 'none'"
slots:
  - slot_id: "entity.badge"
    target_kinds: ["ov.core.Item"]
    label: "Badge"
network_policy:
  connect_allowlist: []
`, id, version, digest))
}

func writeIframePlugin(t *testing.T, dir, id, version, profile string) {
	t.Helper()
	bundle := filepath.Join(dir, "dist")
	mustWriteFile(t, filepath.Join(bundle, "index.html"), fmt.Sprintf(`<!doctype html><html><head>%s</head><body>ok<script nonce="__MARROW_CSP_NONCE__">console.log(1)</script><script>console.log(2)</script><script nonce="stale">console.log(3)</script></body></html>`, testMetaCSP))
	mustWriteFile(t, filepath.Join(bundle, "bundle.js"), `console.log("asset");`)
	mustWriteFile(t, filepath.Join(bundle, "icon.svg"), `<svg xmlns="http://www.w3.org/2000/svg"></svg>`)
	digest := testBundleDigest(t, bundle)
	extra := ""
	if profile == "profile_1" {
		extra = "\n  profile: profile_1"
	}
	mustWriteFile(t, filepath.Join(dir, "plugin.yaml"), fmt.Sprintf(`id: %s
version: %s
sdk_protocol_range: "^1.0"
entrypoint:
  tier: webview_iframe
  asset_bundle: "dist"
  bundle_digest: "%s"
  index: "index.html"
  sandbox: "allow-scripts allow-forms"%s
slots:
  - slot_id: "entity.tab"
    label: "Panel"
network_policy:
  connect_allowlist: []
`, id, version, digest, extra))
}

func validPackYAML(id, version string) string {
	return fmt.Sprintf(`api_version: marrow.pack/v1
id: %s
version: %s
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Item
    fields:
      name:
        type: string
        plane: intended
        field_owner: human
        required: true
      token_ref:
        type: secret_ref
        plane: intended
        field_owner: vault_sync
        schemes: [vault]
        required: false
`, id, version)
}

func TestOverlay_LayeringShadowingNoDowngradeAndPolicy(t *testing.T) {
	sysDir := t.TempDir()
	wsDir := t.TempDir()

	// Missing explicit workspace must fail; absent system dir skips silently.
	if _, err := LoadOverlay(filepath.Join(wsDir, "does-not-exist"), filepath.Join(sysDir, "absent"), nil); err == nil {
		t.Fatal("expected error for missing explicit workspace dir")
	}
	if ov, err := LoadOverlay("", filepath.Join(sysDir, "absent"), nil); err != nil || len(ov.Layers) != 1 || ov.Layers[0] != "embedded" {
		t.Fatalf("expected embedded-only overlay when system absent, got ov=%+v err=%v", ov, err)
	}

	// System layer: valid pack ov.core, pack ov.shadowed, pack ov.signed, worker org/my-worker, iframe org/my-view, worker org/off-worker, theme + views.
	mustWriteFile(t, filepath.Join(sysDir, "packs", "dir-a", "pack.yaml"), validPackYAML("ov.core", "1.0.0"))
	mustWriteFile(t, filepath.Join(sysDir, "packs", "dir-b", "pack.yaml"), validPackYAML("ov.shadowed", "1.0.0"))
	mustWriteFile(t, filepath.Join(sysDir, "packs", "dir-signed", "pack.yaml"), validPackYAML("ov.signed", "1.0.0"))
	writeWorkerPlugin(t, filepath.Join(sysDir, "plugins", "any-dir-1"), "org/my-worker", "1.0.0", map[string]string{"icon.svg": `<svg/>`})
	writeWorkerPlugin(t, filepath.Join(sysDir, "plugins", "any-dir-off"), "org/off-worker", "1.0.0", nil)
	writeIframePlugin(t, filepath.Join(sysDir, "plugins", "any-dir-iframe"), "org/my-view", "1.0.0", "profile_2")
	writeIframePlugin(t, filepath.Join(sysDir, "plugins", "any-dir-p1"), "org/p1-view", "1.0.0", "profile_1")
	mustWriteFile(t, filepath.Join(sysDir, "ui", "theme.yaml"), "color_scheme: dark\ndensity: compact\ntokens:\n  \"--marrow-accent\": \"#3b82f6\"\n")
	mustWriteFile(t, filepath.Join(sysDir, "ui", "views.yaml"), "kinds:\n  ov.core.Item:\n    list_columns: [name]\n    default_plugin: \"org/my-worker\"\n")

	// Workspace layer:
	// - Disables ov.shadowed by ID (different directory name!)
	// - Corrupts ov.signed with an unsigned migration while --pubkeys is active (must NOT fall back to system!)
	// - Disables org/off-worker by ID (different directory name!)
	// - Overrides org/my-worker to 2.0.0
	mustWriteFile(t, filepath.Join(wsDir, "packs", "ws-disable", "pack.yaml"), "api_version: marrow.pack/v1\nid: ov.shadowed\nversion: 2.0.0\ndisabled: true\n")
	mustWriteFile(t, filepath.Join(wsDir, "packs", "ws-signed", "pack.yaml"), validPackYAML("ov.signed", "2.0.0"))
	mustWriteFile(t, filepath.Join(wsDir, "packs", "ws-signed", "migrations", "001.yaml"), "api_version: marrow.migration/v1\npack_id: ov.signed\nfrom_version: 1.0.0\nto_version: 2.0.0\nrules:\n  - target: ov.signed.Item.name\n    op: drop_field\n")
	mustWriteFile(t, filepath.Join(wsDir, "plugins", "ws-off", "plugin.yaml"), "id: org/off-worker\nversion: 2.0.0\ndisabled: true\n")
	writeWorkerPlugin(t, filepath.Join(wsDir, "plugins", "ws-worker-v2"), "org/my-worker", "2.0.0", map[string]string{"icon.svg": `<svg/>`})

	// Test corrupt theme.yaml in workspace refuses downgrade to system dark theme.
	mustWriteFile(t, filepath.Join(wsDir, "ui", "theme.yaml"), "tokens:\n  \"--marrow-accent\": \"url(evil)\"\n")

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ov, err := LoadOverlay(wsDir, sysDir, map[string]ed25519.PublicKey{"k1": pub})
	if err != nil {
		t.Fatalf("LoadOverlay: %v", err)
	}

	bp := ov.bootstrapPayload()
	if strings.Join(bp.Layers, ",") != "workspace,system,embedded" {
		t.Fatalf("layers = %v, want [workspace system embedded]", bp.Layers)
	}

	// SecretFields and FieldRules extracted strictly from active pack ov.core (not shadowed/corrupt).
	if got := ov.SecretFields["ov.core.Item"]; len(got) != 1 || got[0] != "token_ref" {
		t.Fatalf("SecretFields[ov.core.Item] = %v, want [token_ref]", got)
	}
	if rule := ov.FieldRules["ov.core.Item"]["token_ref"]; rule.Owner != "vault_sync" || rule.Plane != "intended" {
		t.Fatalf("FieldRules[ov.core.Item][token_ref] = %+v", rule)
	}
	if _, ok := ov.SecretFields["ov.shadowed.Item"]; ok {
		t.Fatal("shadowed pack must not contribute SecretFields")
	}
	if _, ok := ov.SecretFields["ov.signed.Item"]; ok {
		t.Fatal("corrupt higher-layer pack must not fall back to system SecretFields")
	}

	// Verify active packs = [ov.core] only.
	if len(bp.Packs) != 1 || bp.Packs[0].ID != "ov.core" {
		t.Fatalf("active packs = %+v, want [ov.core]", bp.Packs)
	}

	// Verify federated org/my-worker slug mapping and v2 override.
	foundWorker, foundIframe := false, false
	for _, p := range bp.Plugins {
		switch p.ID {
		case "org/my-worker":
			foundWorker = true
			if p.Version != "2.0.0" || p.Source != "workspace" || p.BaseURL != "/ext/worker/org~my-worker/" || p.EntryURL != "/ext/worker/org~my-worker/index.js" {
				t.Fatalf("unexpected worker DTO: %+v", p)
			}
		case "org/my-view":
			foundIframe = true
			if p.BaseURL != "/ext/iframe/org~my-view/" || p.EntryURL != "/ext/iframe/org~my-view/index.html" {
				t.Fatalf("unexpected iframe DTO: %+v", p)
			}
		case "org/off-worker", "org/p1-view":
			t.Fatalf("plugin %s must not be active", p.ID)
		}
	}
	if !foundWorker || !foundIframe {
		t.Fatalf("expected org/my-worker and org/my-view active, got %+v", bp.Plugins)
	}

	// Verify disabled reasons and ZERO filesystem path leaks.
	wantDis := map[string]string{
		"pack:ov.shadowed":      "PACK_DISABLED",
		"pack:ov.signed":        "PACK_INVALID",
		"plugin:org/off-worker": "PLUGIN_DISABLED",
		"plugin:org/p1-view":    "PROFILE1_ORIGIN_REQUIRED",
		"theme:theme.yaml":      "THEME_INVALID",
	}
	gotDis := map[string]string{}
	for _, d := range bp.Disabled {
		gotDis[d.Kind+":"+d.ID] = d.Reason
	}
	for k, want := range wantDis {
		if gotDis[k] != want {
			t.Fatalf("disabled[%s] = %q, want %q (all=%+v)", k, gotDis[k], want, bp.Disabled)
		}
	}

	// Corrupt higher-layer theme.yaml must NOT fall back to system dark theme.
	if bp.Theme.ColorScheme != "light" || bp.Theme.Density != "default" {
		t.Fatalf("theme = %+v, want default light/default (no fallback to system dark)", bp.Theme)
	}
	if bp.Views.Kinds["ov.core.Item"].DefaultPlugin != "org/my-worker" {
		t.Fatalf("default_plugin = %q, want org/my-worker", bp.Views.Kinds["ov.core.Item"].DefaultPlugin)
	}

	raw, _ := json.Marshal(bp)
	if strings.Contains(string(raw), wsDir) || strings.Contains(string(raw), sysDir) {
		t.Fatalf("bootstrap payload leaked filesystem path: %s", raw)
	}
}

func TestStatic_CSPHeadersMIMEAndSPAFallback(t *testing.T) {
	wsDir := t.TempDir()
	writeWorkerPlugin(t, filepath.Join(wsDir, "plugins", "w"), "org/my-worker", "1.0.0", map[string]string{"icon.svg": `<svg/>`})
	writeIframePlugin(t, filepath.Join(wsDir, "plugins", "v"), "org/my-view", "1.0.0", "profile_2")
	writeIframePlugin(t, filepath.Join(wsDir, "plugins", "p1"), "org/p1-view", "1.0.0", "profile_1")

	ov, err := LoadOverlay(wsDir, filepath.Join(wsDir, "no-sys"), nil)
	if err != nil {
		t.Fatal(err)
	}
	apiStub := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"UNAUTHENTICATED"}`))
	})
	root, err := buildRootHandler(apiStub, nil, ov)
	if err != nil {
		t.Fatal(err)
	}

	do := func(method, target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		rec := httptest.NewRecorder()
		root.ServeHTTP(rec, req)
		return rec
	}

	// Host Shell stub at /.
	home := do(http.MethodGet, "/")
	homeCSP := home.Header().Get("Content-Security-Policy")
	if home.Code != 200 ||
		!strings.HasPrefix(home.Header().Get("Content-Type"), "text/html") ||
		home.Header().Get("X-Content-Type-Options") != "nosniff" ||
		home.Header().Get("X-Frame-Options") != "DENY" ||
		home.Header().Get("Referrer-Policy") != "no-referrer" ||
		homeCSP != hostShellCSP ||
		!strings.Contains(homeCSP, "default-src 'none'") ||
		!strings.Contains(homeCSP, "script-src 'self' 'wasm-unsafe-eval';") ||
		!strings.Contains(homeCSP, "worker-src 'self';") ||
		strings.Contains(homeCSP, "worker-src 'self' blob:") ||
		!strings.Contains(homeCSP, "style-src 'self'") ||
		strings.Contains(homeCSP, "'unsafe-inline'") ||
		strings.Contains(homeCSP, "data:") {
		t.Fatalf("GET / unexpected: code=%d csp=%q headers=%v", home.Code, homeCSP, home.Header())
	}
	homeHead := do(http.MethodHead, "/")
	if homeHead.Code != 200 || homeHead.Body.Len() != 0 || homeHead.Header().Get("X-Frame-Options") != "DENY" || homeHead.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("HEAD / unexpected: code=%d len=%d headers=%v", homeHead.Code, homeHead.Body.Len(), homeHead.Header())
	}

	// Unauthenticated /readyz endpoint outside apiSrv.
	readyGet := do(http.MethodGet, "/readyz")
	if readyGet.Code != 200 ||
		readyGet.Header().Get("Content-Type") != "application/json" ||
		readyGet.Header().Get("Cache-Control") != "no-store" ||
		readyGet.Header().Get("X-Content-Type-Options") != "nosniff" ||
		readyGet.Body.String() != `{"status":"ok"}` {
		t.Fatalf("GET /readyz unexpected: code=%d headers=%v body=%q", readyGet.Code, readyGet.Header(), readyGet.Body.String())
	}
	readyHead := do(http.MethodHead, "/readyz")
	if readyHead.Code != 200 ||
		readyHead.Header().Get("Content-Type") != "application/json" ||
		readyHead.Header().Get("Cache-Control") != "no-store" ||
		readyHead.Header().Get("X-Content-Type-Options") != "nosniff" ||
		readyHead.Body.Len() != 0 {
		t.Fatalf("HEAD /readyz unexpected: code=%d len=%d headers=%v", readyHead.Code, readyHead.Body.Len(), readyHead.Header())
	}
	if readyPost := do(http.MethodPost, "/readyz"); readyPost.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /readyz code = %d, want 405", readyPost.Code)
	}
	if readySub := do(http.MethodGet, "/readyz/extra"); readySub.Code != http.StatusNotFound {
		t.Fatalf("GET /readyz/extra code = %d, want 404 (must not fall back to SPA HTML)", readySub.Code)
	}

	// Worker asset: explicit MIME + Tier A CSP + nosniff.
	js := do(http.MethodGet, "/ext/worker/org~my-worker/index.js")
	if js.Code != 200 || js.Header().Get("Content-Type") != "text/javascript; charset=utf-8" || js.Header().Get("Content-Security-Policy") != workerExtCSP || js.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("GET worker index.js unexpected: code=%d headers=%v", js.Code, js.Header())
	}

	// Iframe asset: Tier B Profile 2 CSP with rotating CSPRNG nonce, tightened sandbox allow-scripts, no default wasm-unsafe-eval, and ZERO allow-same-origin or script 'unsafe-inline'.
	ifr := do(http.MethodGet, "/ext/iframe/org~my-view/index.html")
	ifrCSP := ifr.Header().Get("Content-Security-Policy")
	if ifr.Code != 200 || !strings.HasPrefix(ifr.Header().Get("Content-Type"), "text/html") || strings.Contains(ifrCSP, "allow-same-origin") || !strings.Contains(ifrCSP, "sandbox allow-scripts;") || strings.Contains(ifrCSP, "allow-forms") || strings.Contains(ifrCSP, "'wasm-unsafe-eval'") || !strings.Contains(ifrCSP, "worker-src blob:; child-src blob:") || !strings.Contains(ifrCSP, "style-src 'unsafe-inline' blob:") || !strings.Contains(ifrCSP, "font-src data: blob:") || strings.Contains(ifrCSP, "script-src 'unsafe-inline'") || ifr.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("GET iframe index.html unexpected: code=%d csp=%q headers=%v", ifr.Code, ifrCSP, ifr.Header())
	}
	extractScriptNonce := func(csp string) string {
		const prefix = "script-src 'nonce-"
		idx := strings.Index(csp, prefix)
		if idx < 0 {
			return ""
		}
		rest := csp[idx+len(prefix):]
		end := strings.IndexByte(rest, '\'')
		if end < 0 {
			return ""
		}
		return rest[:end]
	}
	n1 := extractScriptNonce(ifrCSP)
	body1 := ifr.Body.String()
	if len(n1) != 32 || !strings.Contains(body1, "'nonce-"+n1+"'") || strings.Contains(body1, "'wasm-unsafe-eval'") || strings.Count(body1, `nonce="`+n1+`"`) != 3 || strings.Contains(body1, "__MARROW_CSP_NONCE__") || strings.Contains(body1, `nonce="stale"`) {
		t.Fatalf("first iframe nonce rewrite mismatch: nonce=%q csp=%q body=%q", n1, ifrCSP, body1)
	}
	ifr2 := do(http.MethodGet, "/ext/iframe/org~my-view/index.html")
	n2 := extractScriptNonce(ifr2.Header().Get("Content-Security-Policy"))
	body2 := ifr2.Body.String()
	if len(n2) != 32 || n2 == n1 || !strings.Contains(body2, "'nonce-"+n2+"'") || strings.Count(body2, `nonce="`+n2+`"`) != 3 {
		t.Fatalf("second iframe nonce did not rotate: n1=%q n2=%q body2=%q", n1, n2, body2)
	}
	// Verify overlay.byAsset was never mutated.
	orig, ok := ov.pluginAsset("webview_iframe", "org~my-view", "index.html")
	if !ok || !strings.Contains(string(orig), "__MARROW_CSP_NONCE__") {
		t.Fatalf("overlay.byAsset HTML was mutated: %q", string(orig))
	}
	// Non-HTML Profile 2 asset has tightened sandbox allow-scripts, no default wasm-unsafe-eval, blob worker/style/font directives, and no script 'unsafe-inline'.
	ifrJS := do(http.MethodGet, "/ext/iframe/org~my-view/bundle.js")
	ifrJSCSP := ifrJS.Header().Get("Content-Security-Policy")
	if ifrJS.Code != 200 || ifrJSCSP != iframeExtAssetCSP || !strings.Contains(ifrJSCSP, "sandbox allow-scripts;") || strings.Contains(ifrJSCSP, "allow-forms") || strings.Contains(ifrJSCSP, "'wasm-unsafe-eval'") || strings.Contains(ifrJSCSP, "allow-same-origin") || strings.Contains(ifrJSCSP, "script-src 'unsafe-inline'") || !strings.Contains(ifrJSCSP, "worker-src blob:; child-src blob:") || !strings.Contains(ifrJSCSP, "style-src 'unsafe-inline' blob:") || !strings.Contains(ifrJSCSP, "font-src data: blob:") {
		t.Fatalf("GET iframe bundle.js unexpected: code=%d csp=%q", ifrJS.Code, ifrJSCSP)
	}
	// Concurrent safety check under -race.
	var wg sync.WaitGroup
	errs := make(chan string, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := do(http.MethodGet, "/ext/iframe/org~my-view/index.html")
			n := extractScriptNonce(r.Header().Get("Content-Security-Policy"))
			b := r.Body.String()
			if r.Code != 200 || len(n) != 32 || !strings.Contains(b, "'nonce-"+n+"'") || strings.Count(b, `nonce="`+n+`"`) != 3 {
				errs <- fmt.Sprintf("code=%d n=%q body=%q", r.Code, n, b)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Fatalf("concurrent iframe nonce response invalid: %s", msg)
	}

	// Profile 1 refused (404).
	if p1 := do(http.MethodGet, "/ext/iframe/org~p1-view/index.html"); p1.Code != 404 {
		t.Fatalf("profile_1 asset code = %d, want 404", p1.Code)
	}

	// SVG served with sandbox CSP.
	svg := do(http.MethodGet, "/ext/worker/org~my-worker/icon.svg")
	if svg.Code != 200 || svg.Header().Get("Content-Type") != "image/svg+xml" || svg.Header().Get("Content-Security-Policy") != svgExtCSP {
		t.Fatalf("GET svg unexpected: code=%d headers=%v", svg.Code, svg.Header())
	}

	// Traversal & unverified paths return 404.
	for _, p := range []string{
		"/ext/worker/org~my-worker/../secret.txt",
		"/ext/worker/org~my-worker/%2e%2e/secret.txt",
		"/ext/worker/org~my-worker/missing.js",
		"/ext/worker/missing/index.js",
		"/assets/missing.js",
		"/mcp",
		"/mcp/foo",
		"/some/missing.js",
		"/@",
		"/@/",
		"/@main/../secret.txt",
		"/@main/%2e%2e/secret.txt",
	} {
		if r := do(http.MethodGet, p); r.Code != 404 {
			t.Fatalf("GET %s code = %d, want 404", p, r.Code)
		}
	}

	// /v1/ stays routed to apiSrv (401, not SPA HTML).
	for _, v1Path := range []string{"/v1/ui/bootstrap", "/v1/unknown"} {
		if v1 := do(http.MethodGet, v1Path); v1.Code != 401 {
			t.Fatalf("GET %s code = %d, want 401", v1Path, v1.Code)
		}
	}

	// Host Shell /@{branch}... deep links with dots or encoded slashes serve index.html on reload.
	indexBytes, err := fs.ReadFile(embeddedStaticFS, "static/index.html")
	if err != nil || len(indexBytes) == 0 || !strings.Contains(string(indexBytes), `"/assets/`) {
		t.Fatalf("embedded static/index.html invalid: len=%d err=%v", len(indexBytes), err)
	}
	for _, deepLink := range []string{
		"/@main/entities/net.core.BgpRackPeer",
		"/@b%2Fagent-42/entities/net.core.Endpoint/01940b12-7c00-7000-8000-000000000007?inspect=planes&drawer=provenance",
		"/@release-1.2/ext/net.core.rack-elevation",
		"/@release-1.2/branches",
	} {
		dl := do(http.MethodGet, deepLink)
		if dl.Code != http.StatusOK ||
			dl.Header().Get("Content-Type") != "text/html; charset=utf-8" ||
			dl.Header().Get("Content-Security-Policy") != hostShellCSP ||
			dl.Header().Get("X-Frame-Options") != "DENY" ||
			dl.Header().Get("Referrer-Policy") != "no-referrer" ||
			dl.Header().Get("X-Content-Type-Options") != "nosniff" ||
			!bytes.Equal(dl.Body.Bytes(), indexBytes) {
			t.Fatalf("GET %s unexpected: code=%d headers=%v bodyMatch=%v", deepLink, dl.Code, dl.Header(), bytes.Equal(dl.Body.Bytes(), indexBytes))
		}
	}
	headDrift := do(http.MethodHead, "/@main/drift")
	if headDrift.Code != http.StatusOK ||
		headDrift.Body.Len() != 0 ||
		headDrift.Header().Get("Content-Type") != "text/html; charset=utf-8" ||
		headDrift.Header().Get("Content-Security-Policy") != hostShellCSP ||
		headDrift.Header().Get("X-Frame-Options") != "DENY" ||
		headDrift.Header().Get("Referrer-Policy") != "no-referrer" ||
		headDrift.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("HEAD /@main/drift unexpected: code=%d len=%d headers=%v", headDrift.Code, headDrift.Body.Len(), headDrift.Header())
	}
	if postDeep := do(http.MethodPost, "/@main/entities"); postDeep.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /@main/entities code = %d, want 405", postDeep.Code)
	}

	// Extensionless GET outside reserved prefixes falls back to SPA index.
	if spa := do(http.MethodGet, "/branches/42"); spa.Code != 200 || !strings.HasPrefix(spa.Header().Get("Content-Type"), "text/html") || spa.Header().Get("X-Frame-Options") != "DENY" || spa.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("GET /branches/42 code = %d ct=%q headers=%v, want 200 text/html with security headers", spa.Code, spa.Header().Get("Content-Type"), spa.Header())
	}

	// Embedded /assets/* deterministic Content-Type and security headers.
	memFS := fstest.MapFS{
		"static/index.html":         {Data: []byte("<!doctype html><html><body>ok</body></html>")},
		"static/assets/app-123.js":  {Data: []byte("console.log('marrow');")},
		"static/assets/app-123.css": {Data: []byte(":root { color-scheme: light dark; }")},
	}
	assetRoot, err := buildRootHandlerFromFS(memFS, apiStub, nil, ov)
	if err != nil {
		t.Fatalf("buildRootHandlerFromFS: %v", err)
	}
	doAsset := func(method, target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		rec := httptest.NewRecorder()
		assetRoot.ServeHTTP(rec, req)
		return rec
	}
	assetJS := doAsset(http.MethodGet, "/assets/app-123.js")
	if assetJS.Code != 200 ||
		assetJS.Header().Get("Content-Type") != "text/javascript; charset=utf-8" ||
		assetJS.Header().Get("Content-Security-Policy") != hostShellCSP ||
		assetJS.Header().Get("X-Frame-Options") != "DENY" ||
		assetJS.Header().Get("Referrer-Policy") != "no-referrer" ||
		assetJS.Header().Get("X-Content-Type-Options") != "nosniff" ||
		assetJS.Body.String() != "console.log('marrow');" {
		t.Fatalf("GET /assets/app-123.js unexpected: code=%d headers=%v body=%q", assetJS.Code, assetJS.Header(), assetJS.Body.String())
	}
	assetCSS := doAsset(http.MethodGet, "/assets/app-123.css")
	if assetCSS.Code != 200 ||
		assetCSS.Header().Get("Content-Type") != "text/css; charset=utf-8" ||
		assetCSS.Header().Get("Content-Security-Policy") != hostShellCSP ||
		assetCSS.Header().Get("X-Frame-Options") != "DENY" ||
		assetCSS.Header().Get("Referrer-Policy") != "no-referrer" ||
		assetCSS.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("GET /assets/app-123.css unexpected: code=%d headers=%v", assetCSS.Code, assetCSS.Header())
	}
	if assetDir := doAsset(http.MethodGet, "/assets/"); assetDir.Code != http.StatusNotFound {
		t.Fatalf("GET /assets/ code = %d, want 404", assetDir.Code)
	}
	if assetPost := doAsset(http.MethodPost, "/assets/app-123.js"); assetPost.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /assets/app-123.js code = %d, want 405", assetPost.Code)
	}
}

func TestStatic_PluginWasmCapabilityGatedCSPAndLockfile(t *testing.T) {
	wsDir := t.TempDir()
	noSys := filepath.Join(wsDir, "no-sys")

	// 1. Default worker & iframe plugins (wasm: false).
	writeWorkerPlugin(t, filepath.Join(wsDir, "plugins", "def-worker"), "org/def-worker", "1.0.0", nil)
	writeIframePlugin(t, filepath.Join(wsDir, "plugins", "def-iframe"), "org/def-iframe", "1.0.0", "profile_2")

	// 2. Opt-in WASM worker & iframe plugins (requested_capabilities.wasm: true).
	wasmWorkerDir := filepath.Join(wsDir, "plugins", "wasm-worker")
	wasmWorkerBundle := filepath.Join(wasmWorkerDir, "dist")
	mustWriteFile(t, filepath.Join(wasmWorkerBundle, "index.js"), "self.onmessage = () => {};")
	mustWriteFile(t, filepath.Join(wasmWorkerBundle, "mod.wasm"), "\x00asm\x01\x00\x00\x00")
	wasmWorkerDigest := testBundleDigest(t, wasmWorkerBundle)
	mustWriteFile(t, filepath.Join(wasmWorkerDir, "plugin.yaml"), fmt.Sprintf(`id: org/wasm-worker
version: 1.0.0
sdk_protocol_range: "^1.0"
entrypoint:
  tier: declarative_worker
  asset_bundle: "dist"
  bundle_digest: "%s"
  index: "index.js"
  csp: "default-src 'none'; script-src 'self'; connect-src 'none'; worker-src 'none'"
slots:
  - slot_id: "entity.badge"
    label: "WASM Badge"
requested_capabilities:
  operations: ["read_entities"]
  wasm: true
network_policy:
  connect_allowlist: []
`, wasmWorkerDigest))

	wasmIframeDir := filepath.Join(wsDir, "plugins", "wasm-iframe")
	wasmIframeBundle := filepath.Join(wasmIframeDir, "dist")
	noWasmMeta := `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'nonce-__MARROW_CSP_NONCE__' blob:; connect-src 'none'">`
	mustWriteFile(t, filepath.Join(wasmIframeBundle, "index.html"), fmt.Sprintf(`<!doctype html><html><head>%s</head><body><script nonce="__MARROW_CSP_NONCE__">console.log("wasm")</script></body></html>`, noWasmMeta))
	mustWriteFile(t, filepath.Join(wasmIframeBundle, "bundle.js"), `console.log("wasm-asset");`)
	wasmIframeDigest := testBundleDigest(t, wasmIframeBundle)
	mustWriteFile(t, filepath.Join(wasmIframeDir, "plugin.yaml"), fmt.Sprintf(`id: org/wasm-iframe
version: 1.0.0
sdk_protocol_range: "^1.0"
entrypoint:
  tier: webview_iframe
  asset_bundle: "dist"
  bundle_digest: "%s"
  index: "index.html"
  sandbox: "allow-scripts"
slots:
  - slot_id: "entity.tab"
    label: "WASM Tab"
requested_capabilities:
  wasm: true
network_policy:
  connect_allowlist: []
`, wasmIframeDigest))

	ov, err := LoadOverlay(wsDir, noSys, nil)
	if err != nil {
		t.Fatalf("LoadOverlay: %v", err)
	}
	root, err := buildRootHandler(http.NotFoundHandler(), nil, ov)
	if err != nil {
		t.Fatalf("buildRootHandler: %v", err)
	}
	do := func(target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		rec := httptest.NewRecorder()
		root.ServeHTTP(rec, req)
		return rec
	}

	// Default plugins omit 'wasm-unsafe-eval' everywhere and enforce sandbox allow-scripts;.
	defWorker := do("/ext/worker/org~def-worker/index.js")
	if defWorker.Code != 200 || strings.Contains(defWorker.Header().Get("Content-Security-Policy"), "'wasm-unsafe-eval'") {
		t.Fatalf("default worker must omit wasm-unsafe-eval: code=%d csp=%q", defWorker.Code, defWorker.Header().Get("Content-Security-Policy"))
	}
	defIframeHTML := do("/ext/iframe/org~def-iframe/index.html")
	defIframeCSP := defIframeHTML.Header().Get("Content-Security-Policy")
	if defIframeHTML.Code != 200 || !strings.HasPrefix(defIframeCSP, "sandbox allow-scripts;") || strings.Contains(defIframeCSP, "allow-forms") || strings.Contains(defIframeCSP, "'wasm-unsafe-eval'") || strings.Contains(defIframeHTML.Body.String(), "'wasm-unsafe-eval'") {
		t.Fatalf("default iframe HTML must enforce sandbox allow-scripts and strip wasm-unsafe-eval: csp=%q body=%q", defIframeCSP, defIframeHTML.Body.String())
	}
	defIframeJS := do("/ext/iframe/org~def-iframe/bundle.js")
	if defIframeJS.Code != 200 || !strings.HasPrefix(defIframeJS.Header().Get("Content-Security-Policy"), "sandbox allow-scripts;") || strings.Contains(defIframeJS.Header().Get("Content-Security-Policy"), "'wasm-unsafe-eval'") {
		t.Fatalf("default iframe JS must omit wasm-unsafe-eval: csp=%q", defIframeJS.Header().Get("Content-Security-Policy"))
	}

	// Opt-in WASM plugins include 'wasm-unsafe-eval' in worker, iframe HTML header, rewritten <meta>, and iframe JS while keeping connect-src 'none'.
	wWorker := do("/ext/worker/org~wasm-worker/index.js")
	wWorkerCSP := wWorker.Header().Get("Content-Security-Policy")
	if wWorker.Code != 200 || !strings.Contains(wWorkerCSP, "script-src 'self' 'wasm-unsafe-eval';") || !strings.Contains(wWorkerCSP, "connect-src 'none'") {
		t.Fatalf("opt-in wasm worker CSP mismatch: code=%d csp=%q", wWorker.Code, wWorkerCSP)
	}
	wBin := do("/ext/worker/org~wasm-worker/mod.wasm")
	if wBin.Code != 200 || wBin.Header().Get("Content-Type") != "application/wasm" {
		t.Fatalf("wasm MIME mismatch: code=%d ct=%q", wBin.Code, wBin.Header().Get("Content-Type"))
	}
	wIframeHTML := do("/ext/iframe/org~wasm-iframe/index.html")
	wIframeCSP := wIframeHTML.Header().Get("Content-Security-Policy")
	if wIframeHTML.Code != 200 ||
		!strings.HasPrefix(wIframeCSP, "sandbox allow-scripts;") ||
		strings.Contains(wIframeCSP, "allow-forms") ||
		!strings.Contains(wIframeCSP, "'wasm-unsafe-eval'") ||
		!strings.Contains(wIframeCSP, "connect-src 'none'") ||
		!strings.Contains(wIframeHTML.Body.String(), "'wasm-unsafe-eval'") {
		t.Fatalf("opt-in wasm iframe HTML mismatch: csp=%q body=%q", wIframeCSP, wIframeHTML.Body.String())
	}
	wIframeJS := do("/ext/iframe/org~wasm-iframe/bundle.js")
	wIframeJSCSP := wIframeJS.Header().Get("Content-Security-Policy")
	if wIframeJS.Code != 200 ||
		!strings.HasPrefix(wIframeJSCSP, "sandbox allow-scripts;") ||
		!strings.Contains(wIframeJSCSP, "script-src blob: 'wasm-unsafe-eval';") ||
		!strings.Contains(wIframeJSCSP, "connect-src 'none'") {
		t.Fatalf("opt-in wasm iframe JS mismatch: csp=%q", wIframeJSCSP)
	}

	// Verify lockfile capability-widening gate blocks wasm: false -> wasm: true without --approve-capabilities.
	lockWS := t.TempDir()
	lockPath := filepath.Join(lockWS, "extensions.lock.yaml")
	pDir := filepath.Join(lockWS, "plugins", "p")
	writeWorkerPlugin(t, pDir, "org/lock-wasm", "1.0.0", nil)
	b1, d1, err := schema.ResolveWorkspaceBundle(lockWS, noSys, nil)
	if err != nil || len(d1) != 0 {
		t.Fatalf("ResolveWorkspaceBundle v1: err=%v diags=%+v", err, d1)
	}
	lf1, pd1, err := schema.PlanWorkspaceLockfile(b1, lockPath, schema.SyncLockfileOptions{ApproveCapabilities: true})
	if err != nil || len(pd1) != 0 {
		t.Fatalf("PlanWorkspaceLockfile v1: err=%v diags=%+v", err, pd1)
	}
	if err := schema.WriteWorkspaceLockfile(lockPath, lf1); err != nil {
		t.Fatalf("WriteWorkspaceLockfile v1: %v", err)
	}
	// Upgrade to 1.1.0 with requested_capabilities.wasm: true.
	pBundle := filepath.Join(pDir, "dist")
	pDigest := testBundleDigest(t, pBundle)
	mustWriteFile(t, filepath.Join(pDir, "plugin.yaml"), fmt.Sprintf(`id: org/lock-wasm
version: 1.1.0
sdk_protocol_range: "^1.0"
entrypoint:
  tier: declarative_worker
  asset_bundle: "dist"
  bundle_digest: "%s"
  index: "index.js"
  csp: "default-src 'none'; script-src 'self'; connect-src 'none'; worker-src 'none'"
slots:
  - slot_id: "entity.badge"
    label: "Badge"
requested_capabilities:
  wasm: true
network_policy:
  connect_allowlist: []
`, pDigest))
	b2, d2, err := schema.ResolveWorkspaceBundle(lockWS, noSys, nil)
	if err != nil || len(d2) != 0 {
		t.Fatalf("ResolveWorkspaceBundle v2: err=%v diags=%+v", err, d2)
	}
	_, pd2, err := schema.PlanWorkspaceLockfile(b2, lockPath, schema.SyncLockfileOptions{})
	if err != nil || len(pd2) == 0 || pd2[0].Code != "CAPABILITY_WIDENING_BLOCKED" || pd2[0].Witness["wasm"] != true {
		t.Fatalf("expected CAPABILITY_WIDENING_BLOCKED for wasm widening, got err=%v diags=%+v", err, pd2)
	}
	lf2, pd2Approved, err := schema.PlanWorkspaceLockfile(b2, lockPath, schema.SyncLockfileOptions{ApproveCapabilities: true})
	if err != nil || len(pd2Approved) != 0 {
		t.Fatalf("approved wasm widening failed: err=%v diags=%+v", err, pd2Approved)
	}
	if err := schema.WriteWorkspaceLockfile(lockPath, lf2); err != nil {
		t.Fatalf("WriteWorkspaceLockfile v2: %v", err)
	}
	if _, checkDiags, err := schema.PlanWorkspaceLockfile(b2, lockPath, schema.SyncLockfileOptions{CheckOnly: true}); err != nil || len(checkDiags) != 0 {
		t.Fatalf("CheckOnly after approved wasm lockfile failed: err=%v diags=%+v", err, checkDiags)
	}
}

func TestStatic_CustomUIDirAndFailFast(t *testing.T) {
	uiDir := filepath.Join(t.TempDir(), "custom-ui")
	customHTML := `<!doctype html><html><head><title>Custom Shell</title></head><body><script src="/assets/app.js"></script></body></html>`
	customJS := `console.log("replaceable-host-shell");`
	mustWriteFile(t, filepath.Join(uiDir, "index.html"), customHTML)
	mustWriteFile(t, filepath.Join(uiDir, "assets", "app.js"), customJS)

	resolvedDir, err := resolveUIDir(uiDir)
	if err != nil {
		t.Fatalf("resolveUIDir valid dir: %v", err)
	}
	apiStub := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	root, err := buildRootHandlerFromRootFS(os.DirFS(resolvedDir), apiStub, nil, nil)
	if err != nil {
		t.Fatalf("buildRootHandlerFromRootFS: %v", err)
	}
	do := func(target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		rec := httptest.NewRecorder()
		root.ServeHTTP(rec, req)
		return rec
	}

	for _, p := range []string{"/", "/index.html", "/@main/entities/ov.core.Item", "/@b%2Fdev/drift"} {
		res := do(p)
		if res.Code != http.StatusOK ||
			res.Header().Get("Content-Security-Policy") != hostShellCSP ||
			res.Header().Get("X-Frame-Options") != "DENY" ||
			res.Header().Get("Referrer-Policy") != "no-referrer" ||
			res.Header().Get("X-Content-Type-Options") != "nosniff" ||
			res.Body.String() != customHTML {
			t.Fatalf("GET %s unexpected: code=%d headers=%v body=%q", p, res.Code, res.Header(), res.Body.String())
		}
	}
	jsRes := do("/assets/app.js")
	if jsRes.Code != http.StatusOK ||
		jsRes.Header().Get("Content-Type") != "text/javascript; charset=utf-8" ||
		jsRes.Header().Get("Content-Security-Policy") != hostShellCSP ||
		jsRes.Body.String() != customJS {
		t.Fatalf("GET /assets/app.js unexpected: code=%d headers=%v body=%q", jsRes.Code, jsRes.Header(), jsRes.Body.String())
	}
	if v1 := do("/v1/ui/bootstrap"); v1.Code != http.StatusUnauthorized {
		t.Fatalf("GET /v1/ui/bootstrap code = %d, want 401", v1.Code)
	}

	// Fail-fast checks for missing index.html, missing dir, traversal, and symlinks via RunServe and RunServeCLI.
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := auth.NewVerifier([]auth.KeyEntry{{KID: "k1", PublicKey: pub}})
	if err != nil {
		t.Fatal(err)
	}
	emptyUIDir := filepath.Join(t.TempDir(), "empty-ui")
	if err := os.MkdirAll(emptyUIDir, 0o755); err != nil {
		t.Fatal(err)
	}
	symlinkUIDir := filepath.Join(t.TempDir(), "sym-ui")
	if err := os.Symlink(uiDir, symlinkUIDir); err != nil {
		t.Fatal(err)
	}
	nestedSymUIDir := filepath.Join(t.TempDir(), "nested-sym-ui")
	mustWriteFile(t, filepath.Join(nestedSymUIDir, "index.html"), customHTML)
	outsideSecret := filepath.Join(t.TempDir(), "secret.js")
	mustWriteFile(t, outsideSecret, "secret")
	if err := os.MkdirAll(filepath.Join(nestedSymUIDir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideSecret, filepath.Join(nestedSymUIDir, "assets", "leak.js")); err != nil {
		t.Fatal(err)
	}

	for _, badDir := range []string{
		emptyUIDir,
		filepath.Join(t.TempDir(), "does-not-exist"),
		uiDir + "/../custom-ui",
		symlinkUIDir,
		nestedSymUIDir,
	} {
		err := RunServe(context.Background(), ServeConfig{
			DSN:      "postgres://127.0.0.1:1/unused",
			Verifier: verifier,
			UIDir:    badDir,
		})
		if err == nil || !strings.Contains(err.Error(), "ui-dir") {
			t.Fatalf("RunServe(UIDir=%q) expected fail-fast ui-dir error, got %v", badDir, err)
		}
		var outBuf, errBuf bytes.Buffer
		code := RunServeCLI([]string{"--dsn", "postgres://127.0.0.1:1/unused", "--paseto-key", "unused.json", "--ui-dir", badDir}, &outBuf, &errBuf)
		if code != 2 || !strings.Contains(errBuf.String(), "--ui-dir") {
			t.Fatalf("RunServeCLI(--ui-dir %q) expected exit 2, got code=%d stderr=%q", badDir, code, errBuf.String())
		}
	}
}

func TestKeyring_RejectsOversizedFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "huge.json")
	if err := os.WriteFile(p, bytes.Repeat([]byte("a"), maxKeyringBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadEd25519Keyring(p); err == nil || !strings.Contains(err.Error(), "1 MiB") {
		t.Fatalf("expected >1 MiB error, got %v", err)
	}
}

func TestPG_Overlay_RunServeBootstrapAssetsAndMCP(t *testing.T) {
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	tempStore, ts, err := kernel.OpenTempSchemaStore(ctx, dsn)
	if err != nil {
		t.Fatalf("OpenTempSchemaStore: %v", err)
	}
	tempStore.Close()
	t.Cleanup(func() {
		_ = kernel.DropTempSchema(context.Background(), ts)
	})

	wsDir := t.TempDir()
	mustWriteFile(t, filepath.Join(wsDir, "packs", "core", "pack.yaml"), validPackYAML("ov.core", "1.0.0"))
	writeWorkerPlugin(t, filepath.Join(wsDir, "plugins", "w"), "org/my-worker", "1.0.0", nil)
	mustWriteFile(t, filepath.Join(wsDir, "ui", "views.yaml"), "kinds:\n  ov.core.Item:\n    default_plugin: \"org/my-worker\"\n")

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := auth.NewVerifier([]auth.KeyEntry{{KID: "k1", PublicKey: pub}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	payload, _ := json.Marshal(auth.Capability{
		CapVersion: "1", PrincipalID: "usr_ov", PrincipalType: "human",
		IssuedAt: now.Add(-time.Second), ExpiresAt: now.Add(5 * time.Minute),
		AllowedNamespaces: []string{"*"}, AllowedBranches: []string{"main"},
		AllowedPlanes: []string{"intended"}, AllowedOperations: []string{"read"},
		SchemaScopes: []auth.SchemaScope{{Kind: "*"}},
	})
	tok, err := auth.SignToken(priv, []byte(`{"kid":"k1"}`), payload, nil)
	if err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	readyCh := make(chan string, 1)
	srvCtx, srvCancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	scopedDSN := testDSNWithSearchPath(t, ts.DSN, ts.Name)
	go func() {
		done <- RunServe(srvCtx, ServeConfig{
			DSN:                    scopedDSN,
			Addr:                   "127.0.0.1:0",
			Verifier:               verifier,
			WorkspaceDir:           wsDir,
			SystemDir:              filepath.Join(wsDir, "no-sys"),
			AllowUnlockedWorkspace: true,
			MCPEnable:              true,
			MCPBuilder:             mcp.NewHTTPHandler,
			SyncDDL:                true,
			GCInterval:             0,
			Logger:                 slog.New(slog.NewJSONHandler(&logBuf, nil)),
			OnReady:                func(addr string) { readyCh <- addr },
		})
	}()

	var addr string
	select {
	case addr = <-readyCh:
	case err := <-done:
		t.Fatalf("RunServe exited early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for OnReady")
	}

	client := &http.Client{Timeout: 5 * time.Second}
	base := "http://" + addr

	// Unauthenticated /readyz -> 200 {"status":"ok"}.
	rResp, err := client.Get(base + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	rBody, _ := io.ReadAll(rResp.Body)
	rResp.Body.Close()
	if rResp.StatusCode != 200 || rResp.Header.Get("Content-Type") != "application/json" || rResp.Header.Get("Cache-Control") != "no-store" || rResp.Header.Get("X-Content-Type-Options") != "nosniff" || string(rBody) != `{"status":"ok"}` {
		t.Fatalf("unauth /readyz unexpected: code=%d headers=%v body=%q", rResp.StatusCode, rResp.Header, rBody)
	}

	// Unauthenticated /v1/ui/bootstrap -> 401.
	uResp, err := client.Get(base + "/v1/ui/bootstrap")
	if err != nil {
		t.Fatal(err)
	}
	uResp.Body.Close()
	if uResp.StatusCode != 401 {
		t.Fatalf("unauth bootstrap status = %d, want 401", uResp.StatusCode)
	}

	// Authenticated /v1/ui/bootstrap -> 200, no-store, federated entry_url, default_plugin, zero fs paths.
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/ui/bootstrap", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	bResp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	bBody, _ := io.ReadAll(bResp.Body)
	bResp.Body.Close()
	if bResp.StatusCode != 200 || bResp.Header.Get("Cache-Control") != "no-store" || bResp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("bootstrap unexpected: code=%d headers=%v body=%s", bResp.StatusCode, bResp.Header, bBody)
	}
	if !strings.Contains(string(bBody), `"/ext/worker/org~my-worker/index.js"`) || !strings.Contains(string(bBody), `"default_plugin":"org/my-worker"`) {
		t.Fatalf("bootstrap missing expected plugin/view fields: %s", bBody)
	}
	if strings.Contains(string(bBody), wsDir) {
		t.Fatalf("bootstrap leaked workspace dir path: %s", bBody)
	}

	// /ext/worker/org~my-worker/index.js served with Tier A CSP.
	wResp, err := client.Get(base + "/ext/worker/org~my-worker/index.js")
	if err != nil {
		t.Fatal(err)
	}
	wResp.Body.Close()
	if wResp.StatusCode != 200 || wResp.Header.Get("Content-Security-Policy") != workerExtCSP || wResp.Header.Get("Content-Type") != "text/javascript; charset=utf-8" {
		t.Fatalf("worker asset unexpected: code=%d headers=%v", wResp.StatusCode, wResp.Header)
	}

	// POST /mcp initialize + tools/list -> 13 tools.
	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`, 0},
		{`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`, 13},
	} {
		mReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/mcp", strings.NewReader(tc.body))
		mReq.Header.Set("Content-Type", "application/json")
		mResp, err := client.Do(mReq)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(mResp.Body)
		mResp.Body.Close()
		if mResp.StatusCode != 200 {
			t.Fatalf("POST /mcp status = %d body=%s", mResp.StatusCode, raw)
		}
		if tc.want > 0 {
			var parsed struct {
				Result struct {
					Tools []map[string]any `json:"tools"`
				} `json:"result"`
			}
			if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Result.Tools) != tc.want {
				t.Fatalf("tools/list count = %d (err=%v), want %d, body=%s", len(parsed.Result.Tools), err, tc.want, raw)
			}
		}
	}

	srvCancel()
	if err := <-done; err != nil {
		t.Fatalf("RunServe shutdown error: %v", err)
	}
}

func sidecarTestPackYAML() string {
	return `api_version: marrow.pack/v1
id: ov.net
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Device
    fields:
      hostname: { type: string, plane: intended, required: true }
      api_secret: { type: secret_ref, schemes: [vault], plane: intended }
    constraints:
      - id: dev_host_uniq
        primitive: unique_tuple
        enforcement: write_time_invariant
        scope: []
        fields: [hostname]
  - name: BgpAspect
    fields:
      device_ref: { type: entity_ref, target_kind: "Device", plane: intended, required: true }
      local_asn: { type: int64, plane: intended, required: true }
    constraints:
      - id: bgp_sidecar_1to1
        primitive: unique_tuple
        enforcement: write_time_invariant
        scope: []
        fields: [device_ref]
  - name: Interface
    fields:
      device_ref: { type: entity_ref, target_kind: "Device", plane: intended, required: true }
      if_name: { type: string, plane: intended, required: true }
    constraints:
      - id: if_scoped_1toN
        primitive: unique_tuple
        enforcement: write_time_invariant
        scope: [device_ref]
        fields: [if_name]
  - name: SecretAuditAspect
    fields:
      device_ref: { type: entity_ref, target_kind: "ov.net.Device", plane: intended, required: true }
      classification: { type: string, plane: intended }
    constraints:
      - id: audit_sidecar_1to1
        primitive: unique_tuple
        enforcement: write_time_invariant
        scope: []
        fields: [device_ref]
`
}

func TestOverlay_BootstrapSidecarAspectsAndScopeFilter_Offline(t *testing.T) {
	wsDir := t.TempDir()
	mustWriteFile(t, filepath.Join(wsDir, "packs", "net", "pack.yaml"), sidecarTestPackYAML())
	ov, err := LoadOverlay(wsDir, filepath.Join(wsDir, "no-sys"), nil)
	if err != nil {
		t.Fatalf("LoadOverlay: %v", err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := auth.NewVerifier([]auth.KeyEntry{{KID: "k1", PublicKey: pub}})
	if err != nil {
		t.Fatal(err)
	}
	stub := &apiStubStore{
		bindings: []kernel.ConstraintBindingRecord{
			{BindingID: 501, PackID: "ov.net", TargetKind: "ov.net.BgpAspect", ConstraintID: "bgp_sidecar_1to1", Primitive: "unique_tuple", TargetFields: []string{"device_ref"}},
		},
	}
	handler, err := NewServer(Config{Store: stub, Verifier: verifier, Overlay: ov, SecretFields: ov.SecretFields, FieldRules: ov.FieldRules})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	mint := func(c auth.Capability) string {
		now := time.Now().UTC().Truncate(time.Second)
		c.CapVersion, c.IssuedAt, c.ExpiresAt = "1", now.Add(-time.Second), now.Add(5*time.Minute)
		c.AllowedNamespaces = []string{"*"}
		c.AllowedBranches = []string{"*"}
		c.AllowedPlanes = []string{"intended"}
		payload, _ := json.Marshal(c)
		tok, sErr := auth.SignToken(priv, []byte(`{"kid":"k1"}`), payload, nil)
		if sErr != nil {
			t.Fatal(sErr)
		}
		return tok
	}
	fetchBootstrap := func(tok string) bootstrapPayload {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/ui/bootstrap", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, dErr := http.DefaultClient.Do(req)
		if dErr != nil {
			t.Fatal(dErr)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			raw, _ := io.ReadAll(resp.Body)
			t.Fatalf("bootstrap got %d %s", resp.StatusCode, raw)
		}
		var out bootstrapPayload
		if uErr := json.NewDecoder(resp.Body).Decode(&out); uErr != nil {
			t.Fatal(uErr)
		}
		return out
	}

	// 1. Human with revert:force and full scope sees both 1:1 sidecars, excludes 1:N Interface, and gets BindingID=501 hydrated.
	fullBP := fetchBootstrap(mint(auth.Capability{
		PrincipalID: "usr_net", PrincipalType: "human",
		AllowedOperations: []string{"read", "revert:force"},
		SchemaScopes:      []auth.SchemaScope{{Kind: "*"}},
	}))
	if fullBP.Principal == nil || !fullBP.Principal.CanRevertForce || fullBP.Principal.PrincipalID != "usr_net" {
		t.Fatalf("expected human can_revert_force=true, got %+v", fullBP.Principal)
	}
	var devDesc, bgpDesc *schema.KindDescriptor
	for i := range fullBP.Kinds {
		switch fullBP.Kinds[i].KindID {
		case "ov.net.Device":
			devDesc = &fullBP.Kinds[i]
		case "ov.net.BgpAspect":
			bgpDesc = &fullBP.Kinds[i]
		}
	}
	if devDesc == nil || bgpDesc == nil {
		t.Fatalf("missing Device or BgpAspect in bootstrap kinds: %+v", fullBP.Kinds)
	}
	if len(bgpDesc.Constraints) != 1 || bgpDesc.Constraints[0].BindingID != 501 {
		t.Fatalf("expected hydrated BindingID=501 on BgpAspect, got %+v", bgpDesc.Constraints)
	}
	if len(devDesc.SidecarAspects) != 2 || devDesc.SidecarAspects[0].KindID != "ov.net.BgpAspect" || devDesc.SidecarAspects[0].JoinField != "device_ref" || devDesc.SidecarAspects[1].KindID != "ov.net.SecretAuditAspect" {
		t.Fatalf("expected 2 1:1 sidecars [BgpAspect, SecretAuditAspect] (1:N Interface excluded!), got %+v", devDesc.SidecarAspects)
	}

	// 2. Agent without SecretAuditAspect in SchemaScopes gets can_revert_force=false and SecretAuditAspect hidden from sidecar_aspects!
	scopedBP := fetchBootstrap(mint(auth.Capability{
		PrincipalID: "agt_ro", PrincipalType: "agent",
		AllowedOperations: []string{"read"},
		SchemaScopes: []auth.SchemaScope{
			{Kind: "ov.net.Device"},
			{Kind: "ov.net.BgpAspect", FieldMask: []string{"device_ref", "local_asn"}},
			{Kind: "ov.net.Interface"},
		},
	}))
	if scopedBP.Principal == nil || scopedBP.Principal.CanRevertForce {
		t.Fatalf("agent must never have can_revert_force=true: %+v", scopedBP.Principal)
	}
	for _, kd := range scopedBP.Kinds {
		if kd.KindID == "ov.net.SecretAuditAspect" {
			t.Fatalf("out-of-scope SecretAuditAspect leaked in kinds")
		}
		if kd.KindID == "ov.net.Device" {
			if len(kd.SidecarAspects) != 1 || kd.SidecarAspects[0].KindID != "ov.net.BgpAspect" {
				t.Fatalf("expected only BgpAspect sidecar for scoped agent, got %+v", kd.SidecarAspects)
			}
		}
	}
}

func TestOverlay_BootstrapPluginGrantedCapabilitiesLayoutAndAssetDigests_Offline(t *testing.T) {
	wsDir := t.TempDir()
	mustWriteFile(t, filepath.Join(wsDir, "packs", "net", "pack.yaml"), sidecarTestPackYAML())

	pluginDir := filepath.Join(wsDir, "plugins", "rack-view")
	bundleDir := filepath.Join(pluginDir, "dist")
	indexHTML := fmt.Sprintf(`<!doctype html><html><head>%s</head><body><script nonce="__MARROW_CSP_NONCE__">console.log("ok")</script></body></html>`, testMetaCSP)
	chunkJS := `export const version = "1.0.0";`
	mustWriteFile(t, filepath.Join(bundleDir, "index.html"), indexHTML)
	mustWriteFile(t, filepath.Join(bundleDir, "chunks/view.js"), chunkJS)
	digest := testBundleDigest(t, bundleDir)
	mustWriteFile(t, filepath.Join(pluginDir, "plugin.yaml"), fmt.Sprintf(`id: org/rack-view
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
    target_kinds: ["ov.net.Device"]
    label: "Rack Elevation"
    layout:
      min_height_px: 320
      max_height_px: 960
      resizable: true
requested_capabilities:
  operations: ["read_entities", "read_relations", "read_drift", "propose_mutation"]
  schema_kinds: ["ov.net.Device", "ov.net.SecretAuditAspect"]
  planes: ["intended", "observed"]
  clipboard_write: true
network_policy:
  connect_allowlist: []
`, digest))

	workerDir := filepath.Join(wsDir, "plugins", "minimal-worker")
	writeWorkerPlugin(t, workerDir, "org/minimal-worker", "1.0.0", nil)

	ov, err := LoadOverlay(wsDir, filepath.Join(wsDir, "no-sys"), nil)
	if err != nil {
		t.Fatalf("LoadOverlay: %v", err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := auth.NewVerifier([]auth.KeyEntry{{KID: "k1", PublicKey: pub}})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewServer(Config{Store: &apiStubStore{}, Verifier: verifier, Overlay: ov, SecretFields: ov.SecretFields, FieldRules: ov.FieldRules})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	mint := func(c auth.Capability) string {
		now := time.Now().UTC().Truncate(time.Second)
		c.CapVersion, c.IssuedAt, c.ExpiresAt = "1", now.Add(-time.Second), now.Add(5*time.Minute)
		c.AllowedNamespaces = []string{"*"}
		c.AllowedBranches = []string{"b/dev"}
		payload, _ := json.Marshal(c)
		tok, sErr := auth.SignToken(priv, []byte(`{"kid":"k1"}`), payload, nil)
		if sErr != nil {
			t.Fatal(sErr)
		}
		return tok
	}
	fetchRaw := func(tok string) (bootstrapPayload, string) {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/ui/bootstrap", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, dErr := http.DefaultClient.Do(req)
		if dErr != nil {
			t.Fatal(dErr)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("bootstrap got %d %s", resp.StatusCode, raw)
		}
		var out bootstrapPayload
		if uErr := json.Unmarshal(raw, &out); uErr != nil {
			t.Fatal(uErr)
		}
		return out, string(raw)
	}
	findPlugin := func(bp bootstrapPayload, id string) bootstrapPlugin {
		for _, p := range bp.Plugins {
			if p.ID == id {
				return p
			}
		}
		t.Fatalf("plugin %s not found in %+v", id, bp.Plugins)
		return bootstrapPlugin{}
	}

	// 1. Read-only scoped caller: strips propose_mutation, narrows schema_kinds & planes, preserves layout & asset_digests, and emits [] (not null) on minimal worker.
	roBP, roRaw := fetchRaw(mint(auth.Capability{
		PrincipalID:       "agt_ro",
		PrincipalType:     "agent",
		AllowedPlanes:     []string{"intended"},
		AllowedOperations: []string{"read"},
		SchemaScopes:      []auth.SchemaScope{{Kind: "ov.net.Device"}},
	}))
	if strings.Contains(roRaw, `"granted_capabilities":null`) {
		t.Fatalf("granted_capabilities must serialize as [] when empty, got: %s", roRaw)
	}
	roRack := findPlugin(roBP, "org/rack-view")
	wantROGranted := "clipboard_write,read_drift,read_entities,read_relations"
	if got := strings.Join(roRack.GrantedCapabilities, ","); got != wantROGranted {
		t.Fatalf("read-only granted_capabilities = %v, want [%s]", roRack.GrantedCapabilities, wantROGranted)
	}
	if roRack.RequestedCapabilities == nil ||
		strings.Join(roRack.RequestedCapabilities.SchemaKinds, ",") != "ov.net.Device" ||
		strings.Join(roRack.RequestedCapabilities.Planes, ",") != "intended" {
		t.Fatalf("expected filtered requested_capabilities, got %+v", roRack.RequestedCapabilities)
	}
	if len(roRack.Slots) != 1 || roRack.Slots[0].Layout == nil ||
		roRack.Slots[0].Layout.MinHeightPX == nil || *roRack.Slots[0].Layout.MinHeightPX != 320 ||
		roRack.Slots[0].Layout.MaxHeightPX == nil || *roRack.Slots[0].Layout.MaxHeightPX != 960 ||
		!roRack.Slots[0].Layout.Resizable {
		t.Fatalf("unexpected slot layout: %+v", roRack.Slots)
	}
	sumHTML := sha256.Sum256([]byte(indexHTML))
	sumChunk := sha256.Sum256([]byte(chunkJS))
	if roRack.AssetDigests["index.html"] != "sha256:"+hex.EncodeToString(sumHTML[:]) ||
		roRack.AssetDigests["chunks/view.js"] != "sha256:"+hex.EncodeToString(sumChunk[:]) {
		t.Fatalf("unexpected asset_digests: %+v", roRack.AssetDigests)
	}
	roMin := findPlugin(roBP, "org/minimal-worker")
	if roMin.GrantedCapabilities == nil || len(roMin.GrantedCapabilities) != 0 {
		t.Fatalf("expected empty non-nil granted_capabilities on minimal worker, got %#v", roMin.GrantedCapabilities)
	}

	// 2. Write-capable caller on intended plane receives propose_mutation.
	rwBP, _ := fetchRaw(mint(auth.Capability{
		PrincipalID:       "usr_rw",
		PrincipalType:     "human",
		AllowedPlanes:     []string{"intended", "observed"},
		AllowedOperations: []string{"read", "branch.patch"},
		SchemaScopes:      []auth.SchemaScope{{Kind: "*"}},
	}))
	rwRack := findPlugin(rwBP, "org/rack-view")
	wantRWGranted := "clipboard_write,propose_mutation,read_drift,read_entities,read_relations"
	if got := strings.Join(rwRack.GrantedCapabilities, ","); got != wantRWGranted {
		t.Fatalf("write-capable granted_capabilities = %v, want [%s]", rwRack.GrantedCapabilities, wantRWGranted)
	}

	// 3. Observed-only write caller loses propose_mutation because intended plane is denied.
	obsBP, _ := fetchRaw(mint(auth.Capability{
		PrincipalID:       "usr_obs",
		PrincipalType:     "human",
		AllowedPlanes:     []string{"observed"},
		AllowedOperations: []string{"read", "write"},
		SchemaScopes:      []auth.SchemaScope{{Kind: "*"}},
	}))
	obsRack := findPlugin(obsBP, "org/rack-view")
	if slices.Contains(obsRack.GrantedCapabilities, "propose_mutation") {
		t.Fatalf("observed-only caller must not receive propose_mutation: %v", obsRack.GrantedCapabilities)
	}

	// 4. Out-of-scope caller receives zero data read/mutation capabilities.
	noScopeBP, _ := fetchRaw(mint(auth.Capability{
		PrincipalID:       "agt_none",
		PrincipalType:     "agent",
		AllowedPlanes:     []string{"intended"},
		AllowedOperations: []string{"read", "write"},
		SchemaScopes:      []auth.SchemaScope{{Kind: "other.pack.Unrelated"}},
	}))
	noScopeRack := findPlugin(noScopeBP, "org/rack-view")
	if strings.Join(noScopeRack.GrantedCapabilities, ",") != "clipboard_write" {
		t.Fatalf("out-of-scope caller granted_capabilities = %v, want [clipboard_write]", noScopeRack.GrantedCapabilities)
	}
}

func TestPG_Overlay_SidecarAspectsAndEqJoinQuery(t *testing.T) {
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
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

	wsDir := t.TempDir()
	packDir := filepath.Join(wsDir, "packs", "net")
	mustWriteFile(t, filepath.Join(packDir, "pack.yaml"), sidecarTestPackYAML())
	plan, diags, err := schema.CompilePackDDL(packDir, 1)
	if err != nil || len(diags) > 0 {
		t.Fatalf("CompilePackDDL: err=%v diags=%+v", err, diags)
	}
	if err := store.ApplyBundleDDL(ctx, plan); err != nil {
		t.Fatalf("ApplyBundleDDL: %v", err)
	}
	ov, err := LoadOverlay(wsDir, filepath.Join(wsDir, "no-sys"), nil)
	if err != nil {
		t.Fatalf("LoadOverlay: %v", err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := auth.NewVerifier([]auth.KeyEntry{{KID: "k1", PublicKey: pub}})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewServer(Config{Store: store, Verifier: verifier, Overlay: ov, SecretFields: ov.SecretFields, FieldRules: ov.FieldRules})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	now := time.Now().UTC().Truncate(time.Second)
	payload, _ := json.Marshal(auth.Capability{
		CapVersion: "1", PrincipalID: "usr_pg", PrincipalType: "human",
		IssuedAt: now.Add(-time.Second), ExpiresAt: now.Add(5 * time.Minute),
		AllowedNamespaces: []string{"*"}, AllowedBranches: []string{"*"},
		AllowedPlanes: []string{"intended"}, AllowedOperations: []string{"*"},
		SchemaScopes: []auth.SchemaScope{{Kind: "*"}},
	})
	tok, _ := auth.SignToken(priv, []byte(`{"kid":"k1"}`), payload, nil)
	do := func(method, path string, body any) (int, []byte) {
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, srv.URL+path, r)
		req.Header.Set("Authorization", "Bearer "+tok)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, dErr := http.DefaultClient.Do(req)
		if dErr != nil {
			t.Fatal(dErr)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, raw
	}

	// 1. /v1/ui/bootstrap discovers 1:1 sidecars and hydrates live PG BindingID > 0.
	code, raw := do("GET", "/v1/ui/bootstrap", nil)
	if code != 200 {
		t.Fatalf("bootstrap got %d %s", code, raw)
	}
	var bp bootstrapPayload
	if err := json.Unmarshal(raw, &bp); err != nil {
		t.Fatal(err)
	}
	foundBgpBinding := false
	for _, kd := range bp.Kinds {
		if kd.KindID == "ov.net.Device" && len(kd.SidecarAspects) != 2 {
			t.Fatalf("expected 2 1:1 sidecar aspects on Device (1:N Interface excluded), got %+v", kd.SidecarAspects)
		}
		if kd.KindID == "ov.net.BgpAspect" && len(kd.Constraints) == 1 && kd.Constraints[0].BindingID > 0 {
			foundBgpBinding = true
		}
	}
	if !foundBgpBinding {
		t.Fatalf("expected live PG BindingID > 0 on BgpAspect: %+v", bp.Kinds)
	}

	// 2. Open branch, verify missing_entity_ref rejection, create Device + BgpAspect, query via ?eq.device_ref=<id>, reject secret_ref eq filter.
	code, raw = do("POST", "/v1/branches", map[string]any{"name": "b/sidecar-eq"})
	if code != 201 {
		t.Fatalf("create branch: %d %s", code, raw)
	}
	bid := int64(decodeJSON(t, raw)["BranchID"].(float64))
	devID := "00000000-0000-7000-8000-000000002001"
	bgpID := "00000000-0000-7000-8000-000000002002"

	if c, r := do("POST", fmt.Sprintf("/v1/branches/%d/mutations", bid), map[string]any{
		"entities": []map[string]any{{"op": "create", "kind_id": "ov.net.BgpAspect", "entity_id": bgpID, "plane": "intended", "fields": map[string]any{"device_ref": devID, "local_asn": 65001}}},
	}); c != 422 || decodeJSON(t, r)["constraint_kind"] != "missing_entity_ref" {
		t.Fatalf("expected 422 missing_entity_ref for nonexistent device_ref, got %d %s", c, r)
	}

	if c, r := do("POST", fmt.Sprintf("/v1/branches/%d/mutations", bid), map[string]any{
		"entities": []map[string]any{
			{"op": "create", "kind_id": "ov.net.Device", "entity_id": devID, "plane": "intended", "fields": map[string]any{"hostname": "spine-01", "api_secret": "vault://net/spine/key"}},
			{"op": "create", "kind_id": "ov.net.BgpAspect", "entity_id": bgpID, "plane": "intended", "fields": map[string]any{"device_ref": devID, "local_asn": 65001}},
		},
	}); c != 200 {
		t.Fatalf("create Device + BgpAspect failed: %d %s", c, r)
	}

	code, raw = do("GET", fmt.Sprintf("/v1/branches/%d/entities?kind=ov.net.BgpAspect&eq.device_ref=%s", bid, devID), nil)
	if code != 200 {
		t.Fatalf("sidecar ?eq.device_ref query failed: %d %s", code, raw)
	}
	items := decodeJSON(t, raw)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["entity_id"] != bgpID {
		t.Fatalf("expected exact 1:1 sidecar %s, got %s", bgpID, raw)
	}

	if c, r := do("GET", fmt.Sprintf("/v1/branches/%d/entities?kind=ov.net.Device&eq.api_secret=vault://net/spine/key", bid), nil); c != 400 || decodeJSON(t, r)["code"] != "INVALID_REQUEST" {
		t.Fatalf("expected 400 INVALID_REQUEST on secret_ref eq filter, got %d %s", c, r)
	}
}
