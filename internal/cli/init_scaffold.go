package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/marrow-nsot/marrow/internal/schema"
)

const (
	initPackUsage   = "usage: marrow init pack [--out <dir>] [--json] <id>"
	initPluginUsage = "usage: marrow init plugin --tier=worker|webview [--out <dir>] [--json] <id>"
	initThemeUsage  = "usage: marrow init theme [--out <dir>] [--json] <id>"
)

var (
	initPackIDRe   = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
	initPluginIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)
)

type initOptions struct {
	outDir, tier, id string
	asJSON           bool
}

// RunInitPack executes "marrow init pack [--out <dir>] [--json] <id>".
// It returns 0 on pass, 1 on overwrite refusal, and 2 on usage or I/O errors.
func RunInitPack(args []string, stdout, stderr io.Writer) int {
	start := time.Now()
	opts, err := parseInitArgs(args, false)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n%s\n", err, initPackUsage)
		return 2
	}
	if !initPackIDRe.MatchString(opts.id) {
		fmt.Fprintf(stderr, "invalid pack id %q: use dotted lowercase like demo.starter\n", opts.id)
		return 2
	}
	target, err := resolveInitTarget(opts.id, opts.outDir)
	if err != nil {
		fmt.Fprintf(stderr, "invalid target path: %v\n", err)
		return 2
	}
	return writeScaffold("marrow init pack", start, target, packScaffoldFiles(opts.id), opts.asJSON, stdout, stderr)
}

// RunInitPlugin executes "marrow init plugin --tier=worker|webview [--out <dir>] [--json] <id>".
// It returns 0 on pass, 1 on overwrite refusal, and 2 on usage or I/O errors.
func RunInitPlugin(args []string, stdout, stderr io.Writer) int {
	start := time.Now()
	opts, err := parseInitArgs(args, true)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n%s\n", err, initPluginUsage)
		return 2
	}
	if opts.tier != "worker" && opts.tier != "webview" {
		fmt.Fprintf(stderr, "explicit --tier=worker or --tier=webview is required\n%s\n", initPluginUsage)
		return 2
	}
	if !validPluginID(opts.id) {
		fmt.Fprintf(stderr, "invalid plugin id %q\n", opts.id)
		return 2
	}
	target, err := resolveInitTarget(opts.id, opts.outDir)
	if err != nil {
		fmt.Fprintf(stderr, "invalid target path: %v\n", err)
		return 2
	}
	return writeScaffold("marrow init plugin", start, target, pluginScaffoldFiles(opts.id, opts.tier), opts.asJSON, stdout, stderr)
}

// RunInitTheme executes "marrow init theme [--out <dir>] [--json] <id>".
func RunInitTheme(args []string, stdout, stderr io.Writer) int {
	start := time.Now()
	opts, err := parseInitArgs(args, false)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n%s\n", err, initThemeUsage)
		return 2
	}
	if !regexp.MustCompile(`^[a-z][a-z0-9._-]{1,63}$`).MatchString(opts.id) {
		fmt.Fprintf(stderr, "invalid theme id %q\n", opts.id)
		return 2
	}
	target, err := resolveInitTarget(opts.id, opts.outDir)
	if err != nil {
		fmt.Fprintf(stderr, "invalid target path: %v\n", err)
		return 2
	}
	themeYAML := fmt.Sprintf(`api_version: marrow.theme/v1
id: %s
version: 1.0.0
themes:
  - name: default-light
    color_scheme: light
    density: default
    tokens:
      "--marrow-bg-canvas": "#f4f4f5"
      "--marrow-bg-surface": "#ffffff"
      "--marrow-fg-primary": "#09090b"
      "--marrow-fg-muted": "#52525b"
      "--marrow-border-default": "#d4d4d8"
      "--marrow-accent": "#1d4ed8"
      "--marrow-status-ok": "#15803d"
      "--marrow-status-drift": "#b45309"
      "--marrow-status-error": "#b91c1c"
      "--marrow-font-sans": "Inter, ui-sans-serif, system-ui"
      "--marrow-font-mono": "JetBrains Mono, ui-monospace, monospace"
      "--marrow-radius-sm": "3px"
      "--marrow-radius-md": "6px"
`, opts.id)
	skillMD := fmt.Sprintf(`---
name: %s
description: Marrow Theme Pack providing WCAG-checked zinc-neutral tokens.
inputs: theme.yaml with closed 13 --marrow-* tokens
outputs: validated marrow.theme/v1 theme pack
constraints: zero raw CSS; contrast >= 4.5:1
verification: marrow extension build . && marrow extension sign theme.yaml --key key.pem --key-id k1
---
# %s
Edit tokens in theme.yaml using only the 13 canonical --marrow-* keys.
`, opts.id, opts.id)
	return writeScaffold("marrow init theme", start, target, map[string][]byte{"theme.yaml": []byte(themeYAML), "SKILL.md": []byte(skillMD)}, opts.asJSON, stdout, stderr)
}

func parseFlagValue(args []string, idx *int, name string) (string, error) {
	arg := args[*idx]
	if arg == name {
		if *idx+1 >= len(args) {
			return "", fmt.Errorf("missing value for %s", name)
		}
		*idx++
		return args[*idx], nil
	}
	return strings.TrimPrefix(arg, name+"="), nil
}

func parseInitArgs(args []string, allowTier bool) (initOptions, error) {
	var opts initOptions
	var pos []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		var err error
		switch {
		case arg == "--json":
			opts.asJSON = true
		case arg == "--out" || strings.HasPrefix(arg, "--out="):
			opts.outDir, err = parseFlagValue(args, &i, "--out")
		case allowTier && (arg == "--tier" || strings.HasPrefix(arg, "--tier=")):
			opts.tier, err = parseFlagValue(args, &i, "--tier")
		case strings.HasPrefix(arg, "-"):
			return opts, fmt.Errorf("unknown flag %q", arg)
		default:
			pos = append(pos, arg)
		}
		if err != nil {
			return opts, err
		}
	}
	if len(pos) != 1 {
		return opts, errors.New("expected exactly one <id>")
	}
	opts.id = pos[0]
	return opts, nil
}

func validPluginID(id string) bool {
	return initPluginIDRe.MatchString(id) &&
		!strings.Contains(id, "..") && !strings.Contains(id, "//") &&
		!strings.Contains(id, `\`) && !strings.HasPrefix(id, ".") && !strings.HasSuffix(id, "/")
}

func resolveInitTarget(id, outDir string) (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	raw := outDir
	if raw == "" {
		raw = strings.ReplaceAll(id, "/", "-")
	}
	if strings.TrimSpace(raw) == "" || strings.Contains(raw, `\`) {
		return "", fmt.Errorf("unsafe path %q", raw)
	}
	segs, isAbs := strings.Split(filepath.ToSlash(raw), "/"), filepath.IsAbs(raw)
	for i, s := range segs {
		if s == ".." {
			return "", fmt.Errorf("path traversal %q is forbidden", raw)
		}
		if (!isAbs || i == len(segs)-1) && strings.HasPrefix(s, ".") && s != "" {
			return "", fmt.Errorf("dot segment in %q is forbidden", raw)
		}
	}
	target := filepath.Clean(raw)
	if !isAbs {
		target = filepath.Join(cwd, target)
		if err := ensureWithinBase(cwd, target); err != nil {
			return "", err
		}
		return target, nil
	}
	if parent := filepath.Dir(target); parent != "" {
		if _, err := os.Lstat(parent); err == nil {
			realParent, rErr := filepath.EvalSymlinks(parent)
			if rErr != nil {
				return "", rErr
			}
			target = filepath.Join(realParent, filepath.Base(target))
		}
	}
	return target, nil
}

func ensureWithinBase(base, target string) error {
	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("target %q escapes base directory", target)
	}
	parent := filepath.Dir(target)
	if _, statErr := os.Lstat(parent); statErr == nil {
		realParent, rErr := filepath.EvalSymlinks(parent)
		if rErr != nil {
			return rErr
		}
		pRel, rErr := filepath.Rel(realBase, realParent)
		if rErr != nil || pRel == ".." || strings.HasPrefix(pRel, ".."+string(os.PathSeparator)) {
			return fmt.Errorf("parent %q escapes base directory via symlink", parent)
		}
	}
	return nil
}

func writeScaffold(tool string, start time.Time, target string, files map[string][]byte, asJSON bool, stdout, stderr io.Writer) int {
	if err := os.Mkdir(target, 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return writeReport(schema.LintReport{
				Tool: tool, Status: "fail", ElapsedMs: time.Since(start).Milliseconds(),
				Diagnostics: []schema.Diagnostic{{
					Severity: "error", Code: "TARGET_EXISTS", Path: target, ConstraintKind: "filesystem",
					Message: "Target path already exists.", FixHint: "Remove the existing path or choose another --out directory.",
				}},
			}, asJSON, stdout, stderr)
		}
		fmt.Fprintf(stderr, "mkdir %s: %v\n", target, err)
		return 2
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(target)
		}
	}()
	for _, rel := range sortedKeys(files) {
		full := filepath.Join(target, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			fmt.Fprintf(stderr, "mkdir %s: %v\n", filepath.Dir(full), err)
			return 2
		}
		if err := os.WriteFile(full, files[rel], 0o644); err != nil {
			fmt.Fprintf(stderr, "write %s: %v\n", full, err)
			return 2
		}
	}
	cleanup = false
	return writeReport(schema.LintReport{Tool: tool, Status: "pass", ElapsedMs: time.Since(start).Milliseconds(), Diagnostics: []schema.Diagnostic{}}, asJSON, stdout, stderr)
}

func sortedKeys(files map[string][]byte) []string {
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func bundleDigest(files map[string][]byte) string {
	h := sha256.New()
	for _, k := range sortedKeys(files) {
		s := sha256.Sum256(files[k])
		h.Write([]byte(k + "\x00" + hex.EncodeToString(s[:]) + "\n"))
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func packScaffoldFiles(id string) map[string][]byte {
	packYAML := fmt.Sprintf(`api_version: marrow.pack/v1
id: %s
version: 0.1.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Item
    fields:
      code: { type: string, plane: intended, required: true }
      state: { type: enum, values: [active, paused], plane: paired, owners: { intended: intended, observed: observed }, observed_constraint: warn_and_drift }
      priority: { type: int32, plane: intended, intended_constraints: { range: [1, 10] } }
      credential_ref: { type: secret_ref, schemes: [vault, env], plane: intended }
    constraints:
      - { id: item_code_unique, primitive: unique_tuple, enforcement: write_time_invariant, scope: [], fields: [code], null_semantics: nulls_not_distinct }
    ui_hints:
      display_field: code
      list_columns: [code, state, priority]
      field_sections:
        - { label: "Core", fields: [code, state, priority] }
        - { label: "Secrets", fields: [credential_ref] }
      status_mapping: { active: ok, paused: warn }
      unit_suffix: { priority: "pri" }
      default_sort: { field: code, dir: asc }
`, id)
	fixtureYAML := `valid_entities:
  - { kind: Item, plane: intended, fields: { code: "item-alpha", state: "active", priority: 5, credential_ref: "env://STARTER_TOKEN" } }
invalid_entities:
  - { kind: Item, plane: intended, fields: { state: "active", priority: 5 }, expected_error_code: "MISSING_REQUIRED_FIELD" }
  - { kind: Item, plane: intended, fields: { code: "item-bad-priority", state: "active", priority: 99 }, expected_error_code: "RANGE_VIOLATION" }
`
	return map[string][]byte{
		"pack.yaml":             []byte(packYAML),
		"fixtures/starter.yaml": []byte(fixtureYAML),
		"SKILL.md":              []byte(starterSkillMD(id, "marrow pack lint . --json and marrow pack test --dsn <url> . --json")),
	}
}

func pluginScaffoldFiles(id, tier string) map[string][]byte {
	sdkDTS := "export interface MarrowReadyMessage { type: \"marrow:ready\"; nonce: string; }\nexport interface MarrowInitMessage { type: \"marrow:init\"; protocol: \"1.0\"; nonce: string; context?: Record<string, unknown>; }\nexport interface MarrowHostPort { postMessage(message: unknown): void; onmessage: ((event: MessageEvent<unknown>) => void) | null; }\n"
	uiFiles := map[string][]byte{"marrow-sdk.d.ts": []byte(sdkDTS)}
	var epYAML, slotsYAML string
	if tier == "worker" {
		uiFiles["index.js"] = []byte(`const starterNode = { kind: "stack", gap: 4, children: [{ kind: "badge", label: "Starter Ready", tone: "ok" }, { kind: "mono", text: "marrow.ui.sdk/v1" }] };
const handleRpc = (target, msg) => {
  if (!msg || typeof msg !== "object" || msg.jsonrpc !== "2.0" || msg.id === undefined) return;
  if (msg.method === "slot.render") target.postMessage({ jsonrpc: "2.0", id: msg.id, result: starterNode });
  else if (msg.method) target.postMessage({ jsonrpc: "2.0", id: msg.id, result: { ok: true } });
};
self.onmessage = (e) => {
  const p = e.ports && e.ports[0];
  if (p) {
    p.onmessage = (ev) => handleRpc(p, ev.data);
    p.postMessage({ type: "marrow:ready", nonce: String((e.data && e.data.nonce) || "") });
    return;
  }
  handleRpc(self, e.data);
};
`)
		epYAML = fmt.Sprintf("      tier: declarative_worker\n      asset_bundle: \"ui\"\n      bundle_digest: %q\n      index: \"index.js\"\n      csp: \"default-src 'none'; script-src 'self'; connect-src 'none'; worker-src 'none'\"", bundleDigest(uiFiles))
		slotsYAML = "      - { slot_id: \"entity.summary_card\", target_kinds: [\"demo.starter.Item\"], label: \"Starter Card\" }"
	} else {
		uiFiles["index.html"] = []byte(`<!doctype html><html lang="en"><head><meta charset="utf-8">` +
			`<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'nonce-__MARROW_CSP_NONCE__' blob:; style-src 'unsafe-inline' blob:; img-src data: blob:; font-src data: blob:; worker-src blob:; child-src blob:; connect-src 'none'; base-uri 'none'; form-action 'none'">` +
			`<title>Marrow Plugin Starter</title><style>` +
			`body{margin:0;padding:12px;background:var(--marrow-bg-canvas);color:var(--marrow-fg-primary);font-family:var(--marrow-font-sans)}` +
			`.card{background:var(--marrow-bg-surface);border:1px solid var(--marrow-border-default);border-radius:var(--marrow-radius-md);padding:12px}` +
			`.meta{color:var(--marrow-fg-muted);font-family:var(--marrow-font-mono)}</style></head>` +
			`<body><div class="card"><div>Marrow webview starter</div><div id="status" class="meta">Waiting for host port</div></div>` +
			`<script nonce="__MARROW_CSP_NONCE__">const nonce=new URLSearchParams(location.hash.slice(1)).get("nonce")||"";` +
			`const root=document.documentElement;const applyTheme=(t)=>{if(!t||typeof t!=="object")return;` +
			`const tok=t.design_tokens||t.tokens;if(tok&&typeof tok==="object"){for(const[k,v]of Object.entries(tok)){if(k.startsWith("--marrow-")&&typeof v==="string")root.style.setProperty(k,v);}}` +
			`if(typeof t.color_scheme==="string")root.dataset.theme=t.color_scheme;` +
			`if(typeof t.density==="string")root.dataset.density=t.density;};` +
			`let readyDone=false;` +
			`window.addEventListener("message",(e)=>{const d=e.data;if(readyDone||!d||d.type!=="marrow:init"||d.nonce!==nonce||!e.ports||!e.ports[0])return;` +
			`readyDone=true;const p=e.ports[0];applyTheme(d.context);document.getElementById("status").textContent="Connected";` +
			`p.onmessage=(ev)=>{const m=ev.data;if(!m||typeof m!=="object")return;` +
			`if(m.type==="theme.sync"||m.method==="theme.sync")applyTheme(m.params||m.payload||m);` +
			`else if(m.type==="events.notify"||m.method==="events.notify"||m.method==="context.themeChanged"){const prm=m.params||m.payload||m;if((prm.event||prm.kind||m.method)==="context.themeChanged")applyTheme(prm.payload||prm.data||prm);}};});` +
			`window.parent.postMessage({type:"marrow:ready",nonce},"*");</script></body></html>` + "\n")
		epYAML = fmt.Sprintf("      tier: webview_iframe\n      profile: profile_2\n      asset_bundle: \"ui\"\n      bundle_digest: %q\n      index: \"index.html\"\n      sandbox: \"allow-scripts\"", bundleDigest(uiFiles))
		slotsYAML = "      - { slot_id: \"entity.tab\", target_kinds: [\"demo.starter.Item\"], label: \"Starter View\", layout: { min_height_px: 200, max_height_px: 800, resizable: true } }"
	}
	manifest := fmt.Sprintf(`ui_extensions:
  - id: %s
    version: 0.1.0
    sdk_protocol_range: "^1.0"
    entrypoint:
%s
    slots:
%s
    requested_capabilities: { operations: ["read_entities"], schema_kinds: ["demo.starter.Item"], planes: ["intended"], clipboard_write: false, wasm: false }
    network_policy: { connect_allowlist: [] }
`, id, epYAML, slotsYAML)
	out := map[string][]byte{"plugin.yaml": []byte(manifest), "SKILL.md": []byte(starterSkillMD(id, "marrow plugin verify . --json"))}
	for k, v := range uiFiles {
		out["ui/"+k] = v
	}
	return out
}

func starterSkillMD(id, verifyCmd string) string {
	slug := strings.NewReplacer(".", "-", "/", "-", "_", "-").Replace(strings.ToLower(id))
	return fmt.Sprintf(`---
name: %s
description: Author and verify this Marrow extension with local CLI checks.
license: Apache-2.0
compatibility: Requires marrow CLI; live pack tests require PostgreSQL 18.
metadata: { marrow_pack_api: "marrow.pack/v1", marrow_ui_sdk: "marrow.ui.sdk/v1" }
allowed-tools: Read Write Edit Bash
---

# Extension Authoring Rules

1. Assign every field to intended, observed, or paired.
2. Store secrets outside Marrow. Use secret_ref URIs only.
3. Limit ui_hints to the six ratified keys.
4. Use --marrow-* CSS tokens only. Avoid raw hex values.
5. Run until exit code 0: %s.
`, slug, verifyCmd)
}
