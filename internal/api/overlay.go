package api

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/ownership"
	"github.com/marrow-nsot/marrow/internal/schema"
)

const (
	defaultSystemOverlayDir = "/etc/marrow"
	maxOverlayYAMLBytes     = 1 << 20
	profile1ErrorCode       = "PROFILE1_ORIGIN_REQUIRED"
)

var (
	defaultLightTokens = map[string]string{"--marrow-bg-canvas": "#ffffff", "--marrow-bg-surface": "#ffffff", "--marrow-fg-primary": "#09090b", "--marrow-fg-muted": "#71717a", "--marrow-border-default": "#e4e4e7", "--marrow-accent": "#18181b", "--marrow-status-ok": "#15803d", "--marrow-status-drift": "#b45309", "--marrow-status-error": "#dc2626", "--marrow-font-sans": "Geist, Inter, ui-sans-serif, system-ui", "--marrow-font-mono": "Geist Mono, JetBrains Mono, ui-monospace, monospace", "--marrow-radius-sm": "6px", "--marrow-radius-md": "10px"}
	defaultDarkTokens  = map[string]string{"--marrow-bg-canvas": "#09090b", "--marrow-bg-surface": "#18181b", "--marrow-fg-primary": "#fafafa", "--marrow-fg-muted": "#a1a1aa", "--marrow-border-default": "#27272a", "--marrow-accent": "#fafafa", "--marrow-status-ok": "#4ade80", "--marrow-status-drift": "#fbbf24", "--marrow-status-error": "#f87171", "--marrow-font-sans": "Geist, Inter, ui-sans-serif, system-ui", "--marrow-font-mono": "Geist Mono, JetBrains Mono, ui-monospace, monospace", "--marrow-radius-sm": "6px", "--marrow-radius-md": "10px"}
)

// Overlay holds resolved workspace/system/embedded packs, plugins, UI overrides, and derived field policy.
type Overlay struct {
	Layers              []string
	SecretFields        map[string][]string
	FieldSensitivities  map[string]map[string]string
	FieldRules          map[string]map[string]ownership.FieldRule
	PluginSandboxOrigin string

	policyRules []schema.CELPolicySpec
	ddlPlan     kernel.BundleDDLPlan
	kinds       []schema.KindDescriptor
	relations   []schema.RelationDescriptor
	blueprints  []schema.BlueprintDescriptor
	packs       map[string]packState
	plugins     map[string]pluginState
	themePacks  map[string]themePackState
	byAsset     map[string]map[string][]byte
	theme       *schema.ThemeOverride
	views       *schema.ViewsOverride
	extraDis    []disabledEntry
}

type themePackState struct {
	id, version, source, reason string
	active                      bool
	entries                     []schema.ThemePackEntry
}

type packState struct {
	id, version, source, reason, entryPath string
	active                                 bool
	secretFields                           map[string][]string
	fieldSensitivities                     map[string]map[string]string
	fieldPlanes                            map[string]map[string]string
	fieldOwners                            map[string]map[string]string
	policyRules                            []schema.CELPolicySpec
	kinds                                  []schema.KindDescriptor
	relations                              []schema.RelationDescriptor
	blueprints                             []schema.BlueprintDescriptor
}

type pluginState struct {
	id, version, sdkRange, tier, profile, source string
	slug, baseURL, entryURL, index, digest       string
	reason                                       string
	active, clipboardWrite, wasm                 bool
	requestedCaps                                *schema.PluginCapabilities
	connectAllowlist                             []string
	slots                                        []schema.PluginSlot
	assetDigests                                 map[string]string
	assets                                       map[string][]byte
}

type disabledEntry struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Version string `json:"version,omitempty"`
	Source  string `json:"source"`
	Reason  string `json:"reason"`
}

type bootstrapPack struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Source  string `json:"source"`
}

type bootstrapPlugin struct {
	ID                    string                     `json:"id"`
	Version               string                     `json:"version"`
	SDKProtocolRange      string                     `json:"sdk_protocol_range"`
	Tier                  string                     `json:"tier"`
	Profile               string                     `json:"profile"`
	Source                string                     `json:"source"`
	BaseURL               string                     `json:"base_url"`
	EntryURL              string                     `json:"entry_url"`
	Index                 string                     `json:"index"`
	BundleDigest          string                     `json:"bundle_digest"`
	Slots                 []schema.PluginSlot        `json:"slots"`
	ClipboardWrite        bool                       `json:"clipboard_write"`
	Wasm                  bool                       `json:"wasm,omitempty"`
	RequestedCapabilities *schema.PluginCapabilities `json:"requested_capabilities,omitempty"`
	GrantedCapabilities   []string                   `json:"granted_capabilities"`
	ConnectAllowlist      []string                   `json:"connect_allowlist"`
	AssetDigests          map[string]string          `json:"asset_digests,omitempty"`
}

type bootstrapTheme struct {
	ColorScheme string            `json:"color_scheme"`
	Density     string            `json:"density"`
	Locked      bool              `json:"locked,omitempty"`
	Tokens      map[string]string `json:"tokens"`
}

type bootstrapThemePack struct {
	ID          string            `json:"id"`
	Version     string            `json:"version"`
	Name        string            `json:"name"`
	ColorScheme string            `json:"color_scheme"`
	Density     string            `json:"density"`
	Tokens      map[string]string `json:"tokens"`
	Source      string            `json:"source"`
}

type lockedViewsDTO struct {
	Theme bool            `json:"theme"`
	Kinds map[string]bool `json:"kinds"`
}

type bootstrapPrincipal struct {
	PrincipalID    string `json:"principal_id"`
	PrincipalType  string `json:"principal_type"`
	CanRevertForce bool   `json:"can_revert_force"`
}

type bootstrapPayload struct {
	Principal   *bootstrapPrincipal          `json:"principal,omitempty"`
	Layers      []string                     `json:"layers"`
	Theme       bootstrapTheme               `json:"theme"`
	Views       schema.ViewsOverride         `json:"views"`
	Kinds       []schema.KindDescriptor      `json:"kinds"`
	Relations   []schema.RelationDescriptor  `json:"relations"`
	Blueprints  []schema.BlueprintDescriptor `json:"blueprints,omitempty"`
	Plugins     []bootstrapPlugin            `json:"plugins"`
	Packs       []bootstrapPack              `json:"packs"`
	Themes      []bootstrapThemePack         `json:"themes"`
	LockedViews lockedViewsDTO               `json:"locked_views"`
	Disabled    []disabledEntry              `json:"disabled"`
}

// LoadOverlay merges embedded < system < workspace layers with containment and no-downgrade shadowing.
func LoadOverlay(workspaceDir, systemDir string, pubKeys map[string]ed25519.PublicKey) (*Overlay, error) {
	ov := &Overlay{Layers: []string{"embedded"}, SecretFields: map[string][]string{}, FieldSensitivities: map[string]map[string]string{}, FieldRules: map[string]map[string]ownership.FieldRule{}, packs: map[string]packState{}, plugins: map[string]pluginState{}, themePacks: map[string]themePackState{}, byAsset: map[string]map[string][]byte{}}
	sysDir := strings.TrimSpace(systemDir)
	if sysDir == "" {
		sysDir = defaultSystemOverlayDir
	}
	if rootReal, ok, err := checkLayerDir(sysDir, false); err != nil {
		return nil, fmt.Errorf("system overlay dir: %w", err)
	} else if ok {
		ov.Layers = append(ov.Layers, "system")
		ov.applyLayer("system", rootReal, pubKeys)
	}
	if wsDir := strings.TrimSpace(workspaceDir); wsDir != "" {
		rootReal, _, err := checkLayerDir(wsDir, true)
		if err != nil {
			return nil, fmt.Errorf("workspace dir: %w", err)
		}
		ov.Layers = append(ov.Layers, "workspace")
		ov.applyLayer("workspace", rootReal, pubKeys)
	}
	slices.Reverse(ov.Layers)
	ov.rebuildIndexes()
	return ov, nil
}

func checkLayerDir(dir string, required bool) (string, bool, error) {
	info, err := os.Stat(dir)
	if err != nil {
		if !required && errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	if !info.IsDir() {
		return "", false, errors.New("path is not a directory")
	}
	realPath, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", false, err
	}
	return realPath, true, nil
}

func resolveContained(rootReal, target string) (string, os.FileInfo, error) {
	if _, err := os.Lstat(target); err != nil {
		return "", nil, err
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", nil, err
	}
	rel, err := filepath.Rel(rootReal, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", nil, errors.New("path escapes overlay root")
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", nil, err
	}
	return resolved, info, nil
}

func readContainedFile(rootReal, target string) ([]byte, bool, error) {
	resolved, info, err := resolveContained(rootReal, target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, true, err
	}
	if !info.Mode().IsRegular() {
		return nil, true, errors.New("not a regular file")
	}
	f, err := os.Open(resolved)
	if err != nil {
		return nil, true, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxOverlayYAMLBytes+1))
	if err != nil {
		return nil, true, err
	}
	if len(raw) > maxOverlayYAMLBytes {
		return nil, true, errors.New("file exceeds 1 MiB limit")
	}
	return raw, true, nil
}

func (ov *Overlay) applyLayer(layer, rootReal string, pubKeys map[string]ed25519.PublicKey) {
	ov.loadPacksDir(layer, rootReal, pubKeys)
	ov.loadPluginsDir(layer, rootReal)
	ov.loadThemePacksDir(layer, rootReal, filepath.Join(rootReal, "themes"))
	ov.loadUIOverrides(layer, rootReal)
}

func (ov *Overlay) loadThemePacksDir(layer, rootReal, rawDir string) {
	dirPath, info, err := resolveContained(rootReal, rawDir)
	if err != nil || !info.IsDir() {
		return
	}
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		name := e.Name()
		ext := strings.ToLower(filepath.Ext(name))
		var target string
		if e.IsDir() {
			target = filepath.Join(dirPath, name, "theme.yaml")
		} else if ext == ".yaml" || ext == ".yml" {
			target = filepath.Join(dirPath, name)
		} else {
			continue
		}
		raw, present, rErr := readContainedFile(rootReal, target)
		if rErr != nil {
			ov.themePacks[name] = themePackState{id: name, source: layer, reason: "THEME_PACK_INVALID"}
			continue
		}
		if !present {
			continue
		}
		tp, diags := schema.LoadThemePack(raw)
		if len(diags) > 0 {
			key := name
			if tp.ID != "" {
				key = tp.ID
			}
			ov.themePacks[key] = themePackState{id: key, version: tp.Version, source: layer, reason: "THEME_PACK_INVALID"}
			continue
		}
		ov.themePacks[tp.ID] = themePackState{id: tp.ID, version: tp.Version, source: layer, active: true, entries: tp.Themes}
	}
}

func (ov *Overlay) loadPacksDir(layer, rootReal string, pubKeys map[string]ed25519.PublicKey) {
	dirPath, info, err := resolveContained(rootReal, filepath.Join(rootReal, "packs"))
	if err != nil || !info.IsDir() {
		return
	}
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	lintOpts := schema.LintOptions{PubKeys: pubKeys, RequirePubKeys: len(pubKeys) > 0}
	for _, e := range entries {
		name := e.Name()
		ext := strings.ToLower(filepath.Ext(name))
		if !e.IsDir() && ext != ".yaml" && ext != ".yml" {
			continue
		}
		entryPath, _, err := resolveContained(rootReal, filepath.Join(dirPath, name))
		if err != nil {
			ov.packs[name] = packState{id: name, source: layer, reason: "PACK_INVALID"}
			continue
		}
		id, version, disabled, err := schema.PeekPackHeader(entryPath)
		if err != nil || strings.TrimSpace(id) == "" {
			key := name
			if strings.TrimSpace(id) != "" {
				key = id
			}
			ov.packs[key] = packState{id: key, version: version, source: layer, reason: "PACK_INVALID"}
			continue
		}
		if disabled {
			ov.packs[id] = packState{id: id, version: version, source: layer, reason: "PACK_DISABLED"}
			continue
		}
		rep, lintErr := schema.LintPath(entryPath, lintOpts)
		if lintErr != nil || rep.Status != "pass" || len(rep.Diagnostics) > 0 {
			ov.packs[id] = packState{id: id, version: version, source: layer, reason: "PACK_INVALID"}
			continue
		}
		sf, fp, fo, polErr := schema.ExtractPackFieldPolicy(entryPath)
		if polErr != nil {
			ov.packs[id] = packState{id: id, version: version, source: layer, reason: "PACK_INVALID"}
			continue
		}
		fSens, sensErr := schema.ExtractPackFieldSensitivity(entryPath)
		if sensErr != nil {
			ov.packs[id] = packState{id: id, version: version, source: layer, reason: "PACK_INVALID"}
			continue
		}
		polRules, ruleErr := schema.ExtractPackPolicyRules(entryPath)
		if ruleErr != nil {
			ov.packs[id] = packState{id: id, version: version, source: layer, reason: "PACK_INVALID"}
			continue
		}
		kinds, rels, descErr := schema.ExtractPackDescriptors(entryPath)
		if descErr != nil {
			ov.packs[id] = packState{id: id, version: version, source: layer, reason: "PACK_INVALID"}
			continue
		}
		bps, _ := schema.ExtractPackBlueprints(entryPath)
		ov.packs[id] = packState{id: id, version: version, source: layer, entryPath: entryPath, active: true, secretFields: sf, fieldSensitivities: fSens, fieldPlanes: fp, fieldOwners: fo, policyRules: polRules, kinds: kinds, relations: rels, blueprints: bps}
	}
}

func (ov *Overlay) loadPluginsDir(layer, rootReal string) {
	dirPath, info, err := resolveContained(rootReal, filepath.Join(rootReal, "plugins"))
	if err != nil || !info.IsDir() {
		return
	}
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		name := e.Name()
		ext := strings.ToLower(filepath.Ext(name))
		if !e.IsDir() && ext != ".yaml" && ext != ".yml" {
			continue
		}
		entryPath, _, err := resolveContained(rootReal, filepath.Join(dirPath, name))
		if err != nil {
			ov.plugins[name] = pluginState{id: name, source: layer, reason: "PLUGIN_INVALID"}
			continue
		}
		if e.IsDir() {
			ov.loadThemePacksDir("plugin", rootReal, filepath.Join(entryPath, "themes"))
		}
		list, rep, loadErr := schema.LoadVerifiedPlugin(entryPath)
		if loadErr != nil || len(list) == 0 {
			ov.plugins[name] = pluginState{id: name, source: layer, reason: "PLUGIN_INVALID"}
			continue
		}
		invalid := rep.Status != "pass" || len(rep.Diagnostics) > 0
		for _, p := range list {
			id := strings.TrimSpace(p.ID)
			if id == "" {
				id = name
			}
			if p.Disabled {
				ov.plugins[id] = pluginState{id: id, version: p.Version, source: layer, reason: "PLUGIN_DISABLED"}
				continue
			}
			if invalid || !schema.IsValidPluginID(id) {
				ov.plugins[id] = pluginState{id: id, version: p.Version, source: layer, reason: "PLUGIN_INVALID"}
				continue
			}
			if p.Tier == "webview_iframe" && p.Profile == "profile_1" && ov.PluginSandboxOrigin == "" {
				ov.plugins[id] = pluginState{id: id, version: p.Version, source: layer, reason: profile1ErrorCode}
				continue
			}
			slug := strings.ReplaceAll(id, "/", "~")
			prefix := "/ext/worker/"
			if p.Tier == "webview_iframe" {
				prefix = "/ext/iframe/"
			}
			baseURL := prefix + slug + "/"
			entryURL := baseURL + strings.TrimPrefix(p.Index, "/")
			wasmAllowed := p.Wasm || (p.RequestedCapabilities != nil && p.RequestedCapabilities.Wasm)
			ov.plugins[id] = pluginState{id: id, version: p.Version, sdkRange: p.SDKProtocolRange, tier: p.Tier, profile: p.Profile, source: layer, slug: slug, baseURL: baseURL, entryURL: entryURL, index: p.Index, digest: p.BundleDigest, active: true, clipboardWrite: p.ClipboardWrite, wasm: wasmAllowed, requestedCaps: clonePluginCaps(p.RequestedCapabilities, false), connectAllowlist: slices.Clone(p.ConnectAllowlist), slots: clonePluginSlots(p.Slots, false), assetDigests: cloneStringMap(p.AssetDigests), assets: p.Assets}
		}
	}
}

func (ov *Overlay) loadUIOverrides(layer, rootReal string) {
	uiDir, info, err := resolveContained(rootReal, filepath.Join(rootReal, "ui"))
	if err != nil || !info.IsDir() {
		return
	}
	if raw, present, err := readContainedFile(rootReal, filepath.Join(uiDir, "theme.yaml")); err != nil {
		ov.theme = nil
		ov.extraDis = append(ov.extraDis, disabledEntry{Kind: "theme", ID: "theme.yaml", Source: layer, Reason: "THEME_INVALID"})
	} else if present {
		th, diags := schema.LoadThemeOverride(raw)
		if len(diags) > 0 {
			ov.theme = nil
			ov.extraDis = append(ov.extraDis, disabledEntry{Kind: "theme", ID: "theme.yaml", Source: layer, Reason: "THEME_INVALID"})
		} else {
			ov.theme = &th
		}
	}
	if raw, present, err := readContainedFile(rootReal, filepath.Join(uiDir, "views.yaml")); err != nil {
		ov.views = nil
		ov.extraDis = append(ov.extraDis, disabledEntry{Kind: "views", ID: "views.yaml", Source: layer, Reason: "VIEWS_INVALID"})
	} else if present {
		vw, diags := schema.LoadViewsOverride(raw)
		if len(diags) > 0 {
			ov.views = nil
			ov.extraDis = append(ov.extraDis, disabledEntry{Kind: "views", ID: "views.yaml", Source: layer, Reason: "VIEWS_INVALID"})
		} else {
			ov.views = &vw
		}
	}
}

func (ov *Overlay) rebuildIndexes() {
	ov.SecretFields = map[string][]string{}
	ov.FieldSensitivities = map[string]map[string]string{}
	ov.FieldRules = map[string]map[string]ownership.FieldRule{}
	ov.policyRules = nil
	ov.ddlPlan = kernel.BundleDDLPlan{}
	ov.kinds = nil
	ov.relations = nil
	ov.blueprints = nil
	ov.byAsset = map[string]map[string][]byte{}
	packIDs := make([]string, 0, len(ov.packs))
	var activePaths []string
	for id, p := range ov.packs {
		packIDs = append(packIDs, id)
		if p.active && p.entryPath != "" {
			activePaths = append(activePaths, p.entryPath)
		}
	}
	sort.Strings(packIDs)
	sort.Strings(activePaths)
	if len(activePaths) > 0 {
		validIDs, plan := schema.CompileActivePacks(activePaths)
		ov.ddlPlan = plan
		for _, id := range packIDs {
			p := ov.packs[id]
			if p.active && p.entryPath != "" && !validIDs[id] {
				p.active, p.reason = false, "PACK_INVALID"
				ov.packs[id] = p
			}
		}
	}
	for _, id := range packIDs {
		p := ov.packs[id]
		if !p.active {
			continue
		}
		for kind, fields := range p.secretFields {
			ov.SecretFields[kind] = appendUnique(ov.SecretFields[kind], fields...)
		}
		for kind, sm := range p.fieldSensitivities {
			if ov.FieldSensitivities[kind] == nil {
				ov.FieldSensitivities[kind] = map[string]string{}
			}
			for field, level := range sm {
				ov.FieldSensitivities[kind][field] = level
			}
		}
		for kind, planes := range p.fieldPlanes {
			if ov.FieldRules[kind] == nil {
				ov.FieldRules[kind] = map[string]ownership.FieldRule{}
			}
			for field, plane := range planes {
				r := ov.FieldRules[kind][field]
				r.Plane = plane
				ov.FieldRules[kind][field] = r
			}
		}
		for kind, owners := range p.fieldOwners {
			if ov.FieldRules[kind] == nil {
				ov.FieldRules[kind] = map[string]ownership.FieldRule{}
			}
			for field, owner := range owners {
				r := ov.FieldRules[kind][field]
				r.Owner = owner
				ov.FieldRules[kind][field] = r
			}
		}
		ov.policyRules = append(ov.policyRules, p.policyRules...)
		ov.kinds = append(ov.kinds, p.kinds...)
		ov.relations = append(ov.relations, p.relations...)
		ov.blueprints = append(ov.blueprints, p.blueprints...)
	}
	sort.Slice(ov.kinds, func(i, j int) bool { return ov.kinds[i].KindID < ov.kinds[j].KindID })
	sort.Slice(ov.relations, func(i, j int) bool {
		a, b := ov.relations[i], ov.relations[j]
		return a.PackID+"."+a.Name+":"+a.FromKind+"->"+a.ToKind < b.PackID+"."+b.Name+":"+b.FromKind+"->"+b.ToKind
	})
	sort.Slice(ov.blueprints, func(i, j int) bool {
		if ov.blueprints[i].PackID != ov.blueprints[j].PackID {
			return ov.blueprints[i].PackID < ov.blueprints[j].PackID
		}
		return ov.blueprints[i].ID < ov.blueprints[j].ID
	})
	sort.SliceStable(ov.policyRules, func(i, j int) bool {
		if ov.policyRules[i].TargetKind != ov.policyRules[j].TargetKind {
			return ov.policyRules[i].TargetKind < ov.policyRules[j].TargetKind
		}
		return ov.policyRules[i].ID < ov.policyRules[j].ID
	})
	for _, p := range ov.plugins {
		if p.active && len(p.assets) > 0 {
			ov.byAsset[p.tier+"\x00"+p.slug] = p.assets
		}
	}
}

func (ov *Overlay) activePolicyRules() []schema.CELPolicySpec {
	if ov == nil || len(ov.policyRules) == 0 {
		return nil
	}
	return slices.Clone(ov.policyRules)
}

func (ov *Overlay) pluginConnectAllowlist(tier, slug string) []string {
	if ov == nil {
		return nil
	}
	for _, p := range ov.plugins {
		if p.active && p.tier == tier && p.slug == slug {
			return slices.Clone(p.connectAllowlist)
		}
	}
	return nil
}

func (ov *Overlay) pluginWasmAllowed(tier, slug string) bool {
	if ov == nil {
		return false
	}
	for _, p := range ov.plugins {
		if p.active && p.tier == tier && p.slug == slug {
			return p.wasm || (p.requestedCaps != nil && p.requestedCaps.Wasm)
		}
	}
	return false
}

func (ov *Overlay) pluginAsset(tier, slug, relPath string) ([]byte, bool) {
	if ov == nil {
		return nil, false
	}
	clean := path.Clean(strings.TrimPrefix(relPath, "/"))
	if clean == "" || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return nil, false
	}
	assets, ok := ov.byAsset[tier+"\x00"+slug]
	if !ok {
		return nil, false
	}
	data, found := assets[clean]
	return data, found
}

func (ov *Overlay) bootstrapPayload() bootstrapPayload {
	if ov == nil {
		return defaultBootstrapPayload()
	}
	th := defaultTheme()
	if ov.theme != nil {
		if ov.theme.ColorScheme == "dark" {
			th.ColorScheme = "dark"
			th.Tokens = cloneStringMap(defaultDarkTokens)
		} else if ov.theme.ColorScheme == "light" {
			th.ColorScheme = "light"
			th.Tokens = cloneStringMap(defaultLightTokens)
		}
		if ov.theme.Density != "" {
			th.Density = redactLogString(ov.theme.Density)
		}
		th.Locked = ov.theme.Locked
		for k, v := range ov.theme.Tokens {
			th.Tokens[redactLogString(k)] = redactLogString(v)
		}
	}
	locked := lockedViewsDTO{Theme: th.Locked, Kinds: map[string]bool{}}
	views := schema.ViewsOverride{Kinds: map[string]schema.KindViewOverride{}}
	if ov.views != nil {
		for kind, kv := range ov.views.Kinds {
			clean := schema.KindViewOverride{
				Locked:        kv.Locked,
				ListColumns:   redactStrings(kv.ListColumns),
				FieldSections: redactStrings(kv.FieldSections),
				DefaultPlugin: redactLogString(kv.DefaultPlugin),
			}
			if kv.Locked {
				locked.Kinds[redactLogString(kind)] = true
			}
			if kv.DefaultSort != nil {
				clean.DefaultSort = &struct {
					Field string `yaml:"field" json:"field"`
					Dir   string `yaml:"dir" json:"dir"`
				}{Field: redactLogString(kv.DefaultSort.Field), Dir: redactLogString(kv.DefaultSort.Dir)}
			}
			views.Kinds[redactLogString(kind)] = clean
		}
	}
	packs := make([]bootstrapPack, 0, len(ov.packs))
	disabled := make([]disabledEntry, 0, len(ov.extraDis))
	for _, d := range ov.extraDis {
		disabled = append(disabled, disabledEntry{Kind: redactLogString(d.Kind), ID: redactLogString(d.ID), Version: redactLogString(d.Version), Source: redactLogString(d.Source), Reason: redactLogString(d.Reason)})
	}
	for _, p := range ov.packs {
		if p.active {
			packs = append(packs, bootstrapPack{ID: redactLogString(p.id), Version: redactLogString(p.version), Source: redactLogString(p.source)})
		} else {
			disabled = append(disabled, disabledEntry{Kind: "pack", ID: redactLogString(p.id), Version: redactLogString(p.version), Source: redactLogString(p.source), Reason: redactLogString(p.reason)})
		}
	}
	plugins := make([]bootstrapPlugin, 0, len(ov.plugins))
	for _, p := range ov.plugins {
		if p.active {
			var digests map[string]string
			if len(p.assetDigests) > 0 {
				digests = make(map[string]string, len(p.assetDigests))
				for k, v := range p.assetDigests {
					digests[redactLogString(k)] = redactLogString(v)
				}
			}
			plugins = append(plugins, bootstrapPlugin{ID: redactLogString(p.id), Version: redactLogString(p.version), SDKProtocolRange: redactLogString(p.sdkRange), Tier: redactLogString(p.tier), Profile: redactLogString(p.profile), Source: redactLogString(p.source), BaseURL: redactLogString(p.baseURL), EntryURL: redactLogString(p.entryURL), Index: redactLogString(p.index), BundleDigest: redactLogString(p.digest), Slots: clonePluginSlots(p.slots, true), ClipboardWrite: p.clipboardWrite, Wasm: p.wasm, RequestedCapabilities: clonePluginCaps(p.requestedCaps, true), GrantedCapabilities: []string{}, ConnectAllowlist: redactStrings(p.connectAllowlist), AssetDigests: digests})
		} else {
			disabled = append(disabled, disabledEntry{Kind: "plugin", ID: redactLogString(p.id), Version: redactLogString(p.version), Source: redactLogString(p.source), Reason: redactLogString(p.reason)})
		}
	}
	themes := make([]bootstrapThemePack, 0)
	for _, tp := range ov.themePacks {
		if tp.active {
			for _, ent := range tp.entries {
				toks := make(map[string]string, len(ent.Tokens))
				for k, v := range ent.Tokens {
					toks[redactLogString(k)] = redactLogString(v)
				}
				themes = append(themes, bootstrapThemePack{ID: redactLogString(tp.id), Version: redactLogString(tp.version), Name: redactLogString(ent.Name), ColorScheme: ent.ColorScheme, Density: ent.Density, Tokens: toks, Source: redactLogString(tp.source)})
			}
		} else {
			disabled = append(disabled, disabledEntry{Kind: "theme_pack", ID: redactLogString(tp.id), Version: redactLogString(tp.version), Source: redactLogString(tp.source), Reason: redactLogString(tp.reason)})
		}
	}
	sort.Slice(themes, func(i, j int) bool {
		if themes[i].ID != themes[j].ID {
			return themes[i].ID < themes[j].ID
		}
		return themes[i].Name < themes[j].Name
	})
	sort.Slice(packs, func(i, j int) bool { return packs[i].ID < packs[j].ID })
	sort.Slice(plugins, func(i, j int) bool { return plugins[i].ID < plugins[j].ID })
	sort.Slice(disabled, func(i, j int) bool {
		if disabled[i].Kind != disabled[j].Kind {
			return disabled[i].Kind < disabled[j].Kind
		}
		return disabled[i].ID < disabled[j].ID
	})
	return bootstrapPayload{Layers: redactStrings(ov.Layers), Theme: th, Views: views, Kinds: slices.Clone(ov.kinds), Relations: slices.Clone(ov.relations), Blueprints: slices.Clone(ov.blueprints), Plugins: plugins, Packs: packs, Themes: themes, LockedViews: locked, Disabled: disabled}
}

// ExpandBlueprint resolves an active pack blueprint and expands its Intended entity batch.
func (ov *Overlay) ExpandBlueprint(req schema.BlueprintExpandRequest) (schema.BlueprintExpandResult, bool, error) {
	if ov == nil {
		return schema.BlueprintExpandResult{}, false, nil
	}
	bpID := strings.TrimSpace(req.BlueprintID)
	if bpID == "" {
		return schema.BlueprintExpandResult{}, false, nil
	}
	if packID, shortID, hasSlash := strings.Cut(bpID, "/"); hasSlash {
		ps, ok := ov.packs[packID]
		if !ok || !ps.active || ps.entryPath == "" || shortID == "" || !slices.ContainsFunc(ps.blueprints, func(b schema.BlueprintDescriptor) bool { return b.ID == shortID }) {
			return schema.BlueprintExpandResult{}, false, nil
		}
		sub := req
		sub.BlueprintID = shortID
		res, err := schema.ExpandPackBlueprint(ps.entryPath, sub)
		return res, true, err
	}
	packIDs := make([]string, 0, len(ov.packs))
	for id := range ov.packs {
		packIDs = append(packIDs, id)
	}
	sort.Strings(packIDs)
	var matches []packState
	for _, id := range packIDs {
		ps := ov.packs[id]
		if ps.active && ps.entryPath != "" && slices.ContainsFunc(ps.blueprints, func(b schema.BlueprintDescriptor) bool { return b.ID == bpID }) {
			matches = append(matches, ps)
		}
	}
	if len(matches) == 0 {
		return schema.BlueprintExpandResult{}, false, nil
	}
	if len(matches) > 1 {
		return schema.BlueprintExpandResult{}, true, fmt.Errorf("ambiguous blueprint %q across active packs; qualify as <pack_id>/<blueprint_id>", bpID)
	}
	sub := req
	sub.BlueprintID = bpID
	res, err := schema.ExpandPackBlueprint(matches[0].entryPath, sub)
	return res, true, err
}

func (ov *Overlay) summary() map[string]any {
	bp := ov.bootstrapPayload()
	disIDs := make([]string, len(bp.Disabled))
	for i, d := range bp.Disabled {
		disIDs[i] = d.Kind + ":" + d.ID + ":" + d.Reason
	}
	return map[string]any{"layers": bp.Layers, "active_packs": len(bp.Packs), "active_plugins": len(bp.Plugins), "disabled_count": len(bp.Disabled), "disabled_ids": disIDs}
}

func defaultBootstrapPayload() bootstrapPayload {
	return bootstrapPayload{Layers: []string{"embedded"}, Theme: defaultTheme(), Views: schema.ViewsOverride{Kinds: map[string]schema.KindViewOverride{}}, Kinds: []schema.KindDescriptor{}, Relations: []schema.RelationDescriptor{}, Plugins: []bootstrapPlugin{}, Packs: []bootstrapPack{}, Themes: []bootstrapThemePack{}, LockedViews: lockedViewsDTO{Kinds: map[string]bool{}}, Disabled: []disabledEntry{}}
}

func defaultTheme() bootstrapTheme {
	return bootstrapTheme{ColorScheme: "light", Density: "default", Tokens: cloneStringMap(defaultLightTokens)}
}

func cloneStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func clonePluginSlots(in []schema.PluginSlot, redact bool) []schema.PluginSlot {
	out := make([]schema.PluginSlot, len(in))
	for i, s := range in {
		slot := schema.PluginSlot{SlotID: s.SlotID, TargetKinds: slices.Clone(s.TargetKinds), Label: s.Label}
		if redact {
			slot.SlotID, slot.TargetKinds, slot.Label = redactLogString(s.SlotID), redactStrings(s.TargetKinds), redactLogString(s.Label)
		}
		if s.Layout != nil {
			l := &schema.PluginSlotLayout{Resizable: s.Layout.Resizable}
			if s.Layout.MinHeightPX != nil {
				v := *s.Layout.MinHeightPX
				l.MinHeightPX = &v
			}
			if s.Layout.MaxHeightPX != nil {
				v := *s.Layout.MaxHeightPX
				l.MaxHeightPX = &v
			}
			slot.Layout = l
		}
		out[i] = slot
	}
	return out
}

func clonePluginCaps(in *schema.PluginCapabilities, redact bool) *schema.PluginCapabilities {
	if in == nil {
		return nil
	}
	if redact {
		return &schema.PluginCapabilities{Operations: redactStrings(in.Operations), SchemaKinds: redactStrings(in.SchemaKinds), Planes: redactStrings(in.Planes), ClipboardWrite: in.ClipboardWrite, Wasm: in.Wasm}
	}
	return &schema.PluginCapabilities{Operations: slices.Clone(in.Operations), SchemaKinds: slices.Clone(in.SchemaKinds), Planes: slices.Clone(in.Planes), ClipboardWrite: in.ClipboardWrite, Wasm: in.Wasm}
}

func redactStrings(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = redactLogString(s)
	}
	return out
}

func appendUnique(dst []string, vals ...string) []string {
	for _, v := range vals {
		if !slices.Contains(dst, v) {
			dst = append(dst, v)
		}
	}
	return dst
}
