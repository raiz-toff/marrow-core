package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/marrow-nsot/marrow/internal/schema"
	"go.yaml.in/yaml/v3"
)

func assertSkillFrontmatter(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read SKILL.md: %v", err)
	}
	parts := strings.SplitN(string(raw), "---", 3)
	if len(parts) < 3 {
		t.Fatalf("SKILL.md missing YAML frontmatter:\n%s", string(raw))
	}
	var fm map[string]any
	if err := yaml.Unmarshal([]byte(parts[1]), &fm); err != nil {
		t.Fatalf("parse frontmatter: %v", err)
	}
	keys := make([]string, 0, len(fm))
	for k := range fm {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	want := []string{"allowed-tools", "compatibility", "description", "license", "metadata", "name"}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("SKILL.md keys = %v, want %v", keys, want)
	}
}

func TestRunInitPack_ValidAndLintPass(t *testing.T) {
	tmp := t.TempDir()
	outDir := filepath.Join(tmp, "starter-pack")
	var out, errBuf bytes.Buffer

	// Trailing flags after <id>
	code := RunInitPack([]string{"demo.starter", "--out", outDir, "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d; stdout=%s stderr=%s", code, out.String(), errBuf.String())
	}
	if !strings.Contains(out.String(), `"diagnostics": []`) && !strings.Contains(out.String(), `"diagnostics":[]`) {
		t.Fatalf("expected empty diagnostics array, got: %s", out.String())
	}
	var rep schema.LintReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if rep.Tool != "marrow init pack" || rep.Status != "pass" || len(rep.Diagnostics) != 0 {
		t.Fatalf("unexpected report: %+v", rep)
	}
	assertSkillFrontmatter(t, filepath.Join(outDir, "SKILL.md"))

	lintRep, err := schema.LintPath(outDir, schema.LintOptions{})
	if err != nil {
		t.Fatalf("LintPath error: %v", err)
	}
	if lintRep.Status != "pass" || len(lintRep.Diagnostics) != 0 {
		t.Fatalf("generated pack failed lint: %+v", lintRep)
	}
	if lintRep.ElapsedMs >= 200 {
		t.Fatalf("lint exceeded 200 ms: %d ms", lintRep.ElapsedMs)
	}
	if _, cDiags, err := schema.CompilePackDDL(outDir, 1); err != nil || len(cDiags) > 0 {
		t.Fatalf("CompilePackDDL failed: err=%v diags=%+v", err, cDiags)
	}
}

func TestRunInitPlugin_WorkerAndWebviewVerifyPass(t *testing.T) {
	for _, tc := range []struct {
		name string
		id   string
		tier string
	}{
		{name: "worker", id: "org/my-worker", tier: "worker"},
		{name: "webview", id: "org.my.view", tier: "webview"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outDir := filepath.Join(t.TempDir(), tc.name+"-plugin")
			var out, errBuf bytes.Buffer
			code := RunInitPlugin([]string{"--tier=" + tc.tier, "--out", outDir, "--json", tc.id}, &out, &errBuf)
			if code != 0 {
				t.Fatalf("expected exit 0, got %d; stdout=%s stderr=%s", code, out.String(), errBuf.String())
			}
			assertSkillFrontmatter(t, filepath.Join(outDir, "SKILL.md"))

			vRep, err := schema.VerifyPluginPath(outDir)
			if err != nil {
				t.Fatalf("VerifyPluginPath error: %v", err)
			}
			if vRep.Status != "pass" || len(vRep.Diagnostics) != 0 {
				t.Fatalf("generated %s plugin failed verify: %+v", tc.tier, vRep)
			}
			if vRep.ElapsedMs >= 200 {
				t.Fatalf("verify exceeded 200 ms: %d ms", vRep.ElapsedMs)
			}
			manifestRaw, err := os.ReadFile(filepath.Join(outDir, "plugin.yaml"))
			if err != nil {
				t.Fatalf("read plugin.yaml: %v", err)
			}
			manifestStr := string(manifestRaw)
			if !strings.Contains(manifestStr, "wasm: false") {
				t.Fatalf("plugin.yaml missing wasm: false:\n%s", manifestStr)
			}
			if tc.tier == "worker" {
				if !strings.Contains(manifestStr, `csp: "default-src 'none'; script-src 'self'; connect-src 'none'; worker-src 'none'"`) {
					t.Fatalf("worker plugin.yaml missing script-src 'self' CSP:\n%s", manifestStr)
				}
				jsRaw, err := os.ReadFile(filepath.Join(outDir, "ui", "index.js"))
				if err != nil {
					t.Fatalf("read ui/index.js: %v", err)
				}
				js := string(jsRaw)
				for _, needle := range []string{`marrow:ready`, `slot.render`, `kind: "stack"`, `kind: "badge"`, `Starter Ready`, `marrow.ui.sdk/v1`} {
					if !strings.Contains(js, needle) {
						t.Fatalf("worker ui/index.js missing %q:\n%s", needle, js)
					}
				}
			} else {
				if !strings.Contains(manifestStr, `sandbox: "allow-scripts"`) || strings.Contains(manifestStr, "allow-forms") {
					t.Fatalf("webview plugin.yaml expected tightened sandbox allow-scripts:\n%s", manifestStr)
				}
				htmlRaw, err := os.ReadFile(filepath.Join(outDir, "ui", "index.html"))
				if err != nil {
					t.Fatalf("read ui/index.html: %v", err)
				}
				html := string(htmlRaw)
				if strings.Contains(html, "'wasm-unsafe-eval'") {
					t.Fatalf("webview ui/index.html must omit 'wasm-unsafe-eval' by default:\n%s", html)
				}
				readyIdx := strings.Index(html, `window.parent.postMessage({type:"marrow:ready",nonce},"*")`)
				initIdx := strings.Index(html, `d.type!=="marrow:init"`)
				if readyIdx < 0 || initIdx < 0 {
					t.Fatalf("webview ui/index.html missing immediate marrow:ready post or marrow:init listener:\n%s", html)
				}
				for _, needle := range []string{`root.style.setProperty`, `root.dataset.theme`, `root.dataset.density`, `theme.sync`, `context.themeChanged`, `Connected`} {
					if !strings.Contains(html, needle) {
						t.Fatalf("webview ui/index.html missing %q:\n%s", needle, html)
					}
				}
			}
		})
	}
}

func TestRunInit_DefaultFlatDirFromOrgName(t *testing.T) {
	tmp := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	var out, errBuf bytes.Buffer
	code := RunInitPlugin([]string{"org/my-worker", "--tier=worker"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d; stderr=%s", code, errBuf.String())
	}
	flat := filepath.Join(tmp, "org-my-worker")
	if _, err := os.Stat(filepath.Join(flat, "plugin.yaml")); err != nil {
		t.Fatalf("expected flat dir %s: %v", flat, err)
	}
}

func TestRunInit_OverwriteRefusalExit1(t *testing.T) {
	tmp := t.TempDir()
	emptyDir := filepath.Join(tmp, "empty-dir")
	if err := os.Mkdir(emptyDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	dangling := filepath.Join(tmp, "dangling-link")
	if err := os.Symlink(filepath.Join(tmp, "missing-target"), dangling); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	existingFile := filepath.Join(tmp, "existing-file")
	if err := os.WriteFile(existingFile, []byte("x"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	for _, target := range []string{emptyDir, dangling, existingFile} {
		var out, errBuf bytes.Buffer
		code := RunInitPack([]string{"--out", target, "--json", "demo.starter"}, &out, &errBuf)
		if code != 1 {
			t.Fatalf("target=%s expected exit 1, got %d; stdout=%s stderr=%s", target, code, out.String(), errBuf.String())
		}
		var rep schema.LintReport
		if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, out.String())
		}
		if rep.Status != "fail" || len(rep.Diagnostics) != 1 || rep.Diagnostics[0].Code != "TARGET_EXISTS" {
			t.Fatalf("unexpected report: %+v", rep)
		}
	}
}

func TestRunInit_ValidationAndTraversalExit2(t *testing.T) {
	tmp := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	outside := t.TempDir()
	escapeLink := filepath.Join(tmp, "escape")
	if err := os.Symlink(outside, escapeLink); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	packCases := [][]string{
		{"Bad.ID"},
		{"single"},
		{"demo.starter", "--out", "../escape"},
		{"demo.starter", "--out", "escape/nested"},
		{"demo.starter", "--out", ".hidden"},
		{"demo.starter", "--out", `a\b`},
		{"demo.starter", "--unknown"},
	}
	for _, args := range packCases {
		var out, errBuf bytes.Buffer
		if code := RunInitPack(args, &out, &errBuf); code != 2 {
			t.Fatalf("pack args=%v expected exit 2, got %d; stderr=%s", args, code, errBuf.String())
		}
	}

	pluginCases := [][]string{
		{"org/my-worker"},
		{"org/my-worker", "--tier=invalid"},
		{"../bad", "--tier=worker"},
		{"org//bad", "--tier=worker"},
		{`org\bad`, "--tier=worker"},
		{".hidden", "--tier=worker"},
		{"org/bad/", "--tier=worker"},
	}
	for _, args := range pluginCases {
		var out, errBuf bytes.Buffer
		if code := RunInitPlugin(args, &out, &errBuf); code != 2 {
			t.Fatalf("plugin args=%v expected exit 2, got %d; stderr=%s", args, code, errBuf.String())
		}
	}
}
