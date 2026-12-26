package schema

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	pluginIDRe          = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*(?:/[A-Za-z0-9][A-Za-z0-9._-]*)?$`)
	metaTagRe           = regexp.MustCompile(`(?is)<meta\b(?:[^"'>]|"[^"]*"|'[^']*')*>`)
	htmlAttrRe          = regexp.MustCompile(`(?is)([a-z0-9_-]+)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+))`)
	scriptOpenRe        = regexp.MustCompile(`(?is)<script(?:\s+(?:[^"'>]|"[^"]*"|'[^']*')*|/?)>`)
	scriptCloseRe       = regexp.MustCompile(`(?i)</script(?:[>\s]|$)`)
	nonNewlineRe        = regexp.MustCompile(`[^\n]`)
	tierAForbiddenRe    = regexp.MustCompile(`\b(?:XMLHttpRequest|WebSocket|localStorage|sessionStorage|indexedDB)\b|\bfetch\s*\(|\bdocument\s*\.\s*cookie\b|\[\s*["'` + "`" + `](?:fetch|XMLHttpRequest|WebSocket|localStorage|sessionStorage|indexedDB|cookie)["'` + "`" + `]\s*\]`)
	profile2ForbiddenRe = regexp.MustCompile(`\b(?:localStorage|sessionStorage|indexedDB|instantiateStreaming)\b|\bfetch\s*\(|\bdocument\s*\.\s*cookie\b|\[\s*["'` + "`" + `](?:fetch|localStorage|sessionStorage|indexedDB|cookie|instantiateStreaming)["'` + "`" + `]\s*\]`)
	allowedSlotsByTier  = map[string]map[string]bool{
		"declarative_worker": {"entity.badge": true, "entity.header_action": true, "entity.summary_card": true, "field.renderer": true, "table.column_cell": true, "command.palette_action": true},
		"webview_iframe":     {"entity.tab": true, "branch.diff_view": true, "topology.canvas": true, "app.full_page": true},
	}
)

// IsValidPluginID reports whether id is a valid single- or org/name-federated plugin ID.
func IsValidPluginID(id string) bool {
	return !strings.Contains(id, "..") && pluginIDRe.MatchString(id)
}

// PluginSlotLayout bounds the height and resizability of a UI Extension mount slot.
type PluginSlotLayout struct {
	MinHeightPX *int `json:"min_height_px,omitempty"`
	MaxHeightPX *int `json:"max_height_px,omitempty"`
	Resizable   bool `json:"resizable"`
}

// PluginCapabilities declares operations, kinds, planes, clipboard, and WASM access for a UI Extension.
type PluginCapabilities struct {
	Operations     []string `json:"operations,omitempty"`
	SchemaKinds    []string `json:"schema_kinds,omitempty"`
	Planes         []string `json:"planes,omitempty"`
	ClipboardWrite bool     `json:"clipboard_write"`
	Wasm           bool     `json:"wasm,omitempty" yaml:"wasm,omitempty"`
}

// PluginSlot describes a declared UI Extension mount slot.
type PluginSlot struct {
	SlotID      string            `json:"slot_id"`
	TargetKinds []string          `json:"target_kinds,omitempty"`
	Label       string            `json:"label,omitempty"`
	Layout      *PluginSlotLayout `json:"layout,omitempty"`
}

// VerifiedPlugin holds verified plugin metadata and in-memory bundle assets.
// Assets is nil whenever verification produced diagnostics or Disabled is true.
type VerifiedPlugin struct {
	ID                    string              `json:"id"`
	Version               string              `json:"version"`
	SDKProtocolRange      string              `json:"sdk_protocol_range"`
	Tier                  string              `json:"tier"`
	Profile               string              `json:"profile"`
	Index                 string              `json:"index"`
	BundleDigest          string              `json:"bundle_digest"`
	Disabled              bool                `json:"disabled,omitempty"`
	ClipboardWrite        bool                `json:"clipboard_write"`
	Wasm                  bool                `json:"wasm,omitempty"`
	RequestedCapabilities *PluginCapabilities `json:"requested_capabilities,omitempty"`
	ConnectAllowlist      []string            `json:"connect_allowlist"`
	Slots                 []PluginSlot        `json:"slots"`
	AssetDigests          map[string]string   `json:"asset_digests,omitempty"`
	Assets                map[string][]byte   `json:"-"`
}

type pluginManifestDoc struct {
	APIVersion      string            `yaml:"api_version"`
	Signature       *signatureSpec    `yaml:"signature,omitempty"`
	UIExtensions    []uiExtensionSpec `yaml:"ui_extensions"`
	uiExtensionSpec `yaml:",inline"`
}
type uiExtensionSpec struct {
	ID               string `yaml:"id"`
	Version          string `yaml:"version"`
	Disabled         bool   `yaml:"disabled"`
	SDKProtocolRange string `yaml:"sdk_protocol_range"`
	Entrypoint       struct {
		Tier         string `yaml:"tier"`
		Profile      string `yaml:"profile"`
		AssetBundle  string `yaml:"asset_bundle"`
		BundleDigest string `yaml:"bundle_digest"`
		Index        string `yaml:"index"`
		Sandbox      string `yaml:"sandbox"`
		CSP          string `yaml:"csp"`
	} `yaml:"entrypoint"`
	Slots []struct {
		SlotID      string   `yaml:"slot_id"`
		TargetKinds []string `yaml:"target_kinds"`
		Label       string   `yaml:"label"`
		Layout      *struct {
			MinHeightPX *int `yaml:"min_height_px"`
			MaxHeightPX *int `yaml:"max_height_px"`
			Resizable   bool `yaml:"resizable"`
		} `yaml:"layout"`
	} `yaml:"slots"`
	RequestedCapabilities *struct {
		Operations     []string `yaml:"operations"`
		SchemaKinds    []string `yaml:"schema_kinds"`
		Planes         []string `yaml:"planes"`
		ClipboardWrite bool     `yaml:"clipboard_write"`
		Wasm           bool     `yaml:"wasm"`
	} `yaml:"requested_capabilities"`
	NetworkPolicy *struct {
		ConnectAllowlist []string `yaml:"connect_allowlist"`
		CSP              string   `yaml:"csp"`
	} `yaml:"network_policy"`
}

// VerifyPluginPath validates a UI extension directory or manifest YAML file offline.
func VerifyPluginPath(target string) (LintReport, error) {
	_, rep, err := LoadVerifiedPlugin(target)
	return rep, err
}

// LoadVerifiedPlugin verifies a UI extension directory or manifest YAML file offline
// and returns verified plugin descriptors with in-memory assets only on clean pass.
func LoadVerifiedPlugin(target string) ([]VerifiedPlugin, LintReport, error) {
	start, rep := time.Now(), LintReport{Tool: "marrow plugin verify", Status: "pass", Diagnostics: []Diagnostic{}}
	root, label, raw, err := readBoundedYAML(target, "plugin.yaml")
	if err != nil {
		return nil, rep, err
	}
	var doc pluginManifestDoc
	var plugins []VerifiedPlugin
	diags := decodeYAMLStrict(label, raw, &doc, false)
	if !hasBlockingParseError(diags) {
		exts := doc.UIExtensions
		if len(exts) > 0 && doc.ID != "" {
			diags = append(diags, newError("PLUGIN_INVALID_MANIFEST", label, "plugin_manifest", "Mixes root fields and ui_extensions.", "Use one form.", nil))
		} else if len(exts) == 0 && doc.ID == "" && doc.Version == "" && doc.Entrypoint.Tier == "" && !doc.Disabled {
			diags = append(diags, newError("PLUGIN_EMPTY_MANIFEST", label, "plugin_manifest", "No UI extensions declared.", "Declare one extension.", nil))
		} else if len(exts) == 0 {
			exts = []uiExtensionSpec{doc.uiExtensionSpec}
		}
		for i := range exts {
			p, eDiags := verifyUIExtension(root, fmt.Sprintf("%s:ui_extensions[%d]", label, i), &exts[i])
			plugins = append(plugins, p)
			diags = append(diags, eDiags...)
		}
		if doc.Signature != nil {
			diags = append(diags, verifyOptionalSignature(label, raw, doc.Signature, LintOptions{}, "PLUGIN")...)
		}
	}
	sort.Slice(diags, func(i, j int) bool {
		return diags[i].Path+diags[i].Code+diags[i].Message < diags[j].Path+diags[j].Code+diags[j].Message
	})
	if diags == nil {
		diags = []Diagnostic{}
	}
	rep.Diagnostics, rep.ElapsedMs = diags, time.Since(start).Milliseconds()
	if len(diags) > 0 {
		rep.Status = "fail"
		for i := range plugins {
			plugins[i].Assets = nil
			plugins[i].AssetDigests = nil
		}
	}
	return plugins, rep, nil
}

func verifyUIExtension(root, base string, ext *uiExtensionSpec) (VerifiedPlugin, []Diagnostic) {
	if ext.Disabled && IsValidPluginID(ext.ID) {
		return VerifiedPlugin{ID: ext.ID, Version: ext.Version, Disabled: true}, nil
	}
	ep, tier, profile := &ext.Entrypoint, ext.Entrypoint.Tier, ext.Entrypoint.Profile
	slots, okTier := allowedSlotsByTier[tier]
	if profile == "" && tier == "webview_iframe" {
		profile = "profile_2"
	}
	indexRel := ep.Index
	if strings.TrimSpace(indexRel) == "" {
		if tier == "declarative_worker" {
			indexRel = "index.js"
		} else if tier == "webview_iframe" {
			indexRel = "index.html"
		}
	}
	idxTraversal := ep.Index != "" && (filepath.IsAbs(ep.Index) || strings.HasPrefix(ep.Index, "/") || strings.HasPrefix(filepath.Clean(filepath.FromSlash(ep.Index)), ".."))
	if indexRel != "" && !idxTraversal {
		indexRel = filepath.ToSlash(filepath.Clean(filepath.FromSlash(indexRel)))
	}
	var diags []Diagnostic
	chk := func(bad bool, code, rel, kind, msg, hint string) {
		if bad {
			diags = append(diags, newError(code, base+rel, kind, msg, hint, nil))
		}
	}
	chk(!IsValidPluginID(ext.ID), "PLUGIN_INVALID_ID", ".id", "plugin_manifest", fmt.Sprintf("Invalid id %q.", ext.ID), "Fix id.")
	chk(!semverRe.MatchString(ext.Version), "PLUGIN_INVALID_VERSION", ".version", "plugin_manifest", fmt.Sprintf("Invalid SemVer %q.", ext.Version), "Use SemVer.")
	chk(strings.TrimSpace(ext.SDKProtocolRange) == "", "PLUGIN_INVALID_SDK_RANGE", ".sdk_protocol_range", "plugin_manifest", "sdk_protocol_range required.", "Set e.g. \"^1.0\".")
	chk(!okTier, "PLUGIN_INVALID_TIER", ".entrypoint.tier", "plugin_manifest", fmt.Sprintf("Invalid tier %q.", tier), "Use declarative_worker or webview_iframe.")
	chk(profile != "" && profile != "profile_1" && profile != "profile_2", "PLUGIN_INVALID_PROFILE", ".entrypoint.profile", "plugin_manifest", fmt.Sprintf("Invalid profile %q.", profile), "Use profile_1 or profile_2.")
	chk(idxTraversal, "PLUGIN_PATH_TRAVERSAL", ".entrypoint.index", "plugin_security", "Index escapes bundle root.", "Use relative index.")
	vp := VerifiedPlugin{
		ID: ext.ID, Version: ext.Version, SDKProtocolRange: ext.SDKProtocolRange,
		Tier: tier, Profile: profile, Index: indexRel, BundleDigest: ep.BundleDigest,
		Slots: make([]PluginSlot, 0, len(ext.Slots)),
	}
	if ext.RequestedCapabilities != nil {
		vp.ClipboardWrite = ext.RequestedCapabilities.ClipboardWrite
		vp.Wasm = ext.RequestedCapabilities.Wasm
	}
	if ext.NetworkPolicy != nil && len(ext.NetworkPolicy.ConnectAllowlist) > 0 {
		vp.ConnectAllowlist = append([]string(nil), ext.NetworkPolicy.ConnectAllowlist...)
	}
	for i, s := range ext.Slots {
		chk(okTier && !slots[s.SlotID], "PLUGIN_INVALID_SLOT", fmt.Sprintf(".slots[%d].slot_id", i), "plugin_manifest", fmt.Sprintf("Slot %q invalid for %q.", s.SlotID, tier), "Use allowed slot_id.")
		l := s.Layout
		chk(l != nil && ((l.MinHeightPX != nil && *l.MinHeightPX < 0) || (l.MaxHeightPX != nil && *l.MaxHeightPX < 0) || (l.MinHeightPX != nil && l.MaxHeightPX != nil && *l.MinHeightPX > *l.MaxHeightPX)), "PLUGIN_INVALID_LAYOUT", fmt.Sprintf(".slots[%d].layout", i), "plugin_manifest", "Invalid layout height bounds.", "0 <= min <= max.")
		vp.Slots = append(vp.Slots, PluginSlot{
			SlotID: s.SlotID, Label: s.Label,
			TargetKinds: append([]string(nil), s.TargetKinds...),
		})
	}
	files, digests, bDiags := inspectPluginBundle(root, base+".entrypoint", ext)
	diags = append(diags, bDiags...)
	if okTier && files != nil && !idxTraversal && !hasAnyDiagCode(bDiags, "PLUGIN_SYMLINK_FORBIDDEN", "PLUGIN_BUNDLE_READ_ERROR", "PLUGIN_SIZE_CAP_EXCEEDED") {
		if _, ok := files[indexRel]; !ok {
			diags = append(diags, newError("PLUGIN_MISSING_INDEX", base+".entrypoint.index", "plugin_manifest", fmt.Sprintf("Index %q not found in bundle.", indexRel), "Include entrypoint index in asset_bundle.", nil))
		}
	}
	if tier == "declarative_worker" || (tier == "webview_iframe" && profile != "profile_1") {
		diags = append(diags, checkBundlePolicy(base, ext, indexRel, files, tier == "declarative_worker")...)
	}
	if len(diags) == 0 {
		for i, s := range ext.Slots {
			if s.Layout != nil {
				vp.Slots[i].Layout = &PluginSlotLayout{
					MinHeightPX: cloneIntPtr(s.Layout.MinHeightPX),
					MaxHeightPX: cloneIntPtr(s.Layout.MaxHeightPX),
					Resizable:   s.Layout.Resizable,
				}
			}
		}
		if rc := ext.RequestedCapabilities; rc != nil {
			vp.RequestedCapabilities = &PluginCapabilities{
				Operations:     append([]string(nil), rc.Operations...),
				SchemaKinds:    append([]string(nil), rc.SchemaKinds...),
				Planes:         append([]string(nil), rc.Planes...),
				ClipboardWrite: rc.ClipboardWrite,
				Wasm:           rc.Wasm,
			}
		}
		vp.AssetDigests = digests
		vp.Assets = files
	}
	return vp, diags
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func hasAnyDiagCode(diags []Diagnostic, codes ...string) bool {
	for _, d := range diags {
		for _, c := range codes {
			if d.Code == c {
				return true
			}
		}
	}
	return false
}

func inspectPluginBundle(root, base string, ext *uiExtensionSpec) (map[string][]byte, map[string]string, []Diagnostic) {
	ep, diags := &ext.Entrypoint, []Diagnostic(nil)
	fail := func(code, msg string) (map[string][]byte, map[string]string, []Diagnostic) {
		return nil, nil, append(diags, newError(code, base+".asset_bundle", "plugin_security", msg, "Fix asset_bundle.", nil))
	}
	validDigest := sha256DigestRe.MatchString(ep.BundleDigest)
	if !validDigest {
		diags = append(diags, newError("PLUGIN_INVALID_DIGEST", base+".bundle_digest", "plugin_security", fmt.Sprintf("Invalid bundle_digest %q.", ep.BundleDigest), "Use sha256:<64 hex>.", nil))
	}
	cleanRoot, err := filepath.Abs(root)
	bundlePath := filepath.Join(cleanRoot, filepath.Clean(filepath.FromSlash(ep.AssetBundle)))
	relCheck, rErr := filepath.Rel(cleanRoot, bundlePath)
	if strings.TrimSpace(ep.AssetBundle) == "" {
		return fail("PLUGIN_MISSING_BUNDLE", "asset_bundle is required.")
	}
	if filepath.IsAbs(ep.AssetBundle) || strings.HasPrefix(ep.AssetBundle, "/") || strings.HasPrefix(ep.AssetBundle, "\\") || err != nil || rErr != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(os.PathSeparator)) {
		return fail("PLUGIN_PATH_TRAVERSAL", fmt.Sprintf("asset_bundle %q escapes plugin root.", ep.AssetBundle))
	}
	cur := cleanRoot
	for _, seg := range append([]string{"."}, strings.Split(relCheck, string(os.PathSeparator))...) {
		if seg != "" && seg != "." {
			cur = filepath.Join(cur, seg)
		}
		if fi, lErr := os.Lstat(cur); lErr != nil {
			return fail("PLUGIN_BUNDLE_MISSING", lErr.Error())
		} else if seg != "." && fi.Mode()&os.ModeSymlink != 0 {
			return fail("PLUGIN_SYMLINK_FORBIDDEN", fmt.Sprintf("Symlink %q forbidden.", filepath.ToSlash(cur)))
		} else if cur == bundlePath && !fi.IsDir() {
			return fail("PLUGIN_BUNDLE_MISSING", "asset_bundle is not a directory.")
		}
	}
	const maxBundleFileBytes = int64(8 << 20)
	const maxBundleTotalBytes = int64(32 << 20)
	files, keys, total, skip := map[string][]byte{}, []string{}, int64(0), false
	if wErr := filepath.WalkDir(bundlePath, func(p string, d fs.DirEntry, wErr error) error {
		rel, _ := filepath.Rel(bundlePath, p)
		rs := filepath.ToSlash(rel)
		if wErr != nil {
			skip, diags = true, append(diags, newError("PLUGIN_BUNDLE_READ_ERROR", rs, "plugin_security", wErr.Error(), "Fix bundle.", nil))
		} else if d.Type()&os.ModeSymlink != 0 {
			skip, diags = true, append(diags, newError("PLUGIN_SYMLINK_FORBIDDEN", rs, "plugin_security", fmt.Sprintf("Symlink %q forbidden.", rs), "Remove symlinks.", nil))
		} else if !d.IsDir() {
			data, code, msg := readBundleFileSafe(p, rs, total, maxBundleFileBytes, maxBundleTotalBytes)
			if code != "" {
				skip, diags = true, append(diags, newError(code, rs, "plugin_security", msg, "Fix bundle.", nil))
			} else {
				total += int64(len(data))
				files[rs], keys = data, append(keys, rs)
			}
		}
		return nil
	}); wErr != nil {
		skip, diags = true, append(diags, newError("PLUGIN_BUNDLE_READ_ERROR", ".", "plugin_security", wErr.Error(), "Fix bundle.", nil))
	}
	sort.Strings(keys)
	var digests map[string]string
	if !skip && validDigest {
		h := sha256.New()
		digests = make(map[string]string, len(keys))
		for _, k := range keys {
			s := sha256.Sum256(files[k])
			hexSum := hex.EncodeToString(s[:])
			digests[k] = "sha256:" + hexSum
			h.Write([]byte(k + "\x00" + hexSum + "\n"))
		}
		if got := "sha256:" + hex.EncodeToString(h.Sum(nil)); got != ep.BundleDigest {
			digests = nil
			diags = append(diags, newError("PLUGIN_DIGEST_MISMATCH", base+".bundle_digest", "plugin_security", fmt.Sprintf("Digest mismatch: got %s, want %s.", got, ep.BundleDigest), "Recompute digest.", map[string]any{"computed": got, "expected": ep.BundleDigest}))
		}
	}
	return files, digests, diags
}

func readBundleFileSafe(fullPath, rel string, total, maxFile, maxTotal int64) ([]byte, string, string) {
	lfi, err := os.Lstat(fullPath)
	if err != nil {
		return nil, "PLUGIN_BUNDLE_READ_ERROR", err.Error()
	}
	if lfi.Mode()&os.ModeSymlink != 0 {
		return nil, "PLUGIN_SYMLINK_FORBIDDEN", fmt.Sprintf("Symlink %q forbidden.", rel)
	}
	if !lfi.Mode().IsRegular() {
		return nil, "PLUGIN_BUNDLE_READ_ERROR", fmt.Sprintf("Non-regular file %q forbidden.", rel)
	}
	if lfi.Size() > maxFile || total+lfi.Size() > maxTotal {
		return nil, "PLUGIN_SIZE_CAP_EXCEEDED", fmt.Sprintf("Size cap exceeded at %q.", rel)
	}
	f, err := os.Open(fullPath)
	if err != nil {
		return nil, "PLUGIN_BUNDLE_READ_ERROR", err.Error()
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, "PLUGIN_BUNDLE_READ_ERROR", err.Error()
	}
	if !fi.Mode().IsRegular() || !os.SameFile(lfi, fi) {
		return nil, "PLUGIN_BUNDLE_READ_ERROR", fmt.Sprintf("File %q changed during open.", rel)
	}
	if fi.Size() > maxFile || total+fi.Size() > maxTotal {
		return nil, "PLUGIN_SIZE_CAP_EXCEEDED", fmt.Sprintf("Size cap exceeded at %q.", rel)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return nil, "PLUGIN_BUNDLE_READ_ERROR", err.Error()
	}
	if int64(len(data)) > maxFile || total+int64(len(data)) > maxTotal {
		return nil, "PLUGIN_SIZE_CAP_EXCEEDED", fmt.Sprintf("Size cap exceeded at %q.", rel)
	}
	return data, "", ""
}

func checkBundlePolicy(base string, ext *uiExtensionSpec, indexRel string, files map[string][]byte, isTierA bool) []Diagnostic {
	var diags []Diagnostic
	if isTierA {
		csps := []string{ext.Entrypoint.CSP}
		if ext.NetworkPolicy != nil {
			csps = append(csps, ext.NetworkPolicy.CSP)
			if len(ext.NetworkPolicy.ConnectAllowlist) > 0 {
				diags = append(diags, newError("TIERA_CONNECT_ALLOWLIST_FORBIDDEN", base+".network_policy.connect_allowlist", "plugin_security", "Tier A requires empty connect_allowlist.", "Set [].", nil))
			}
		}
		for _, csp := range csps {
			if strings.TrimSpace(csp) != "" && (!hasCSP(csp, "default-src", "'none'") || !hasCSP(csp, "connect-src", "'none'") || !hasCSP(csp, "worker-src", "'none'")) {
				diags = append(diags, newError("TIERA_INVALID_CSP", base+".csp", "plugin_security", "Tier A CSP needs default-src, connect-src, worker-src 'none'.", "Add missing directives.", nil))
			}
		}
	} else if strings.Contains(strings.ToLower(ext.Entrypoint.Sandbox), "allow-same-origin") {
		diags = append(diags, newError("PROFILE2_ALLOW_SAME_ORIGIN_FORBIDDEN", base+".entrypoint.sandbox", "plugin_security", "Profile 2 forbids allow-same-origin.", "Remove it.", nil))
	}
	foundMeta, apiRe, apiCode := false, profile2ForbiddenRe, "PROFILE2_FORBIDDEN_API"
	if indexRel == "" {
		indexRel = "index.html"
	}
	if isTierA {
		apiRe, apiCode = tierAForbiddenRe, "TIERA_FORBIDDEN_API"
	}
	for rel, data := range files {
		if en := strings.ToLower(filepath.Ext(rel)); en == ".js" || en == ".mjs" || en == ".html" {
			s := stripCommentsPreserveStrings(string(data), en == ".html")
			if !isTierA && rel == indexRel && en == ".html" {
				foundMeta = hasValidMetaCSP(s)
			}
			if !isTierA && strings.Contains(strings.ToLower(s), "allow-same-origin") {
				diags = append(diags, newError("PROFILE2_ALLOW_SAME_ORIGIN_FORBIDDEN", rel, "plugin_security", fmt.Sprintf("Forbidden allow-same-origin in %s.", rel), "Remove it.", nil))
			}
			if m := apiRe.FindString(s); m != "" {
				diags = append(diags, newError(apiCode, rel, "plugin_security", fmt.Sprintf("Forbidden API %q in %s.", m, rel), "Use host SDK.", map[string]any{"match": m}))
			}
		}
	}
	if !isTierA && !foundMeta {
		diags = append(diags, newError("PROFILE2_MISSING_META_CSP", indexRel, "plugin_security", indexRel+" lacks meta CSP default-src/connect-src 'none'.", "Add meta CSP.", nil))
	}
	return diags
}

func hasValidMetaCSP(html string) bool {
	for _, tag := range metaTagRe.FindAllString(html, -1) {
		a := map[string]string{}
		for _, m := range htmlAttrRe.FindAllStringSubmatch(tag, -1) {
			a[strings.ToLower(m[1])] = m[2] + m[3] + m[4]
		}
		if strings.EqualFold(a["http-equiv"], "Content-Security-Policy") &&
			hasCSP(a["content"], "default-src", "'none'") &&
			hasCSP(a["content"], "connect-src", "'none'") &&
			!hasUnsafeInlineScriptCSP(a["content"]) {
			return true
		}
	}
	return false
}

func hasUnsafeInlineScriptCSP(csp string) bool {
	for _, part := range strings.Split(csp, ";") {
		t := strings.Fields(strings.ToLower(part))
		if len(t) >= 2 && (t[0] == "script-src" || t[0] == "script-src-elem") {
			for _, tok := range t[1:] {
				if tok == "'unsafe-inline'" {
					return true
				}
			}
		}
	}
	return false
}

func hasCSP(csp, name, want string) bool {
	for _, part := range strings.Split(csp, ";") {
		if t := strings.Fields(strings.ToLower(part)); len(t) >= 2 && t[0] == name && strings.Contains(" "+strings.Join(t[1:], " ")+" ", " "+want+" ") {
			return true
		}
	}
	return false
}

func stripCommentsPreserveStrings(src string, isHTML bool) string {
	var out strings.Builder
	blank := func(s string) { out.WriteString(nonNewlineRe.ReplaceAllString(s, " ")) }
	if isHTML {
		for i := 0; i < len(src); {
			cmt, scr := strings.Index(src[i:], "<!--"), scriptOpenRe.FindStringIndex(src[i:])
			if cmt >= 0 && (scr == nil || cmt < scr[0]) {
				out.WriteString(src[i : i+cmt])
				end := strings.Index(src[i+cmt+4:], "-->")
				if end < 0 {
					blank(src[i+cmt:])
					return out.String()
				}
				blank(src[i+cmt : i+cmt+end+7])
				i += cmt + end + 7
			} else if scr != nil {
				out.WriteString(src[i : i+scr[1]])
				tag := strings.TrimSpace(src[i+scr[0] : i+scr[1]])
				i += scr[1]
				if !strings.HasSuffix(tag, "/>") {
					end := len(src)
					if cl := scriptCloseRe.FindStringIndex(src[i:]); cl != nil {
						end = i + cl[0]
					}
					out.WriteString(stripCommentsPreserveStrings(src[i:end], false))
					i = end
				}
			} else {
				out.WriteString(src[i:])
				return out.String()
			}
		}
		return out.String()
	}
	var stack []int
	for st, i, n := byte(0), 0, len(src); i < n; {
		c := src[i]
		switch {
		case st != 0 && c == '\\' && i+1 < n:
			out.WriteString(src[i : i+2])
			i += 2
		case st == '`' && c == '$' && i+1 < n && src[i+1] == '{':
			out.WriteString("${")
			stack, st, i = append(stack, 1), 0, i+2
		case st != 0:
			out.WriteByte(c)
			if c == st {
				st = 0
			}
			i++
		case c == '\'' || c == '"' || c == '`':
			out.WriteByte(c)
			st, i = c, i+1
		case c == '/' && i+1 < n && (src[i+1] == '/' || src[i+1] == '*'):
			delim, skip := "\n", 0
			if src[i+1] == '*' {
				delim, skip = "*/", 2
			}
			end := strings.Index(src[i+2:], delim)
			if end < 0 {
				blank(src[i:])
				return out.String()
			}
			blank(src[i : i+2+end+skip])
			i += 2 + end + skip
		default:
			if len(stack) > 0 && c == '{' {
				stack[len(stack)-1]++
			} else if len(stack) > 0 && c == '}' {
				if stack[len(stack)-1]--; stack[len(stack)-1] == 0 {
					stack, st = stack[:len(stack)-1], '`'
				}
			}
			out.WriteByte(c)
			i++
		}
	}
	return out.String()
}
