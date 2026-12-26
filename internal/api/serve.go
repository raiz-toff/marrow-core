package api

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/ownership"
	"github.com/marrow-nsot/marrow/internal/schema"
)

const (
	defaultServeAddr  = "127.0.0.1:8080"
	defaultGCInterval = 5 * time.Minute
	shutdownTimeout   = 10 * time.Second
	maxKeyringBytes   = 1 << 20
)

var (
	dsnKVPassRe  = regexp.MustCompile(`(?i)(\bpassword\s*=\s*)(?:'[^']*'|\S+)`)
	dsnURLPassRe = regexp.MustCompile(`(?i)(postgres(?:ql)?://[^:/\s]+:)([^@\s/]+)(@)`)
)

// ServeConfig configures the HTTP server, mounted extra handlers, and background workers.
type ServeConfig struct {
	DSN                    string
	Addr                   string
	Verifier               *auth.Verifier
	SecretFields           map[string][]string
	FieldSensitivities     map[string]map[string]string
	FieldRules             map[string]map[string]ownership.FieldRule
	AllowedOrigins         []string
	CursorKeys             []kernel.CursorKey
	WorkspaceDir           string
	AllowUnlockedWorkspace bool
	SystemDir              string
	UIDir                  string
	PubKeys                map[string]ed25519.PublicKey
	Overlay                *Overlay
	MCPEnable              bool
	MCPBuilder             func(kernel.KernelStore, *auth.Verifier, map[string][]string, map[string]map[string]ownership.FieldRule, []kernel.CursorKey, []schema.CELPolicySpec, *slog.Logger) (http.Handler, error)
	MCPActiveViewBuilder   func(kernel.KernelStore, *auth.Verifier, map[string][]string, map[string]map[string]ownership.FieldRule, []kernel.CursorKey, []schema.CELPolicySpec, func(string) (map[string]any, bool), *slog.Logger) (http.Handler, error)
	OutboxEnable           bool
	OutboxSink             OutboxSinkAdapter
	SyncDDL                bool
	GCInterval             time.Duration
	SessionIdleTimeout     time.Duration
	SessionTTL             time.Duration
	SigningKey             ed25519.PrivateKey
	SigningKID             string
	ACLPath                string
	ACLStore               *auth.ACLStore
	ImmutableExtensions    bool
	PluginSandboxOrigin    string
	CatalogPath            string
	EnterpriseAuth         EnterpriseAuthConfig
	ExtraHandlers          map[string]http.Handler
	Logger                 *slog.Logger
	OnReady                func(addr string)
}

// RunServe boots the PostgreSQL store, serves HTTP endpoints until ctx ends,
// then drains HTTP, stops background workers, and closes the store.
func RunServe(ctx context.Context, cfg ServeConfig) error {
	if strings.TrimSpace(cfg.DSN) == "" {
		return errors.New("serve requires non-empty DSN")
	}
	if cfg.Verifier == nil {
		return errors.New("serve requires non-nil Verifier")
	}
	if cfg.GCInterval < 0 {
		return errors.New("serve gc interval must not be negative")
	}
	if cfg.SessionIdleTimeout < 0 {
		return errors.New("serve session idle timeout must not be negative")
	}

	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	addr := strings.TrimSpace(cfg.Addr)
	if addr == "" {
		addr = defaultServeAddr
	}
	rawPass := extractDSNPassword(cfg.DSN)
	safeDSN := redactDSN(cfg.DSN)

	extra := make(map[string]http.Handler, len(cfg.ExtraHandlers)+1)
	for k, v := range cfg.ExtraHandlers {
		extra[k] = v
	}
	if err := validateExtraHandlers(extra); err != nil {
		return err
	}
	var uiFS fs.FS
	if strings.TrimSpace(cfg.UIDir) != "" {
		resolvedUIDir, err := resolveUIDir(cfg.UIDir)
		if err != nil {
			return fmt.Errorf("invalid ui-dir: %s", sanitizeSecret(err.Error(), rawPass))
		}
		uiFS = os.DirFS(resolvedUIDir)
	}

	if strings.TrimSpace(cfg.PluginSandboxOrigin) != "" {
		if err := validatePluginSandboxOrigin(cfg.PluginSandboxOrigin); err != nil {
			return fmt.Errorf("invalid plugin-sandbox-origin: %w", err)
		}
	}
	overlay := cfg.Overlay
	if overlay == nil {
		if err := verifyServeLockfile(cfg.WorkspaceDir, cfg.SystemDir, cfg.PubKeys, cfg.AllowUnlockedWorkspace); err != nil {
			return fmt.Errorf("verify workspace lockfile: %s", sanitizeSecret(err.Error(), rawPass))
		}
		var err error
		overlay, err = LoadOverlay(cfg.WorkspaceDir, cfg.SystemDir, cfg.PubKeys)
		if err != nil {
			return fmt.Errorf("load overlay: %s", sanitizeSecret(err.Error(), rawPass))
		}
	}
	if strings.TrimSpace(cfg.PluginSandboxOrigin) != "" {
		overlay.PluginSandboxOrigin = strings.TrimSpace(cfg.PluginSandboxOrigin)
	}
	secretFields, fieldRules := mergeFieldPolicy(overlay, cfg.SecretFields, cfg.FieldRules)
	fieldSens := mergeFieldSensitivities(overlay, cfg.FieldSensitivities)

	store, err := kernel.OpenPGStore(ctx, cfg.DSN)
	if err != nil {
		return fmt.Errorf("open postgres store (%s): %s", safeDSN, sanitizeSecret(err.Error(), rawPass))
	}
	if err := store.Bootstrap(ctx); err != nil {
		store.Close()
		return fmt.Errorf("bootstrap postgres store (%s): %s", safeDSN, sanitizeSecret(err.Error(), rawPass))
	}
	if err := enforceServeDDL(ctx, store, overlay, cfg.SyncDDL, cfg.WorkspaceDir, safeDSN, logger); err != nil {
		store.Close()
		return fmt.Errorf("%s", sanitizeSecret(err.Error(), rawPass))
	}

	sharedCursorKeys := slices.Clone(cfg.CursorKeys)
	if len(sharedCursorKeys) == 0 {
		var err error
		sharedCursorKeys, err = mintEphemeralCursorKeys()
		if err != nil {
			store.Close()
			return fmt.Errorf("mint ephemeral cursor key: %s", sanitizeSecret(err.Error(), rawPass))
		}
	}

	aclStore := cfg.ACLStore
	if aclStore == nil && strings.TrimSpace(cfg.ACLPath) != "" {
		aclStore = &auth.ACLStore{}
		if err := aclStore.ReloadFile(strings.TrimSpace(cfg.ACLPath)); err != nil {
			if errors.Is(err, auth.ErrAuthPolicyViolation) {
				return fmt.Errorf("AUTH_POLICY_VIOLATION: %w", err)
			}
			return fmt.Errorf("load acl: %w", err)
		}
	}

	reloadFn := func(context.Context) (*Overlay, error) {
		if err := verifyServeLockfile(cfg.WorkspaceDir, cfg.SystemDir, cfg.PubKeys, cfg.AllowUnlockedWorkspace); err != nil {
			return nil, err
		}
		return LoadOverlay(cfg.WorkspaceDir, cfg.SystemDir, cfg.PubKeys)
	}
	broadcaster := NewOutboxBroadcaster()
	apiSrv, err := NewServer(Config{
		Store:               store,
		Verifier:            cfg.Verifier,
		SecretFields:        secretFields,
		FieldSensitivities:  fieldSens,
		FieldRules:          fieldRules,
		AllowedOrigins:      cfg.AllowedOrigins,
		CursorKeys:          sharedCursorKeys,
		Overlay:             overlay,
		Broadcaster:         broadcaster,
		SessionIdleTimeout:  cfg.SessionIdleTimeout,
		SessionTTL:          cfg.SessionTTL,
		SigningKey:          cfg.SigningKey,
		SigningKID:          cfg.SigningKID,
		ACLStore:            aclStore,
		ImmutableExtensions: cfg.ImmutableExtensions,
		ReloadOverlay:       reloadFn,
		PluginSandboxOrigin: strings.TrimSpace(cfg.PluginSandboxOrigin),
		CatalogPath:         strings.TrimSpace(cfg.CatalogPath),
		EnterpriseAuth:      cfg.EnterpriseAuth,
		Logger:              logger,
	})
	if err != nil {
		store.Close()
		return fmt.Errorf("build api server: %s", sanitizeSecret(err.Error(), rawPass))
	}

	mcpActive := cfg.MCPEnable && (cfg.MCPActiveViewBuilder != nil || cfg.MCPBuilder != nil)
	if cfg.MCPEnable && cfg.MCPActiveViewBuilder == nil && cfg.MCPBuilder == nil {
		logger.Warn("mcp_enabled_without_builder")
	}
	if mcpActive {
		var mcpHandler http.Handler
		if cfg.MCPActiveViewBuilder != nil {
			mcpHandler, err = cfg.MCPActiveViewBuilder(store, cfg.Verifier, secretFields, fieldRules, sharedCursorKeys, overlay.activePolicyRules(), apiSrv.ReadActiveView, logger)
		} else {
			mcpHandler, err = cfg.MCPBuilder(store, cfg.Verifier, secretFields, fieldRules, sharedCursorKeys, overlay.activePolicyRules(), logger)
		}
		if err != nil {
			store.Close()
			return fmt.Errorf("build mcp handler: %s", sanitizeSecret(err.Error(), rawPass))
		}
		if setter, ok := mcpHandler.(interface{ SetFieldSensitivities(map[string]map[string]string) }); ok {
			setter.SetFieldSensitivities(fieldSens)
		}
		extra["/mcp"] = mcpHandler
	}

	var rootHandler http.Handler
	if uiFS != nil {
		rootHandler, err = buildRootHandlerFromRootFS(uiFS, apiSrv, extra, overlay)
	} else {
		rootHandler, err = buildRootHandler(apiSrv, extra, overlay)
	}
	if err != nil {
		store.Close()
		return err
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		store.Close()
		return fmt.Errorf("listen %s: %s", addr, sanitizeSecret(err.Error(), rawPass))
	}

	tlsCfg, err := buildTLSConfig(cfg.EnterpriseAuth)
	if err != nil {
		store.Close()
		return fmt.Errorf("build tls config: %w", err)
	}
	httpSrv := &http.Server{
		Handler:           rootHandler,
		ReadHeaderTimeout: 10 * time.Second,
		TLSConfig:         tlsCfg,
	}

	workerCtx, workerCancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	outboxActive := cfg.OutboxEnable
	if outboxActive {
		var sink OutboxSinkAdapter = broadcaster
		if cfg.OutboxSink != nil {
			sink = &teeOutboxSink{primary: broadcaster, secondary: cfg.OutboxSink}
		}
		poller := NewOutboxPoller(store, sink, logger)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := poller.Run(workerCtx); err != nil && workerCtx.Err() == nil {
				logger.Warn("outbox_poller_stopped", "err", sanitizeSecret(err.Error(), rawPass))
			}
		}()
	}
	if cfg.GCInterval > 0 {
		wg.Add(1)
		go runGCLoop(workerCtx, &wg, store, cfg.GCInterval, logger, rawPass)
	}

	hupCh := make(chan os.Signal, 1)
	signal.Notify(hupCh, syscall.SIGHUP)
	defer signal.Stop(hupCh)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-workerCtx.Done():
				return
			case <-hupCh:
				if cfg.ImmutableExtensions {
					logger.Warn("extensions_reload_skipped_immutable")
					continue
				}
				next, rErr := reloadFn(workerCtx)
				if rErr != nil {
					logger.Warn("extensions_reload_failed", "err", sanitizeSecret(rErr.Error(), rawPass))
					continue
				}
				apiSrv.overlay.Store(next)
				logger.Info("extensions_reloaded", "source", "sighup")
			}
		}
	}()

	serveErrCh := make(chan error, 1)
	go func() {
		if tlsCfg != nil {
			serveErrCh <- httpSrv.ServeTLS(ln, cfg.EnterpriseAuth.TLSCert, cfg.EnterpriseAuth.TLSKey)
			return
		}
		serveErrCh <- httpSrv.Serve(ln)
	}()

	ovSum := overlay.summary()
	logger.Info(
		"serve_started",
		"addr", ln.Addr().String(),
		"dsn", safeDSN,
		"outbox_enabled", outboxActive,
		"mcp_enabled", mcpActive,
		"gc_interval", cfg.GCInterval.String(),
		"layers", ovSum["layers"],
		"active_packs", ovSum["active_packs"],
		"active_plugins", ovSum["active_plugins"],
		"disabled_count", ovSum["disabled_count"],
		"disabled_ids", ovSum["disabled_ids"],
	)
	if cfg.OnReady != nil {
		cfg.OnReady(ln.Addr().String())
	}

	var serveErr error
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			_ = httpSrv.Close()
			serveErr = fmt.Errorf("http shutdown: %s", sanitizeSecret(err.Error(), rawPass))
		}
		if err := <-serveErrCh; err != nil && !errors.Is(err, http.ErrServerClosed) && serveErr == nil {
			serveErr = fmt.Errorf("http serve: %s", sanitizeSecret(err.Error(), rawPass))
		}
	case err := <-serveErrCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr = fmt.Errorf("http serve: %s", sanitizeSecret(err.Error(), rawPass))
		}
	}

	workerCancel()
	wg.Wait()
	store.Close()
	logger.Info("serve_stopped", "addr", ln.Addr().String())
	return serveErr
}

type teeOutboxSink struct {
	primary   OutboxSinkAdapter
	secondary OutboxSinkAdapter
}

var _ OutboxSinkAdapter = (*teeOutboxSink)(nil)

func (t *teeOutboxSink) Deliver(ctx context.Context, ev kernel.OutboxEvent) error {
	if t.primary != nil {
		if err := t.primary.Deliver(ctx, ev); err != nil {
			return err
		}
	}
	if t.secondary != nil {
		return t.secondary.Deliver(ctx, ev)
	}
	return nil
}

// RunServeCLI parses "marrow serve" flags and runs the server until SIGINT/SIGTERM.
func RunServeCLI(args []string, stdout, stderr io.Writer, mcpBuilder ...func(kernel.KernelStore, *auth.Verifier, map[string][]string, map[string]map[string]ownership.FieldRule, []kernel.CursorKey, []schema.CELPolicySpec, *slog.Logger) (http.Handler, error)) int {
	var builder func(kernel.KernelStore, *auth.Verifier, map[string][]string, map[string]map[string]ownership.FieldRule, []kernel.CursorKey, []schema.CELPolicySpec, *slog.Logger) (http.Handler, error)
	if len(mcpBuilder) > 0 {
		builder = mcpBuilder[0]
	}
	return runServeCLI(args, stdout, stderr, builder, nil)
}

// RunServeCLIWithActiveView parses "marrow serve" flags and wires active-view MCP access.
func RunServeCLIWithActiveView(args []string, stdout, stderr io.Writer, mcpBuilder func(kernel.KernelStore, *auth.Verifier, map[string][]string, map[string]map[string]ownership.FieldRule, []kernel.CursorKey, []schema.CELPolicySpec, func(string) (map[string]any, bool), *slog.Logger) (http.Handler, error)) int {
	return runServeCLI(args, stdout, stderr, nil, mcpBuilder)
}

func runServeCLI(
	args []string,
	stdout, stderr io.Writer,
	builder func(kernel.KernelStore, *auth.Verifier, map[string][]string, map[string]map[string]ownership.FieldRule, []kernel.CursorKey, []schema.CELPolicySpec, *slog.Logger) (http.Handler, error),
	activeViewBuilder func(kernel.KernelStore, *auth.Verifier, map[string][]string, map[string]map[string]ownership.FieldRule, []kernel.CursorKey, []schema.CELPolicySpec, func(string) (map[string]any, bool), *slog.Logger) (http.Handler, error),
) int {
	_ = stdout
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)

	dsn := fs.String("dsn", "", "PostgreSQL connection URL")
	addr := fs.String("addr", defaultServeAddr, "HTTP listen address")
	pubkeysPath := fs.String("pubkeys", "", "optional pack verification pubkeys JSON file")
	pasetoKeyPath := fs.String("paseto-key", "", "Ed25519 public keyring JSON file (required unless --signing-key is set)")
	signingKeyPath := fs.String("signing-key", "", "optional Ed25519 private signing key JSON/PEM enabling built-in auth")
	aclPath := fs.String("acl", "", "optional marrow.acl/v1 YAML policy path")
	immutableExtensions := fs.Bool("immutable-extensions", false, "disable runtime extension hot-reload")
	pluginSandboxOrigin := fs.String("plugin-sandbox-origin", "", "sandbox origin enabling Profile 1 webview plugins")
	catalogPath := fs.String("catalog", "", "optional marrow.catalog/v1 index path")
	oidcIssuer := fs.String("oidc-issuer", "", "OIDC issuer URL")
	oidcClientID := fs.String("oidc-client-id", "", "OIDC client ID")
	oidcAuthURL := fs.String("oidc-auth-url", "", "OIDC authorization endpoint URL")
	oidcTokenURL := fs.String("oidc-token-url", "", "OIDC token endpoint URL")
	oidcJWKSURL := fs.String("oidc-jwks-url", "", "OIDC JWKS URL")
	oidcRedirectURL := fs.String("oidc-redirect-url", "", "OIDC callback redirect URL")
	iapHeader := fs.String("iap-header", defaultIAPHeader, "IAP JWT header name")
	iapIssuer := fs.String("iap-issuer", "", "IAP JWT issuer")
	iapAudience := fs.String("iap-audience", "", "IAP JWT audience")
	iapJWKSURL := fs.String("iap-jwks-url", "", "IAP JWKS URL")
	tlsCert := fs.String("tls-cert", "", "TLS server certificate PEM path")
	tlsKey := fs.String("tls-key", "", "TLS server private key PEM path")
	tlsClientCA := fs.String("tls-client-ca", "", "PEM client CA bundle enabling mTLS")
	cursorKeysPath := fs.String("cursor-keys", "", "optional HMAC cursor keyring JSON file")
	workspaceDir := fs.String("workspace", "", "optional workspace overlay directory")
	allowUnlockedWorkspace := fs.Bool("allow-unlocked-workspace", false, "allow workspace with active extensions without extensions.lock.yaml")
	uiDir := fs.String("ui-dir", "", "optional directory containing index.html and assets/ overriding embedded Host Shell")
	mcpEnable := fs.Bool("mcp-enable", false, "enable HTTP MCP endpoint at /mcp")
	outboxEnable := fs.Bool("outbox-enable", false, "enable outbox poller loop")
	syncDDL := fs.Bool("sync-ddl", false, "apply additive workspace Schema Pack DDL on startup")
	gcInterval := fs.Duration("gc-interval", defaultGCInterval, "background GC interval (0 disables)")
	sessionIdleTimeout := fs.Duration("session-idle-timeout", defaultSessionIdleTimeout, "cookie session idle timeout")

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "marrow serve: unexpected positional arguments")
		return 2
	}
	if strings.TrimSpace(*dsn) == "" {
		fmt.Fprintln(stderr, "marrow serve: --dsn is required")
		return 2
	}
	if strings.TrimSpace(*pasetoKeyPath) == "" && strings.TrimSpace(*signingKeyPath) == "" {
		fmt.Fprintln(stderr, "marrow serve: --paseto-key or --signing-key is required")
		return 2
	}
	if *gcInterval < 0 {
		fmt.Fprintln(stderr, "marrow serve: --gc-interval must not be negative")
		return 2
	}
	if *sessionIdleTimeout < 0 {
		fmt.Fprintln(stderr, "marrow serve: --session-idle-timeout must not be negative")
		return 2
	}
	if strings.TrimSpace(*pluginSandboxOrigin) != "" {
		if err := validatePluginSandboxOrigin(*pluginSandboxOrigin); err != nil {
			fmt.Fprintf(stderr, "marrow serve: invalid --plugin-sandbox-origin: %s\n", redactLogString(err.Error()))
			return 2
		}
	}
	if strings.TrimSpace(*uiDir) != "" {
		if _, err := resolveUIDir(*uiDir); err != nil {
			fmt.Fprintf(stderr, "marrow serve: invalid --ui-dir: %s\n", redactLogString(err.Error()))
			return 2
		}
	}
	var pubKeys map[string]ed25519.PublicKey
	if strings.TrimSpace(*pubkeysPath) != "" {
		entries, err := loadEd25519Keyring(*pubkeysPath)
		if err != nil {
			fmt.Fprintf(stderr, "marrow serve: invalid --pubkeys: %s\n", redactLogString(err.Error()))
			return 2
		}
		pubKeys = make(map[string]ed25519.PublicKey, len(entries))
		for _, e := range entries {
			pubKeys[e.KID] = e.PublicKey
		}
	}

	var cursorKeys []kernel.CursorKey
	if strings.TrimSpace(*cursorKeysPath) != "" {
		var err error
		cursorKeys, err = loadCursorKeys(*cursorKeysPath)
		if err != nil {
			fmt.Fprintf(stderr, "marrow serve: invalid --cursor-keys: %s\n", redactLogString(err.Error()))
			return 2
		}
	}

	var signingKID string
	var signingKey ed25519.PrivateKey
	if strings.TrimSpace(*signingKeyPath) != "" {
		var err error
		signingKID, signingKey, err = loadEd25519SigningKey(strings.TrimSpace(*signingKeyPath))
		if err != nil {
			fmt.Fprintf(stderr, "marrow serve: invalid --signing-key: %s\n", redactLogString(err.Error()))
			return 2
		}
	}
	var aclStore *auth.ACLStore
	if strings.TrimSpace(*aclPath) != "" {
		aclStore = &auth.ACLStore{}
		if err := aclStore.ReloadFile(strings.TrimSpace(*aclPath)); err != nil {
			if errors.Is(err, auth.ErrAuthPolicyViolation) {
				fmt.Fprintf(stderr, "marrow serve: AUTH_POLICY_VIOLATION: %s\n", redactLogString(err.Error()))
			} else {
				fmt.Fprintf(stderr, "marrow serve: invalid --acl: %s\n", redactLogString(err.Error()))
			}
			return 2
		}
	}

	var keys []auth.KeyEntry
	if strings.TrimSpace(*pasetoKeyPath) != "" {
		var err error
		keys, err = loadEd25519Keyring(*pasetoKeyPath)
		if err != nil {
			fmt.Fprintf(stderr, "marrow serve: invalid --paseto-key: %s\n", redactLogString(err.Error()))
			return 2
		}
	}
	if len(signingKey) == ed25519.PrivateKeySize {
		pub := signingKey.Public().(ed25519.PublicKey)
		if !slices.ContainsFunc(keys, func(e auth.KeyEntry) bool { return e.KID == signingKID }) {
			keys = append(keys, auth.KeyEntry{KID: signingKID, PublicKey: pub})
		}
	}
	verifier, err := auth.NewVerifier(keys)
	if err != nil {
		fmt.Fprintf(stderr, "marrow serve: build auth verifier: %s\n", redactLogString(err.Error()))
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger := slog.New(slog.NewJSONHandler(stderr, nil))
	err = RunServe(ctx, ServeConfig{
		DSN:                    *dsn,
		Addr:                   *addr,
		Verifier:               verifier,
		CursorKeys:             cursorKeys,
		WorkspaceDir:           *workspaceDir,
		AllowUnlockedWorkspace: *allowUnlockedWorkspace,
		UIDir:                  *uiDir,
		PubKeys:                pubKeys,
		MCPEnable:              *mcpEnable,
		MCPBuilder:             builder,
		MCPActiveViewBuilder:   activeViewBuilder,
		OutboxEnable:           *outboxEnable,
		SyncDDL:                *syncDDL,
		GCInterval:             *gcInterval,
		SessionIdleTimeout:     *sessionIdleTimeout,
		SigningKey:             signingKey,
		SigningKID:             signingKID,
		ACLPath:                *aclPath,
		ACLStore:               aclStore,
		ImmutableExtensions:    *immutableExtensions,
		PluginSandboxOrigin:    strings.TrimSpace(*pluginSandboxOrigin),
		CatalogPath:            strings.TrimSpace(*catalogPath),
		EnterpriseAuth: EnterpriseAuthConfig{
			OIDCIssuer: strings.TrimSpace(*oidcIssuer), OIDCClientID: strings.TrimSpace(*oidcClientID),
			OIDCAuthURL: strings.TrimSpace(*oidcAuthURL), OIDCTokenURL: strings.TrimSpace(*oidcTokenURL),
			OIDCJWKSURL: strings.TrimSpace(*oidcJWKSURL), OIDCRedirectURL: strings.TrimSpace(*oidcRedirectURL),
			IAPHeader: strings.TrimSpace(*iapHeader), IAPIssuer: strings.TrimSpace(*iapIssuer),
			IAPAudience: strings.TrimSpace(*iapAudience), IAPJWKSURL: strings.TrimSpace(*iapJWKSURL),
			TLSCert: strings.TrimSpace(*tlsCert), TLSKey: strings.TrimSpace(*tlsKey), TLSClientCA: strings.TrimSpace(*tlsClientCA),
		},
		Logger:                 logger,
	})
	if err != nil {
		fmt.Fprintf(stderr, "marrow serve: %s\n", sanitizeSecret(redactDSN(err.Error()), extractDSNPassword(*dsn)))
		return 2
	}
	return 0
}

func mergeFieldPolicy(ov *Overlay, sec map[string][]string, rules map[string]map[string]ownership.FieldRule) (map[string][]string, map[string]map[string]ownership.FieldRule) {
	outSec := make(map[string][]string)
	outRules := make(map[string]map[string]ownership.FieldRule)
	if ov != nil {
		for k, fs := range ov.SecretFields {
			outSec[k] = appendUnique(outSec[k], fs...)
		}
		for k, rm := range ov.FieldRules {
			if outRules[k] == nil {
				outRules[k] = make(map[string]ownership.FieldRule, len(rm))
			}
			for f, r := range rm {
				outRules[k][f] = r
			}
		}
	}
	for k, fs := range sec {
		outSec[k] = appendUnique(outSec[k], fs...)
	}
	for k, rm := range rules {
		if outRules[k] == nil {
			outRules[k] = make(map[string]ownership.FieldRule, len(rm))
		}
		for f, r := range rm {
			outRules[k][f] = r
		}
	}
	return outSec, outRules
}

func mergeFieldSensitivities(ov *Overlay, extra map[string]map[string]string) map[string]map[string]string {
	out := make(map[string]map[string]string)
	if ov != nil {
		for k, sm := range ov.FieldSensitivities {
			if out[k] == nil {
				out[k] = make(map[string]string, len(sm))
			}
			for f, level := range sm {
				out[k][f] = level
			}
		}
	}
	for k, sm := range extra {
		if out[k] == nil {
			out[k] = make(map[string]string, len(sm))
		}
		for f, level := range sm {
			out[k][f] = level
		}
	}
	return out
}

func validatePluginSandboxOrigin(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return errors.New("expected origin URL such as https://plugins.example.com")
	}
	if u.Scheme == "https" {
		return nil
	}
	host := strings.ToLower(u.Hostname())
	if u.Scheme == "http" && (host == "127.0.0.1" || host == "localhost" || host == "::1") {
		return nil
	}
	return errors.New("sandbox origin must use https:// or http://127.0.0.1")
}

func runGCLoop(ctx context.Context, wg *sync.WaitGroup, store kernel.KernelStore, interval time.Duration, logger *slog.Logger, rawPass string) {
	defer wg.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			rep, err := store.RunGCBatch(ctx, kernel.GCConfig{Now: time.Now().UTC()})
			if err != nil {
				if ctx.Err() == nil {
					logger.Warn("gc_batch_failed", "err", sanitizeSecret(err.Error(), rawPass))
				}
				continue
			}
			logger.Info(
				"gc_batch_completed",
				"expired_pins", rep.ExpiredPins,
				"gc_watermark", rep.GCWatermark,
				"purged_idempotency", rep.PurgedIdempotency,
				"purged_slot_rows", rep.PurgedSlotRows,
				"detached_partitions", len(rep.DetachedPartitions),
				"created_partitions", len(rep.CreatedPartitions),
			)
		}
	}
}

func validateExtraHandlers(extra map[string]http.Handler) error {
	for pattern, h := range extra {
		p := strings.TrimSpace(pattern)
		if p == "" {
			return errors.New("extra handler pattern must not be empty")
		}
		if h == nil {
			return fmt.Errorf("extra handler for %q must not be nil", p)
		}
		pathPart := p
		if _, rest, ok := strings.Cut(p, " "); ok {
			pathPart = strings.TrimSpace(rest)
		}
		if pathPart == "/" || pathPart == "/v1" || strings.HasPrefix(pathPart, "/v1/") {
			return fmt.Errorf("extra handler pattern %q conflicts with /v1/ API routes", p)
		}
	}
	return nil
}

func extractDSNPassword(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.User != nil {
		if p, ok := u.User.Password(); ok {
			return p
		}
	}
	if m := dsnKVPassRe.FindStringSubmatch(raw); len(m) == 2 {
		val := strings.TrimPrefix(m[0], m[1])
		return strings.Trim(val, "'")
	}
	return ""
}

func redactDSN(raw string) string {
	u, err := url.Parse(raw)
	if err == nil && u.Scheme != "" {
		hasPass := false
		if u.User != nil {
			if _, ok := u.User.Password(); ok {
				u.User = url.UserPassword(u.User.Username(), "***")
				hasPass = true
			}
		}
		q := u.Query()
		for _, k := range []string{"password", "sslpassword"} {
			if q.Has(k) {
				q.Set(k, "***")
				hasPass = true
			}
		}
		if hasPass {
			u.RawQuery = q.Encode()
			s := strings.Replace(u.String(), "%2A%2A%2A", "***", -1)
			return redactLogString(s)
		}
		return redactLogString(u.String())
	}
	return dsnURLPassRe.ReplaceAllString(dsnKVPassRe.ReplaceAllString(redactLogString(raw), "${1}***"), "${1}***${3}")
}

func sanitizeSecret(s, secret string) string {
	out := dsnURLPassRe.ReplaceAllString(dsnKVPassRe.ReplaceAllString(redactLogString(s), "${1}***"), "${1}***${3}")
	if secret != "" {
		out = strings.ReplaceAll(out, secret, "***")
		out = strings.ReplaceAll(out, url.QueryEscape(secret), "***")
	}
	return out
}

func verifyServeLockfile(workspaceDir, systemDir string, pubKeys map[string]ed25519.PublicKey, allowUnlocked bool) error {
	ws := strings.TrimSpace(workspaceDir)
	if ws == "" || allowUnlocked {
		return nil
	}
	lockPath := filepath.Join(ws, "extensions.lock.yaml")
	_, statErr := os.Lstat(lockPath)
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	resolved, diags, err := schema.ResolveWorkspaceBundle(ws, systemDir, pubKeys)
	if err != nil {
		return err
	}
	if len(diags) > 0 {
		return fmt.Errorf("%s: %s", diags[0].Code, diags[0].Message)
	}
	if errors.Is(statErr, os.ErrNotExist) {
		if len(resolved.Extensions) > 0 || len(resolved.DDLPlan.Kinds) > 0 {
			return errors.New(`LOCKFILE_MISSING: workspace has active extensions without extensions.lock.yaml (run "marrow workspace sync" or pass --allow-unlocked-workspace)`)
		}
		return nil
	}
	if _, lDiags, err := schema.PlanWorkspaceLockfile(resolved, lockPath, schema.SyncLockfileOptions{CheckOnly: true}); err != nil {
		return err
	} else if len(lDiags) > 0 {
		return fmt.Errorf("%s: %s (%s)", lDiags[0].Code, lDiags[0].Message, lDiags[0].FixHint)
	}
	return nil
}

func enforceServeDDL(ctx context.Context, store *kernel.PGStore, ov *Overlay, syncDDL bool, workspaceDir, safeDSN string, logger *slog.Logger) error {
	if ov == nil || (len(ov.ddlPlan.Kinds) == 0 && len(ov.ddlPlan.RelationBindings) == 0) {
		return nil
	}
	kinds, err := store.ListActiveKinds(ctx)
	if err != nil {
		return fmt.Errorf("list active kinds: %w", err)
	}
	bindings, err := store.ListConstraintBindings(ctx, "", "")
	if err != nil {
		return fmt.Errorf("list constraint bindings: %w", err)
	}
	diags, unapplied := schema.DiffBundleAgainstStore(ov.ddlPlan, kinds, bindings)
	if len(diags) > 0 {
		return fmt.Errorf("%s: %s (%s)", diags[0].Code, diags[0].Message, diags[0].FixHint)
	}
	if len(unapplied) == 0 {
		return nil
	}
	if !syncDDL {
		ws := strings.TrimSpace(workspaceDir)
		if ws == "" {
			ws = "."
		}
		return fmt.Errorf("WORKSPACE_DDL_UNAPPLIED: active Schema Pack DDL is unapplied in PostgreSQL for [%s]; run 'marrow workspace sync --dsn %s --workspace %s' or pass '--sync-ddl'", strings.Join(unapplied, ", "), safeDSN, ws)
	}
	rep, err := store.SyncBundleDDL(ctx, ov.ddlPlan, 5*time.Second)
	if err != nil {
		return fmt.Errorf("sync workspace DDL: %w", err)
	}
	logger.Info("workspace_ddl_synced", "bundle_id", rep.BundleID, "created_kinds", rep.CreatedKinds, "deactivated_kinds", rep.DeactivatedKinds, "added_columns", rep.AddedColumns, "ddl_epoch", rep.DDLEpoch)
	return nil
}

func loadEd25519Keyring(path string) ([]auth.KeyEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxKeyringBytes+1))
	if err != nil {
		return nil, err
	}
	parsed, err := schema.ParseEd25519Keyring(data)
	if err != nil {
		return nil, err
	}
	kids := make([]string, 0, len(parsed))
	for kid := range parsed {
		kids = append(kids, kid)
	}
	sort.Strings(kids)
	entries := make([]auth.KeyEntry, 0, len(kids))
	for _, kid := range kids {
		entries = append(entries, auth.KeyEntry{KID: kid, PublicKey: parsed[kid]})
	}
	return entries, nil
}

type rawCursorKeyEntry struct {
	KID          string    `json:"kid"`
	Secret       string    `json:"secret"`
	SecretBase64 string    `json:"secret_base64"`
	SecretHex    string    `json:"secret_hex"`
	NotBefore    time.Time `json:"not_before,omitempty"`
	NotAfter     time.Time `json:"not_after,omitempty"`
}

func loadCursorKeys(path string) ([]kernel.CursorKey, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxKeyringBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxKeyringBytes {
		return nil, errors.New("cursor keyring file exceeds 1 MiB limit")
	}
	var raw []rawCursorKeyEntry
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, errors.New("decode cursor keyring array failed")
	}
	if len(raw) == 0 {
		return nil, errors.New("cursor keyring must contain at least one key")
	}
	out := make([]kernel.CursorKey, 0, len(raw))
	for i, item := range raw {
		kid := strings.TrimSpace(item.KID)
		if kid == "" {
			return nil, fmt.Errorf("cursor key entry %d missing kid", i)
		}
		if !item.NotBefore.IsZero() && !item.NotAfter.IsZero() && item.NotAfter.Before(item.NotBefore) {
			return nil, fmt.Errorf("cursor key %q has not_after before not_before", kid)
		}
		secret, err := decodeCursorSecret(item)
		if err != nil {
			return nil, fmt.Errorf("cursor key %q: %w", kid, err)
		}
		out = append(out, kernel.CursorKey{
			KID:       kid,
			Secret:    secret,
			NotBefore: item.NotBefore,
			NotAfter:  item.NotAfter,
		})
	}
	return out, nil
}

func decodeCursorSecret(item rawCursorKeyEntry) ([]byte, error) {
	setCount := 0
	if strings.TrimSpace(item.Secret) != "" {
		setCount++
	}
	if strings.TrimSpace(item.SecretBase64) != "" {
		setCount++
	}
	if strings.TrimSpace(item.SecretHex) != "" {
		setCount++
	}
	if setCount != 1 {
		return nil, errors.New("specify exactly one of secret, secret_base64, or secret_hex")
	}
	var secret []byte
	var err error
	switch {
	case strings.TrimSpace(item.SecretHex) != "":
		secret, err = hex.DecodeString(strings.TrimSpace(item.SecretHex))
		if err != nil {
			return nil, errors.New("invalid hex secret")
		}
	case strings.TrimSpace(item.SecretBase64) != "":
		s := strings.TrimSpace(item.SecretBase64)
		secret, err = decodeBase64Flexible(s)
		if err != nil {
			return nil, errors.New("invalid base64 secret")
		}
	default:
		s := strings.TrimSpace(item.Secret)
		if b, hErr := hex.DecodeString(s); hErr == nil && len(b) >= 32 {
			secret = b
		} else if b, bErr := decodeBase64Flexible(s); bErr == nil {
			secret = b
		} else {
			return nil, errors.New("invalid hex or base64 secret")
		}
	}
	if len(secret) < 32 {
		return nil, errors.New("secret must be at least 32 bytes")
	}
	return secret, nil
}

func decodeBase64Flexible(s string) ([]byte, error) {
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, nil
		}
	}
	return nil, errors.New("invalid base64 encoding")
}

func resolveUIDir(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || hasTraversalSegment(filepath.ToSlash(trimmed)) {
		return "", errors.New("ui-dir path invalid or contains traversal")
	}
	lfi, err := os.Lstat(trimmed)
	if err != nil {
		return "", err
	}
	if lfi.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("ui-dir symlink is forbidden")
	}
	if !lfi.IsDir() {
		return "", errors.New("ui-dir must be a directory")
	}
	rootReal, err := filepath.EvalSymlinks(trimmed)
	if err != nil {
		return "", err
	}
	idxInfo, err := os.Lstat(filepath.Join(rootReal, "index.html"))
	if err != nil {
		return "", errors.New("ui-dir must contain index.html")
	}
	if !idxInfo.Mode().IsRegular() {
		return "", errors.New("ui-dir index.html must be a regular file")
	}
	err = filepath.WalkDir(rootReal, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink %q is forbidden in ui-dir", filepath.Base(p))
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return rootReal, nil
}
