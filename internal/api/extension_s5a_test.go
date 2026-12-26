package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/marrow-nsot/marrow/internal/auth"
)

func TestOverlayHotReload_RaceAndImmutable(t *testing.T) {
	baseSrv, baseStore, priv := newAuthTestServer(t, standardACLYAML, true)
	ov1 := &Overlay{Layers: []string{"v1"}}
	ov2 := &Overlay{Layers: []string{"v2"}}
	fail := false
	var mu sync.Mutex
	srv, err := NewServer(Config{
		Store:    baseStore,
		Verifier: baseSrv.verifier,
		ACLStore: baseSrv.aclStore,
		Overlay:  ov1,
		Now:      baseSrv.now,
		ReloadOverlay: func(context.Context) (*Overlay, error) {
			mu.Lock()
			f := fail
			mu.Unlock()
			if f {
				return nil, errors.New("broken manifest")
			}
			return ov2, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	cap, err := baseSrv.buildIssuedCapability("usr_admin", "human", "", 0, baseSrv.now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	adminTok, err := signCapToken(priv, "k1", cap)
	if err != nil {
		t.Fatal(err)
	}

	// Concurrent reads while reloading under -race.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 10 {
			_ = doJSONReq(srv, http.MethodGet, "/v1/ui/bootstrap", adminTok, nil)
		}
	}()
	go func() {
		defer wg.Done()
		r := doJSONReq(srv, http.MethodPost, "/v1/admin/extensions/reload", adminTok, nil)
		if r.Code != 200 || !strings.Contains(r.Body.String(), `"reloaded"`) {
			t.Errorf("reload status=%d body=%s", r.Code, r.Body.String())
		}
	}()
	wg.Wait()
	if got := srv.currentOverlay().Layers[0]; got != "v2" {
		t.Fatalf("expected active overlay v2, got %q", got)
	}

	// Failed reload preserves prior good overlay (v2) and emits audit event.
	mu.Lock()
	fail = true
	mu.Unlock()
	if r := doJSONReq(srv, http.MethodPost, "/v1/admin/extensions/reload", adminTok, nil); r.Code != 422 {
		t.Fatalf("failed reload status=%d want=422", r.Code)
	}
	if got := srv.currentOverlay().Layers[0]; got != "v2" {
		t.Fatalf("failed reload replaced active overlay with %q", got)
	}

	// Immutable mode rejects reload with 403 EXTENSIONS_IMMUTABLE.
	immSrv, err := NewServer(Config{
		Store:               baseStore,
		Verifier:            baseSrv.verifier,
		ACLStore:            baseSrv.aclStore,
		Overlay:             ov1,
		ImmutableExtensions: true,
		Now:                 baseSrv.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if r := doJSONReq(immSrv, http.MethodPost, "/v1/admin/extensions/reload", adminTok, nil); r.Code != 403 || !strings.Contains(r.Body.String(), "EXTENSIONS_IMMUTABLE") {
		t.Fatalf("immutable reload status=%d body=%s", r.Code, r.Body.String())
	}
	if !baseStore.hasAudit("extensions_reloaded") || !baseStore.hasAudit("extensions_reload_rejected") {
		t.Fatalf("missing reload audit events: %+v", baseStore.auditEntries)
	}
	var _ auth.Capability
}

func TestExtensionDev_ZeroPostgres(t *testing.T) {
	dir := t.TempDir()
	themeYAML := `
api_version: marrow.theme/v1
id: dev.theme
version: 1.0.0
themes:
  - name: dev-light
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
`
	if err := os.WriteFile(filepath.Join(dir, "theme.yaml"), []byte(themeYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := buildExtensionDevHandler(dir, "")
	if err != nil {
		t.Fatalf("buildExtensionDevHandler: %v", err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/ui/bootstrap", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"dev.theme"`) {
		t.Fatalf("dev bootstrap status=%d body=%s", rec.Code, rec.Body.String())
	}
	idxRec := httptest.NewRecorder()
	h.ServeHTTP(idxRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if idxRec.Code != 200 || !strings.Contains(idxRec.Body.String(), "html") {
		t.Fatalf("dev embedded index status=%d", idxRec.Code)
	}
}
