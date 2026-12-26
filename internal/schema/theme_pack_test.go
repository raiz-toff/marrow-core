package schema

import (
	"strings"
	"testing"
)

const validThemePackYAML = `
api_version: marrow.theme/v1
id: acme.blueprint
version: 1.0.0
themes:
  - name: zinc-light
    color_scheme: light
    density: compact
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
`

func TestLoadThemePack(t *testing.T) {
	tp, diags := LoadThemePack([]byte(validThemePackYAML))
	if len(diags) != 0 {
		t.Fatalf("expected valid theme pack, got %+v", diags)
	}
	if tp.ID != "acme.blueprint" || len(tp.Themes) != 1 || tp.Themes[0].Density != "compact" {
		t.Fatalf("unexpected theme pack: %+v", tp)
	}

	// Reject unknown raw CSS field.
	rawCSS := validThemePackYAML + "      raw_css: \"body { display: none; }\"\n"
	if _, d := LoadThemePack([]byte(rawCSS)); len(d) == 0 {
		t.Fatal("expected unknown raw_css token rejected")
	}

	// Reject low contrast text token (< 4.5:1).
	lowContrast := strings.Replace(validThemePackYAML, `"#52525b"`, `"#d4d4d8"`, 1)
	if _, d := LoadThemePack([]byte(lowContrast)); !hasDiagCode(LintReport{Diagnostics: d}, "THEME_CONTRAST_VIOLATION") {
		t.Fatalf("expected THEME_CONTRAST_VIOLATION, got %+v", d)
	}

	// Reject malformed signature block.
	badSig := strings.Replace(validThemePackYAML, "themes:\n", "signature:\n  alg: rsa\n  key_id: k1\n  digest: bad\n  sig: short\nthemes:\n", 1)
	if _, d := LoadThemePack([]byte(badSig)); !hasDiagCode(LintReport{Diagnostics: d}, "THEME_PACK_INVALID_SIGNATURE") {
		t.Fatalf("expected THEME_PACK_INVALID_SIGNATURE, got %+v", d)
	}

	// Locked flag supported in ThemeOverride and ViewsOverride.
	th, d := LoadThemeOverride([]byte("color_scheme: dark\nlocked: true\n"))
	if len(d) != 0 || !th.Locked {
		t.Fatalf("expected locked theme override, got th=%+v diags=%+v", th, d)
	}
	vw, d := LoadViewsOverride([]byte("kinds:\n  net.dcim.Device:\n    locked: true\n    list_columns: [hostname]\n"))
	if len(d) != 0 || !vw.Kinds["net.dcim.Device"].Locked {
		t.Fatalf("expected locked views override, got vw=%+v diags=%+v", vw, d)
	}
}
