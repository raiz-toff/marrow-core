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
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"slices"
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
	DSN            string
	Addr           string
	Verifier       *auth.Verifier
	SecretFields   map[string][]string
	FieldRules     map[string]map[string]ownership.FieldRule
	AllowedOrigins []string
	CursorKeys     []kernel.CursorKey
	WorkspaceDir   string
	SystemDir      string
	PubKeys        map[string]ed25519.PublicKey
	Overlay        *Overlay
	MCPEnable      bool
	MCPBuilder     func(kernel.KernelStore, *auth.Verifier, map[string][]string, map[string]map[string]ownership.FieldRule, []kernel.CursorKey, []schema.CELPolicySpec, *slog.Logger) (http.Handler, error)
	OutboxEnable   bool
	OutboxSink     OutboxSinkAdapter
	GCInterval     time.Duration
	ExtraHandlers  map[string]http.Handler
	Logger         *slog.Logger
	OnReady        func(addr string)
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

	overlay := cfg.Overlay
	if overlay == nil {
		var err error
		overlay, err = LoadOverlay(cfg.WorkspaceDir, cfg.SystemDir, cfg.PubKeys)
		if err != nil {
			return fmt.Errorf("load overlay: %s", sanitizeSecret(err.Error(), rawPass))
		}
	}
	secretFields, fieldRules := mergeFieldPolicy(overlay, cfg.SecretFields, cfg.FieldRules)

	store, err := kernel.OpenPGStore(ctx, cfg.DSN)
	if err != nil {
		return fmt.Errorf("open postgres store (%s): %s", safeDSN, sanitizeSecret(err.Error(), rawPass))
	}
	if err := store.Bootstrap(ctx); err != nil {
		store.Close()
		return fmt.Errorf("bootstrap postgres store (%s): %s", safeDSN, sanitizeSecret(err.Error(), rawPass))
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

	apiSrv, err := NewServer(Config{
		Store:          store,
		Verifier:       cfg.Verifier,
		SecretFields:   secretFields,
		FieldRules:     fieldRules,
		AllowedOrigins: cfg.AllowedOrigins,
		CursorKeys:     sharedCursorKeys,
		Overlay:        overlay,
		Logger:         logger,
	})
	if err != nil {
		store.Close()
		return fmt.Errorf("build api server: %s", sanitizeSecret(err.Error(), rawPass))
	}

	mcpActive := cfg.MCPEnable && cfg.MCPBuilder != nil
	if cfg.MCPEnable && cfg.MCPBuilder == nil {
		logger.Warn("mcp_enabled_without_builder")
	}
	if mcpActive {
		mcpHandler, err := cfg.MCPBuilder(store, cfg.Verifier, secretFields, fieldRules, sharedCursorKeys, overlay.activePolicyRules(), logger)
		if err != nil {
			store.Close()
			return fmt.Errorf("build mcp handler: %s", sanitizeSecret(err.Error(), rawPass))
		}
		extra["/mcp"] = mcpHandler
	}

	rootHandler, err := buildRootHandler(apiSrv, extra, overlay)
	if err != nil {
		store.Close()
		return err
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		store.Close()
		return fmt.Errorf("listen %s: %s", addr, sanitizeSecret(err.Error(), rawPass))
	}

	httpSrv := &http.Server{
		Handler:           rootHandler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	workerCtx, workerCancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	outboxActive := cfg.OutboxEnable && cfg.OutboxSink != nil
	if cfg.OutboxEnable && cfg.OutboxSink == nil {
		logger.Warn("outbox_enabled_without_sink")
	}
	if outboxActive {
		poller := NewOutboxPoller(store, cfg.OutboxSink, logger)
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

	serveErrCh := make(chan error, 1)
	go func() {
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

// RunServeCLI parses "marrow serve" flags and runs the server until SIGINT/SIGTERM.
func RunServeCLI(args []string, stdout, stderr io.Writer, mcpBuilder ...func(kernel.KernelStore, *auth.Verifier, map[string][]string, map[string]map[string]ownership.FieldRule, []kernel.CursorKey, []schema.CELPolicySpec, *slog.Logger) (http.Handler, error)) int {
	_ = stdout
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)

	dsn := fs.String("dsn", "", "PostgreSQL connection URL")
	addr := fs.String("addr", defaultServeAddr, "HTTP listen address")
	pubkeysPath := fs.String("pubkeys", "", "optional pack verification pubkeys JSON file")
	pasetoKeyPath := fs.String("paseto-key", "", "required Ed25519 public keyring JSON file")
	cursorKeysPath := fs.String("cursor-keys", "", "optional HMAC cursor keyring JSON file")
	workspaceDir := fs.String("workspace", "", "optional workspace overlay directory")
	mcpEnable := fs.Bool("mcp-enable", false, "enable HTTP MCP endpoint at /mcp")
	outboxEnable := fs.Bool("outbox-enable", false, "enable outbox poller loop")
	gcInterval := fs.Duration("gc-interval", defaultGCInterval, "background GC interval (0 disables)")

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
	if strings.TrimSpace(*pasetoKeyPath) == "" {
		fmt.Fprintln(stderr, "marrow serve: --paseto-key is required")
		return 2
	}
	if *gcInterval < 0 {
		fmt.Fprintln(stderr, "marrow serve: --gc-interval must not be negative")
		return 2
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

	keys, err := loadEd25519Keyring(*pasetoKeyPath)
	if err != nil {
		fmt.Fprintf(stderr, "marrow serve: invalid --paseto-key: %s\n", redactLogString(err.Error()))
		return 2
	}
	verifier, err := auth.NewVerifier(keys)
	if err != nil {
		fmt.Fprintf(stderr, "marrow serve: build auth verifier: %s\n", redactLogString(err.Error()))
		return 2
	}

	var builder func(kernel.KernelStore, *auth.Verifier, map[string][]string, map[string]map[string]ownership.FieldRule, []kernel.CursorKey, []schema.CELPolicySpec, *slog.Logger) (http.Handler, error)
	if len(mcpBuilder) > 0 {
		builder = mcpBuilder[0]
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger := slog.New(slog.NewJSONHandler(stderr, nil))
	err = RunServe(ctx, ServeConfig{
		DSN:          *dsn,
		Addr:         *addr,
		Verifier:     verifier,
		CursorKeys:   cursorKeys,
		WorkspaceDir: *workspaceDir,
		PubKeys:      pubKeys,
		MCPEnable:    *mcpEnable,
		MCPBuilder:   builder,
		OutboxEnable: *outboxEnable,
		GCInterval:   *gcInterval,
		Logger:       logger,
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

type rawKeyEntry struct {
	KID       string `json:"kid"`
	PublicKey string `json:"public_key"`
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
	if len(data) > maxKeyringBytes {
		return nil, errors.New("keyring file exceeds 1 MiB limit")
	}
	if strings.Contains(strings.ToUpper(string(data)), "PRIVATE KEY") {
		return nil, errors.New("private key material is forbidden in public keyring")
	}
	if err := rejectPrivateKeyFields(data); err != nil {
		return nil, err
	}

	var entries []auth.KeyEntry
	trimmed := strings.TrimSpace(string(data))
	switch {
	case strings.HasPrefix(trimmed, "["):
		var list []rawKeyEntry
		if err := json.Unmarshal(data, &list); err != nil {
			return nil, fmt.Errorf("decode keyring array: %w", err)
		}
		entries, err = decodeRawKeyList(list)
		if err != nil {
			return nil, err
		}
	case strings.HasPrefix(trimmed, "{"):
		var env struct {
			Keys []rawKeyEntry `json:"keys"`
		}
		if err := json.Unmarshal(data, &env); err == nil && env.Keys != nil {
			entries, err = decodeRawKeyList(env.Keys)
			if err != nil {
				return nil, err
			}
			break
		}
		var m map[string]string
		if err := json.Unmarshal(data, &m); err != nil {
			return nil, fmt.Errorf("decode keyring object: %w", err)
		}
		entries = make([]auth.KeyEntry, 0, len(m))
		for kid, enc := range m {
			pub, err := decodeEd25519PublicKey(enc)
			if err != nil {
				return nil, fmt.Errorf("key %q: %w", kid, err)
			}
			entries = append(entries, auth.KeyEntry{KID: kid, PublicKey: pub})
		}
	default:
		return nil, errors.New("keyring must be a JSON object or array")
	}
	if len(entries) == 0 {
		return nil, errors.New("keyring must contain at least one Ed25519 public key")
	}
	return entries, nil
}

func rejectPrivateKeyFields(data []byte) error {
	var parsed any
	if err := json.Unmarshal(data, &parsed); err != nil {
		return err
	}
	var walk func(any) error
	walk = func(v any) error {
		switch x := v.(type) {
		case map[string]any:
			_, hasJWK := x["kty"]
			if !hasJWK {
				_, hasJWK = x["crv"]
			}
			for k, val := range x {
				switch strings.ToLower(k) {
				case "private_key", "privatekey", "priv_key", "secret_key", "seed":
					return fmt.Errorf("private key field %q is forbidden", k)
				case "d":
					if hasJWK {
						return fmt.Errorf("private key field %q is forbidden", k)
					}
				}
				if err := walk(val); err != nil {
					return err
				}
			}
		case []any:
			for _, item := range x {
				if err := walk(item); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk(parsed)
}

func decodeRawKeyList(list []rawKeyEntry) ([]auth.KeyEntry, error) {
	out := make([]auth.KeyEntry, 0, len(list))
	for i, item := range list {
		if strings.TrimSpace(item.KID) == "" {
			return nil, fmt.Errorf("key entry %d missing kid", i)
		}
		pub, err := decodeEd25519PublicKey(item.PublicKey)
		if err != nil {
			return nil, fmt.Errorf("key %q: %w", item.KID, err)
		}
		out = append(out, auth.KeyEntry{KID: item.KID, PublicKey: pub})
	}
	return out, nil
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

func decodeEd25519PublicKey(encoded string) (ed25519.PublicKey, error) {
	s := strings.TrimSpace(encoded)
	if b, err := hex.DecodeString(s); err == nil {
		if len(b) == ed25519.PrivateKeySize {
			return nil, errors.New("64-byte private key is forbidden; supply 32-byte public key")
		}
		if len(b) == ed25519.PublicKeySize {
			return ed25519.PublicKey(b), nil
		}
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			if len(b) == ed25519.PrivateKeySize {
				return nil, errors.New("64-byte private key is forbidden; supply 32-byte public key")
			}
			if len(b) == ed25519.PublicKeySize {
				return ed25519.PublicKey(b), nil
			}
		}
	}
	return nil, errors.New("expected 32-byte Ed25519 public key (hex or base64)")
}
