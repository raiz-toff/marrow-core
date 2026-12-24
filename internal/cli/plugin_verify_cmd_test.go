package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marrow-nsot/marrow/internal/schema"
)

func writeTestPlugin(t *testing.T, html string, overrideDigest string) string {
	t.Helper()
	root := t.TempDir()
	bundleDir := filepath.Join(root, "ui")
	if err := os.MkdirAll(bundleDir, 0o755); err != nil {
		t.Fatalf("mkdir ui: %v", err)
	}
	htmlBytes := []byte(html)
	if err := os.WriteFile(filepath.Join(bundleDir, "index.html"), htmlBytes, 0o644); err != nil {
		t.Fatalf("write index.html: %v", err)
	}

	digest := overrideDigest
	if digest == "" {
		fileSum := sha256.Sum256(htmlBytes)
		manifestSum := sha256.Sum256([]byte("index.html\x00" + hex.EncodeToString(fileSum[:]) + "\n"))
		digest = "sha256:" + hex.EncodeToString(manifestSum[:])
	}

	manifest := fmt.Sprintf(`ui_extensions:
  - id: test.widget
    version: 1.0.0
    sdk_protocol_range: "^1.0"
    entrypoint:
      tier: webview_iframe
      profile: profile_2
      asset_bundle: "ui"
      bundle_digest: %q
      index: "index.html"
    slots:
      - slot_id: "entity.tab"
        target_kinds: ["net.core.Node"]
        label: "Widget"
        layout: { min_height_px: 200, max_height_px: 800, resizable: true }
    requested_capabilities:
      operations: ["read_entities"]
      schema_kinds: ["net.core.Node"]
      planes: ["intended"]
      clipboard_write: false
    network_policy:
      connect_allowlist: []
`, digest)
	if err := os.WriteFile(filepath.Join(root, "plugin.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatalf("write plugin.yaml: %v", err)
	}
	return root
}

func TestRunPluginVerify_PassFailAndUsage(t *testing.T) {
	validHTML := `<!doctype html><html><head><meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'nonce-abc' blob: 'wasm-unsafe-eval'; style-src 'unsafe-inline' blob:; img-src data: blob:; font-src data: blob:; worker-src blob:; child-src blob:; connect-src 'none'; base-uri 'none'; form-action 'none'"></head><body><script>console.log("ok")</script></body></html>`

	t.Run("valid json exits 0", func(t *testing.T) {
		dir := writeTestPlugin(t, validHTML, "")
		var out, errBuf bytes.Buffer
		code := RunPluginVerify([]string{"--json", dir}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d; stdout=%s stderr=%s", code, out.String(), errBuf.String())
		}
		var rep schema.LintReport
		if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, out.String())
		}
		if rep.Tool != "marrow plugin verify" || rep.Status != "pass" || len(rep.Diagnostics) != 0 {
			t.Fatalf("unexpected report: %+v", rep)
		}
	})

	t.Run("valid human exits 0", func(t *testing.T) {
		dir := writeTestPlugin(t, validHTML, "")
		var out, errBuf bytes.Buffer
		code := RunPluginVerify([]string{dir}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d; stdout=%s stderr=%s", code, out.String(), errBuf.String())
		}
		if !strings.Contains(out.String(), "PASS") {
			t.Fatalf("expected PASS in stdout: %s", out.String())
		}
	})

	t.Run("invalid digest exits 1 with json", func(t *testing.T) {
		badDigest := "sha256:" + strings.Repeat("0", 64)
		dir := writeTestPlugin(t, validHTML, badDigest)
		var out, errBuf bytes.Buffer
		code := RunPluginVerify([]string{"--json", dir}, &out, &errBuf)
		if code != 1 {
			t.Fatalf("expected exit 1, got %d; stdout=%s stderr=%s", code, out.String(), errBuf.String())
		}
		var rep schema.LintReport
		if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, out.String())
		}
		if rep.Status != "fail" || len(rep.Diagnostics) == 0 {
			t.Fatalf("expected fail diagnostics, got %+v", rep)
		}
	})

	t.Run("missing path and bad flags exit 2", func(t *testing.T) {
		cases := [][]string{
			nil,
			{"--unknown", "x"},
			{filepath.Join(t.TempDir(), "does-not-exist")},
		}
		for _, args := range cases {
			var out, errBuf bytes.Buffer
			code := RunPluginVerify(args, &out, &errBuf)
			if code != 2 {
				t.Fatalf("args=%v expected exit 2, got %d; stderr=%q", args, code, errBuf.String())
			}
		}
	})
}
