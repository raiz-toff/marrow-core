package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/schema"
)

type prefsTestStore struct {
	*nsBulkStore
	prefs map[string][]byte
}

func (s *prefsTestStore) GetPrincipalUIPrefs(_ context.Context, pid string) ([]byte, error) {
	if raw, ok := s.prefs[pid]; ok {
		return append([]byte(nil), raw...), nil
	}
	return []byte("{}"), nil
}

func (s *prefsTestStore) PutPrincipalUIPrefs(_ context.Context, pid string, raw []byte) error {
	if len(raw) > maxUIPrefsBytes {
		return &kernel.ConstraintError{Code: "PREFS_TOO_LARGE", Message: "Preferences exceed 16 KiB."}
	}
	if s.prefs == nil {
		s.prefs = map[string][]byte{}
	}
	s.prefs[pid] = append([]byte(nil), raw...)
	return nil
}

func TestUIPrefs_ThemePacksLockedViewsAndExport(t *testing.T) {
	ws := t.TempDir()
	for _, dir := range []string{filepath.Join(ws, "themes"), filepath.Join(ws, "ui")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	validTheme := `
api_version: marrow.theme/v1
id: acme.cobalt
version: 1.0.0
themes:
  - name: cobalt-light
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
	if err := os.WriteFile(filepath.Join(ws, "themes", "cobalt.yaml"), []byte(validTheme), 0o600); err != nil {
		t.Fatal(err)
	}
	// Invalid theme pack must land in disabled[] with THEME_PACK_INVALID.
	if err := os.WriteFile(filepath.Join(ws, "themes", "bad.yaml"), []byte("api_version: marrow.theme/v1\nid: bad.theme\nversion: 1.0.0\nthemes: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "ui", "views.yaml"), []byte("kinds:\n  net.dcim.Device:\n    locked: true\n    list_columns: [hostname]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ov, err := LoadOverlay(ws, filepath.Join(ws, "no-sys"), nil)
	if err != nil {
		t.Fatalf("LoadOverlay: %v", err)
	}

	baseSrv, baseStore, priv := newAuthTestServer(t, standardACLYAML, true)
	store := &prefsTestStore{
		nsBulkStore: &nsBulkStore{authTestStore: baseStore},
		prefs:       map[string][]byte{},
	}
	srv, err := NewServer(Config{
		Store:    store,
		Verifier: baseSrv.verifier,
		Overlay:  ov,
		Now:      baseSrv.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(auth.Capability{
		CapVersion: "1", TokenID: "c1", PrincipalID: "usr_alice", PrincipalType: "human",
		IssuedAt: baseSrv.now().Add(-time.Second), ExpiresAt: baseSrv.now().Add(30 * time.Minute),
		AllowedNamespaces: []string{"*"}, AllowedBranches: []string{"*"},
		AllowedPlanes: []string{"intended"}, AllowedOperations: []string{"read", "ui.bootstrap"},
		SchemaScopes: []auth.SchemaScope{{Kind: "*"}},
	})
	tok, err := auth.SignToken(priv, []byte(`{"kid":"k1"}`), payload, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Bootstrap exposes themes[], locked_views, and disabled THEME_PACK_INVALID.
	boot := doJSONReq(srv, http.MethodGet, "/v1/ui/bootstrap", tok, nil)
	if boot.Code != 200 {
		t.Fatalf("bootstrap status=%d body=%s", boot.Code, boot.Body.String())
	}
	bStr := boot.Body.String()
	if !strings.Contains(bStr, `"acme.cobalt"`) || !strings.Contains(bStr, `"THEME_PACK_INVALID"`) || !strings.Contains(bStr, `"net.dcim.Device":true`) {
		t.Fatalf("bootstrap missing theme/locked/disabled data: %s", bStr)
	}

	// Default prefs returns {}.
	get0 := doJSONReq(srv, http.MethodGet, "/v1/me/preferences", tok, nil)
	if get0.Code != 200 || strings.TrimSpace(get0.Body.String()) != "{}" {
		t.Fatalf("default prefs unexpected: status=%d body=%s", get0.Code, get0.Body.String())
	}

	// Overriding locked kind view returns 403 VIEW_LOCKED_BY_POLICY.
	rLock := doJSONReq(srv, http.MethodPut, "/v1/me/preferences", tok, map[string]any{
		"view_overrides": map[string]any{"net.dcim.Device": map[string]any{"list_columns": []string{"status"}}},
	})
	if rLock.Code != 403 || !strings.Contains(rLock.Body.String(), "VIEW_LOCKED_BY_POLICY") {
		t.Fatalf("locked view override status=%d body=%s", rLock.Code, rLock.Body.String())
	}

	// Unlocked view + theme_id saves cleanly and exports valid YAML.
	rSave := doJSONReq(srv, http.MethodPut, "/v1/me/preferences", tok, map[string]any{
		"theme_id":       "acme.cobalt/cobalt-light",
		"color_scheme":   "light",
		"density":        "compact",
		"slot_winners":   map[string]string{"cell.status": "acme.plugin"},
		"view_overrides": map[string]any{"net.ipam.Prefix": map[string]any{"list_columns": []any{"cidr", "status"}}},
	})
	if rSave.Code != 200 {
		t.Fatalf("save prefs status=%d body=%s", rSave.Code, rSave.Body.String())
	}

	expViews := httptest.NewRecorder()
	reqV := httptest.NewRequest(http.MethodGet, "/v1/me/preferences/export?target=views", nil)
	reqV.Header.Set("Authorization", "Bearer "+tok)
	srv.ServeHTTP(expViews, reqV)
	if expViews.Code != 200 {
		t.Fatalf("export views status=%d body=%s", expViews.Code, expViews.Body.String())
	}
	if _, diags := schema.LoadViewsOverride(expViews.Body.Bytes()); len(diags) != 0 {
		t.Fatalf("exported views.yaml invalid: %+v\n%s", diags, expViews.Body.String())
	}

	expTheme := httptest.NewRecorder()
	reqT := httptest.NewRequest(http.MethodGet, "/v1/me/preferences/export?target=theme", nil)
	reqT.Header.Set("Authorization", "Bearer "+tok)
	srv.ServeHTTP(expTheme, reqT)
	if expTheme.Code != 200 {
		t.Fatalf("export theme status=%d body=%s", expTheme.Code, expTheme.Body.String())
	}
	if _, diags := schema.LoadThemeOverride(expTheme.Body.Bytes()); len(diags) != 0 {
		t.Fatalf("exported theme.yaml invalid: %+v\n%s", diags, expTheme.Body.String())
	}
}
