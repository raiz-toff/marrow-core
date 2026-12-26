package schema

import (
	"bytes"
	"fmt"
	"regexp"
)

var (
	themePackIDRe   = regexp.MustCompile(`^[a-z][a-z0-9._-]{1,63}$`)
	themeEntryNamRe = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)
)

// ThemePack defines a validated marrow.theme/v1 pack with one or more token-only themes.
type ThemePack struct {
	APIVersion string           `yaml:"api_version" json:"api_version"`
	ID         string           `yaml:"id" json:"id"`
	Version    string           `yaml:"version" json:"version"`
	Signature  *signatureSpec   `yaml:"signature,omitempty" json:"signature,omitempty"`
	Themes     []ThemePackEntry `yaml:"themes" json:"themes"`
}

// ThemePackEntry defines one named token-only theme inside a marrow.theme/v1 pack.
type ThemePackEntry struct {
	Name        string            `yaml:"name" json:"name"`
	ColorScheme string            `yaml:"color_scheme" json:"color_scheme"`
	Density     string            `yaml:"density" json:"density"`
	Tokens      map[string]string `yaml:"tokens" json:"tokens"`
}

// LoadThemePack strictly parses and validates a marrow.theme/v1 YAML document.
// Zero raw CSS is allowed: only the closed 13 --marrow-* tokens passing WCAG >= 4.5:1 are accepted.
func LoadThemePack(raw []byte) (ThemePack, []Diagnostic) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return ThemePack{}, []Diagnostic{newError("THEME_PACK_EMPTY", "theme.yaml", "ui_theme", "Theme pack YAML is empty.", "Provide a marrow.theme/v1 document.", nil)}
	}
	var tp ThemePack
	diags := decodeYAMLStrict("theme.yaml", raw, &tp, false)
	if hasBlockingParseError(diags) {
		return ThemePack{}, diags
	}
	if tp.APIVersion != "marrow.theme/v1" {
		diags = append(diags, newError("THEME_PACK_INVALID_API_VERSION", "theme.yaml:api_version", "ui_theme",
			fmt.Sprintf("Invalid api_version %q.", tp.APIVersion), "Set api_version to marrow.theme/v1.", nil))
	}
	if !themePackIDRe.MatchString(tp.ID) {
		diags = append(diags, newError("THEME_PACK_INVALID_ID", "theme.yaml:id", "ui_theme",
			fmt.Sprintf("Invalid theme pack id %q.", tp.ID), "Use lowercase identifier matching ^[a-z][a-z0-9._-]{1,63}$.", nil))
	}
	if !semverRe.MatchString(tp.Version) {
		diags = append(diags, newError("THEME_PACK_INVALID_VERSION", "theme.yaml:version", "ui_theme",
			fmt.Sprintf("Invalid SemVer version %q.", tp.Version), "Use MAJOR.MINOR.PATCH format.", nil))
	}
	if tp.Signature != nil {
		diags = append(diags, verifyOptionalSignature("theme.yaml", raw, tp.Signature, LintOptions{}, "THEME_PACK")...)
	}
	if len(tp.Themes) == 0 {
		diags = append(diags, newError("THEME_PACK_EMPTY_THEMES", "theme.yaml:themes", "ui_theme",
			"Theme pack must define at least one theme entry.", "Add one or more entries under themes.", nil))
	}
	seen := make(map[string]bool, len(tp.Themes))
	for i, ent := range tp.Themes {
		prefix := fmt.Sprintf("theme.yaml:themes[%d]", i)
		if !themeEntryNamRe.MatchString(ent.Name) || seen[ent.Name] {
			diags = append(diags, newError("THEME_PACK_INVALID_NAME", prefix+".name", "ui_theme",
				fmt.Sprintf("Theme entry name %q is invalid or duplicated.", ent.Name), "Use unique lowercase theme names.", nil))
		}
		seen[ent.Name] = true
		if ent.ColorScheme != "light" && ent.ColorScheme != "dark" {
			diags = append(diags, newError("THEME_INVALID_COLOR_SCHEME", prefix+".color_scheme", "ui_theme",
				fmt.Sprintf("Invalid color_scheme %q.", ent.ColorScheme), "Use light or dark.", nil))
		}
		if ent.Density != "default" && ent.Density != "compact" {
			diags = append(diags, newError("THEME_INVALID_DENSITY", prefix+".density", "ui_theme",
				fmt.Sprintf("Invalid density %q.", ent.Density), "Use default or compact.", nil))
		}
		if len(ent.Tokens) != len(themeTokenRe) {
			diags = append(diags, newError("THEME_PACK_MISSING_TOKENS", prefix+".tokens", "ui_theme",
				fmt.Sprintf("Theme %q defines %d tokens; all 13 canonical --marrow-* tokens are required.", ent.Name, len(ent.Tokens)),
				"Declare all 13 --marrow-* tokens.", nil))
		}
		diags = append(diags, validateThemeTokenMap(prefix+".tokens", ent.Tokens)...)
		base := defaultLightThemeTokens
		if ent.ColorScheme == "dark" {
			base = defaultDarkThemeTokens
		}
		if len(ent.Tokens) > 0 {
			diags = append(diags, validateThemeContrast(prefix+".tokens", base, ent.Tokens)...)
		}
	}
	if len(diags) > 0 {
		return ThemePack{}, diags
	}
	return tp, nil
}
