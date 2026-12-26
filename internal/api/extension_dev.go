package api

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/ownership"
	"github.com/marrow-nsot/marrow/internal/schema"
	"go.yaml.in/yaml/v3"
)

type devFixtureDoc struct {
	Entities []kernel.EntityView `yaml:"entities"`
}

// RunExtensionDevCLI serves the embedded Host Shell and a live-reloaded Theme or
// UI Plugin against in-memory YAML fixtures with zero PostgreSQL required.
func RunExtensionDevCLI(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("marrow extension dev", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", "127.0.0.1:8090", "HTTP listen address")
	fixturesPath := fs.String("fixtures", "", "Optional YAML fixture file")
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: marrow extension dev [--addr 127.0.0.1:8090] [--fixtures <file.yaml>] <dir>")
		return 2
	}
	dir := fs.Arg(0)
	h, err := buildExtensionDevHandler(dir, strings.TrimSpace(*fixturesPath))
	if err != nil {
		fmt.Fprintf(stderr, "marrow extension dev: %v\n", err)
		return 2
	}
	ln, err := net.Listen("tcp", strings.TrimSpace(*addr))
	if err != nil {
		fmt.Fprintf(stderr, "marrow extension dev: listen: %v\n", err)
		return 2
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	fmt.Fprintf(stdout, "extension dev server listening on http://%s (zero-db mode)\n", ln.Addr().String())
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		fmt.Fprintf(stderr, "marrow extension dev: %v\n", err)
		return 1
	}
	return 0
}

func buildExtensionDevHandler(dir, fixturesPath string) (http.Handler, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if fi, err := os.Stat(absDir); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("%s must be an existing directory", dir)
	}
	var fixtures devFixtureDoc
	if fixturesPath != "" {
		raw, err := os.ReadFile(fixturesPath)
		if err != nil {
			return nil, err
		}
		if err := yaml.Unmarshal(raw, &fixtures); err != nil {
			return nil, fmt.Errorf("parse fixtures: %w", err)
		}
	}
	loadDevOverlay := func() *Overlay {
		ov := &Overlay{
			Layers:       []string{"dev"},
			SecretFields: map[string][]string{}, FieldSensitivities: map[string]map[string]string{},
			FieldRules: map[string]map[string]ownership.FieldRule{},
			packs:      map[string]packState{}, plugins: map[string]pluginState{},
			themePacks: map[string]themePackState{}, byAsset: map[string]map[string][]byte{},
		}
		if raw, err := os.ReadFile(filepath.Join(absDir, "theme.yaml")); err == nil {
			if tp, diags := schema.LoadThemePack(raw); len(diags) == 0 {
				ov.themePacks[tp.ID] = themePackState{id: tp.ID, version: tp.Version, source: "workspace", active: true, entries: tp.Themes}
			} else {
				ov.themePacks[filepath.Base(absDir)] = themePackState{id: filepath.Base(absDir), source: "workspace", reason: "THEME_PACK_INVALID"}
			}
		}
		if _, err := os.Stat(filepath.Join(absDir, "plugin.yaml")); err == nil {
			if list, rep, lErr := schema.LoadVerifiedPlugin(absDir); lErr == nil && rep.Status == "pass" {
				for _, p := range list {
					if p.Disabled {
						continue
					}
					slug := strings.ReplaceAll(p.ID, "/", "~")
					prefix := "/ext/worker/"
					if p.Tier == "webview_iframe" {
						prefix = "/ext/iframe/"
					}
					ov.plugins[p.ID] = pluginState{
						id: p.ID, version: p.Version, sdkRange: p.SDKProtocolRange, tier: p.Tier, profile: p.Profile,
						source: "workspace", slug: slug, baseURL: prefix + slug + "/", entryURL: prefix + slug + "/" + strings.TrimPrefix(p.Index, "/"),
						index: p.Index, digest: p.BundleDigest, active: true, clipboardWrite: p.ClipboardWrite, wasm: p.Wasm,
						requestedCaps: p.RequestedCapabilities, connectAllowlist: p.ConnectAllowlist, slots: p.Slots,
						assetDigests: p.AssetDigests, assets: p.Assets,
					}
				}
			}
		}
		ov.rebuildIndexes()
		return ov
	}

	devAPI := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		switch r.URL.Path {
		case "/v1/auth/methods":
			_ = json.NewEncoder(w).Encode(authMethodsResponse{Mode: "external", PolicyProfile: "standard", Adapters: []string{"cli-login"}, SessionTTLSeconds: 3600, IdleTimeoutSeconds: 1800})
		case "/v1/ui/bootstrap":
			_ = json.NewEncoder(w).Encode(loadDevOverlay().bootstrapPayload())
		case "/v1/branches":
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{{"branch_id": 0, "name": "main", "status": "open", "last_snapshot_seq": 1}}})
		case "/v1/namespaces":
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{{"namespace_id": defaultNamespaceID, "name": "default"}}})
		case "/v1/me/preferences":
			_, _ = w.Write([]byte("{}"))
		default:
			if strings.HasSuffix(r.URL.Path, "/entities") {
				_ = json.NewEncoder(w).Encode(map[string]any{"snapshot_id": "0@1", "items": fixtures.Entities, "truncated": false})
				return
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"NOT_FOUND","message":"not available in extension dev mode"}`))
		}
	})
	return buildRootHandler(devAPI, nil, loadDevOverlay())
}
