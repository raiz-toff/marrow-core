package mcp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/ownership"
)

const maxHotPinTTLSeconds, maxBranchAllocAttempts, maxWitnesses, defaultNS = 21600, 5, 5, "00000000-0000-0000-0000-000000000000"

func (s *Server) loadAuthorizedBranch(ctx context.Context, cap auth.Capability, id int64) (kernel.BranchRecord, *toolErr) {
	if id == 0 {
		return kernel.BranchRecord{}, &toolErr{Code: "DIRECT_MAIN_WRITE_FORBIDDEN", Message: "Direct writes to main (branch_id=0) are forbidden.", FixHint: "Open a branch with branch.open and submit via proposal.submit."}
	}
	if id < 0 {
		return kernel.BranchRecord{}, invalidReqErr("branch_id must be > 0.")
	}
	b, err := s.store.GetBranch(ctx, id)
	if err != nil {
		return kernel.BranchRecord{}, kernelToToolErr(err)
	}
	if !cap.AllowsBranch(b.Name, b.BranchID) {
		return kernel.BranchRecord{}, &toolErr{Code: "FIELD_OWNER_VIOLATION", Message: "Capability does not allow accessing this branch.", FixHint: "Request a capability scoped to this branch."}
	}
	return b, nil
}

func (s *Server) toolBranchOpen(ctx context.Context, cap auth.Capability, raw json.RawMessage) (map[string]any, *toolErr) {
	var a struct {
		Name             string `json:"name"`
		ParentBranchID   int64  `json:"parent_branch_id"`
		HotPinTTLSeconds int    `json:"hot_pin_ttl_seconds"`
		CreateProposal   bool   `json:"create_proposal"`
		RationaleRef     string `json:"rationale_ref"`
	}
	if decodeStrictJSON(raw, &a) != nil || a.Name == "" || a.ParentBranchID < 0 || a.HotPinTTLSeconds < 0 || a.HotPinTTLSeconds > maxHotPinTTLSeconds {
		return nil, invalidReqErr("branch.open requires name, parent_branch_id >= 0, and hot_pin_ttl_seconds <= 21600.")
	}
	if !cap.AllowsBranch(a.Name, -1) {
		return nil, &toolErr{Code: "FIELD_OWNER_VIOLATION", Message: "Capability does not allow opening this branch.", FixHint: "Request a capability scoped to this branch name."}
	}
	var b kernel.BranchRecord
	var err error
	for i := 0; i < maxBranchAllocAttempts; i++ {
		var buf [8]byte
		if _, err = rand.Read(buf[:]); err != nil {
			return nil, kernelToToolErr(err)
		}
		id := int64((binary.BigEndian.Uint64(buf[:]) & ((uint64(1) << 52) - 1)) | 1)
		if b, err = s.store.CreateBranch(ctx, kernel.BranchSpec{BranchID: id, Name: a.Name, ParentBranchID: a.ParentBranchID, HotPinTTL: time.Duration(a.HotPinTTLSeconds) * time.Second}); err == nil || !kernel.IsSQLState(err, "23505") {
			break
		}
	}
	if err != nil {
		return nil, kernelToToolErr(err)
	}
	resp := map[string]any{"branch_id": b.BranchID, "name": b.Name, "base_snapshot_seq": b.BaseSnapshotSeq, "snapshot_id": fmt.Sprintf("%d@%d", b.BranchID, b.LastSnapshotSeq), "pinned_schema_bundle_id": b.PinnedSchemaBundleID, "status": b.Status, "pin_state": b.PinState}
	if a.CreateProposal {
		p, pErr := s.store.CreateProposal(ctx, kernel.ProposalRecord{BranchID: b.BranchID, PrincipalID: cap.PrincipalID, PrincipalType: cap.PrincipalType, RationaleRef: a.RationaleRef})
		if pErr != nil {
			return nil, kernelToToolErr(pErr)
		}
		resp["proposal_id"], resp["proposal_status"] = p.ProposalID, p.Status
	}
	return resp, nil
}

func (s *Server) toolBranchPatch(ctx context.Context, cap auth.Capability, raw json.RawMessage) (map[string]any, *toolErr) {
	var a struct {
		BranchID        int64                   `json:"branch_id"`
		CommitPlane     string                  `json:"commit_plane"`
		BatchMode       string                  `json:"batch_mode"`
		DryRun          bool                    `json:"dry_run"`
		CausalRequestID string                  `json:"causal_request_id"`
		Entities        []kernel.EntityMutation `json:"entities"`
		Relations       []kernel.RelationEdge   `json:"relations"`
		PoolAllocations []struct {
			BindingID      int64                     `json:"binding_id"`
			NamespaceID    string                    `json:"namespace_id"`
			SupernetCIDR   string                    `json:"supernet_cidr"`
			ScopeValues    []kernel.UniqueFieldValue `json:"scope_values"`
			PrefixLen      int                       `json:"prefix_len"`
			RangeKind      string                    `json:"range_kind"`
			PoolMin        int64                     `json:"pool_min"`
			PoolMax        int64                     `json:"pool_max"`
			SpanSize       int64                     `json:"span_size"`
			TTLSeconds     int                       `json:"ttl_seconds"`
			TargetEntityID string                    `json:"target_entity_id"`
			TargetField    string                    `json:"target_field"`
		} `json:"pool_allocations"`
	}
	if decodeStrictJSON(raw, &a) != nil {
		return nil, invalidReqErr("Invalid branch.patch arguments.")
	}
	if _, te := s.loadAuthorizedBranch(ctx, cap, a.BranchID); te != nil {
		return nil, te
	}
	mode, plane := firstNonEmpty(a.BatchMode, "strict_atomic"), firstNonEmpty(a.CommitPlane, "intended")
	if len(a.Relations) > 0 {
		if !cap.AllowsPlane(plane) {
			return nil, &toolErr{Code: "FIELD_OWNER_VIOLATION", Message: "Capability does not allow writing relations on this plane.", FixHint: "Request a capability permitting this plane."}
		}
		for i := range a.Relations {
			a.Relations[i].NamespaceID = firstNonEmpty(a.Relations[i].NamespaceID, defaultNS)
			if !cap.AllowsNamespace(a.Relations[i].NamespaceID) {
				return nil, &toolErr{Code: "FIELD_OWNER_VIOLATION", Message: "Capability does not allow writing relations in this namespace.", FixHint: "Request a capability permitting this namespace."}
			}
			relPlane := firstNonEmpty(a.Relations[i].Plane, plane)
			if !cap.AllowsPlane(relPlane) {
				return nil, &toolErr{Code: "FIELD_OWNER_VIOLATION", Message: "Capability does not allow writing relations on this plane.", FixHint: "Request a capability permitting this plane."}
			}
		}
	}
	for i := range a.Entities {
		a.Entities[i].NamespaceID = firstNonEmpty(a.Entities[i].NamespaceID, defaultNS)
	}
	var leases []kernel.PoolLease
	committed := false
	defer func() {
		if !committed {
			for _, l := range leases {
				_ = s.store.ReleasePoolLease(context.WithoutCancel(ctx), a.BranchID, l.LeaseID)
			}
		}
	}()
	if !a.DryRun {
		if allowed, retryAfter := s.rateLimiter.Allow(cap.PrincipalID, cap.MaxMutationsPerMinute, len(a.Entities)+len(a.Relations), s.now()); !allowed {
			return nil, &toolErr{Code: "RATE_LIMIT_EXCEEDED", Message: fmt.Sprintf("Principal exceeded max_mutations_per_minute; retry after %s.", retryAfter.Round(time.Second)), FixHint: "Wait before submitting more mutations.", Retryable: true}
		}
		for _, pa := range a.PoolAllocations {
			l, err := s.store.AllocateFromPool(ctx, kernel.PoolAllocRequest{BranchID: a.BranchID, BindingID: pa.BindingID, NamespaceID: pa.NamespaceID, SupernetCIDR: pa.SupernetCIDR, ScopeValues: pa.ScopeValues, PrefixLen: pa.PrefixLen, RangeKind: pa.RangeKind, PoolMin: pa.PoolMin, PoolMax: pa.PoolMax, SpanSize: pa.SpanSize, TTL: time.Duration(pa.TTLSeconds) * time.Second})
			if err != nil {
				return nil, kernelToToolErr(err)
			}
			leases = append(leases, l)
			for i := range a.Entities {
				if pa.TargetEntityID != "" && pa.TargetField != "" && a.Entities[i].EntityID == pa.TargetEntityID {
					if a.Entities[i].Fields == nil {
						a.Entities[i].Fields = map[string]any{}
					}
					a.Entities[i].Fields[pa.TargetField] = firstNonEmpty(l.LeasedCIDR, l.LeasedRange)
				}
			}
		}
	}
	owners, oErr := s.loadAllManagedOwners(ctx, a.Entities)
	if oErr != nil {
		return nil, kernelToToolErr(oErr)
	}
	dec, eErr := ownership.EvaluateBatch(cap, mode, a.Entities, s.fieldRules, owners, nil)
	if eErr != nil {
		return nil, invalidReqErr(eErr.Error())
	}
	if len(dec.Rejected) > 0 && (mode == "strict_atomic" || len(dec.Accepted) == 0) {
		return nil, ownershipToToolErr(dec.Rejected)
	}
	if a.DryRun {
		mr, err := s.store.DryRunMerge(ctx, kernel.MergeRequest{TargetBranchID: a.BranchID, PrincipalID: cap.PrincipalID, PrincipalType: cap.PrincipalType, CausalRequestID: a.CausalRequestID, TokenIssuedAt: cap.IssuedAt, DirectEntities: dec.Accepted, SecretFields: s.secretFields})
		if err != nil {
			return nil, kernelToToolErr(err)
		}
		if mr.HTTPStatus >= 400 {
			return nil, mergeResultToToolErr(mr, cap, s.secretFields, s.fieldSensitivities)
		}
		return map[string]any{"dry_run": true, "branch_id": mr.BranchID, "snapshot_id": mr.SnapshotID, "accepted_count": len(dec.Accepted), "rejected_count": len(dec.Rejected)}, nil
	}
	resp := map[string]any{"branch_id": a.BranchID, "accepted_count": len(dec.Accepted), "rejected_count": len(dec.Rejected), "pool_leases": leases}
	if len(dec.Rejected) > 0 {
		resp["rejected"] = formatRejectedFields(dec.Rejected)
	}
	if len(dec.Accepted) > 0 {
		rec, err := s.store.CommitMutation(ctx, kernel.MutationBatch{BranchID: a.BranchID, CommitPlane: plane, PrincipalID: cap.PrincipalID, PrincipalType: cap.PrincipalType, CausalRequestID: a.CausalRequestID, Entities: dec.Accepted, SecretFields: s.secretFields})
		if err != nil {
			return nil, kernelToToolErr(err)
		}
		resp["snapshot_id"], resp["snapshot_seq"], resp["provenance_id"] = rec.SnapshotID, rec.SnapshotSeq, rec.ProvenanceID
	}
	if len(a.Relations) > 0 {
		relSeq, err := s.store.StageRelations(ctx, a.BranchID, plane, a.Relations)
		if err != nil {
			return nil, kernelToToolErr(err)
		}
		resp["relations_snapshot_seq"] = relSeq
	}
	committed = true
	return resp, nil
}

func (s *Server) toolBranchDiff(ctx context.Context, cap auth.Capability, raw json.RawMessage) (map[string]any, *toolErr) {
	var a struct {
		budgetArgs
		SourceBranchID int64 `json:"source_branch_id"`
		TargetBranchID int64 `json:"target_branch_id"`
	}
	if decodeStrictJSON(raw, &a) != nil || a.SourceBranchID <= 0 || a.TargetBranchID < 0 {
		return nil, invalidReqErr("branch.diff requires positive source_branch_id.")
	}
	if te := s.checkReadBranch(ctx, cap, a.SourceBranchID); te != nil {
		return nil, te
	}
	if te := s.checkReadBranch(ctx, cap, a.TargetBranchID); te != nil {
		return nil, te
	}
	diff, err := s.store.DiffBranch(ctx, a.SourceBranchID, a.TargetBranchID, s.secretFields)
	if err != nil {
		return nil, kernelToToolErr(err)
	}
	maxF, st, truncF, muts := clampBound(a.MaxFieldBytes, maxFieldBytesCap), shouldStripUntrusted(cap, a.IncludeUntrustedText), []string(nil), []map[string]any{}
	for _, m := range diff.Mutations {
		if !cap.AllowsPlane(m.Plane) || !ownership.AllowsReadScope(cap, m.KindID) {
			continue
		}
		if !cap.AllowsNamespace(firstNonEmpty(m.NamespaceID, defaultNS)) {
			continue
		}
		scoped := ownership.FilterReadMap(cap, m.KindID, m.Fields)
		fields, red := redactMapWithPolicy(scoped, m.KindID, m.Plane == "observed" && st, redactPolicy{secrets: s.secretFields, sens: s.fieldSensitivities, cap: cap}, maxF, &truncF)
		item := map[string]any{"op": m.Op, "kind_id": m.KindID, "entity_id": m.EntityID, "plane": m.Plane, "fields": fields}
		if m.TemplateOriginRef != "" {
			item["template_origin_ref"] = m.TemplateOriginRef
		}
		if m.Plane == "observed" {
			markUntrusted(item, red)
		}
		muts = append(muts, item)
	}
	cf, tw := formatConflicts(filterVisibleConflicts(diff.Conflicts, cap), cap, a.IncludeUntrustedText, s.secretFields, maxF, &truncF, s.fieldSensitivities)
	return finishBudget(map[string]any{"source_branch_id": diff.SourceBranchID, "target_branch_id": diff.TargetBranchID, "base_snapshot_seq": diff.BaseSnapshotSeq, "source_snapshot_seq": diff.SourceSnapshotSeq, "target_snapshot_seq": diff.TargetSnapshotSeq, "mutations": muts, "conflicts": cf, "truncated_witnesses": tw}, truncF, a.MaxBytes, "mutations"), nil
}

func (s *Server) toolBranchRebasePreview(ctx context.Context, cap auth.Capability, raw json.RawMessage) (map[string]any, *toolErr) {
	var a struct {
		budgetArgs
		BranchID       int64 `json:"branch_id"`
		TargetBranchID int64 `json:"target_branch_id"`
	}
	if decodeStrictJSON(raw, &a) != nil || a.BranchID <= 0 || a.TargetBranchID < 0 {
		return nil, invalidReqErr("branch.rebase_preview requires positive branch_id.")
	}
	if te := s.checkReadBranch(ctx, cap, a.BranchID); te != nil {
		return nil, te
	}
	if te := s.checkReadBranch(ctx, cap, a.TargetBranchID); te != nil {
		return nil, te
	}
	mr, err := s.store.DryRunMerge(ctx, kernel.MergeRequest{SourceBranchID: a.BranchID, TargetBranchID: a.TargetBranchID, PrincipalID: cap.PrincipalID, PrincipalType: cap.PrincipalType, TokenIssuedAt: cap.IssuedAt, SecretFields: s.secretFields})
	if err != nil {
		return nil, kernelToToolErr(err)
	}
	var truncF []string
	cf, tw := formatConflicts(filterVisibleConflicts(mr.Conflicts, cap), cap, a.IncludeUntrustedText, s.secretFields, clampBound(a.MaxFieldBytes, maxFieldBytesCap), &truncF, s.fieldSensitivities)
	return finishBudget(map[string]any{"branch_id": a.BranchID, "target_branch_id": a.TargetBranchID, "would_succeed": mr.HTTPStatus < 400, "status_code": mr.ErrorCode, "message": redactLogString(mr.Message), "fix_hint": redactLogString(mr.FixHint), "conflicts": cf, "truncated_witnesses": tw}, truncF, a.MaxBytes, "conflicts"), nil
}

func (s *Server) toolRebaseBranch(ctx context.Context, cap auth.Capability, raw json.RawMessage) (map[string]any, *toolErr) {
	var a struct {
		BranchID       int64 `json:"branch_id"`
		TargetBranchID int64 `json:"target_branch_id"`
	}
	if decodeStrictJSON(raw, &a) != nil || a.TargetBranchID != 0 {
		return nil, invalidReqErr("rebase_branch only supports target_branch_id=0 (main).")
	}
	src, te := s.loadAuthorizedBranch(ctx, cap, a.BranchID)
	if te != nil {
		return nil, te
	}
	b, err := s.store.RebaseBranch(ctx, a.BranchID, cap.PrincipalID, cap.IssuedAt)
	if err != nil {
		te = kernelToToolErr(err)
		if te.Code != "UNAUTHENTICATED" && te.Code != "TOKEN_REVOKED" && te.Code != "INVALID_REQUEST" {
			tgt, _ := s.store.GetBranch(ctx, 0)
			if rErr := s.stepRetryRing(ctx, a.BranchID, canonicalDeltaBytes(a.BranchID, src.LastSnapshotSeq, nil), tgt.PinnedSchemaBundleID, nil, te.Code, true); rErr != nil {
				return nil, rErr
			}
		}
		return nil, te
	}
	return map[string]any{"branch_id": b.BranchID, "base_snapshot_seq": b.BaseSnapshotSeq, "pinned_schema_bundle_id": b.PinnedSchemaBundleID, "status": b.Status, "pin_state": b.PinState}, nil
}

func (s *Server) toolBranchAbort(ctx context.Context, cap auth.Capability, raw json.RawMessage) (map[string]any, *toolErr) {
	var a struct {
		BranchID int64 `json:"branch_id"`
	}
	if decodeStrictJSON(raw, &a) != nil {
		return nil, invalidReqErr("Invalid branch.abort arguments.")
	}
	if _, te := s.loadAuthorizedBranch(ctx, cap, a.BranchID); te != nil {
		return nil, te
	}
	b, err := s.store.AbortBranch(ctx, a.BranchID, cap.PrincipalID, cap.IssuedAt)
	if err != nil {
		return nil, kernelToToolErr(err)
	}
	return map[string]any{"branch_id": b.BranchID, "status": b.Status, "pin_state": b.PinState}, nil
}

func (s *Server) toolProposalSubmit(ctx context.Context, cap auth.Capability, raw json.RawMessage) (map[string]any, *toolErr) {
	var a struct {
		BranchID            int64  `json:"branch_id"`
		TargetBranchID      int64  `json:"target_branch_id"`
		ProposalID          string `json:"proposal_id"`
		ExpectedBundleID    string `json:"expected_bundle_id"`
		ExpectedIntendedSeq *int64 `json:"expected_intended_seq"`
		IdempotencyKey      string `json:"idempotency_key"`
		CausalRequestID     string `json:"causal_request_id"`
		RationaleRef        string `json:"rationale_ref"`
		MaxEntitiesTouched  int    `json:"max_entities_touched"`
		MaxRelationsDeleted int    `json:"max_relations_deleted"`
	}
	if decodeStrictJSON(raw, &a) != nil || a.TargetBranchID < 0 || a.MaxEntitiesTouched < 0 || a.MaxRelationsDeleted < 0 {
		return nil, invalidReqErr("proposal.submit requires positive branch_id and non-negative limits.")
	}
	src, te := s.loadAuthorizedBranch(ctx, cap, a.BranchID)
	if te != nil {
		return nil, te
	}
	tgt, tErr := s.store.GetBranch(ctx, a.TargetBranchID)
	if tErr != nil {
		return nil, kernelToToolErr(tErr)
	}
	if a.TargetBranchID > 0 {
		if !cap.AllowsBranch(tgt.Name, tgt.BranchID) {
			return nil, &toolErr{Code: "FIELD_OWNER_VIOLATION", Message: "Capability does not allow targeting this branch.", FixHint: "Request a capability scoped to the target branch."}
		}
	} else if cap.PrincipalType != "agent" && !cap.AllowsBranch("main", 0) {
		return nil, &toolErr{Code: "FIELD_OWNER_VIOLATION", Message: "Capability does not allow targeting branch main.", FixHint: "Request a capability scoped to branch main."}
	}
	diff, dErr := s.store.DiffBranch(ctx, a.BranchID, a.TargetBranchID, s.secretFields)
	if dErr != nil {
		return nil, kernelToToolErr(dErr)
	}
	delta := canonicalDeltaBytes(a.BranchID, src.LastSnapshotSeq, diff.Mutations)
	fail := func(code string, dig []byte, te *toolErr) *toolErr {
		if rErr := s.stepRetryRing(ctx, a.BranchID, delta, tgt.PinnedSchemaBundleID, dig, code, false); rErr != nil {
			return rErr
		}
		return te
	}
	delEdges := 0
	for _, e := range diff.DAGEdges {
		if e.Op == "delete" {
			delEdges++
		}
	}
	if (a.MaxEntitiesTouched > 0 && len(diff.Mutations) > a.MaxEntitiesTouched) || (a.MaxRelationsDeleted > 0 && delEdges > a.MaxRelationsDeleted) {
		return nil, fail("CONSTRAINT_BUDGET_EXCEEDED", nil, &toolErr{Code: "CONSTRAINT_BUDGET_EXCEEDED", Message: "Proposal exceeds blast-radius limits.", FixHint: "Split into smaller proposals."})
	}
	if len(diff.Mutations) > 0 {
		owners, err := s.loadAllManagedOwners(ctx, diff.Mutations)
		if err != nil {
			return nil, kernelToToolErr(err)
		}
		dec, err := ownership.EvaluateBatch(cap, "strict_atomic", diff.Mutations, s.fieldRules, owners, nil)
		if err != nil {
			return nil, invalidReqErr(err.Error())
		}
		if len(dec.Rejected) > 0 {
			return nil, fail("FIELD_OWNER_VIOLATION", nil, ownershipToToolErr(dec.Rejected))
		}
	}
	mrReq := kernel.MergeRequest{SourceBranchID: a.BranchID, TargetBranchID: a.TargetBranchID, ExpectedBundleID: a.ExpectedBundleID, ExpectedIntendedSeq: a.ExpectedIntendedSeq, PrincipalID: cap.PrincipalID, PrincipalType: cap.PrincipalType, CapabilityID: cap.TokenID, CausalRequestID: a.CausalRequestID, ProposalID: a.ProposalID, IdempotencyKey: a.IdempotencyKey, RationaleRef: a.RationaleRef, TokenIssuedAt: cap.IssuedAt, SecretFields: s.secretFields}
	if dry, err := s.store.DryRunMerge(ctx, mrReq); err != nil {
		return nil, kernelToToolErr(err)
	} else if dry.HTTPStatus >= 400 {
		te := mergeResultToToolErr(dry, cap, s.secretFields, s.fieldSensitivities)
		if dry.ErrorCode == "DRY_RUN_BUSY" {
			return nil, te
		}
		return nil, fail(dry.ErrorCode, nil, te)
	}
	propEnts := make([]map[string]any, 0, len(diff.Mutations))
	for _, m := range diff.Mutations {
		propEnts = append(propEnts, projectProposedMutation(ctx, s.store, a.BranchID, src.LastSnapshotSeq, m))
	}
	pol := evaluatePolicySafe(ctx, s.policy, PolicyInput{PrincipalID: cap.PrincipalID, PrincipalType: cap.PrincipalType, CapabilityID: cap.TokenID, BranchID: a.BranchID, ProposalID: a.ProposalID, TargetSchemaBundleID: tgt.PinnedSchemaBundleID, SnapshotSeq: src.LastSnapshotSeq, Mutations: diff.Mutations, ProposedEntities: propEnts})
	mrReq.PolicyEvalDigest = pol.PolicyEvalDigest
	if pol.Verdict == verdictDeny {
		if a.ProposalID != "" {
			_, _ = s.store.TransitionProposal(ctx, a.ProposalID, "rejected_policy", pol.Code, pol.PolicyEvalDigest)
		}
		return nil, fail(pol.Code, pol.PolicyEvalDigest, &toolErr{Code: pol.Code, Message: pol.Message, FixHint: pol.FixHint, Witness: pol.Witness})
	}
	if pol.Verdict == verdictRequireHuman {
		existing, found, gErr := s.store.GetBranchProposal(ctx, a.BranchID)
		if gErr != nil {
			return nil, kernelToToolErr(gErr)
		}
		var prop kernel.ProposalRecord
		var pErr error
		if !found {
			prop, pErr = s.store.CreateProposal(ctx, kernel.ProposalRecord{
				ProposalID:           a.ProposalID,
				BranchID:             a.BranchID,
				Status:               "pending_human_approval",
				BaseSnapshotSeq:      src.BaseSnapshotSeq,
				TargetSchemaBundleID: tgt.PinnedSchemaBundleID,
				PrincipalID:          cap.PrincipalID,
				PrincipalType:        cap.PrincipalType,
				PolicyEvalDigest:     pol.PolicyEvalDigest,
				RationaleRef:         a.RationaleRef,
			})
			if pErr != nil && strings.Contains(pErr.Error(), "proposal already exists") {
				existing, found, gErr = s.store.GetBranchProposal(ctx, a.BranchID)
				if gErr != nil {
					return nil, kernelToToolErr(gErr)
				}
			}
		}
		if found {
			if a.ProposalID != "" && existing.ProposalID != a.ProposalID {
				return nil, &toolErr{Code: "INVALID_REQUEST", Message: "Supplied proposal_id does not belong to branch_id.", FixHint: "Pass the branch's proposal_id or omit proposal_id."}
			}
			prop, pErr = s.store.TransitionProposal(ctx, existing.ProposalID, "pending_human_approval", "", pol.PolicyEvalDigest)
		}
		if pErr != nil {
			return nil, kernelToToolErr(pErr)
		}
		return map[string]any{"status": "pending_human_approval", "verdict": verdictRequireHuman, "rule_id": pol.RuleID, "branch_id": a.BranchID, "proposal_id": prop.ProposalID, "policy_eval_digest": hex.EncodeToString(pol.PolicyEvalDigest)}, nil
	}
	var truncF []string
	var checks []map[string]any
	if a.ProposalID != "" {
		rawCh, err := s.store.ListExternalChecks(ctx, a.ProposalID)
		if err != nil {
			return nil, kernelToToolErr(err)
		}
		for _, ch := range rawCh {
			sum, red := redactUntrustedText(ch.Summary, "external_checks.summary", cap, false, maxFieldBytesCap, &truncF, false)
			checks = append(checks, map[string]any{"check_id": ch.CheckID, "name": ch.Name, "status": ch.Status, "required_for_merge": ch.RequiredForMerge, "summary": sum, "untrusted_redacted": red})
		}
	}
	mr, err := s.store.MergeBranch(ctx, mrReq)
	if err != nil {
		return nil, kernelToToolErr(err)
	}
	if mr.HTTPStatus >= 400 {
		te := mergeResultToToolErr(mr, cap, s.secretFields, s.fieldSensitivities)
		if mr.ErrorCode == "IDEMPOTENCY_KEY_REUSED" || mr.ErrorCode == "DRY_RUN_BUSY" {
			return nil, te
		}
		return nil, fail(mr.ErrorCode, pol.PolicyEvalDigest, te)
	}
	rat, _ := redactUntrustedText(a.RationaleRef, "rationale_ref", cap, false, maxFieldBytesCap, &truncF, true)
	return map[string]any{"status": "merged", "verdict": verdictAllow, "replayed": mr.Replayed, "branch_id": mr.BranchID, "snapshot_id": mr.SnapshotID, "snapshot_seq": mr.SnapshotSeq, "provenance_id": mr.ProvenanceID, "policy_eval_digest": hex.EncodeToString(pol.PolicyEvalDigest), "rationale_ref": rat, "external_checks": checks}, nil
}

func (s *Server) toolProposalRevert(ctx context.Context, cap auth.Capability, raw json.RawMessage) (map[string]any, *toolErr) {
	var a struct {
		ProvenanceID   string `json:"provenance_id"`
		BranchName     string `json:"branch_name"`
		TargetBranchID int64  `json:"target_branch_id"`
		ForcePreImage  bool   `json:"force_pre_image"`
		RationaleRef   string `json:"rationale_ref"`
	}
	if decodeStrictJSON(raw, &a) != nil || a.ProvenanceID == "" {
		return nil, invalidReqErr("proposal.revert requires provenance_id.")
	}
	if a.TargetBranchID > 0 {
		if _, te := s.loadAuthorizedBranch(ctx, cap, a.TargetBranchID); te != nil {
			return nil, te
		}
	}
	if a.ForcePreImage && !(cap.PrincipalType == "human" && cap.AllowsOperation("revert:force")) {
		return nil, &toolErr{Code: "FIELD_OWNER_VIOLATION", Message: "force_pre_image requires a human principal holding revert:force.", FixHint: "Retry without force_pre_image or escalate to a human operator."}
	}
	res, err := s.store.PrepareRevert(ctx, kernel.RevertRequest{TargetProvenanceID: a.ProvenanceID, BranchName: a.BranchName, TargetBranchID: a.TargetBranchID, PrincipalID: cap.PrincipalID, PrincipalType: cap.PrincipalType, HasRevertForceCap: a.ForcePreImage, RationaleRef: a.RationaleRef, SecretFields: s.secretFields})
	var truncF []string
	cf, tw := formatConflicts(res.Conflicts, cap, false, s.secretFields, maxFieldBytesCap, &truncF, s.fieldSensitivities)
	if err != nil {
		te := kernelToToolErr(err)
		if len(cf) > 0 {
			te.Witness = map[string]any{"conflicts": cf, "truncated_witnesses": tw}
		}
		return nil, te
	}
	return map[string]any{"branch_id": res.BranchID, "snapshot_id": res.SnapshotID, "snapshot_seq": res.SnapshotSeq, "provenance_id": res.ProvenanceID, "inverted_entities": res.InvertedEntities, "forced": res.Forced, "conflicts": cf, "truncated_witnesses": tw}, nil
}

func (s *Server) stepRetryRing(ctx context.Context, branchID int64, delta []byte, bundleID string, dig []byte, code string, isRebase bool) *toolErr {
	if _, err := s.store.RetryRingStep(ctx, branchID, delta, bundleID, dig, code, isRebase); err != nil {
		var ce *kernel.ConstraintError
		if errors.As(err, &ce) && (ce.Code == "DUPLICATE_FAILED_STATE" || ce.Code == "RETRY_LIMIT_EXCEEDED") {
			return kernelToToolErr(err)
		}
	}
	return nil
}
func (s *Server) loadAllManagedOwners(ctx context.Context, muts []kernel.EntityMutation) (map[string]string, error) {
	byKind, out := map[string][]string{}, map[string]string{}
	for _, m := range muts {
		if m.KindID != "" && m.EntityID != "" {
			byKind[m.KindID] = appendUnique(byKind[m.KindID], m.EntityID)
		}
	}
	for k, ids := range byKind {
		owners, err := s.store.LoadManagedOwners(ctx, k, ids)
		if err != nil {
			return nil, err
		}
		for ok, v := range owners {
			out[ok] = v
		}
	}
	return out, nil
}
func canonicalDeltaBytes(branchID, snapSeq int64, muts []kernel.EntityMutation) []byte {
	c := append([]kernel.EntityMutation(nil), muts...)
	sort.Slice(c, func(i, j int) bool {
		return c[i].KindID+c[i].EntityID+c[i].Plane < c[j].KindID+c[j].EntityID+c[j].Plane
	})
	raw, _ := json.Marshal(struct {
		BranchID, SnapshotSeq int64
		Mutations             []kernel.EntityMutation
	}{branchID, snapSeq, c})
	sum := sha256.Sum256(raw)
	return sum[:]
}
func formatRejectedFields(rej []ownership.RejectedField) []map[string]any {
	out := make([]map[string]any, 0, len(rej))
	for _, r := range rej {
		out = append(out, map[string]any{"entity_id": r.EntityID, "kind_id": r.KindID, "plane": r.Plane, "field": r.Field, "code": r.Code, "owner": r.Owner, "message": redactLogString(r.Message), "fix_hint": redactLogString(r.FixHint), "retryable": false})
	}
	return out
}
func ownershipToToolErr(rej []ownership.RejectedField) *toolErr {
	return &toolErr{Code: rej[0].Code, Message: redactLogString(rej[0].Message), FixHint: redactLogString(rej[0].FixHint), Witness: map[string]any{"rejected": formatRejectedFields(rej)}}
}
func filterVisibleConflicts(in []kernel.MergeConflict, cap auth.Capability) []kernel.MergeConflict {
	out := make([]kernel.MergeConflict, 0, len(in))
	for _, c := range in {
		if c.Plane != "" && !cap.AllowsPlane(c.Plane) {
			continue
		}
		if c.KindID != "" && !ownership.AllowsReadScope(cap, c.KindID) {
			continue
		}
		if c.KindID != "" && c.Field != "" && len(ownership.FilterReadMap(cap, c.KindID, map[string]any{c.Field: true})) == 0 {
			continue
		}
		out = append(out, c)
	}
	return out
}

func formatConflicts(in []kernel.MergeConflict, cap auth.Capability, inc bool, secrets map[string][]string, maxF int, truncF *[]string, sens ...map[string]map[string]string) ([]map[string]any, bool) {
	trunc := len(in) > maxWitnesses
	if trunc {
		in = in[:maxWitnesses]
	}
	out := make([]map[string]any, 0, len(in))
	for _, c := range in {
		out = append(out, redactConflict(c, cap, inc, secrets, maxF, truncF, sens...))
	}
	return out, trunc
}
func mergeResultToToolErr(mr kernel.MergeResult, cap auth.Capability, secrets map[string][]string, sens ...map[string]map[string]string) *toolErr {
	var truncF []string
	cf, tw := formatConflicts(mr.Conflicts, cap, false, secrets, maxFieldBytesCap, &truncF, sens...)
	var w map[string]any
	if len(cf) > 0 {
		w = map[string]any{"conflicts": cf, "truncated_witnesses": tw}
	}
	return &toolErr{Code: mr.ErrorCode, Message: redactLogString(mr.Message), FixHint: redactLogString(mr.FixHint), Witness: w, Retryable: mr.ErrorCode == "DRY_RUN_BUSY" || mr.ErrorCode == "STALE_SNAPSHOT"}
}
