package cli

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/marrow-nsot/marrow/internal/kernel"
)

// RunAuthBotAdd registers a bot Ed25519 public key in auth_credentials.
func RunAuthBotAdd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("marrow auth bot add", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dsn := fs.String("dsn", "", "PostgreSQL connection URL")
	principal := fs.String("principal", "", "Bot principal ID (e.g. rcn_netbox)")
	pubkeyPath := fs.String("pubkey", "", "Path to Ed25519 public key file (PEM, hex, or base64)")
	label := fs.String("label", "", "Optional key label")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return 2
	}
	resolvedDSN := strings.TrimSpace(*dsn)
	if resolvedDSN == "" {
		resolvedDSN = strings.TrimSpace(os.Getenv("MARROW_DSN"))
	}
	pid := strings.TrimSpace(*principal)
	if resolvedDSN == "" || pid == "" || strings.TrimSpace(*pubkeyPath) == "" {
		fmt.Fprintln(stderr, "marrow auth bot add: --dsn, --principal, and --pubkey are required")
		return 2
	}
	pub, err := readEd25519PublicKeyFile(strings.TrimSpace(*pubkeyPath))
	if err != nil {
		fmt.Fprintf(stderr, "marrow auth bot add: invalid --pubkey: %v\n", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	store, err := kernel.OpenPGStore(ctx, resolvedDSN)
	if err != nil {
		fmt.Fprintf(stderr, "marrow auth bot add: %s\n", maskDSNError(err.Error(), resolvedDSN))
		return 2
	}
	defer store.Close()

	credID := "bot:" + pid
	if err := store.UpsertAuthCredential(ctx, kernel.AuthCredentialRecord{
		CredentialID:    credID,
		PrincipalID:     pid,
		AdapterKind:     "bot-keypair",
		PublicKeyOrHash: pub,
		Metadata:        map[string]any{"label": strings.TrimSpace(*label)},
	}); err != nil {
		fmt.Fprintf(stderr, "marrow auth bot add: %s\n", maskDSNError(err.Error(), resolvedDSN))
		return 1
	}
	_, _ = store.AppendSecurityAudit(ctx, kernel.SecurityAuditEntry{
		EventKind:   "auth.bot_key.registered",
		PrincipalID: pid,
		Outcome:     "allow",
		Detail:      map[string]any{"credential_id": credID},
	})
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"status": "ok", "credential_id": credID, "principal_id": pid})
		return 0
	}
	fmt.Fprintf(stdout, "registered bot keypair %s for %s\n", credID, pid)
	return 0
}

// RunAuthRevoke revokes a principal monotonically and appends a security audit record.
func RunAuthRevoke(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("marrow auth revoke", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dsn := fs.String("dsn", "", "PostgreSQL connection URL")
	principal := fs.String("principal", "", "Principal ID to revoke")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return 2
	}
	resolvedDSN := strings.TrimSpace(*dsn)
	if resolvedDSN == "" {
		resolvedDSN = strings.TrimSpace(os.Getenv("MARROW_DSN"))
	}
	pid := strings.TrimSpace(*principal)
	if resolvedDSN == "" || pid == "" {
		fmt.Fprintln(stderr, "marrow auth revoke: --dsn and --principal are required")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	store, err := kernel.OpenPGStore(ctx, resolvedDSN)
	if err != nil {
		fmt.Fprintf(stderr, "marrow auth revoke: %s\n", maskDSNError(err.Error(), resolvedDSN))
		return 2
	}
	defer store.Close()

	now := time.Now().UTC()
	if err := store.RevokePrincipal(ctx, pid, now); err != nil {
		fmt.Fprintf(stderr, "marrow auth revoke: %s\n", maskDSNError(err.Error(), resolvedDSN))
		return 1
	}
	_, _ = store.AppendSecurityAudit(ctx, kernel.SecurityAuditEntry{
		EventKind:   "auth.revoke",
		PrincipalID: pid,
		Outcome:     "allow",
		ReasonCode:  "CLI_REVOKE",
	})
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"status": "revoked", "principal_id": pid, "min_issued_at": now.Format(time.RFC3339)})
		return 0
	}
	fmt.Fprintf(stdout, "revoked principal %s as of %s\n", pid, now.Format(time.RFC3339))
	return 0
}

func readEd25519PublicKeyFile(path string) (ed25519.PublicKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if blk, _ := pem.Decode(raw); blk != nil {
		parsed, err := x509.ParsePKIXPublicKey(blk.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse PKIX public key: %w", err)
		}
		pub, ok := parsed.(ed25519.PublicKey)
		if !ok {
			return nil, errors.New("public key must be Ed25519")
		}
		return pub, nil
	}
	s := strings.TrimSpace(string(raw))
	if b, err := hex.DecodeString(s); err == nil && len(b) == ed25519.PublicKeySize {
		return ed25519.PublicKey(b), nil
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil && len(b) == ed25519.PublicKeySize {
			return ed25519.PublicKey(b), nil
		}
	}
	return nil, errors.New("expected PEM, hex, or base64 32-byte Ed25519 public key")
}
