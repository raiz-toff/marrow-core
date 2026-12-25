package kernel

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	retryRingSize, maxRebaseAttempts, maxValidationFailures = 16, 3, 5
	maxRationaleRefBytes, maxCheckSummaryBytes              = 512, 256
	maxBranchAllocAttempts                                  = 5
	proposalCols                                            = `proposal_id,branch_id,status,base_snapshot_seq,target_schema_bundle_id,principal_id,principal_type,rebase_attempts,validation_failures,ring_cursor,last_error_code,policy_eval_digest,rationale_ref,created_at,updated_at`
	externalCheckCols                                       = `check_id,proposal_id,snapshot_id,producer_principal,name,status,required_for_merge,summary,artifact_uri,signed_digest,reported_at`
)

var (
	validProposalStatuses = []string{"open", "validating", "rejected_violation", "rejected_policy", "conflict_requires_rebase", "pending_human_approval", "merged", "aborted", "expired", "expired_retry_limit"}
	validCheckStatuses    = []string{"pass", "fail", "pending", "stale"}
)

// ProposalRecord represents a reviewable Mutation Proposal bound to one overlay branch.
type ProposalRecord struct {
	ProposalID, Status, TargetSchemaBundleID, PrincipalID, PrincipalType, LastErrorCode, RationaleRef string
	BranchID, BaseSnapshotSeq                                                                         int64
	RebaseAttempts, ValidationFailures                                                                int
	RingCursor                                                                                        int16
	PolicyEvalDigest                                                                                  []byte
	CreatedAt, UpdatedAt                                                                              time.Time
}

// ExternalCheckRecord stores one external validation check linked to a proposal snapshot.
type ExternalCheckRecord struct {
	CheckID, ProposalID, SnapshotID, ProducerPrincipal, Name, Status, Summary, ArtifactURI, SignedDigest string
	RequiredForMerge                                                                                     bool
	ReportedAt                                                                                           time.Time
}

// RevertRequest configures PrepareRevert for a committed provenance record on main.
type RevertRequest struct {
	TargetProvenanceID, BranchName, PrincipalID, PrincipalType, RationaleRef string
	TargetBranchID                                                           int64
	HasRevertForceCap                                                        bool
	SecretFields                                                             map[string][]string
}

// RevertResult reports the staged inverse intended-plane commit or conflict witnesses.
type RevertResult struct {
	BranchID, SnapshotSeq    int64
	SnapshotID, ProvenanceID string
	InvertedEntities         int
	Conflicts                []MergeConflict
	Forced                   bool
}

type deltaCell struct {
	EntityID          string         `json:"entity_id"`
	KindID            string         `json:"kind_id"`
	NamespaceID       string         `json:"namespace_id"`
	Op                string         `json:"op"`
	TemplateOriginRef string         `json:"template_origin_ref,omitempty"`
	PreFields         map[string]any `json:"pre_fields,omitempty"`
	PostFields        map[string]any `json:"post_fields,omitempty"`
	PreSlots          []SlotWrite    `json:"pre_slots,omitempty"`
	PostSlots         []SlotWrite    `json:"post_slots,omitempty"`
}

type deltaEdge struct {
	Op           string             `json:"op"`
	BindingID    int64              `json:"binding_id"`
	EdgeID       string             `json:"edge_id"`
	NamespaceID  string             `json:"namespace_id,omitempty"`
	RelationKind string             `json:"relation_kind,omitempty"`
	SrcID        string             `json:"src_id"`
	DstID        string             `json:"dst_id"`
	ScopeValues  []UniqueFieldValue `json:"scope_values,omitempty"`
	IsRelation   bool               `json:"is_relation,omitempty"`
	Plane        string             `json:"plane,omitempty"`
	PreKind      string             `json:"pre_kind,omitempty"`
	PreSrcID     string             `json:"pre_src_id,omitempty"`
	PreDstID     string             `json:"pre_dst_id,omitempty"`
	PreAttrs     map[string]any     `json:"pre_attrs,omitempty"`
	PostAttrs    map[string]any     `json:"post_attrs,omitempty"`
}

type intendedDelta struct {
	Cells []deltaCell
	Edges []deltaEdge
}

// CreateProposal inserts a new Mutation Proposal for an existing overlay branch.
func (s *PGStore) CreateProposal(ctx context.Context, spec ProposalRecord) (ProposalRecord, error) {
	if spec.BranchID <= 0 || spec.PrincipalID == "" || spec.PrincipalType == "" || len(spec.RationaleRef) > maxRationaleRefBytes {
		return ProposalRecord{}, newCE("INVALID_REQUEST", "proposal", 0, "", "", "branch_id > 0, principal fields, and rationale_ref <= 512 bytes are required", "Provide valid proposal fields.")
	}
	if spec.Status == "" {
		spec.Status = "open"
	}
	if !slices.Contains(validProposalStatuses, spec.Status) {
		return ProposalRecord{}, newCE("INVALID_REQUEST", "proposal", 0, "", "", fmt.Sprintf("invalid proposal status %q", spec.Status), "Use a supported proposal status.")
	}
	if spec.ProposalID == "" {
		u, err := newUUIDv7String()
		if err != nil {
			return ProposalRecord{}, err
		}
		spec.ProposalID = "prop_" + u
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ProposalRecord{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	b, err := scanBranchRecord(tx.QueryRow(ctx, `SELECT `+branchCols+` FROM branches WHERE branch_id=$1 FOR UPDATE`, spec.BranchID))
	if err != nil {
		return ProposalRecord{}, err
	}
	if spec.TargetSchemaBundleID == "" {
		spec.TargetSchemaBundleID = b.PinnedSchemaBundleID
	}
	if spec.BaseSnapshotSeq == 0 {
		spec.BaseSnapshotSeq = b.BaseSnapshotSeq
	}
	rec, err := scanProposalRow(tx.QueryRow(ctx, `INSERT INTO proposals (`+proposalCols+`) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,now(),now()) RETURNING `+proposalCols,
		spec.ProposalID, spec.BranchID, spec.Status, spec.BaseSnapshotSeq, spec.TargetSchemaBundleID, spec.PrincipalID, spec.PrincipalType, spec.RebaseAttempts, spec.ValidationFailures, spec.RingCursor, nullableStr(spec.LastErrorCode), nullableBytes(spec.PolicyEvalDigest), nullableStr(spec.RationaleRef)))
	if IsSQLState(err, "23505") {
		return ProposalRecord{}, newCE("INVALID_REQUEST", "proposal", 0, "", "", fmt.Sprintf("proposal already exists for branch %d", spec.BranchID), "Use GetProposal or open a new branch.")
	}
	return rec, firstErr(err, tx.Commit(ctx))
}
func (s *PGStore) GetProposal(ctx context.Context, proposalID string) (ProposalRecord, bool, error) {
	rec, err := scanProposalRow(s.pool.QueryRow(ctx, `SELECT `+proposalCols+` FROM proposals WHERE proposal_id=$1`, proposalID))
	return rec, err == nil, map[bool]error{true: nil, false: err}[errors.Is(err, pgx.ErrNoRows)]
}
func (s *PGStore) GetBranchProposal(ctx context.Context, branchID int64) (ProposalRecord, bool, error) {
	if branchID < 0 {
		return ProposalRecord{}, false, newCE("INVALID_REQUEST", "proposal", 0, "", "", "branch_id must be >= 0", "Provide a non-negative branch_id.")
	}
	var rec ProposalRecord
	var found bool
	return rec, found, s.retry0A000(ctx, func(rCtx context.Context) error {
		r, qErr := scanProposalRow(s.pool.QueryRow(rCtx, `SELECT `+proposalCols+` FROM proposals WHERE branch_id=$1`, branchID))
		rec, found = r, qErr == nil
		return map[bool]error{true: nil, false: qErr}[errors.Is(qErr, pgx.ErrNoRows)]
	})
}
func (s *PGStore) TransitionProposal(ctx context.Context, proposalID, nextStatus, lastErrorCode string, policyEvalDigest []byte) (ProposalRecord, error) {
	if !slices.Contains(validProposalStatuses, nextStatus) {
		return ProposalRecord{}, newCE("INVALID_REQUEST", "proposal", 0, "", "", fmt.Sprintf("invalid proposal status %q", nextStatus), "Use a supported proposal status.")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ProposalRecord{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var branchID int64
	if err = tx.QueryRow(ctx, `SELECT branch_id FROM proposals WHERE proposal_id=$1`, proposalID).Scan(&branchID); err != nil {
		return ProposalRecord{}, map[bool]error{true: newCE("INVALID_REQUEST", "proposal", 0, "", "", "proposal not found", "Verify the proposal_id."), false: err}[errors.Is(err, pgx.ErrNoRows)]
	}
	_, bErr := scanBranchRecord(tx.QueryRow(ctx, `SELECT `+branchCols+` FROM branches WHERE branch_id=$1 FOR UPDATE`, branchID))
	cur, cErr := scanProposalRow(tx.QueryRow(ctx, `SELECT `+proposalCols+` FROM proposals WHERE proposal_id=$1 FOR UPDATE`, proposalID))
	if err = firstErr(bErr, cErr); err != nil {
		return ProposalRecord{}, err
	}
	if isTerminalProposalStatus(cur.Status) && cur.Status != nextStatus {
		return cur, newCE("BRANCH_NOT_OPEN", "proposal", 0, "", "", fmt.Sprintf("proposal %s is already terminal (%s)", proposalID, cur.Status), "Open a new branch and proposal.")
	}
	upd, err := scanProposalRow(tx.QueryRow(ctx, `UPDATE proposals SET status=$2,last_error_code=$3,policy_eval_digest=COALESCE($4,policy_eval_digest),updated_at=now() WHERE proposal_id=$1 RETURNING `+proposalCols, proposalID, nextStatus, nullableStr(lastErrorCode), nullableBytes(policyEvalDigest)))
	return upd, firstErr(err, tx.Commit(ctx))
}

// RetryRingStep records a failed attempt in the 16-slot retry_hash_ring and enforces retry limits.
func (s *PGStore) RetryRingStep(ctx context.Context, branchID int64, branchDeltaCanonical []byte, targetBundleID string, policyEvalDigest []byte, failureCode string, isRebase bool) (ProposalRecord, error) {
	if branchID <= 0 {
		return ProposalRecord{}, newCE("INVALID_REQUEST", "retry_hash_ring", 0, "", "", "branch_id must be > 0", "Retry tracking applies only to overlay branches.")
	}
	digest := computeRetryStateDigest(branchDeltaCanonical, targetBundleID, policyEvalDigest)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ProposalRecord{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// Lock hierarchy: branches FOR UPDATE before proposals or retry_hash_ring.
	if _, err = scanBranchRecord(tx.QueryRow(ctx, `SELECT `+branchCols+` FROM branches WHERE branch_id=$1 FOR UPDATE`, branchID)); err != nil {
		return ProposalRecord{}, err
	}
	p, err := scanProposalRow(tx.QueryRow(ctx, `SELECT `+proposalCols+` FROM proposals WHERE branch_id=$1 FOR UPDATE`, branchID))
	if errors.Is(err, pgx.ErrNoRows) {
		return ProposalRecord{}, newCE("INVALID_REQUEST", "retry_hash_ring", 0, "", "", fmt.Sprintf("no proposal found for branch %d", branchID), "Create a proposal before recording retry steps.")
	} else if err != nil {
		return ProposalRecord{}, err
	}
	if p.Status == "expired_retry_limit" {
		return p, newCE("RETRY_LIMIT_EXCEEDED", "retry_hash_ring", 0, "", "", "proposal already reached retry limit", "Open a new branch and proposal.")
	}
	if isTerminalProposalStatus(p.Status) {
		return p, newCE("BRANCH_NOT_OPEN", "retry_hash_ring", 0, "", "", fmt.Sprintf("proposal status %q rejects retries", p.Status), "Open a new branch and proposal.")
	}
	// Probe duplicate digest FIRST so wraparound never throws raw SQLSTATE 23505.
	var existingSlot int16
	if err = tx.QueryRow(ctx, `SELECT slot_idx FROM retry_hash_ring WHERE branch_id=$1 AND state_digest=$2 LIMIT 1`, branchID, digest).Scan(&existingSlot); err == nil {
		return p, newCE("DUPLICATE_FAILED_STATE", "retry_hash_ring", 0, "", "", fmt.Sprintf("state digest already failed in ring slot %d", existingSlot), "Change the branch delta, target schema bundle, or policy inputs before retrying.")
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return ProposalRecord{}, err
	}
	slotIdx, nextCursor := p.RingCursor%retryRingSize, (p.RingCursor%retryRingSize+1)%retryRingSize
	nextRebase, nextVal := p.RebaseAttempts, p.ValidationFailures
	if isRebase {
		nextRebase++
	} else {
		nextVal++
	}
	limitHit, nextStatus, errCode := nextRebase >= maxRebaseAttempts || nextVal >= maxValidationFailures, p.Status, failureCode
	if limitHit {
		nextStatus, errCode = "expired_retry_limit", "RETRY_LIMIT_EXCEEDED"
	}
	ringErr := execTx(ctx, tx, `INSERT INTO retry_hash_ring (branch_id,slot_idx,state_digest,failure_code,target_bundle_id,policy_eval_digest,created_at) VALUES ($1,$2,$3,$4,$5,$6,now()) ON CONFLICT (branch_id,slot_idx) DO UPDATE SET state_digest=EXCLUDED.state_digest,failure_code=EXCLUDED.failure_code,target_bundle_id=EXCLUDED.target_bundle_id,policy_eval_digest=EXCLUDED.policy_eval_digest,created_at=now()`,
		branchID, slotIdx, digest, errCode, targetBundleID, nullableBytes(policyEvalDigest))
	upd, uErr := scanProposalRow(tx.QueryRow(ctx, `UPDATE proposals SET status=$2,rebase_attempts=$3,validation_failures=$4,ring_cursor=$5,last_error_code=$6,policy_eval_digest=COALESCE($7,policy_eval_digest),updated_at=now() WHERE proposal_id=$1 RETURNING `+proposalCols,
		p.ProposalID, nextStatus, nextRebase, nextVal, nextCursor, nullableStr(errCode), nullableBytes(policyEvalDigest)))
	var bErr error
	if limitHit && ringErr == nil && uErr == nil {
		bErr = firstErr(execTx(ctx, tx, `UPDATE branches SET status='expired_retry_limit',pin_state='released',hot_pin_expires_at=NULL WHERE branch_id=$1`, branchID), releaseBranchPoolLeasesTx(ctx, tx, branchID))
	}
	if err = firstErr(ringErr, uErr, bErr, tx.Commit(ctx)); err != nil {
		return ProposalRecord{}, err
	}
	if limitHit {
		return upd, newCE("RETRY_LIMIT_EXCEEDED", "retry_hash_ring", 0, "", "", fmt.Sprintf("retry limit exceeded (rebase=%d/%d, validation=%d/%d)", nextRebase, maxRebaseAttempts, nextVal, maxValidationFailures), "Open a new branch and proposal to continue.")
	}
	return upd, nil
}

// RecordExternalCheck stores an external check bound to a proposal snapshot ID.
func (s *PGStore) RecordExternalCheck(ctx context.Context, check ExternalCheckRecord) (ExternalCheckRecord, error) {
	if len(check.Summary) > maxCheckSummaryBytes || check.ProposalID == "" || check.Name == "" || check.ProducerPrincipal == "" || !slices.Contains(validCheckStatuses, check.Status) {
		return ExternalCheckRecord{}, newCE("INVALID_REQUEST", "external_checks", 0, "", "", "valid proposal_id, name, producer_principal, status, and summary <= 256 bytes are required", "Provide valid external check fields.")
	}
	if check.CheckID == "" {
		u, err := newUUIDv7String()
		if err != nil {
			return ExternalCheckRecord{}, err
		}
		check.CheckID = "chk_" + u
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ExternalCheckRecord{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var branchID, lastSeq int64
	if err = tx.QueryRow(ctx, `SELECT p.branch_id,b.last_snapshot_seq FROM proposals p JOIN branches b ON b.branch_id=p.branch_id WHERE p.proposal_id=$1`, check.ProposalID).Scan(&branchID, &lastSeq); err != nil {
		return ExternalCheckRecord{}, map[bool]error{true: newCE("INVALID_REQUEST", "external_checks", 0, "", "", "proposal not found", "Verify the proposal_id."), false: err}[errors.Is(err, pgx.ErrNoRows)]
	}
	if check.SnapshotID == "" {
		check.SnapshotID = fmt.Sprintf("%d@%d", branchID, lastSeq)
	}
	rec, err := scanExternalCheckRow(tx.QueryRow(ctx, `INSERT INTO external_checks (`+externalCheckCols+`) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,now()) RETURNING `+externalCheckCols, check.CheckID, check.ProposalID, check.SnapshotID, check.ProducerPrincipal, check.Name, check.Status, check.RequiredForMerge, check.Summary, nullableStr(check.ArtifactURI), nullableStr(check.SignedDigest)))
	return rec, firstErr(err, tx.Commit(ctx))
}
func (s *PGStore) ListExternalChecks(ctx context.Context, proposalID string) ([]ExternalCheckRecord, error) {
	var branchID, lastSeq int64
	if err := s.pool.QueryRow(ctx, `SELECT p.branch_id,b.last_snapshot_seq FROM proposals p JOIN branches b ON b.branch_id=p.branch_id WHERE p.proposal_id=$1`, proposalID).Scan(&branchID, &lastSeq); err != nil {
		return nil, map[bool]error{true: newCE("INVALID_REQUEST", "external_checks", 0, "", "", "proposal not found", "Verify the proposal_id."), false: err}[errors.Is(err, pgx.ErrNoRows)]
	}
	curSnapID, out := fmt.Sprintf("%d@%d", branchID, lastSeq), make([]ExternalCheckRecord, 0)
	rows, err := s.pool.Query(ctx, `SELECT `+externalCheckCols+` FROM external_checks WHERE proposal_id=$1 ORDER BY reported_at ASC,check_id ASC`, proposalID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		rec, sErr := scanExternalCheckRow(rows)
		if sErr != nil {
			return nil, sErr
		}
		if rec.SnapshotID != curSnapID {
			rec.Status = "stale"
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// PrepareRevert computes and stages an intended-plane inverse commit onto an isolated branch.
func (s *PGStore) PrepareRevert(ctx context.Context, req RevertRequest) (RevertResult, error) {
	if req.HasRevertForceCap && req.PrincipalType != "human" {
		return RevertResult{}, newCE("FIELD_OWNER_VIOLATION", "revert_force", 0, "", "", "Only human principals may force a conflicting revert.", "Retry without HasRevertForceCap or request human approval.")
	}
	if len(req.RationaleRef) > maxRationaleRefBytes {
		return RevertResult{}, newCE("INVALID_REQUEST", "revert", 0, "", "", "rationale_ref exceeds 512 bytes", "Shorten rationale_ref to 512 bytes or fewer.")
	}
	targetProv, found, err := s.GetProvenance(ctx, req.TargetProvenanceID)
	if err != nil || !found || targetProv.BranchID != 0 {
		return RevertResult{}, firstErr(err, newCE("REVERT_UNAVAILABLE", "revert", 0, "", "", "Target main provenance record not found.", "Provide a committed main provenance_id."))
	}
	invMuts, invEdges, invRels, conflicts, err := s.planRevertDelta(ctx, targetProv, req.SecretFields)
	if err != nil {
		return RevertResult{}, err
	}
	forced := req.PrincipalType == "human" && req.HasRevertForceCap && len(conflicts) > 0
	if len(conflicts) > 0 && !forced {
		return RevertResult{Conflicts: conflicts}, newCE("REVERT_CONFLICT", "revert", 0, "", "", fmt.Sprintf("Revert hit %d conflict(s) on main.", len(conflicts)), "Resolve conflicting fields or have a human principal retry with revert force.")
	}
	if len(invMuts) == 0 && len(invEdges) == 0 && len(invRels) == 0 {
		return RevertResult{BranchID: req.TargetBranchID, Forced: forced}, nil
	}
	branchID, err := s.resolveRevertBranch(ctx, req)
	if err != nil {
		return RevertResult{}, err
	}
	mr, err := s.MergeBranch(ctx, MergeRequest{TargetBranchID: branchID, PrincipalID: req.PrincipalID, PrincipalType: req.PrincipalType, CausalRequestID: "revert:" + req.TargetProvenanceID, RationaleRef: req.RationaleRef, RevertsProvenanceID: req.TargetProvenanceID, DirectEntities: invMuts, DirectDAGEdges: invEdges, DirectRelations: invRels, SecretFields: req.SecretFields})
	if err != nil {
		return RevertResult{}, err
	}
	if mr.HTTPStatus >= 400 {
		return RevertResult{BranchID: branchID, Conflicts: mr.Conflicts, Forced: forced}, newCE(mr.ErrorCode, "revert", 0, "", "", mr.Message, mr.FixHint)
	}
	return RevertResult{BranchID: branchID, SnapshotSeq: mr.SnapshotSeq, SnapshotID: mr.SnapshotID, ProvenanceID: mr.ProvenanceID, InvertedEntities: len(invMuts), Conflicts: conflicts, Forced: forced}, nil
}

// DryRunMerge validates a merge inside a rolled-back transaction without locking branches.
func (s *PGStore) DryRunMerge(ctx context.Context, req MergeRequest) (MergeResult, error) {
	select {
	case s.dryRunSem <- struct{}{}:
		defer func() { <-s.dryRunSem }()
	default:
		return errRes(429, "DRY_RUN_BUSY", "Dry-run concurrency limit reached.", "Retry after active dry-run validations complete."), nil
	}
	if req.TargetBranchID < 0 || req.SourceBranchID < 0 || (req.SourceBranchID > 0 && req.SourceBranchID == req.TargetBranchID) || len(req.IdempotencyKey) > 256 || len(req.RationaleRef) > maxRationaleRefBytes {
		return MergeResult{}, fmt.Errorf("invalid dry-run merge request source=%d target=%d", req.SourceBranchID, req.TargetBranchID)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return MergeResult{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err = firstErr(execTx(ctx, tx, `SET LOCAL statement_timeout = '500ms'`), execTx(ctx, tx, `SET LOCAL lock_timeout = '100ms'`)); err != nil {
		return MergeResult{}, err
	}
	target, err := scanBranchRecord(tx.QueryRow(ctx, `SELECT `+branchCols+` FROM branches WHERE branch_id=$1`, req.TargetBranchID))
	var source BranchRecord
	if err == nil && req.SourceBranchID > 0 {
		source, err = scanBranchRecord(tx.QueryRow(ctx, `SELECT `+branchCols+` FROM branches WHERE branch_id=$1`, req.SourceBranchID))
	}
	if err != nil {
		return mapOrReturnErr(err)
	}
	if res, denied, rErr := checkRevokedPrincipalTx(ctx, tx, req.PrincipalID, req.TokenIssuedAt); rErr != nil || denied {
		return res, rErr
	}
	if req.SourceBranchID == 0 && req.TargetBranchID == 0 && req.PrincipalType == "agent" {
		return errRes(403, "DIRECT_MAIN_WRITE_FORBIDDEN", "Agent principals cannot write directly to main.", "Open an isolated Branch and submit a Mutation Proposal."), nil
	}
	if isTerminalBranchStatus(target.Status) || (req.SourceBranchID > 0 && isTerminalBranchStatus(source.Status)) {
		return errRes(409, "BRANCH_NOT_OPEN", "Branch is no longer open for merge.", "Open a new branch from current main."), nil
	}
	if (req.SourceBranchID > 0 && source.PinnedSchemaBundleID != target.PinnedSchemaBundleID) || (req.ExpectedBundleID != "" && req.ExpectedBundleID != target.PinnedSchemaBundleID) {
		res := errRes(409, "SCHEMA_INCOMPATIBLE", "Source or expected schema bundle does not match target.", "Rebase onto the target schema bundle before merging.")
		if req.SourceBranchID > 0 && source.PinnedSchemaBundleID != target.PinnedSchemaBundleID {
			if dc, cErr := evalSchemaDeltaConflictsTx(ctx, tx, source, target, req.SecretFields); cErr != nil {
				return MergeResult{}, cErr
			} else {
				res.Conflicts = dc
			}
		}
		return res, nil
	}
	if req.ExpectedIntendedSeq != nil && *req.ExpectedIntendedSeq != target.LastIntendedSeq {
		return errRes(409, "STALE_SNAPSHOT", fmt.Sprintf("Expected intended seq %d, target is at %d.", *req.ExpectedIntendedSeq, target.LastIntendedSeq), "Refresh intended state and retry with the current last_intended_seq."), nil
	}
	if req.SourceBranchID > 0 {
		if res, blocked, cErr := checkRequiredExternalChecksTx(ctx, tx, source); cErr != nil || blocked {
			return res, cErr
		}
	}
	entities, edges, rels, kindTables, conflicts, err := loadDryRunDeltaTx(ctx, tx, req, source, target)
	if err != nil {
		return mapOrReturnErr(err)
	}
	if len(conflicts) > 0 {
		res := errRes(409, "MERGE_CONFLICT", fmt.Sprintf("Merge produced %d conflict(s).", len(conflicts)), "Resolve conflicting fields or references and rebase the branch.")
		res.Conflicts = conflicts
		return res, nil
	}
	if req.SourceBranchID > 0 && req.TargetBranchID == 0 {
		if res, preempted, pErr := checkLeasePreemptedTx(ctx, tx, source, target, entities); pErr != nil || preempted {
			return res, pErr
		}
	}
	sortEntitiesAndSlots(entities)
	edges = sortDAGEdges(edges)
	rels = sortRelationEdges(rels)
	newSnapSeq := target.LastSnapshotSeq + 1
	if err = execTx(ctx, tx, `SAVEPOINT dry_run_probe`); err != nil {
		return mapOrReturnErr(err)
	}
	probeErr := applyDryRunWritesTx(ctx, tx, target, newSnapSeq, entities, edges, rels, kindTables, req.SecretFields)
	if rbErr := execTx(ctx, tx, `ROLLBACK TO SAVEPOINT dry_run_probe`); rbErr != nil && probeErr == nil {
		probeErr = rbErr
	}
	if probeErr != nil {
		return mapOrReturnErr(probeErr)
	}
	return MergeResult{HTTPStatus: 200, BranchID: target.BranchID, SnapshotSeq: newSnapSeq, SnapshotID: fmt.Sprintf("%d@%d", target.BranchID, newSnapSeq)}, nil
}

func loadDryRunDeltaTx(ctx context.Context, tx pgx.Tx, req MergeRequest, source, target BranchRecord) ([]EntityMutation, []DAGEdgeWrite, []RelationEdge, map[string]KindTableRecord, []MergeConflict, error) {
	if req.SourceBranchID > 0 {
		return collectAndCheckMergeDeltaTx(ctx, tx, source, target, req.SecretFields)
	}
	entities, eErr := normalizeDirectEntities(req.DirectEntities)
	rels, rErr := validateDirectRelations(req.DirectRelations)
	if err := firstErr(eErr, rErr); err != nil {
		return nil, nil, nil, nil, nil, err
	}
	tables, err := loadKindTablesTx(ctx, tx, entities)
	return entities, sortDAGEdges(req.DirectDAGEdges), sortRelationEdges(rels), tables, nil, err
}
func applyDryRunWritesTx(ctx context.Context, tx pgx.Tx, target BranchRecord, newSnapSeq int64, entities []EntityMutation, edges []DAGEdgeWrite, rels []RelationEdge, kindTables map[string]KindTableRecord, secretFields map[string][]string) error {
	carried, err := prepareEntitiesTx(ctx, tx, target, entities, kindTables, secretFields)
	for _, ent := range entities {
		if err == nil {
			tbl, _ := planeTableAndCols(kindTables[ent.KindID], ent.Plane)
			err = closeEntityPhaseATx(ctx, tx, target.BranchID, newSnapSeq, ent, tbl)
		}
	}
	if err = firstErr(err, closeConstraintSlotsPhaseATx(ctx, tx, target, newSnapSeq, entities, edges)); err != nil {
		return err
	}
	for i, ent := range entities {
		if tbl, cols := planeTableAndCols(kindTables[ent.KindID], ent.Plane); ent.Op != "delete" && err == nil {
			err = insertEntityPhaseBTx(ctx, tx, target.BranchID, newSnapSeq, ent, tbl, cols, carried[i])
		}
	}
	if err = firstErr(err, insertAndProbeConstraintSlotsPhaseBCTx(ctx, tx, target, newSnapSeq, entities, edges)); err == nil && len(rels) > 0 {
		err = stageRelationsAtSeqTx(ctx, tx, target, newSnapSeq, rels)
	}
	return err
}
func mapOrReturnErr(err error) (MergeResult, error) {
	var ce *ConstraintError
	if errors.As(err, &ce) {
		return errRes(422, ce.Code, ce.Message, ce.FixHint), nil
	}
	switch {
	case IsSQLState(err, "23P01"):
		return errRes(422, "CONSTRAINT_VIOLATION", "Dry-run merge hit an exclusion constraint violation.", "Adjust overlapping range values and retry."), nil
	case IsSQLState(err, "23505"):
		return errRes(422, "CONSTRAINT_VIOLATION", "Dry-run merge hit a uniqueness constraint violation.", "Choose distinct key values and retry."), nil
	case IsSQLState(err, "25P02"):
		return errRes(409, "CONSTRAINT_VIOLATION", "Dry-run transaction aborted after a constraint failure.", "Inspect conflicting fields and retry."), nil
	case IsSQLState(err, "40P01"), IsSQLState(err, "55P03"), IsSQLState(err, "57014"):
		return errRes(503, "DRY_RUN_BUSY", "Dry-run timed out or hit a transient deadlock waiting for locks.", "Retry after concurrent work finishes."), nil
	}
	return MergeResult{}, err
}

func captureIntendedDeltaTx(ctx context.Context, tx pgx.Tx, target BranchRecord, entities []EntityMutation, edges []DAGEdgeWrite, rels []RelationEdge, kindTables map[string]KindTableRecord) (intendedDelta, error) {
	var d intendedDelta
	for _, ent := range entities {
		if ent.Plane != "intended" {
			continue
		}
		rec, cell := kindTables[ent.KindID], deltaCell{EntityID: ent.EntityID, KindID: ent.KindID, NamespaceID: ent.NamespaceID, Op: ent.Op, TemplateOriginRef: ent.TemplateOriginRef}
		var preRow map[string]any
		if ent.Op == "update" || ent.Op == "delete" {
			var err error
			if preRow, _, err = queryPlaneRowAtTx(ctx, tx, target.BranchID, target.LastSnapshotSeq, ent.EntityID, rec.SpecTable, rec.SpecColumns); err != nil {
				return intendedDelta{}, err
			}
			baseSeq := map[bool]int64{true: target.BaseSnapshotSeq, false: target.LastSnapshotSeq}[target.BranchID > 0]
			var preOriginRef string
			if err = tx.QueryRow(ctx, `SELECT COALESCE(template_origin_ref, '') FROM entity_index WHERE entity_id=$2::uuid AND ((branch_id=$1 AND sys_range @> $3::bigint) OR (branch_id=0 AND sys_range @> $4::bigint)) ORDER BY branch_id DESC LIMIT 1`, target.BranchID, ent.EntityID, target.LastSnapshotSeq, baseSeq).Scan(&preOriginRef); err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return intendedDelta{}, err
			}
			if preOriginRef != "" {
				cell.TemplateOriginRef = preOriginRef
			}
		}
		switch ent.Op {
		case "create":
			cell.PostFields, cell.PostSlots = cloneUnmaskedMap(ent.Fields), append([]SlotWrite(nil), ent.Slots...)
		case "delete":
			cell.PreFields = cloneUnmaskedMap(preRow)
		case "update":
			preF, postF := make(map[string]any, len(ent.Fields)), make(map[string]any, len(ent.Fields))
			for k, v := range ent.Fields {
				var preV any
				if preRow != nil {
					preV = preRow[k]
				}
				if !valuesEqual(preV, v) {
					preF[k], postF[k] = walkValue(preV, false), walkValue(v, false)
				}
			}
			if len(postF) == 0 && len(ent.Slots) == 0 {
				continue
			}
			cell.PreFields, cell.PostFields, cell.PostSlots = preF, postF, append([]SlotWrite(nil), ent.Slots...)
		}
		d.Cells = append(d.Cells, cell)
	}
	for _, e := range edges {
		d.Edges = append(d.Edges, deltaEdge{Op: e.Op, BindingID: e.BindingID, EdgeID: e.EdgeID, NamespaceID: e.NamespaceID, RelationKind: e.RelationKind, SrcID: e.SrcID, DstID: e.DstID, ScopeValues: append([]UniqueFieldValue(nil), e.ScopeValues...)})
	}
	for _, r := range rels {
		if r.Plane != "intended" {
			continue
		}
		de := deltaEdge{IsRelation: true, Op: r.Op, EdgeID: r.RelationID, NamespaceID: r.NamespaceID, RelationKind: r.RelationKind, Plane: r.Plane, SrcID: r.SrcID, DstID: r.DstID, PostAttrs: cloneUnmaskedMap(r.Attrs)}
		if r.Op == "update" || r.Op == "delete" {
			pre, err := queryRelationAtTx(ctx, tx, target.BranchID, target.LastSnapshotSeq, r.RelationID)
			if err != nil {
				return intendedDelta{}, err
			}
			if pre != nil {
				de.PreKind, de.PreSrcID, de.PreDstID, de.PreAttrs = pre.RelationKind, pre.SrcID, pre.DstID, cloneUnmaskedMap(pre.Attrs)
			}
		}
		d.Edges = append(d.Edges, de)
	}
	return d, nil
}

func insertIntendedDeltaTx(ctx context.Context, tx pgx.Tx, provID string, d intendedDelta) error {
	if len(d.Cells) == 0 && len(d.Edges) == 0 {
		return nil
	}
	cellsRaw, cErr := json.Marshal(append([]deltaCell{}, d.Cells...))
	edgesRaw, eErr := json.Marshal(append([]deltaEdge{}, d.Edges...))
	return firstErr(cErr, eErr, execTx(ctx, tx, `INSERT INTO provenance_deltas (provenance_id,pre_post_cells,pre_post_edges) VALUES ($1,$2::jsonb,$3::jsonb)`, provID, cellsRaw, edgesRaw))
}

func checkRequiredExternalChecksTx(ctx context.Context, tx pgx.Tx, source BranchRecord) (MergeResult, bool, error) {
	expectedSnap := fmt.Sprintf("%d@%d", source.BranchID, source.LastSnapshotSeq)
	var checkID, name, status, snapID string
	err := tx.QueryRow(ctx, `SELECT ec.check_id,ec.name,ec.status,ec.snapshot_id FROM external_checks ec JOIN proposals p ON p.proposal_id=ec.proposal_id WHERE p.branch_id=$1 AND ec.required_for_merge=true AND (ec.status IN ('fail','pending','stale') OR ec.snapshot_id<>$2) ORDER BY ec.reported_at ASC,ec.check_id ASC LIMIT 1`, source.BranchID, expectedSnap).Scan(&checkID, &name, &status, &snapID)
	if errors.Is(err, pgx.ErrNoRows) {
		return MergeResult{}, false, nil
	}
	if err != nil {
		return MergeResult{}, false, err
	}
	effective := status
	if snapID != expectedSnap {
		effective = "stale"
	}
	msg := fmt.Sprintf("Required external check %q is %s for snapshot %s (expected %s).", name, effective, snapID, expectedSnap)
	hint := fmt.Sprintf("Report a passing check %q against snapshot %s before merging.", name, expectedSnap)
	res := errRes(409, "EXTERNAL_CHECK_BLOCKED", msg, hint)
	res.Conflicts = []MergeConflict{{Kind: "external_check_blocked", Field: name, WitnessID: checkID, SourceValue: snapID, TargetValue: expectedSnap, Message: msg, FixHint: hint}}
	return res, true, nil
}

func (s *PGStore) planRevertDelta(ctx context.Context, targetProv ProvenanceRecord, secretFields map[string][]string) ([]EntityMutation, []DAGEdgeWrite, []RelationEdge, []MergeConflict, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return nil, nil, nil, nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var cellsRaw, edgesRaw []byte
	if err = tx.QueryRow(ctx, `SELECT pre_post_cells,pre_post_edges FROM provenance_deltas WHERE provenance_id=$1`, targetProv.ProvenanceID).Scan(&cellsRaw, &edgesRaw); errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil, nil, newCE("REVERT_UNAVAILABLE", "revert", 0, "", "", "No intended-plane revert delta exists for this provenance record.", "Only commits with intended-plane deltas can be reverted.")
	} else if err != nil {
		return nil, nil, nil, nil, err
	}
	var cells []deltaCell
	var edges []deltaEdge
	if err = firstErr(decodeJSONPreserveInts(cellsRaw, &cells), decodeJSONPreserveInts(edgesRaw, &edges)); err != nil {
		return nil, nil, nil, nil, err
	}
	if len(cells) == 0 && len(edges) == 0 {
		return nil, nil, nil, nil, newCE("REVERT_UNAVAILABLE", "revert", 0, "", "", "No intended-plane revert delta exists for this provenance record.", "Only commits with intended-plane deltas can be reverted.")
	}
	mainBranch, bErr := scanBranchRecord(tx.QueryRow(ctx, `SELECT `+branchCols+` FROM branches WHERE branch_id=0`))
	newerTouched, newerLifecycle, nErr := loadNewerMainDeltaFieldsTx(ctx, tx, targetProv.SnapshotSeq)
	synth := make([]EntityMutation, len(cells))
	for i, c := range cells {
		synth[i].KindID = c.KindID
	}
	tables, tErr := loadKindTablesTx(ctx, tx, synth)
	if err = firstErr(bErr, nErr, tErr); err != nil {
		return nil, nil, nil, nil, err
	}
	var muts []EntityMutation
	var conflicts []MergeConflict
	mkC := func(c deltaCell, field string, baseVal, curVal any, msg string) MergeConflict {
		return MergeConflict{Kind: "revert_conflict", EntityID: c.EntityID, KindID: c.KindID, Plane: "intended", Field: field, BaseValue: maskSecretValue(c.KindID, field, baseVal, secretFields), TargetValue: maskSecretValue(c.KindID, field, curVal, secretFields), Message: msg, FixHint: "Inspect subsequent main commits or have a human principal force revert."}
	}
	for _, c := range cells {
		rec := tables[c.KindID]
		cur, _, qErr := queryPlaneRowAtTx(ctx, tx, 0, mainBranch.LastSnapshotSeq, c.EntityID, rec.SpecTable, rec.SpecColumns)
		if qErr != nil {
			return nil, nil, nil, nil, qErr
		}
		ns := map[bool]string{true: c.NamespaceID, false: defaultNamespaceID}[c.NamespaceID != ""]
		switch c.Op {
		case "create":
			if cur == nil {
				continue
			}
			for k, postV := range c.PostFields {
				if !valuesEqual(cur[k], postV) || newerTouched[c.EntityID][k] || newerLifecycle[c.EntityID] {
					conflicts = append(conflicts, mkC(c, k, postV, cur[k], fmt.Sprintf("Field %s changed on main after create.", k)))
				}
			}
			muts = append(muts, EntityMutation{Op: "delete", NamespaceID: ns, KindID: c.KindID, EntityID: c.EntityID, Plane: "intended"})
		case "delete":
			op := "create"
			if cur != nil {
				op = "update"
				maskedCur := make(map[string]any, len(cur))
				for k, v := range cur {
					maskedCur[k] = maskSecretValue(c.KindID, k, v, secretFields)
				}
				conflicts = append(conflicts, mkC(c, "", nil, maskedCur, "Entity was recreated on main after delete."))
			}
			muts = append(muts, EntityMutation{Op: op, NamespaceID: ns, KindID: c.KindID, EntityID: c.EntityID, Plane: "intended", TemplateOriginRef: c.TemplateOriginRef, Fields: cloneUnmaskedMap(c.PreFields)})
		case "update":
			restore := make(map[string]any)
			for k, postV := range c.PostFields {
				preV := c.PreFields[k]
				if cur == nil {
					conflicts, restore[k] = append(conflicts, mkC(c, k, postV, nil, "Entity was deleted on main after update.")), preV
				} else if valuesEqual(cur[k], preV) && !newerLifecycle[c.EntityID] {
					continue
				} else if !valuesEqual(cur[k], postV) || newerTouched[c.EntityID][k] || newerLifecycle[c.EntityID] {
					conflicts, restore[k] = append(conflicts, mkC(c, k, postV, cur[k], fmt.Sprintf("Field %s was modified on main after target commit.", k))), preV
				} else {
					restore[k] = preV
				}
			}
			if len(restore) > 0 {
				op := "update"
				if cur == nil {
					op = "create"
					for k, v := range c.PreFields {
						if _, ok := restore[k]; !ok {
							restore[k] = v
						}
					}
				}
				muts = append(muts, EntityMutation{Op: op, NamespaceID: ns, KindID: c.KindID, EntityID: c.EntityID, Plane: "intended", TemplateOriginRef: c.TemplateOriginRef, Fields: restore})
			}
		}
	}
	invEdges := make([]DAGEdgeWrite, 0, len(edges))
	invRels := make([]RelationEdge, 0)
	for _, e := range edges {
		if !e.IsRelation {
			invEdges = append(invEdges, DAGEdgeWrite{Op: map[bool]string{true: "delete", false: "insert"}[e.Op == "insert"], BindingID: e.BindingID, EdgeID: e.EdgeID, NamespaceID: e.NamespaceID, RelationKind: e.RelationKind, SrcID: e.SrcID, DstID: e.DstID, ScopeValues: e.ScopeValues})
			continue
		}
		ns := map[bool]string{true: e.NamespaceID, false: defaultNamespaceID}[e.NamespaceID != ""]
		curRel, rErr := queryRelationAtTx(ctx, tx, 0, mainBranch.LastSnapshotSeq, e.EdgeID)
		if rErr != nil {
			return nil, nil, nil, nil, rErr
		}
		switch e.Op {
		case "create":
			if curRel == nil {
				continue
			}
			postRel := &RelationEdge{NamespaceID: ns, RelationKind: e.RelationKind, Plane: "intended", SrcID: e.SrcID, DstID: e.DstID, Attrs: e.PostAttrs}
			if !relationRowsEqual(curRel, postRel) {
				conflicts = append(conflicts, MergeConflict{Kind: "revert_conflict", EntityID: e.EdgeID, Plane: "intended", Field: "relation", WitnessID: e.EdgeID, BaseValue: maskRelationWitness(postRel), TargetValue: maskRelationWitness(curRel), Message: "Relation changed on main after create.", FixHint: "Inspect subsequent main commits or have a human principal force revert."})
			}
			invRels = append(invRels, RelationEdge{Op: "delete", RelationID: e.EdgeID, NamespaceID: ns, RelationKind: e.RelationKind, Plane: "intended", SrcID: e.SrcID, DstID: e.DstID})
		case "delete":
			preKind := map[bool]string{true: e.PreKind, false: e.RelationKind}[e.PreKind != ""]
			preSrc := map[bool]string{true: e.PreSrcID, false: e.SrcID}[e.PreSrcID != ""]
			preDst := map[bool]string{true: e.PreDstID, false: e.DstID}[e.PreDstID != ""]
			op := "create"
			if curRel != nil {
				op = "update"
				conflicts = append(conflicts, MergeConflict{Kind: "revert_conflict", EntityID: e.EdgeID, Plane: "intended", Field: "relation", WitnessID: e.EdgeID, TargetValue: maskRelationWitness(curRel), Message: "Relation was recreated on main after delete.", FixHint: "Inspect subsequent main commits or have a human principal force revert."})
			}
			invRels = append(invRels, RelationEdge{Op: op, RelationID: e.EdgeID, NamespaceID: ns, RelationKind: preKind, Plane: "intended", SrcID: preSrc, DstID: preDst, Attrs: cloneUnmaskedMap(e.PreAttrs)})
		case "update":
			preKind := map[bool]string{true: e.PreKind, false: e.RelationKind}[e.PreKind != ""]
			preSrc := map[bool]string{true: e.PreSrcID, false: e.SrcID}[e.PreSrcID != ""]
			preDst := map[bool]string{true: e.PreDstID, false: e.DstID}[e.PreDstID != ""]
			postRel := &RelationEdge{NamespaceID: ns, RelationKind: e.RelationKind, Plane: "intended", SrcID: e.SrcID, DstID: e.DstID, Attrs: e.PostAttrs}
			op := "update"
			if curRel == nil {
				op = "create"
				conflicts = append(conflicts, MergeConflict{Kind: "revert_conflict", EntityID: e.EdgeID, Plane: "intended", Field: "relation", WitnessID: e.EdgeID, BaseValue: maskRelationWitness(postRel), Message: "Relation was deleted on main after update.", FixHint: "Inspect subsequent main commits or have a human principal force revert."})
			} else if !relationRowsEqual(curRel, postRel) {
				conflicts = append(conflicts, MergeConflict{Kind: "revert_conflict", EntityID: e.EdgeID, Plane: "intended", Field: "relation", WitnessID: e.EdgeID, BaseValue: maskRelationWitness(postRel), TargetValue: maskRelationWitness(curRel), Message: "Relation was modified on main after target commit.", FixHint: "Inspect subsequent main commits or have a human principal force revert."})
			}
			invRels = append(invRels, RelationEdge{Op: op, RelationID: e.EdgeID, NamespaceID: ns, RelationKind: preKind, Plane: "intended", SrcID: preSrc, DstID: preDst, Attrs: cloneUnmaskedMap(e.PreAttrs)})
		}
	}
	sort.Slice(conflicts, func(i, j int) bool {
		return conflicts[i].KindID+conflicts[i].EntityID+conflicts[i].Field < conflicts[j].KindID+conflicts[j].EntityID+conflicts[j].Field
	})
	return muts, invEdges, invRels, conflicts, nil
}

func loadNewerMainDeltaFieldsTx(ctx context.Context, tx pgx.Tx, afterSeq int64) (map[string]map[string]bool, map[string]bool, error) {
	rows, err := tx.Query(ctx, `SELECT d.pre_post_cells FROM provenance_deltas d JOIN provenance_records p ON p.provenance_id=d.provenance_id WHERE p.branch_id=0 AND p.snapshot_seq>$1`, afterSeq)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out, lifecycle := make(map[string]map[string]bool), make(map[string]bool)
	for rows.Next() {
		var raw []byte
		var cells []deltaCell
		if err = firstErr(rows.Scan(&raw), decodeJSONPreserveInts(raw, &cells)); err != nil {
			return nil, nil, err
		}
		for _, c := range cells {
			if out[c.EntityID] == nil {
				out[c.EntityID] = make(map[string]bool)
			}
			for k := range c.PreFields {
				out[c.EntityID][k] = true
			}
			for k := range c.PostFields {
				out[c.EntityID][k] = true
			}
			if c.Op == "delete" || c.Op == "create" {
				lifecycle[c.EntityID] = true
			}
		}
	}
	return out, lifecycle, rows.Err()
}

func (s *PGStore) resolveRevertBranch(ctx context.Context, req RevertRequest) (int64, error) {
	if req.TargetBranchID > 0 {
		b, err := s.GetBranch(ctx, req.TargetBranchID)
		if err != nil || isTerminalBranchStatus(b.Status) {
			return 0, firstErr(err, newCE("BRANCH_NOT_OPEN", "revert", 0, "", "", fmt.Sprintf("Branch %d status %q rejects revert staging.", b.BranchID, b.Status), "Open a new branch."))
		}
		return b.BranchID, nil
	}
	baseName, lastErr := map[bool]string{true: req.BranchName, false: "b/revert-" + strings.TrimPrefix(req.TargetProvenanceID, "prov_")}[req.BranchName != ""], error(nil)
	for i := 0; i < maxBranchAllocAttempts; i++ {
		id, err := randomBranchID52()
		if err != nil {
			return 0, err
		}
		name := map[bool]string{true: fmt.Sprintf("%s-%x", baseName, id&0xffff), false: baseName}[i > 0 && req.BranchName == ""]
		if _, err = s.CreateBranch(ctx, BranchSpec{BranchID: id, Name: name, ParentBranchID: 0}); err == nil {
			return id, nil
		} else if lastErr = err; !IsSQLState(err, "23505") {
			return 0, err
		}
	}
	return 0, lastErr
}

func randomBranchID52() (int64, error) {
	var b [8]byte
	_, err := rand.Read(b[:])
	return int64((binary.BigEndian.Uint64(b[:]) & ((uint64(1) << 52) - 1)) | 1), err
}
func computeRetryStateDigest(delta []byte, bundleID string, policyDigest []byte) []byte {
	h, lenBuf := sha256.New(), [8]byte{}
	for _, part := range [][]byte{delta, []byte(bundleID), policyDigest} {
		binary.BigEndian.PutUint64(lenBuf[:], uint64(len(part)))
		h.Write(lenBuf[:])
		h.Write(part)
	}
	return h.Sum(nil)
}
func isTerminalProposalStatus(s string) bool {
	return s == "merged" || s == "aborted" || s == "expired" || s == "expired_retry_limit"
}
func nullableStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
func nullableBytes(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	return b
}
func cloneUnmaskedMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = walkValue(v, false)
	}
	return out
}
func decodeJSONPreserveInts(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if cells, ok := dst.(*[]deltaCell); ok {
		for i := range *cells {
			(*cells)[i].PreFields, (*cells)[i].PostFields = normalizeNumberMap((*cells)[i].PreFields), normalizeNumberMap((*cells)[i].PostFields)
		}
	} else if edges, ok := dst.(*[]deltaEdge); ok {
		for i := range *edges {
			(*edges)[i].PreAttrs, (*edges)[i].PostAttrs = normalizeNumberMap((*edges)[i].PreAttrs), normalizeNumberMap((*edges)[i].PostAttrs)
		}
	}
	return nil
}
func normalizeNumberMap(m map[string]any) map[string]any {
	for k, v := range m {
		if n, ok := v.(json.Number); ok {
			if i, err := n.Int64(); err == nil {
				m[k] = i
			} else if f, err := n.Float64(); err == nil {
				m[k] = f
			}
		} else if sub, ok := v.(map[string]any); ok {
			m[k] = normalizeNumberMap(sub)
		}
	}
	return m
}
func scanProposalRow(row pgx.Row) (ProposalRecord, error) {
	var r ProposalRecord
	var lastErr, ratRef *string
	err := row.Scan(&r.ProposalID, &r.BranchID, &r.Status, &r.BaseSnapshotSeq, &r.TargetSchemaBundleID, &r.PrincipalID, &r.PrincipalType, &r.RebaseAttempts, &r.ValidationFailures, &r.RingCursor, &lastErr, &r.PolicyEvalDigest, &ratRef, &r.CreatedAt, &r.UpdatedAt)
	if lastErr != nil {
		r.LastErrorCode = *lastErr
	}
	if ratRef != nil {
		r.RationaleRef = *ratRef
	}
	return r, err
}
func scanExternalCheckRow(row pgx.Row) (ExternalCheckRecord, error) {
	var r ExternalCheckRecord
	var uri, dig *string
	err := row.Scan(&r.CheckID, &r.ProposalID, &r.SnapshotID, &r.ProducerPrincipal, &r.Name, &r.Status, &r.RequiredForMerge, &r.Summary, &uri, &dig, &r.ReportedAt)
	if uri != nil {
		r.ArtifactURI = *uri
	}
	if dig != nil {
		r.SignedDigest = *dig
	}
	return r, err
}
