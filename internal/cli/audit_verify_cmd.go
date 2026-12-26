package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/marrow-nsot/marrow/internal/kernel"
)

const auditVerifyTool = "marrow audit verify"

type auditVerifyReport struct {
	Tool                  string `json:"tool"`
	Status                string `json:"status"`
	ElapsedMs             int64  `json:"elapsed_ms"`
	Valid                 bool   `json:"valid"`
	SecurityChecked       int64  `json:"security_checked"`
	ProvenanceChecked     int64  `json:"provenance_checked"`
	BrokenSecuritySeq     *int64 `json:"broken_security_seq,omitempty"`
	BrokenSecurityAuditID string `json:"broken_security_audit_id,omitempty"`
	BrokenProvenanceID    string `json:"broken_provenance_id,omitempty"`
	BrokenBranchID        *int64 `json:"broken_branch_id,omitempty"`
	Reason                string `json:"reason,omitempty"`
	ErrorCode             string `json:"error_code,omitempty"`
	Message               string `json:"message,omitempty"`
}

// RunAuditVerify executes "marrow audit verify" to verify hash-chain integrity.
// It returns 0 when chains are valid, 1 on tampered chains, and 2 on flag or infrastructure errors.
func RunAuditVerify(args []string, stdout, stderr io.Writer) int {
	start := time.Now()
	dsn, branchID, asJSON, err := parseAuditVerifyFlags(args, os.Getenv)
	if err != nil {
		return writeAuditVerifyError(start, asJSON, "INVALID_ARGUMENTS", err.Error(), stdout, stderr)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store, err := kernel.OpenPGStore(ctx, dsn)
	if err != nil {
		return writeAuditVerifyError(start, asJSON, "STORE_OPEN_FAILED", maskDSNError(err.Error(), dsn), stdout, stderr)
	}
	defer store.Close()

	rep, err := store.VerifyAuditChains(ctx, branchID)
	if err != nil {
		return writeAuditVerifyError(start, asJSON, "VERIFY_FAILED", maskDSNError(err.Error(), dsn), stdout, stderr)
	}
	return writeAuditVerifyReport(start, rep, asJSON, stdout, stderr)
}

func parseAuditVerifyFlags(args []string, getenv func(string) string) (string, *int64, bool, error) {
	fs := flag.NewFlagSet(auditVerifyTool, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dsn := fs.String("dsn", "", "PostgreSQL connection URL")
	branchRaw := fs.String("branch", "", "Optional branch id to verify provenance chain")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		return "", nil, *asJSON, err
	}
	if fs.NArg() > 0 {
		return "", nil, *asJSON, fmt.Errorf("unexpected positional arguments: %s", strings.Join(fs.Args(), " "))
	}
	resolvedDSN := strings.TrimSpace(*dsn)
	if resolvedDSN == "" && getenv != nil {
		resolvedDSN = strings.TrimSpace(getenv("MARROW_DSN"))
	}
	if resolvedDSN == "" {
		return "", nil, *asJSON, errors.New("--dsn (or MARROW_DSN) is required")
	}
	var branchID *int64
	if raw := strings.TrimSpace(*branchRaw); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id < 0 {
			return "", nil, *asJSON, fmt.Errorf("invalid --branch %q: expected non-negative integer", raw)
		}
		branchID = &id
	}
	return resolvedDSN, branchID, *asJSON, nil
}

func writeAuditVerifyReport(start time.Time, rep kernel.AuditVerifyReport, asJSON bool, stdout, stderr io.Writer) int {
	out := auditVerifyReport{
		Tool:                  auditVerifyTool,
		Status:                "pass",
		ElapsedMs:             time.Since(start).Milliseconds(),
		Valid:                 rep.Valid,
		SecurityChecked:       rep.SecurityChecked,
		ProvenanceChecked:     rep.ProvenanceChecked,
		BrokenSecuritySeq:     rep.BrokenSecuritySeq,
		BrokenSecurityAuditID: rep.BrokenSecurityAuditID,
		BrokenProvenanceID:    rep.BrokenProvenanceID,
		BrokenBranchID:        rep.BrokenBranchID,
		Reason:                rep.Reason,
	}
	code := 0
	if !rep.Valid {
		out.Status = "fail"
		out.ErrorCode = "AUDIT_CHAIN_BROKEN"
		code = 1
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(out)
		return code
	}
	if rep.Valid {
		fmt.Fprintf(stdout, "audit verify: PASS (security_checked=%d provenance_checked=%d)\n", rep.SecurityChecked, rep.ProvenanceChecked)
		return 0
	}
	fmt.Fprintf(stderr, "audit verify: FAIL (%s)", rep.Reason)
	if rep.BrokenSecuritySeq != nil {
		fmt.Fprintf(stderr, " security_seq=%d", *rep.BrokenSecuritySeq)
	}
	if rep.BrokenSecurityAuditID != "" {
		fmt.Fprintf(stderr, " security_audit_id=%s", rep.BrokenSecurityAuditID)
	}
	if rep.BrokenBranchID != nil {
		fmt.Fprintf(stderr, " branch_id=%d", *rep.BrokenBranchID)
	}
	if rep.BrokenProvenanceID != "" {
		fmt.Fprintf(stderr, " provenance_id=%s", rep.BrokenProvenanceID)
	}
	fmt.Fprintln(stderr)
	return 1
}

func writeAuditVerifyError(start time.Time, asJSON bool, code, msg string, stdout, stderr io.Writer) int {
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(auditVerifyReport{
			Tool:      auditVerifyTool,
			Status:    "error",
			ElapsedMs: time.Since(start).Milliseconds(),
			Valid:     false,
			ErrorCode: code,
			Message:   msg,
		})
		return 2
	}
	fmt.Fprintf(stderr, "marrow audit verify: %s: %s\n", code, msg)
	return 2
}
