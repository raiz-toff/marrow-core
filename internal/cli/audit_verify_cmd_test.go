package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/marrow-nsot/marrow/internal/kernel"
)

func TestParseAuditVerifyFlags(t *testing.T) {
	t.Run("missing_dsn", func(t *testing.T) {
		if _, _, _, err := parseAuditVerifyFlags(nil, func(string) string { return "" }); err == nil {
			t.Fatal("expected error for missing DSN")
		}
	})

	t.Run("env_dsn_fallback", func(t *testing.T) {
		dsn, branch, asJSON, err := parseAuditVerifyFlags([]string{"--json"}, func(k string) string {
			if k == "MARROW_DSN" {
				return "postgres://127.0.0.1:5432/marrow"
			}
			return ""
		})
		if err != nil || dsn != "postgres://127.0.0.1:5432/marrow" || branch != nil || !asJSON {
			t.Fatalf("unexpected parse result: dsn=%q branch=%v json=%v err=%v", dsn, branch, asJSON, err)
		}
	})

	t.Run("branch_flag", func(t *testing.T) {
		_, branch, _, err := parseAuditVerifyFlags([]string{"--dsn", "postgres://127.0.0.1:5432/db", "--branch", "7"}, nil)
		if err != nil || branch == nil || *branch != 7 {
			t.Fatalf("unexpected branch=%v err=%v", branch, err)
		}
	})

	t.Run("negative_branch_rejected", func(t *testing.T) {
		if _, _, _, err := parseAuditVerifyFlags([]string{"--dsn", "postgres://127.0.0.1:5432/db", "--branch", "-1"}, nil); err == nil {
			t.Fatal("expected error for negative --branch")
		}
	})

	t.Run("positional_arg_rejected", func(t *testing.T) {
		if _, _, _, err := parseAuditVerifyFlags([]string{"--dsn", "postgres://127.0.0.1:5432/db", "extra"}, nil); err == nil {
			t.Fatal("expected error for unexpected positional argument")
		}
	})
}

func TestRunAuditVerify_ExitCodesAndWitness(t *testing.T) {
	// Missing DSN -> exit 2 with JSON error envelope.
	t.Setenv("MARROW_DSN", "")
	var out, errBuf bytes.Buffer
	if code := RunAuditVerify([]string{"--json"}, &out, &errBuf); code != 2 {
		t.Fatalf("missing dsn exit=%d want=2 out=%s", code, out.String())
	}
	var errRep auditVerifyReport
	if err := json.Unmarshal(out.Bytes(), &errRep); err != nil || errRep.Status != "error" || errRep.ErrorCode != "INVALID_ARGUMENTS" {
		t.Fatalf("unexpected error JSON: %s (err=%v)", out.String(), err)
	}

	// Unreachable DB -> exit 2 (infra error) and DSN password masked.
	out.Reset()
	errBuf.Reset()
	if code := RunAuditVerify([]string{"--dsn", "postgres://user:supersecret@127.0.0.1:1/marrow?connect_timeout=1"}, &out, &errBuf); code != 2 {
		t.Fatalf("unreachable dsn exit=%d want=2 stderr=%s", code, errBuf.String())
	}
	if strings.Contains(errBuf.String(), "supersecret") {
		t.Fatalf("DSN password leaked to stderr: %s", errBuf.String())
	}

	// Valid report -> exit 0.
	out.Reset()
	errBuf.Reset()
	if code := writeAuditVerifyReport(time.Now(), kernel.AuditVerifyReport{Valid: true, SecurityChecked: 4, ProvenanceChecked: 9}, true, &out, &errBuf); code != 0 {
		t.Fatalf("valid report exit=%d want=0", code)
	}
	var okRep auditVerifyReport
	if err := json.Unmarshal(out.Bytes(), &okRep); err != nil || !okRep.Valid || okRep.Status != "pass" || okRep.SecurityChecked != 4 || okRep.ProvenanceChecked != 9 {
		t.Fatalf("unexpected valid JSON: %s (err=%v)", out.String(), err)
	}

	// Broken security audit witness -> exit 1.
	seq := int64(3)
	out.Reset()
	errBuf.Reset()
	if code := writeAuditVerifyReport(time.Now(), kernel.AuditVerifyReport{
		Valid:                 false,
		SecurityChecked:       3,
		BrokenSecuritySeq:     &seq,
		BrokenSecurityAuditID: "sec_003",
		Reason:                "security entry_hash mismatch",
	}, false, &out, &errBuf); code != 1 {
		t.Fatalf("broken security report exit=%d want=1", code)
	}
	if !strings.Contains(errBuf.String(), "security_seq=3") || !strings.Contains(errBuf.String(), "security_audit_id=sec_003") {
		t.Fatalf("missing security witness in stderr: %q", errBuf.String())
	}

	// Broken provenance witness -> exit 1 JSON.
	br := int64(0)
	out.Reset()
	errBuf.Reset()
	if code := writeAuditVerifyReport(time.Now(), kernel.AuditVerifyReport{
		Valid:              false,
		ProvenanceChecked:  2,
		BrokenBranchID:     &br,
		BrokenProvenanceID: "prov_002",
		Reason:             "provenance prev_provenance_hash mismatch",
	}, true, &out, &errBuf); code != 1 {
		t.Fatalf("broken provenance report exit=%d want=1", code)
	}
	var failRep auditVerifyReport
	if err := json.Unmarshal(out.Bytes(), &failRep); err != nil || failRep.Valid || failRep.Status != "fail" || failRep.BrokenBranchID == nil || *failRep.BrokenBranchID != 0 || failRep.BrokenProvenanceID != "prov_002" {
		t.Fatalf("unexpected broken provenance JSON: %s (err=%v)", out.String(), err)
	}
}
