package schema

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

const minThemeContrastRatio = 4.5

var (
	hexColorRe    = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	themeRadiusRe = regexp.MustCompile(`^(?:0|[1-9]|1[0-9]|2[0-4])px$`)
	themeFontRe   = regexp.MustCompile(`^[A-Za-z0-9 ,'"_-]{1,128}$`)
	themeTokenRe  = map[string]*regexp.Regexp{
		"--marrow-bg-canvas":      hexColorRe,
		"--marrow-bg-surface":     hexColorRe,
		"--marrow-fg-primary":     hexColorRe,
		"--marrow-fg-muted":       hexColorRe,
		"--marrow-border-default": hexColorRe,
		"--marrow-accent":         hexColorRe,
		"--marrow-status-ok":      hexColorRe,
		"--marrow-status-drift":   hexColorRe,
		"--marrow-status-error":   hexColorRe,
		"--marrow-radius-sm":      themeRadiusRe,
		"--marrow-radius-md":      themeRadiusRe,
		"--marrow-font-sans":      themeFontRe,
		"--marrow-font-mono":      themeFontRe,
	}
	// DESIGN.md §2 canonical light and dark defaults used as merge baselines for contrast checks.
	defaultLightThemeTokens = map[string]string{
		"--marrow-bg-canvas":      "#ffffff",
		"--marrow-bg-surface":     "#ffffff",
		"--marrow-fg-primary":     "#09090b",
		"--marrow-fg-muted":       "#71717a",
		"--marrow-border-default": "#e4e4e7",
		"--marrow-accent":         "#18181b",
		"--marrow-status-ok":      "#15803d",
		"--marrow-status-drift":   "#b45309",
		"--marrow-status-error":   "#dc2626",
		"--marrow-font-sans":      "Geist, Inter, ui-sans-serif, system-ui",
		"--marrow-font-mono":      "Geist Mono, JetBrains Mono, ui-monospace, monospace",
		"--marrow-radius-sm":      "6px",
		"--marrow-radius-md":      "10px",
	}
	defaultDarkThemeTokens = map[string]string{
		"--marrow-bg-canvas":      "#09090b",
		"--marrow-bg-surface":     "#18181b",
		"--marrow-fg-primary":     "#fafafa",
		"--marrow-fg-muted":       "#a1a1aa",
		"--marrow-border-default": "#27272a",
		"--marrow-accent":         "#fafafa",
		"--marrow-status-ok":      "#4ade80",
		"--marrow-status-drift":   "#fbbf24",
		"--marrow-status-error":   "#f87171",
		"--marrow-font-sans":      "Geist, Inter, ui-sans-serif, system-ui",
		"--marrow-font-mono":      "Geist Mono, JetBrains Mono, ui-monospace, monospace",
		"--marrow-radius-sm":      "6px",
		"--marrow-radius-md":      "10px",
	}
	themeContrastForegrounds = []string{
		"--marrow-fg-primary",
		"--marrow-fg-muted",
		"--marrow-accent",
		"--marrow-status-ok",
		"--marrow-status-drift",
		"--marrow-status-error",
	}
	themeContrastBackgrounds = []string{
		"--marrow-bg-canvas",
		"--marrow-bg-surface",
	}
)

// ThemeOverride defines operator overrides for the canonical 13 --marrow-* CSS tokens.
type ThemeOverride struct {
	ColorScheme string            `yaml:"color_scheme" json:"color_scheme,omitempty"`
	Density     string            `yaml:"density" json:"density,omitempty"`
	Locked      bool              `yaml:"locked,omitempty" json:"locked,omitempty"`
	Tokens      map[string]string `yaml:"tokens" json:"tokens,omitempty"`
	DarkTokens  map[string]string `yaml:"dark_tokens" json:"dark_tokens,omitempty"`
}

// CELPolicySpec describes one extracted CEL policy rule from a Schema Pack manifest.
type CELPolicySpec struct {
	ID         string `json:"id"`
	TargetKind string `json:"target_kind"`
	Expression string `json:"expression"`
	Verdict    string `json:"verdict"`
	Message    string `json:"message,omitempty"`
}

// ViewsOverride defines per-kind UI view overrides and default plugin associations.
type ViewsOverride struct {
	Kinds map[string]KindViewOverride `yaml:"kinds" json:"kinds,omitempty"`
}

// KindViewOverride configures columns, sections, sort order, and default plugin for one kind.
type KindViewOverride struct {
	Locked        bool     `yaml:"locked,omitempty" json:"locked,omitempty"`
	ListColumns   []string `yaml:"list_columns" json:"list_columns,omitempty"`
	FieldSections []string `yaml:"field_sections" json:"field_sections,omitempty"`
	DefaultSort   *struct {
		Field string `yaml:"field" json:"field"`
		Dir   string `yaml:"dir" json:"dir"`
	} `yaml:"default_sort" json:"default_sort,omitempty"`
	DefaultPlugin string `yaml:"default_plugin" json:"default_plugin,omitempty"`
}

// LoadThemeOverride strictly parses and validates theme.yaml bytes.
func LoadThemeOverride(raw []byte) (ThemeOverride, []Diagnostic) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return ThemeOverride{}, nil
	}
	var t ThemeOverride
	diags := decodeYAMLStrict("theme.yaml", raw, &t, false)
	if hasBlockingParseError(diags) {
		return ThemeOverride{}, diags
	}
	if t.ColorScheme != "" && t.ColorScheme != "light" && t.ColorScheme != "dark" {
		diags = append(diags, newError("THEME_INVALID_COLOR_SCHEME", "theme.yaml:color_scheme", "ui_theme",
			fmt.Sprintf("Invalid color_scheme %q.", t.ColorScheme), "Use light or dark.", nil))
	}
	if t.Density != "" && t.Density != "compact" && t.Density != "default" {
		diags = append(diags, newError("THEME_INVALID_DENSITY", "theme.yaml:density", "ui_theme",
			fmt.Sprintf("Invalid density %q.", t.Density), "Use compact or default.", nil))
	}
	diags = append(diags, validateThemeTokenMap("theme.yaml:tokens", t.Tokens)...)
	diags = append(diags, validateThemeTokenMap("theme.yaml:dark_tokens", t.DarkTokens)...)
	lightBase := defaultLightThemeTokens
	if t.ColorScheme == "dark" {
		lightBase = defaultDarkThemeTokens
	}
	if len(t.Tokens) > 0 {
		diags = append(diags, validateThemeContrast("theme.yaml:tokens", lightBase, t.Tokens)...)
	}
	if len(t.DarkTokens) > 0 {
		diags = append(diags, validateThemeContrast("theme.yaml:dark_tokens", defaultDarkThemeTokens, t.DarkTokens)...)
	}
	if len(diags) > 0 {
		return ThemeOverride{}, diags
	}
	return t, nil
}

func validateThemeTokenMap(prefix string, tokens map[string]string) []Diagnostic {
	if len(tokens) == 0 {
		return nil
	}
	keys := make([]string, 0, len(tokens))
	for k := range tokens {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var diags []Diagnostic
	for _, k := range keys {
		re, ok := themeTokenRe[k]
		if !ok {
			diags = append(diags, newError("THEME_UNKNOWN_TOKEN", prefix+"."+k, "ui_theme",
				fmt.Sprintf("Unknown theme token %q.", k), "Use only the 13 canonical --marrow-* tokens.", nil))
			continue
		}
		if !re.MatchString(tokens[k]) {
			diags = append(diags, newError("THEME_INVALID_TOKEN_VALUE", prefix+"."+k, "ui_theme",
				fmt.Sprintf("Invalid value %q for %s.", tokens[k], k), "Provide a valid token value matching DESIGN.md §2.", nil))
		}
	}
	return diags
}

func validateThemeContrast(prefix string, base, overrides map[string]string) []Diagnostic {
	merged := make(map[string]string, len(base))
	for k, v := range base {
		merged[k] = v
	}
	for k, v := range overrides {
		if hexColorRe.MatchString(v) {
			merged[k] = v
		}
	}
	var diags []Diagnostic
	for _, fg := range themeContrastForegrounds {
		fgHex, ok := merged[fg]
		if !ok || !hexColorRe.MatchString(fgHex) {
			continue
		}
		for _, bg := range themeContrastBackgrounds {
			bgHex, ok := merged[bg]
			if !ok || !hexColorRe.MatchString(bgHex) {
				continue
			}
			ratio, ok := wcagContrastRatio(fgHex, bgHex)
			if !ok || ratio >= minThemeContrastRatio {
				continue
			}
			rounded := math.Round(ratio*100) / 100
			diags = append(diags, newError("THEME_CONTRAST_VIOLATION", prefix+"."+fg, "ui_theme",
				fmt.Sprintf("Token %s (%s) has contrast %.2f:1 against %s (%s); minimum is 4.5:1.", fg, fgHex, ratio, bg, bgHex),
				"Adjust foreground or background hex colors to meet WCAG 2.1 AA contrast >= 4.5:1.",
				map[string]any{"foreground": fg, "foreground_hex": fgHex, "background": bg, "background_hex": bgHex, "contrast_ratio": rounded, "min_ratio": minThemeContrastRatio}))
		}
	}
	return diags
}

func wcagContrastRatio(hexA, hexB string) (float64, bool) {
	l1, ok1 := relativeLuminance(hexA)
	l2, ok2 := relativeLuminance(hexB)
	if !ok1 || !ok2 {
		return 0, false
	}
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05), true
}

func relativeLuminance(hexColor string) (float64, bool) {
	if !hexColorRe.MatchString(hexColor) {
		return 0, false
	}
	ch := func(offset int) (float64, bool) {
		v, err := strconv.ParseUint(hexColor[offset:offset+2], 16, 8)
		if err != nil {
			return 0, false
		}
		c := float64(v) / 255.0
		if c <= 0.04045 {
			return c / 12.92, true
		}
		return math.Pow((c+0.055)/1.055, 2.4), true
	}
	r, okR := ch(1)
	g, okG := ch(3)
	b, okB := ch(5)
	if !okR || !okG || !okB {
		return 0, false
	}
	return 0.2126*r + 0.7152*g + 0.0722*b, true
}

// LoadViewsOverride strictly parses and validates views.yaml bytes.
func LoadViewsOverride(raw []byte) (ViewsOverride, []Diagnostic) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return ViewsOverride{}, nil
	}
	var v ViewsOverride
	diags := decodeYAMLStrict("views.yaml", raw, &v, false)
	if hasBlockingParseError(diags) {
		return ViewsOverride{}, diags
	}
	kinds := make([]string, 0, len(v.Kinds))
	for k := range v.Kinds {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, k := range kinds {
		kv, base := v.Kinds[k], "views.yaml:kinds."+k
		if strings.TrimSpace(k) == "" {
			diags = append(diags, newError("VIEWS_INVALID_KIND", base, "ui_views", "Kind name must not be empty.", "Specify a valid kind name.", nil))
		}
		if len(kv.ListColumns) > maxListColumns {
			diags = append(diags, newError("VIEWS_TOO_MANY_COLUMNS", base+".list_columns", "ui_views",
				fmt.Sprintf("list_columns has %d entries; max is %d.", len(kv.ListColumns), maxListColumns), "Reduce list_columns to at most 8 entries.", nil))
		}
		for i, col := range kv.ListColumns {
			if strings.TrimSpace(col) == "" {
				diags = append(diags, newError("VIEWS_INVALID_COLUMN", fmt.Sprintf("%s.list_columns[%d]", base, i), "ui_views", "Column name must not be empty.", "Use a non-empty field name.", nil))
			}
		}
		if kv.DefaultSort != nil && (strings.TrimSpace(kv.DefaultSort.Field) == "" || (kv.DefaultSort.Dir != "asc" && kv.DefaultSort.Dir != "desc")) {
			diags = append(diags, newError("VIEWS_INVALID_SORT", base+".default_sort", "ui_views",
				"default_sort requires non-empty field and dir asc or desc.", "Set field and dir (asc|desc).", nil))
		}
		if kv.DefaultPlugin != "" && !IsValidPluginID(kv.DefaultPlugin) {
			diags = append(diags, newError("VIEWS_INVALID_DEFAULT_PLUGIN", base+".default_plugin", "ui_views",
				fmt.Sprintf("Invalid default_plugin id %q.", kv.DefaultPlugin), "Use a valid plugin ID such as org/my-view.", nil))
		}
	}
	if len(diags) > 0 {
		return ViewsOverride{}, diags
	}
	return v, nil
}

// PeekPackHeader reads only id, version, and optional disabled from a pack directory or YAML file.
// Unknown keys are ignored so full schema validation remains in LintPath.
func PeekPackHeader(target string) (id, version string, disabled bool, err error) {
	_, label, raw, err := readBoundedYAML(target, "pack.yaml")
	if err != nil {
		return "", "", false, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return "", "", false, fmt.Errorf("parse %s: %w", label, err)
	}
	if diags := inspectYAMLNodeLimits(label, &doc); len(diags) > 0 {
		return "", "", false, fmt.Errorf("%s: %s", label, diags[0].Message)
	}
	if len(doc.Content) == 0 {
		return "", "", false, nil
	}
	var hdr struct {
		ID       string `yaml:"id"`
		Version  string `yaml:"version"`
		Disabled bool   `yaml:"disabled"`
	}
	if err := doc.Decode(&hdr); err != nil {
		return "", "", false, fmt.Errorf("decode %s: %w", label, err)
	}
	return hdr.ID, hdr.Version, hdr.Disabled, nil
}

// ExtractPackFieldPolicy extracts secret_ref field names, planes, and owners keyed by "<pack_id>.<kind_name>".
func ExtractPackFieldPolicy(target string) (secretFields map[string][]string, fieldPlanes map[string]map[string]string, fieldOwners map[string]map[string]string, err error) {
	_, label, raw, err := readBoundedYAML(target, "pack.yaml")
	if err != nil {
		return nil, nil, nil, err
	}
	var p packManifest
	if diags := decodeYAMLStrict(label, raw, &p, true); hasBlockingParseError(diags) {
		return nil, nil, nil, fmt.Errorf("%s: %s", label, diags[0].Message)
	}
	secretFields = map[string][]string{}
	fieldPlanes = map[string]map[string]string{}
	fieldOwners = map[string]map[string]string{}
	for _, k := range p.SchemaKinds {
		kindID := p.ID + "." + k.Name
		var secrets []string
		planes, owners := map[string]string{}, map[string]string{}
		for fname, f := range k.Fields {
			if f.Type == "secret_ref" {
				secrets = append(secrets, fname)
			}
			if f.Plane != "" {
				planes[fname] = f.Plane
			}
			if owner := f.FieldOwner; owner != "" {
				owners[fname] = owner
			} else if owner := f.Owners["intended"]; owner != "" {
				owners[fname] = owner
			} else if owner := f.Owners["observed"]; owner != "" {
				owners[fname] = owner
			}
		}
		if len(secrets) > 0 {
			sort.Strings(secrets)
			secretFields[kindID] = secrets
		}
		if len(planes) > 0 {
			fieldPlanes[kindID] = planes
		}
		if len(owners) > 0 {
			fieldOwners[kindID] = owners
		}
	}
	return secretFields, fieldPlanes, fieldOwners, nil
}

// ExtractPackPolicyRules reads extensions.cel_gates from a pack directory, YAML file, or .tar/.tar.gz bundle.
func ExtractPackPolicyRules(target string) ([]CELPolicySpec, error) {
	label, raw, err := readPackManifestFromTarget(target)
	if err != nil {
		return nil, err
	}
	var p packManifest
	if diags := decodeYAMLStrict(label, raw, &p, true); hasBlockingParseError(diags) {
		return nil, fmt.Errorf("%s: %s", label, diags[0].Message)
	}
	if p.Extensions == nil || len(p.Extensions.CelGates) == 0 {
		return nil, nil
	}
	var rules []CELPolicySpec
	for _, gate := range p.Extensions.CelGates {
		verdict := gate.Verdict
		if verdict == "" {
			verdict = "ALLOW"
		}
		if len(gate.AppliesToKinds) == 0 {
			rules = append(rules, CELPolicySpec{
				ID:         gate.ID,
				Expression: gate.Expression,
				Verdict:    verdict,
			})
			continue
		}
		for _, tk := range gate.AppliesToKinds {
			targetKind := tk
			if p.ID != "" && !strings.Contains(tk, ".") {
				targetKind = p.ID + "." + tk
			}
			rules = append(rules, CELPolicySpec{
				ID:         gate.ID,
				TargetKind: targetKind,
				Expression: gate.Expression,
				Verdict:    verdict,
			})
		}
	}
	return rules, nil
}

func readPackManifestFromTarget(target string) (string, []byte, error) {
	lower := strings.ToLower(target)
	isTar := strings.HasSuffix(lower, ".tar")
	isTGZ := strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz")
	if !isTar && !isTGZ {
		_, label, raw, err := readBoundedYAML(target, "pack.yaml")
		return label, raw, err
	}
	li, err := os.Lstat(target)
	if err != nil {
		return "", nil, fmt.Errorf("stat %s: %w", target, err)
	}
	if li.Mode()&os.ModeSymlink != 0 || !li.Mode().IsRegular() {
		return "", nil, fmt.Errorf("%s is not a regular file", target)
	}
	f, err := os.Open(target)
	if err != nil {
		return "", nil, fmt.Errorf("open %s: %w", target, err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", nil, fmt.Errorf("stat fd %s: %w", target, err)
	}
	if !fi.Mode().IsRegular() || !os.SameFile(li, fi) {
		return "", nil, fmt.Errorf("%s changed during open", target)
	}
	var r io.Reader = f
	if isTGZ {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return "", nil, fmt.Errorf("open gzip %s: %w", target, err)
		}
		defer gz.Close()
		r = gz
	}
	tr := tar.NewReader(r)
	var nestedLabel string
	var nestedRaw []byte
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", nil, fmt.Errorf("read tar %s: %w", target, err)
		}
		rawName := strings.TrimPrefix(hdr.Name, "./")
		if rawName == "" || strings.HasPrefix(rawName, "/") {
			continue
		}
		cleanName := path.Clean(rawName)
		if cleanName == ".." || strings.HasPrefix(cleanName, "../") {
			continue
		}
		isRoot := cleanName == "pack.yaml"
		isNested := path.Base(cleanName) == "pack.yaml" && strings.Count(cleanName, "/") == 1
		if !isRoot && !isNested {
			continue
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			return "", nil, fmt.Errorf("symlink %s forbidden in archive", cleanName)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if hdr.Size > maxYAMLBytes {
			return "", nil, fmt.Errorf("%s exceeds %d bytes", cleanName, maxYAMLBytes)
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxYAMLBytes+1))
		if err != nil {
			return "", nil, fmt.Errorf("read %s: %w", cleanName, err)
		}
		if len(data) > maxYAMLBytes {
			return "", nil, fmt.Errorf("%s exceeds %d bytes", cleanName, maxYAMLBytes)
		}
		if isRoot {
			return cleanName, data, nil
		}
		if nestedRaw == nil {
			nestedLabel, nestedRaw = cleanName, data
		}
	}
	if nestedRaw != nil {
		return nestedLabel, nestedRaw, nil
	}
	return "", nil, fmt.Errorf("pack.yaml not found in %s", target)
}

func isWithinDir(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func readBoundedYAML(target, defaultFile string) (string, string, []byte, error) {
	li, err := os.Lstat(target)
	if err != nil {
		return "", "", nil, fmt.Errorf("stat %s: %w", target, err)
	}
	resolved, err := filepath.Abs(target)
	if err != nil {
		return "", "", nil, fmt.Errorf("abs %s: %w", target, err)
	}
	if li.Mode()&os.ModeSymlink != 0 {
		parent, pErr := filepath.EvalSymlinks(filepath.Dir(resolved))
		if pErr != nil {
			return "", "", nil, fmt.Errorf("resolve parent %s: %w", target, pErr)
		}
		eval, eErr := filepath.EvalSymlinks(resolved)
		if eErr != nil {
			return "", "", nil, fmt.Errorf("resolve symlink %s: %w", target, eErr)
		}
		if !isWithinDir(parent, eval) {
			return "", "", nil, fmt.Errorf("symlink %s escapes directory", target)
		}
		resolved = eval
		if li, err = os.Lstat(resolved); err != nil {
			return "", "", nil, fmt.Errorf("stat %s: %w", resolved, err)
		}
	}
	root, path, label := filepath.Dir(resolved), resolved, filepath.Base(resolved)
	if li.IsDir() {
		root, path, label = resolved, filepath.Join(resolved, defaultFile), defaultFile
	}
	cleanRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", nil, fmt.Errorf("resolve root %s: %w", root, err)
	}
	fli, err := os.Lstat(path)
	if err != nil {
		return "", "", nil, fmt.Errorf("stat %s: %w", path, err)
	}
	if fli.Mode()&os.ModeSymlink != 0 {
		eval, eErr := filepath.EvalSymlinks(path)
		if eErr != nil {
			return "", "", nil, fmt.Errorf("resolve symlink %s: %w", path, eErr)
		}
		if !isWithinDir(cleanRoot, eval) {
			return "", "", nil, fmt.Errorf("symlink %s escapes root", label)
		}
		path = eval
		if fli, err = os.Lstat(path); err != nil {
			return "", "", nil, fmt.Errorf("stat %s: %w", path, err)
		}
	}
	if !fli.Mode().IsRegular() {
		return "", "", nil, fmt.Errorf("%s is not a regular file", label)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", "", nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", "", nil, fmt.Errorf("stat fd %s: %w", label, err)
	}
	if !fi.Mode().IsRegular() || !os.SameFile(fli, fi) {
		return "", "", nil, fmt.Errorf("%s changed during open", label)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxYAMLBytes+1))
	if err != nil {
		return "", "", nil, fmt.Errorf("read %s: %w", path, err)
	}
	if len(raw) > maxYAMLBytes {
		return "", "", nil, fmt.Errorf("%s exceeds %d bytes", label, maxYAMLBytes)
	}
	return cleanRoot, label, raw, nil
}
