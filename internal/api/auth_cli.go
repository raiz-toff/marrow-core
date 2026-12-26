package api

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
)

// RunAuthCLI dispatches "marrow auth lint|login|grant|mint-break-glass".
func RunAuthCLI(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "marrow auth: expected subcommand (lint|login|grant|bot add|revoke|mint-break-glass)")
		return 2
	}
	switch args[0] {
	case "lint":
		return runAuthLint(args[1:], stdout, stderr)
	case "grant":
		return runAuthGrant(args[1:], stdout, stderr)
	case "login":
		return runAuthLogin(args[1:], stdout, stderr)
	case "mint-break-glass":
		return runAuthMintBreakGlass(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "marrow auth: unknown subcommand %q\n", args[0])
		return 2
	}
}

func runAuthLint(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("marrow auth lint", flag.ContinueOnError)
	fs.SetOutput(stderr)
	aclPath := fs.String("acl", "workspace/auth/acl.yaml", "Path to marrow.acl/v1 YAML file")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return 2
	}
	raw, err := os.ReadFile(strings.TrimSpace(*aclPath))
	if err != nil {
		return writeAuthCLIResult(stdout, stderr, *asJSON, "error", "READ_FAILED", err.Error(), 2)
	}
	p, err := auth.ParseACL(raw)
	if err != nil {
		code := "ACL_INVALID"
		if errors.Is(err, auth.ErrAuthPolicyViolation) {
			code = "AUTH_POLICY_VIOLATION"
		}
		return writeAuthCLIResult(stdout, stderr, *asJSON, "fail", code, err.Error(), 1)
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{
			"tool":           "marrow auth lint",
			"status":         "pass",
			"policy_profile": p.PolicyProfile,
			"adapters":       p.EnabledAdapters,
			"roles":          len(p.Roles),
			"bindings":       len(p.Bindings),
		})
		return 0
	}
	fmt.Fprintf(stdout, "auth lint: PASS (profile=%s adapters=%s)\n", p.PolicyProfile, strings.Join(p.EnabledAdapters, ","))
	return 0
}

func runAuthGrant(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("marrow auth grant", flag.ContinueOnError)
	fs.SetOutput(stderr)
	aclPath := fs.String("acl", "", "Path to marrow.acl/v1 YAML file")
	principal := fs.String("principal", "", "Principal ID to bind")
	role := fs.String("role", "", "Role name to grant")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return 2
	}
	if strings.TrimSpace(*aclPath) == "" || strings.TrimSpace(*principal) == "" || strings.TrimSpace(*role) == "" {
		fmt.Fprintln(stderr, "marrow auth grant: --acl, --principal, and --role are required")
		return 2
	}
	raw, err := os.ReadFile(*aclPath)
	if err != nil {
		fmt.Fprintf(stderr, "marrow auth grant: %v\n", err)
		return 2
	}
	updated, err := auth.GrantRoleYAML(raw, strings.TrimSpace(*principal), strings.TrimSpace(*role))
	if err != nil {
		fmt.Fprintf(stderr, "marrow auth grant: %v\n", err)
		return 1
	}
	tmp := *aclPath + ".tmp"
	if err := os.WriteFile(tmp, updated, 0o600); err != nil {
		fmt.Fprintf(stderr, "marrow auth grant: %v\n", err)
		return 2
	}
	if err := os.Rename(tmp, *aclPath); err != nil {
		_ = os.Remove(tmp)
		fmt.Fprintf(stderr, "marrow auth grant: %v\n", err)
		return 2
	}
	fmt.Fprintf(stdout, "granted role %q to %q in %s\n", *role, *principal, *aclPath)
	return 0
}

func runAuthLogin(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("marrow auth login", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "http://127.0.0.1:8080", "Marrow server URL")
	dsn := fs.String("dsn", "", "PostgreSQL connection URL for cross-process login ticket")
	principal := fs.String("principal", "", "Principal ID")
	aclPath := fs.String("acl", "", "Optional marrow.acl/v1 YAML path")
	signingKeyPath := fs.String("signing-key", "", "Optional Ed25519 signing key JSON/PEM for offline token mint")
	ttl := fs.Duration("ttl", defaultSessionTTL, "Session token TTL")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return 2
	}
	pid := strings.TrimSpace(*principal)
	if pid == "" {
		fmt.Fprintln(stderr, "marrow auth login: --principal is required")
		return 2
	}
	if strings.TrimSpace(*signingKeyPath) != "" {
		kid, priv, err := loadEd25519SigningKey(*signingKeyPath)
		if err != nil {
			fmt.Fprintf(stderr, "marrow auth login: invalid --signing-key: %v\n", err)
			return 2
		}
		var aclStore auth.ACLStore
		if strings.TrimSpace(*aclPath) != "" {
			if err := aclStore.ReloadFile(*aclPath); err != nil {
				fmt.Fprintf(stderr, "marrow auth login: invalid --acl: %v\n", err)
				return 1
			}
		}
		now := time.Now().UTC()
		tmpSrv := &Server{aclStore: &aclStore, signingKey: priv, signingKID: kid, sessionTTL: *ttl}
		cap, err := tmpSrv.buildIssuedCapability(pid, "human", "", *ttl, now)
		if err != nil {
			fmt.Fprintf(stderr, "marrow auth login: %v\n", err)
			return 1
		}
		tok, err := signCapToken(priv, kid, cap)
		if err != nil {
			fmt.Fprintf(stderr, "marrow auth login: sign token: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, tok)
		return 0
	}
	if rawDSN := cmpOr(strings.TrimSpace(*dsn), strings.TrimSpace(os.Getenv("MARROW_DSN"))); rawDSN != "" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		store, err := kernel.OpenPGStore(ctx, rawDSN)
		if err != nil {
			fmt.Fprintf(stderr, "marrow auth login: %s\n", sanitizeSecret(redactDSN(err.Error()), extractDSNPassword(rawDSN)))
			return 2
		}
		defer store.Close()
		var adapter auth.CLILoginAdapter
		ticket, hash, err := adapter.IssuePersistedTicket()
		if err != nil {
			fmt.Fprintf(stderr, "marrow auth login: %v\n", err)
			return 1
		}
		exp := time.Now().UTC().Add(defaultChallengeWindow)
		if err := store.UpsertAuthPrincipal(ctx, kernel.AuthPrincipalRecord{PrincipalID: pid, PrincipalType: "human"}); err != nil {
			fmt.Fprintf(stderr, "marrow auth login: upsert principal: %s\n", sanitizeSecret(redactDSN(err.Error()), extractDSNPassword(rawDSN)))
			return 1
		}
		credID := "cli_" + hex.EncodeToString(hash[:8])
		if err := store.UpsertAuthCredential(ctx, kernel.AuthCredentialRecord{
			CredentialID: credID, PrincipalID: pid, AdapterKind: "cli-login", PublicKeyOrHash: hash,
			Metadata: map[string]any{"expires_at": exp.Format(time.RFC3339), "principal_type": "human"},
		}); err != nil {
			fmt.Fprintf(stderr, "marrow auth login: store ticket: %s\n", sanitizeSecret(redactDSN(err.Error()), extractDSNPassword(rawDSN)))
			return 1
		}
		fmt.Fprintf(stdout, "%s/#login=%s\n", strings.TrimRight(*baseURL, "/"), ticket)
		fmt.Fprintf(stderr, "ticket expires at %s\n", exp.Format(time.RFC3339))
		return 0
	}
	var adapter auth.CLILoginAdapter
	ticket, exp, err := adapter.IssueTicket(pid, "human", defaultChallengeWindow)
	if err != nil {
		fmt.Fprintf(stderr, "marrow auth login: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "%s/#login=%s\n", strings.TrimRight(*baseURL, "/"), ticket)
	fmt.Fprintf(stderr, "ticket expires at %s\n", exp.UTC().Format(time.RFC3339))
	return 0
}

func runAuthMintBreakGlass(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("marrow auth mint-break-glass", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dsn := fs.String("dsn", "", "PostgreSQL connection URL")
	signingKeyPath := fs.String("signing-key", "", "Ed25519 private signing key JSON/PEM")
	principal := fs.String("principal", "", "Operator principal ID")
	rationale := fs.String("rationale", "", "Incident rationale (required)")
	ttl := fs.Duration("ttl", maxBotTokenTTL, "Break-glass token TTL (<= 15m)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return 2
	}
	resolvedDSN := cmpOr(strings.TrimSpace(*dsn), strings.TrimSpace(os.Getenv("MARROW_DSN")))
	if resolvedDSN == "" || strings.TrimSpace(*signingKeyPath) == "" || strings.TrimSpace(*principal) == "" || strings.TrimSpace(*rationale) == "" {
		fmt.Fprintln(stderr, "marrow auth mint-break-glass: --dsn, --signing-key, --principal, and --rationale are required")
		return 2
	}
	if *ttl <= 0 || *ttl > maxBotTokenTTL {
		fmt.Fprintf(stderr, "marrow auth mint-break-glass: --ttl must be between 1s and %s\n", maxBotTokenTTL)
		return 2
	}
	kid, priv, err := loadEd25519SigningKey(*signingKeyPath)
	if err != nil || len(priv) != ed25519.PrivateKeySize {
		fmt.Fprintf(stderr, "marrow auth mint-break-glass: invalid --signing-key: %v\n", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	store, err := kernel.OpenPGStore(ctx, resolvedDSN)
	if err != nil {
		fmt.Fprintf(stderr, "marrow auth mint-break-glass: %s\n", sanitizeSecret(redactDSN(err.Error()), extractDSNPassword(resolvedDSN)))
		return 2
	}
	defer store.Close()

	now := time.Now().UTC()
	pid := strings.TrimSpace(*principal)
	rat := strings.TrimSpace(*rationale)
	cap := auth.Capability{
		CapVersion:        "1",
		TokenID:           randomTokenID(),
		PrincipalID:       pid,
		PrincipalType:     "human",
		IssuedAt:          now,
		ExpiresAt:         now.Add(*ttl),
		AllowedNamespaces: []string{"*"},
		AllowedBranches:   []string{"*"},
		AllowedPlanes:     []string{"intended", "observed"},
		AllowedOperations: []string{"*"},
		SchemaScopes:      []auth.SchemaScope{{Kind: "*"}},
		MaxEntitiesBatch:  50,
	}
	tok, err := signCapToken(priv, kid, cap)
	if err != nil {
		fmt.Fprintf(stderr, "marrow auth mint-break-glass: sign token: %v\n", err)
		return 1
	}
	if _, err := store.AppendSecurityAudit(ctx, kernel.SecurityAuditEntry{
		EventKind:   "break_glass_elevated",
		PrincipalID: pid,
		Outcome:     "allow",
		ReasonCode:  "BREAK_GLASS",
		Detail:      map[string]any{"rationale": redactLogString(rat), "ttl_seconds": int64(ttl.Seconds()), "token_id": cap.TokenID},
	}); err != nil {
		fmt.Fprintf(stderr, "marrow auth mint-break-glass: audit log failed: %s\n", sanitizeSecret(redactDSN(err.Error()), extractDSNPassword(resolvedDSN)))
		return 2
	}
	fmt.Fprintln(stdout, tok)
	return 0
}

func writeAuthCLIResult(stdout, stderr io.Writer, asJSON bool, status, code, msg string, exitCode int) int {
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{
			"tool":       "marrow auth lint",
			"status":     status,
			"error_code": code,
			"message":    msg,
		})
		return exitCode
	}
	fmt.Fprintf(stderr, "marrow auth lint: %s: %s\n", code, msg)
	return exitCode
}
