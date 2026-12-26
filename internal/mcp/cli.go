package mcp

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
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/ownership"
	"github.com/marrow-nsot/marrow/internal/schema"
)

const maxCLIKeyringBytes = 1 << 20

// RunMCPCLI runs the Marrow MCP JSON-RPC 2.0 server over stdin and stdout.
func RunMCPCLI(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("marrow mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dsn := fs.String("dsn", "", "PostgreSQL 18 connection string (required)")
	pasetoKey := fs.String("paseto-key", "", "Ed25519 public keyring JSON file (required)")
	token := fs.String("token", "", "Default PASETO v4.public capability token (or MARROW_TOKEN)")
	workspace := fs.String("workspace", "", "Workspace directory for pack rules and CEL policies")
	pubkeys := fs.String("pubkeys", "", "Ed25519 pack signature public keyring JSON file")
	cursorKeysPath := fs.String("cursor-keys", "", "HMAC cursor keyring JSON file")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "marrow mcp: unexpected positional arguments: %v\n", fs.Args())
		return 2
	}
	if strings.TrimSpace(*dsn) == "" {
		fmt.Fprintln(stderr, "marrow mcp: --dsn is required")
		return 2
	}
	if strings.TrimSpace(*pasetoKey) == "" {
		fmt.Fprintln(stderr, "marrow mcp: --paseto-key is required")
		return 2
	}
	verifier, err := loadPasetoVerifier(strings.TrimSpace(*pasetoKey))
	if err != nil {
		fmt.Fprintf(stderr, "marrow mcp: load --paseto-key: %v\n", err)
		return 1
	}
	var cursorKeys []kernel.CursorKey
	if strings.TrimSpace(*cursorKeysPath) != "" {
		cursorKeys, err = loadCursorKeyring(strings.TrimSpace(*cursorKeysPath))
		if err != nil {
			fmt.Fprintf(stderr, "marrow mcp: load --cursor-keys: %v\n", err)
			return 1
		}
	}
	secretFields, fieldSens, fieldRules, policySpecs, err := loadWorkspaceMCPConfig(strings.TrimSpace(*workspace), strings.TrimSpace(*pubkeys))
	if err != nil {
		fmt.Fprintf(stderr, "marrow mcp: load workspace: %v\n", err)
		return 1
	}
	defTok := strings.TrimSpace(*token)
	if defTok == "" {
		defTok = strings.TrimSpace(os.Getenv("MARROW_TOKEN"))
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	store, err := kernel.OpenPGStore(ctx, strings.TrimSpace(*dsn))
	if err != nil {
		fmt.Fprintf(stderr, "marrow mcp: connect postgres: %v\n", err)
		return 1
	}
	defer store.Close()
	policy, err := buildPolicyEvaluator(store, policySpecs)
	if err != nil {
		fmt.Fprintf(stderr, "marrow mcp: init policy evaluator: %v\n", err)
		return 1
	}
	logger := slog.New(slog.NewJSONHandler(stderr, nil))
	srv, err := NewServer(Config{
		Store:              store,
		Verifier:           verifier,
		Policy:             policy,
		SecretFields:       secretFields,
		FieldSensitivities: fieldSens,
		FieldRules:         fieldRules,
		CursorKeys:         cursorKeys,
		DefaultToken:       defTok,
		Logger:             logger,
	})
	if err != nil {
		fmt.Fprintf(stderr, "marrow mcp: init server: %v\n", err)
		return 1
	}
	if err := srv.ServeStdio(ctx, stdin, stdout); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(stderr, "marrow mcp: serve stdio: %v\n", err)
		return 1
	}
	return 0
}

func readBoundedKeyFile(path string) ([]byte, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxCLIKeyringBytes {
		return nil, errors.New("keyring file must be a regular file <= 1 MiB")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxCLIKeyringBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxCLIKeyringBytes {
		return nil, errors.New("keyring file exceeds 1 MiB")
	}
	return raw, nil
}

func containsPrivateMaterial(v any) bool {
	switch x := v.(type) {
	case []any:
		return slices.ContainsFunc(x, containsPrivateMaterial)
	case map[string]any:
		for k, val := range x {
			lk := strings.ToLower(k)
			if slices.Contains([]string{"private_key", "privatekey", "priv_key", "secret_key", "seed"}, lk) {
				return true
			}
			if lk == "d" && (x["kty"] != nil || x["crv"] != nil) {
				return true
			}
			if containsPrivateMaterial(val) {
				return true
			}
		}
	}
	return false
}

func extractKeyObjects(parsed any, valField, altField string) ([]map[string]any, error) {
	if arr, ok := parsed.([]any); ok {
		return toMapSlice(arr)
	}
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, errors.New("keyring JSON must be an object or array")
	}
	if ks, hasKS := obj["keys"].([]any); hasKS {
		return toMapSlice(ks)
	}
	if _, hasKID := obj["kid"].(string); hasKID {
		return []map[string]any{obj}, nil
	}
	out := make([]map[string]any, 0, len(obj))
	for k, v := range obj {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("invalid key entry %q", k)
		}
		out = append(out, map[string]any{"kid": k, valField: s})
	}
	_ = altField
	return out, nil
}

func toMapSlice(arr []any) ([]map[string]any, error) {
	out := make([]map[string]any, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, errors.New("keyring entry must be a JSON object")
		}
		out = append(out, m)
	}
	return out, nil
}

func decodeKeyBytes(raw string) ([]byte, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, errors.New("empty key material")
	}
	if len(s)%2 == 0 {
		if b, err := hex.DecodeString(s); err == nil {
			return b, nil
		}
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, nil
		}
	}
	return nil, errors.New("key material is neither valid hex nor base64")
}

func parseKeyWindow(m map[string]any) (notBefore, notAfter time.Time, err error) {
	if nb, ok := m["not_before"].(string); ok && strings.TrimSpace(nb) != "" {
		notBefore, err = time.Parse(time.RFC3339Nano, strings.TrimSpace(nb))
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("parse not_before: %w", err)
		}
	}
	if na, ok := m["not_after"].(string); ok && strings.TrimSpace(na) != "" {
		notAfter, err = time.Parse(time.RFC3339Nano, strings.TrimSpace(na))
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("parse not_after: %w", err)
		}
	}
	return notBefore, notAfter, nil
}

func loadPasetoVerifier(path string) (*auth.Verifier, error) {
	raw, err := readBoundedKeyFile(path)
	if err != nil {
		return nil, err
	}
	var parsed any
	if strings.Contains(strings.ToUpper(string(raw)), "PRIVATE KEY") || json.Unmarshal(raw, &parsed) != nil || containsPrivateMaterial(parsed) {
		return nil, errors.New("keyring invalid or contains forbidden private key material")
	}
	items, err := extractKeyObjects(parsed, "public_key", "pub")
	if err != nil || len(items) == 0 {
		return nil, errors.New("keyring must contain at least one Ed25519 public key")
	}
	entries := make([]auth.KeyEntry, 0, len(items))
	for _, m := range items {
		kid, _ := m["kid"].(string)
		pubStr, _ := m["public_key"].(string)
		if pubStr == "" {
			pubStr, _ = m["pub"].(string)
		}
		b, dErr := decodeKeyBytes(pubStr)
		if strings.TrimSpace(kid) == "" || dErr != nil || len(b) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("invalid Ed25519 public key for kid %q", kid)
		}
		nb, na, wErr := parseKeyWindow(m)
		if wErr != nil {
			return nil, wErr
		}
		entries = append(entries, auth.KeyEntry{KID: strings.TrimSpace(kid), PublicKey: ed25519.PublicKey(b), NotBefore: nb, NotAfter: na})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].KID < entries[j].KID })
	return auth.NewVerifier(entries)
}

func loadCursorKeyring(path string) ([]kernel.CursorKey, error) {
	raw, err := readBoundedKeyFile(path)
	if err != nil {
		return nil, err
	}
	var parsed any
	if json.Unmarshal(raw, &parsed) != nil {
		return nil, errors.New("invalid cursor keyring JSON")
	}
	items, err := extractKeyObjects(parsed, "secret", "key")
	if err != nil || len(items) == 0 {
		return nil, errors.New("cursor keyring must contain at least one key")
	}
	keys := make([]kernel.CursorKey, 0, len(items))
	for _, m := range items {
		kid, _ := m["kid"].(string)
		secStr, _ := m["secret"].(string)
		if secStr == "" {
			secStr, _ = m["key"].(string)
		}
		b, dErr := decodeKeyBytes(secStr)
		if strings.TrimSpace(kid) == "" || dErr != nil || len(b) < 16 {
			return nil, fmt.Errorf("invalid cursor key secret for kid %q", kid)
		}
		nb, na, wErr := parseKeyWindow(m)
		if wErr != nil {
			return nil, wErr
		}
		keys = append(keys, kernel.CursorKey{KID: strings.TrimSpace(kid), Secret: b, NotBefore: nb, NotAfter: na})
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].KID < keys[j].KID })
	return keys, nil
}

func loadWorkspaceMCPConfig(workspaceDir, pubkeysPath string) (map[string][]string, map[string]map[string]string, map[string]map[string]ownership.FieldRule, []schema.CELPolicySpec, error) {
	var pubKeys map[string]ed25519.PublicKey
	if pubkeysPath != "" {
		raw, err := readBoundedKeyFile(pubkeysPath)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("read --pubkeys: %w", err)
		}
		pubKeys, err = schema.ParseEd25519Keyring(raw)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("parse --pubkeys: %w", err)
		}
	}
	if workspaceDir == "" {
		return nil, nil, nil, nil, nil
	}
	_, diags, err := schema.ResolveWorkspaceBundle(workspaceDir, "", pubKeys)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	for _, d := range diags {
		if d.Severity == "error" && !strings.HasPrefix(d.Path, "plugins/") {
			return nil, nil, nil, nil, fmt.Errorf("%s (%s): %s", d.Code, d.Path, d.Message)
		}
	}
	packsDir := filepath.Join(workspaceDir, "packs")
	entries, err := os.ReadDir(packsDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil, nil, nil
	}
	if err != nil {
		return nil, nil, nil, nil, err
	}
	secretFields := map[string][]string{}
	fieldSens := map[string]map[string]string{}
	fieldRules := map[string]map[string]ownership.FieldRule{}
	var policySpecs []schema.CELPolicySpec
	for _, e := range entries {
		name, low := e.Name(), strings.ToLower(e.Name())
		ep := filepath.Join(packsDir, name)
		fi, sErr := os.Stat(ep)
		if sErr != nil {
			continue
		}
		isYAML := fi.IsDir() || strings.HasSuffix(low, ".yaml") || strings.HasSuffix(low, ".yml")
		isArchive := strings.HasSuffix(low, ".tar") || strings.HasSuffix(low, ".tar.gz") || strings.HasSuffix(low, ".tgz")
		if !isYAML && !isArchive {
			continue
		}
		if isYAML {
			if _, _, disabled, hErr := schema.PeekPackHeader(ep); hErr == nil && disabled {
				continue
			}
			sf, fp, fo, fErr := schema.ExtractPackFieldPolicy(ep)
			if fErr != nil {
				return nil, nil, nil, nil, fErr
			}
			fs, sErr := schema.ExtractPackFieldSensitivity(ep)
			if sErr != nil {
				return nil, nil, nil, nil, sErr
			}
			for kindID, fields := range sf {
				for _, f := range fields {
					secretFields[kindID] = appendUnique(secretFields[kindID], f)
				}
				sort.Strings(secretFields[kindID])
			}
			for kindID, sm := range fs {
				if fieldSens[kindID] == nil {
					fieldSens[kindID] = map[string]string{}
				}
				for field, level := range sm {
					fieldSens[kindID][field] = level
				}
			}
			for kindID, planes := range fp {
				if fieldRules[kindID] == nil {
					fieldRules[kindID] = map[string]ownership.FieldRule{}
				}
				for field, plane := range planes {
					r := fieldRules[kindID][field]
					r.Plane = plane
					fieldRules[kindID][field] = r
				}
			}
			for kindID, owners := range fo {
				if fieldRules[kindID] == nil {
					fieldRules[kindID] = map[string]ownership.FieldRule{}
				}
				for field, owner := range owners {
					r := fieldRules[kindID][field]
					r.Owner = owner
					fieldRules[kindID][field] = r
				}
			}
		}
		rules, rErr := schema.ExtractPackPolicyRules(ep)
		if rErr != nil {
			return nil, nil, nil, nil, rErr
		}
		policySpecs = append(policySpecs, rules...)
	}
	return secretFields, fieldSens, fieldRules, policySpecs, nil
}
