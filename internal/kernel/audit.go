package kernel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	securityAuditHashDomain = "marrow.security_audit.v1\x00"
	provenanceHashDomain    = "marrow.provenance.v1\x00"
	hashLenBytes            = 32
	erasedDisplayName       = "[erased]"
)

type actorIDContextKey struct{}

// WithActorID returns a context carrying an optional delegating actor_id.
func WithActorID(ctx context.Context, actorID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, actorIDContextKey{}, strings.TrimSpace(actorID))
}

// ActorIDFromContext returns the optional actor_id bound to ctx.
func ActorIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(actorIDContextKey{}).(string)
	return v
}

// SecurityAuditEntry defines input fields for one control-plane audit record.
type SecurityAuditEntry struct {
	EventKind   string
	PrincipalID string
	ActorID     string
	NamespaceID string
	Outcome     string
	ReasonCode  string
	Detail      map[string]any
}

// SecurityAuditRecord represents one persisted hash-chained security_audit_log row.
type SecurityAuditRecord struct {
	AuditSeq    int64
	AuditID     string
	EventKind   string
	PrincipalID string
	ActorID     string
	NamespaceID string
	Outcome     string
	ReasonCode  string
	Detail      map[string]any
	PrevHash    []byte
	EntryHash   []byte
	OccurredAt  time.Time
}

// AuditVerifyReport summarizes chain integrity for security and provenance logs.
type AuditVerifyReport struct {
	Valid                 bool
	SecurityChecked       int64
	ProvenanceChecked     int64
	BrokenSecuritySeq     *int64
	BrokenSecurityAuditID string
	BrokenProvenanceID    string
	BrokenBranchID        *int64
	Reason                string
}

// AuthPrincipalRecord represents one GDPR PII directory row in auth_principals.
type AuthPrincipalRecord struct {
	PrincipalID   string
	PrincipalType string
	ExternalSub   string
	DisplayName   string
	Email         string
}

type provenanceInsert struct {
	provenanceID        string
	proposalID          string
	branchID            int64
	snapshotSeq         int64
	parentSnapshotSeq   *int64
	principalID         string
	actorID             string
	principalType       string
	capabilityID        string
	schemaBundleID      string
	causalRequestID     string
	diffDigest          []byte
	diffSummary         []byte
	policyEvalDigest    []byte
	rationaleRef        string
	revertsProvenanceID string
	committedAt         time.Time
}

// AppendSecurityAudit appends one hash-chained row in an independent transaction.
func (s *PGStore) AppendSecurityAudit(ctx context.Context, entry SecurityAuditEntry) (SecurityAuditRecord, error) {
	eventKind := strings.TrimSpace(entry.EventKind)
	principalID := strings.TrimSpace(entry.PrincipalID)
	outcome := strings.TrimSpace(entry.Outcome)
	actorID := strings.TrimSpace(entry.ActorID)
	if actorID == "" {
		actorID = ActorIDFromContext(ctx)
	}
	nsID := strings.TrimSpace(entry.NamespaceID)
	reasonCode := strings.TrimSpace(entry.ReasonCode)
	if eventKind == "" || principalID == "" || outcome == "" {
		return SecurityAuditRecord{}, fmt.Errorf("security audit requires event_kind, principal_id, and outcome")
	}
	if nsID != "" {
		if err := validateUUIDs(nsID); err != nil {
			return SecurityAuditRecord{}, fmt.Errorf("invalid audit namespace_id: %w", err)
		}
	}

	rawDetail := []byte("{}")
	var err error
	if entry.Detail != nil {
		rawDetail, err = json.Marshal(entry.Detail)
		if err != nil {
			return SecurityAuditRecord{}, fmt.Errorf("marshal audit detail: %w", err)
		}
	}
	canonDetail, err := canonicalJSONBytes(rawDetail)
	if err != nil {
		return SecurityAuditRecord{}, fmt.Errorf("canonicalize audit detail: %w", err)
	}

	auditUUID, err := newUUIDv7String()
	if err != nil {
		return SecurityAuditRecord{}, fmt.Errorf("generate audit_id: %w", err)
	}
	auditID := "aud_" + auditUUID
	occurredAt := time.Now().UTC().Truncate(time.Microsecond)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return SecurityAuditRecord{}, fmt.Errorf("begin security audit tx: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	// Never acquire branches FOR UPDATE in this control-plane transaction.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(0, 1)`); err != nil {
		return SecurityAuditRecord{}, fmt.Errorf("lock security audit chain: %w", err)
	}

	var prevSeq int64
	prevHash := zeroHash32()
	err = tx.QueryRow(ctx, `SELECT audit_seq, entry_hash FROM security_audit_log ORDER BY audit_seq DESC LIMIT 1`).Scan(&prevSeq, &prevHash)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return SecurityAuditRecord{}, fmt.Errorf("read security audit tail: %w", err)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		prevSeq = 0
		prevHash = zeroHash32()
	}

	seq := prevSeq + 1
	entryHash := computeSecurityAuditHash(prevHash, seq, auditID, eventKind, principalID, actorID, nsID, outcome, reasonCode, canonDetail, occurredAt)

	_, err = tx.Exec(ctx, `
		INSERT INTO security_audit_log (
			audit_seq, audit_id, event_kind, principal_id, actor_id, namespace_id,
			outcome, reason_code, detail_json, prev_hash, entry_hash, occurred_at
		) VALUES ($1,$2,$3,$4,$5,$6::uuid,$7,$8,$9::jsonb,$10,$11,$12)`,
		seq, auditID, eventKind, principalID, nullString(actorID), nullString(nsID),
		outcome, nullString(reasonCode), canonDetail, prevHash, entryHash, occurredAt,
	)
	if err != nil {
		return SecurityAuditRecord{}, fmt.Errorf("insert security audit record: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return SecurityAuditRecord{}, fmt.Errorf("commit security audit tx: %w", err)
	}

	var detailCopy map[string]any
	_ = json.Unmarshal(canonDetail, &detailCopy)
	return SecurityAuditRecord{
		AuditSeq:    seq,
		AuditID:     auditID,
		EventKind:   eventKind,
		PrincipalID: principalID,
		ActorID:     actorID,
		NamespaceID: nsID,
		Outcome:     outcome,
		ReasonCode:  reasonCode,
		Detail:      detailCopy,
		PrevHash:    prevHash,
		EntryHash:   entryHash,
		OccurredAt:  occurredAt,
	}, nil
}

// VerifyAuditChains checks security_audit_log and provenance_records hash chains.
func (s *PGStore) VerifyAuditChains(ctx context.Context, branchID *int64) (AuditVerifyReport, error) {
	if branchID != nil && *branchID < 0 {
		return AuditVerifyReport{}, fmt.Errorf("branch_id must be >= 0, got %d", *branchID)
	}
	report := AuditVerifyReport{Valid: true}

	if err := s.verifySecurityAuditChain(ctx, &report); err != nil || !report.Valid {
		return report, err
	}
	if err := s.verifyProvenanceChains(ctx, branchID, &report); err != nil {
		return report, err
	}
	return report, nil
}

func (s *PGStore) verifySecurityAuditChain(ctx context.Context, report *AuditVerifyReport) error {
	rows, err := s.pool.Query(ctx, `
		SELECT audit_seq, audit_id, event_kind, principal_id, actor_id, namespace_id::text,
		       outcome, reason_code, detail_json::text, prev_hash, entry_hash, occurred_at
		FROM security_audit_log
		ORDER BY audit_seq ASC`)
	if err != nil {
		return fmt.Errorf("query security_audit_log: %w", err)
	}
	defer rows.Close()

	expectedSeq := int64(1)
	expectedPrev := zeroHash32()
	for rows.Next() {
		var seq int64
		var auditID, eventKind, principalID, outcome, detailText string
		var actorPtr, nsPtr, reasonPtr *string
		var prevHash, entryHash []byte
		var occurredAt time.Time
		if err := rows.Scan(&seq, &auditID, &eventKind, &principalID, &actorPtr, &nsPtr, &outcome, &reasonPtr, &detailText, &prevHash, &entryHash, &occurredAt); err != nil {
			return fmt.Errorf("scan security_audit_log row: %w", err)
		}
		report.SecurityChecked++

		if seq != expectedSeq {
			failSecurityAudit(report, seq, auditID, fmt.Sprintf("expected audit_seq %d, got %d", expectedSeq, seq))
			return nil
		}
		if !bytes.Equal(prevHash, expectedPrev) {
			failSecurityAudit(report, seq, auditID, fmt.Sprintf("prev_hash mismatch at audit_seq %d", seq))
			return nil
		}
		canonDetail, cErr := canonicalJSONBytes([]byte(detailText))
		if cErr != nil {
			failSecurityAudit(report, seq, auditID, fmt.Sprintf("invalid detail_json at audit_seq %d: %v", seq, cErr))
			return nil
		}
		wantHash := computeSecurityAuditHash(prevHash, seq, auditID, eventKind, principalID, derefStr(actorPtr), derefStr(nsPtr), outcome, derefStr(reasonPtr), canonDetail, occurredAt.UTC().Truncate(time.Microsecond))
		if !bytes.Equal(entryHash, wantHash) {
			failSecurityAudit(report, seq, auditID, fmt.Sprintf("entry_hash mismatch at audit_seq %d", seq))
			return nil
		}
		expectedPrev = append([]byte(nil), entryHash...)
		expectedSeq++
	}
	return rows.Err()
}

func (s *PGStore) verifyProvenanceChains(ctx context.Context, branchFilter *int64, report *AuditVerifyReport) error {
	var branchIDs []int64
	if branchFilter != nil {
		branchIDs = []int64{*branchFilter}
	} else {
		rows, err := s.pool.Query(ctx, `SELECT DISTINCT branch_id FROM provenance_records ORDER BY branch_id ASC`)
		if err != nil {
			return fmt.Errorf("list provenance branches: %w", err)
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return fmt.Errorf("scan provenance branch_id: %w", err)
			}
			branchIDs = append(branchIDs, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}

	for _, bID := range branchIDs {
		rows, err := s.pool.Query(ctx, `
			SELECT provenance_id, proposal_id, branch_id, snapshot_seq, parent_snapshot_seq,
			       principal_id, actor_id, principal_type, capability_id, schema_bundle_id,
			       causal_request_id, diff_digest, diff_summary::text, policy_eval_digest,
			       rationale_ref, reverts_provenance_id, prev_provenance_hash, entry_hash, committed_at
			FROM provenance_records
			WHERE branch_id = $1
			ORDER BY snapshot_seq ASC, committed_at ASC, provenance_id ASC`, bID)
		if err != nil {
			return fmt.Errorf("query provenance_records for branch %d: %w", bID, err)
		}

		expectedPrev := zeroHash32()
		for rows.Next() {
			var rec provenanceInsert
			var propPtr, actorPtr, capPtr, ratPtr, revPtr *string
			var summaryText string
			var prevHash, entryHash []byte
			if err := rows.Scan(
				&rec.provenanceID, &propPtr, &rec.branchID, &rec.snapshotSeq, &rec.parentSnapshotSeq,
				&rec.principalID, &actorPtr, &rec.principalType, &capPtr, &rec.schemaBundleID,
				&rec.causalRequestID, &rec.diffDigest, &summaryText, &rec.policyEvalDigest,
				&ratPtr, &revPtr, &prevHash, &entryHash, &rec.committedAt,
			); err != nil {
				rows.Close()
				return fmt.Errorf("scan provenance_records row: %w", err)
			}
			report.ProvenanceChecked++
			rec.proposalID = derefStr(propPtr)
			rec.actorID = derefStr(actorPtr)
			rec.capabilityID = derefStr(capPtr)
			rec.rationaleRef = derefStr(ratPtr)
			rec.revertsProvenanceID = derefStr(revPtr)
			rec.committedAt = rec.committedAt.UTC().Truncate(time.Microsecond)

			if !bytes.Equal(prevHash, expectedPrev) {
				rows.Close()
				failProvenanceAudit(report, bID, rec.provenanceID, fmt.Sprintf("prev_provenance_hash mismatch at %s", rec.provenanceID))
				return nil
			}
			canonSummary, cErr := canonicalJSONBytes([]byte(summaryText))
			if cErr != nil {
				rows.Close()
				failProvenanceAudit(report, bID, rec.provenanceID, fmt.Sprintf("invalid diff_summary at %s: %v", rec.provenanceID, cErr))
				return nil
			}
			rec.diffSummary = canonSummary
			wantHash := computeProvenanceHash(prevHash, rec)
			if !bytes.Equal(entryHash, wantHash) {
				rows.Close()
				failProvenanceAudit(report, bID, rec.provenanceID, fmt.Sprintf("entry_hash mismatch at %s", rec.provenanceID))
				return nil
			}
			expectedPrev = append([]byte(nil), entryHash...)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

// UpsertAuthPrincipal creates or updates one auth_principals PII directory row.
func (s *PGStore) UpsertAuthPrincipal(ctx context.Context, rec AuthPrincipalRecord) error {
	pid := strings.TrimSpace(rec.PrincipalID)
	ptype := strings.TrimSpace(rec.PrincipalType)
	if pid == "" {
		return errors.New("principal_id is required")
	}
	switch ptype {
	case "human", "agent", "reconciler", "system":
	default:
		return fmt.Errorf("unknown principal_type %q", ptype)
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth_principals (principal_id, principal_type, external_sub, display_name, email)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (principal_id) DO UPDATE
		SET principal_type = EXCLUDED.principal_type,
		    external_sub   = EXCLUDED.external_sub,
		    display_name   = EXCLUDED.display_name,
		    email          = EXCLUDED.email,
		    erased_at      = NULL`,
		pid, ptype, nullString(strings.TrimSpace(rec.ExternalSub)), nullString(strings.TrimSpace(rec.DisplayName)), nullString(strings.TrimSpace(rec.Email)),
	)
	return err
}

// EraseAuthPrincipalPII nulls mutable PII without altering audit hash chains.
func (s *PGStore) EraseAuthPrincipalPII(ctx context.Context, principalID string) error {
	pid := strings.TrimSpace(principalID)
	if pid == "" {
		return errors.New("principal_id is required")
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE auth_principals
		SET email = NULL, display_name = $2, external_sub = NULL, erased_at = now()
		WHERE principal_id = $1`, pid, erasedDisplayName)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("auth principal %q not found: %w", pid, pgx.ErrNoRows)
	}
	return nil
}

// RevokePrincipal records or advances a revocation watermark for principalID.
func (s *PGStore) RevokePrincipal(ctx context.Context, principalID string, minIssuedAt time.Time) error {
	pid := strings.TrimSpace(principalID)
	if pid == "" {
		return errors.New("principal_id is required")
	}
	if minIssuedAt.IsZero() {
		minIssuedAt = time.Now().UTC()
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO revoked_principals (principal_id, min_issued_at)
		VALUES ($1, $2)
		ON CONFLICT (principal_id) DO UPDATE
		SET min_issued_at = GREATEST(revoked_principals.min_issued_at, EXCLUDED.min_issued_at)`,
		pid, minIssuedAt.UTC().Truncate(time.Microsecond),
	)
	return err
}

// ClearPrincipalRevocation deletes any revocation watermark for principalID.
func (s *PGStore) ClearPrincipalRevocation(ctx context.Context, principalID string) error {
	pid := strings.TrimSpace(principalID)
	if pid == "" {
		return errors.New("principal_id is required")
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM revoked_principals WHERE principal_id = $1`, pid)
	return err
}

// insertProvenanceChainedTx appends one hash-chained provenance row under branches FOR UPDATE.
func insertProvenanceChainedTx(ctx context.Context, tx pgx.Tx, rec provenanceInsert) error {
	if rec.actorID == "" {
		rec.actorID = ActorIDFromContext(ctx)
	}
	rec.committedAt = rec.committedAt.UTC().Truncate(time.Microsecond)
	canonSummary, err := canonicalJSONBytes(rec.diffSummary)
	if err != nil {
		return fmt.Errorf("canonicalize provenance diff_summary: %w", err)
	}
	rec.diffSummary = canonSummary

	prevHash := zeroHash32()
	err = tx.QueryRow(ctx, `
		SELECT entry_hash
		FROM provenance_records
		WHERE branch_id = $1
		ORDER BY snapshot_seq DESC, committed_at DESC, provenance_id DESC
		LIMIT 1`, rec.branchID).Scan(&prevHash)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read provenance tail for branch %d: %w", rec.branchID, err)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		prevHash = zeroHash32()
	}

	entryHash := computeProvenanceHash(prevHash, rec)
	var polDigest []byte
	if len(rec.policyEvalDigest) > 0 {
		polDigest = rec.policyEvalDigest
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO provenance_records (
			provenance_id, proposal_id, branch_id, snapshot_seq, parent_snapshot_seq,
			principal_id, actor_id, principal_type, capability_id, schema_bundle_id,
			causal_request_id, diff_digest, diff_summary, policy_eval_digest,
			rationale_ref, reverts_provenance_id, prev_provenance_hash, entry_hash, committed_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13::jsonb,$14,$15,$16,$17,$18,$19)`,
		rec.provenanceID, nullString(rec.proposalID), rec.branchID, rec.snapshotSeq, rec.parentSnapshotSeq,
		rec.principalID, nullString(rec.actorID), rec.principalType, nullString(rec.capabilityID), rec.schemaBundleID,
		rec.causalRequestID, rec.diffDigest, rec.diffSummary, polDigest,
		nullString(rec.rationaleRef), nullString(rec.revertsProvenanceID), prevHash, entryHash, rec.committedAt,
	)
	return err
}

func computeSecurityAuditHash(prevHash []byte, seq int64, auditID, eventKind, principalID, actorID, nsID, outcome, reasonCode string, canonDetail []byte, occurredAt time.Time) []byte {
	h := sha256.New()
	h.Write([]byte(securityAuditHashDomain))
	writeHashBytes(h, prevHash)
	writeHashInt64(h, seq)
	writeHashString(h, auditID)
	writeHashString(h, eventKind)
	writeHashString(h, principalID)
	writeHashOptString(h, actorID)
	writeHashOptString(h, nsID)
	writeHashString(h, outcome)
	writeHashOptString(h, reasonCode)
	writeHashBytes(h, canonDetail)
	writeHashInt64(h, occurredAt.UTC().Truncate(time.Microsecond).UnixMicro())
	return h.Sum(nil)
}

func computeProvenanceHash(prevHash []byte, rec provenanceInsert) []byte {
	h := sha256.New()
	h.Write([]byte(provenanceHashDomain))
	writeHashBytes(h, prevHash)
	writeHashString(h, rec.provenanceID)
	writeHashOptString(h, rec.proposalID)
	writeHashInt64(h, rec.branchID)
	writeHashInt64(h, rec.snapshotSeq)
	writeHashOptInt64(h, rec.parentSnapshotSeq)
	writeHashString(h, rec.principalID)
	writeHashOptString(h, rec.actorID)
	writeHashString(h, rec.principalType)
	writeHashOptString(h, rec.capabilityID)
	writeHashString(h, rec.schemaBundleID)
	writeHashString(h, rec.causalRequestID)
	writeHashBytes(h, rec.diffDigest)
	writeHashBytes(h, rec.diffSummary)
	writeHashOptBytes(h, rec.policyEvalDigest)
	writeHashOptString(h, rec.rationaleRef)
	writeHashOptString(h, rec.revertsProvenanceID)
	writeHashInt64(h, rec.committedAt.UTC().Truncate(time.Microsecond).UnixMicro())
	return h.Sum(nil)
}

func canonicalJSONBytes(raw []byte) ([]byte, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return []byte("{}"), nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return nil, err
	}
	return json.Marshal(val)
}

func zeroHash32() []byte {
	return make([]byte, hashLenBytes)
}

func writeHashBytes(h hash.Hash, b []byte) {
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(b)))
	h.Write(lenBuf[:])
	h.Write(b)
}

func writeHashString(h hash.Hash, s string) {
	writeHashBytes(h, []byte(s))
}

func writeHashOptString(h hash.Hash, s string) {
	if s == "" {
		h.Write([]byte{0})
		return
	}
	h.Write([]byte{1})
	writeHashString(h, s)
}

func writeHashOptBytes(h hash.Hash, b []byte) {
	if len(b) == 0 {
		h.Write([]byte{0})
		return
	}
	h.Write([]byte{1})
	writeHashBytes(h, b)
}

func writeHashInt64(h hash.Hash, v int64) {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(v))
	h.Write(buf[:])
}

func writeHashOptInt64(h hash.Hash, v *int64) {
	if v == nil {
		h.Write([]byte{0})
		return
	}
	h.Write([]byte{1})
	writeHashInt64(h, *v)
}

func nullString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func failSecurityAudit(report *AuditVerifyReport, seq int64, auditID, reason string) {
	s := seq
	report.Valid = false
	report.BrokenSecuritySeq = &s
	report.BrokenSecurityAuditID = auditID
	report.Reason = reason
}

func failProvenanceAudit(report *AuditVerifyReport, branchID int64, provID, reason string) {
	b := branchID
	report.Valid = false
	report.BrokenBranchID = &b
	report.BrokenProvenanceID = provID
	report.Reason = reason
}
