package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/ownership"
)

const maxConflictWitnesses = 5

func redactFreeText(s string, cap auth.Capability) (string, bool) {
	if s == "" {
		return "", false
	}
	clean := redactLogString(s)
	if isAgentRestricted(cap) && (strings.ContainsAny(clean, " \t\r\n") || !isAlreadyMasked(clean)) {
		return redactedUntrustedObserved, true
	}
	return clean, false
}
func formatCheckDTO(chk kernel.ExternalCheckRecord, curSnapID string, cap auth.Capability) map[string]any {
	stale := chk.Status == "stale" || (curSnapID != "" && chk.SnapshotID != curSnapID)
	sum, sumRed := redactFreeText(chk.Summary, cap)
	uri, uriRed := redactFreeText(chk.ArtifactURI, cap)
	return map[string]any{"check_id": chk.CheckID, "proposal_id": chk.ProposalID, "snapshot_id": chk.SnapshotID, "producer_principal": redactLogString(chk.ProducerPrincipal), "name": redactLogString(chk.Name), "status": map[bool]string{true: "stale", false: chk.Status}[stale], "stale": stale, "required_for_merge": chk.RequiredForMerge, "summary": sum, "artifact_uri": uri, "signed_digest": redactLogString(chk.SignedDigest), "reported_at": chk.ReportedAt, "untrusted_redacted": sumRed || uriRed}
}
func formatProposalDTO(prop kernel.ProposalRecord, curSnapID string, targetBranchID int64, checks []kernel.ExternalCheckRecord, cap auth.Capability) map[string]any {
	rat, ratRed := redactFreeText(prop.RationaleRef, cap)
	chkDTOs := mapSlice(checks, func(chk kernel.ExternalCheckRecord) map[string]any { return formatCheckDTO(chk, curSnapID, cap) })
	return map[string]any{"proposal_id": prop.ProposalID, "branch_id": prop.BranchID, "target_branch_id": targetBranchID, "snapshot_id": curSnapID, "base_snapshot_seq": prop.BaseSnapshotSeq, "target_schema_bundle_id": prop.TargetSchemaBundleID, "principal_id": redactLogString(prop.PrincipalID), "author_principal": redactLogString(prop.PrincipalID), "principal_type": prop.PrincipalType, "status": prop.Status, "rebase_attempts": prop.RebaseAttempts, "validation_failures": prop.ValidationFailures, "last_error_code": redactLogString(prop.LastErrorCode), "rationale": rat, "rationale_ref": rat, "rationale_redacted": ratRed, "untrusted_redacted": ratRed, "created_at": prop.CreatedAt, "updated_at": prop.UpdatedAt, "external_checks": chkDTOs}
}
func (s *Server) formatProvenanceDTO(rec kernel.ProvenanceRecord, cap auth.Capability) map[string]any {
	summary, _ := redactMap(rec.DiffSummary, "", false, s.secretFields)
	rat, ratRed := redactFreeText(rec.RationaleRef, cap)
	op := "commit"
	if rec.RevertsProvenanceID != "" {
		op = "revert"
	} else if strings.HasPrefix(rec.CausalRequestID, "upgrade:") {
		op = "schema_upgrade"
	} else if rec.DiffSummary["op"] == "ownership.cutover" {
		op = "ownership.cutover"
	} else if rec.DiffSummary["source_branch_id"] != nil {
		op = "merge"
	}
	return map[string]any{"provenance_id": rec.ProvenanceID, "proposal_id": rec.ProposalID, "branch_id": rec.BranchID, "snapshot_seq": rec.SnapshotSeq, "snapshot_id": fmt.Sprintf("%d@%d", rec.BranchID, rec.SnapshotSeq), "parent_snapshot_seq": rec.ParentSnapshotSeq, "principal_id": redactLogString(rec.PrincipalID), "principal_type": rec.PrincipalType, "capability_id": rec.CapabilityID, "schema_bundle_id": rec.SchemaBundleID, "causal_request_id": redactLogString(rec.CausalRequestID), "operation": op, "diff_summary": summary, "rationale_ref": rat, "rationale_redacted": ratRed, "untrusted_redacted": ratRed, "reverts_provenance_id": rec.RevertsProvenanceID, "committed_at": rec.CommittedAt}
}
func (s *Server) filterAndRedactConflicts(in []kernel.MergeConflict, cap auth.Capability, maxItems int) ([]conflictDTO, bool) {
	visible := make([]kernel.MergeConflict, 0, len(in))
	for _, c := range in {
		if (c.KindID == "" || ownership.AllowsReadScope(cap, c.KindID)) && (c.Plane == "" || cap.AllowsPlane(c.Plane)) && (c.KindID == "" || c.Field == "" || fieldAllowedByReadScope(cap, c.KindID, c.Field)) {
			visible = append(visible, c)
		}
	}
	trunc := maxItems > 0 && len(visible) > maxItems
	if trunc {
		visible = visible[:maxItems]
	}
	return mapSlice(visible, func(c kernel.MergeConflict) conflictDTO {
		dto := redactConflict(c, cap, s.secretFields, s.fieldSensitivities)
		dto.Message, dto.FixHint = redactLogString(dto.Message), redactLogString(dto.FixHint)
		return dto
	}), trunc
}
func (s *Server) readOptionalStrictJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		return true
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, s.maxBodyBytes))
	var maxErr *http.MaxBytesError
	if err != nil {
		s.errJSON(w, map[bool]int{true: 413, false: 400}[errors.As(err, &maxErr)], map[bool]string{true: "PAYLOAD_TOO_LARGE", false: "INVALID_REQUEST"}[errors.As(err, &maxErr)], "Request body rejected.", "Send a valid UTF-8 JSON object within the size limit.")
		return false
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return true
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	_, ok := s.readStrictJSON(w, r, s.maxBodyBytes, dst)
	return ok
}
func (s *Server) evalDiffOwnership(w http.ResponseWriter, ctx context.Context, cap auth.Capability, srcID, tgtID int64) bool {
	diff, err := s.store.DiffBranch(ctx, srcID, tgtID, s.secretFields)
	if !s.ok(w, err, "Branch diff failed.") {
		return false
	}
	_, stop := s.evalOwnership(w, ctx, cap, kernel.BranchRecord{BranchID: srcID, LastSnapshotSeq: diff.SourceSnapshotSeq}, "strict_atomic", mapSlice(diff.Mutations, func(m kernel.EntityMutation) kernel.EntityMutation {
		m.NamespaceID = cmpOr(strings.TrimSpace(m.NamespaceID), defaultNamespaceID)
		return m
	}))
	return !stop
}
func (s *Server) loadAuthorizedProposal(w http.ResponseWriter, r *http.Request, cap auth.Capability) (kernel.ProposalRecord, kernel.BranchRecord, bool) {
	pid := strings.TrimSpace(r.PathValue("id"))
	if pid == "" {
		return kernel.ProposalRecord{}, kernel.BranchRecord{}, !s.badReq(w, "Missing proposal id.", "Supply a valid proposal_id.")
	}
	prop, found, err := s.store.GetProposal(r.Context(), pid)
	if !s.ok(w, err, "Proposal lookup failed.") || (!found && s.notFound(w, "", "Proposal not found.", "Verify proposal_id.")) {
		return kernel.ProposalRecord{}, kernel.BranchRecord{}, false
	}
	branch, ok := s.mustAllowBranch(w, r.Context(), cap, prop.BranchID)
	return prop, branch, ok
}
func (s *Server) allowProposalTarget(w http.ResponseWriter, ctx context.Context, cap auth.Capability, targetID int64) (string, bool) {
	if targetID > 0 || cap.PrincipalType != "agent" {
		tgt, ok := s.mustAllowBranch(w, ctx, cap, targetID)
		return tgt.PinnedSchemaBundleID, ok
	}
	tgt, _ := s.store.GetBranch(ctx, 0)
	return tgt.PinnedSchemaBundleID, true
}
func (s *Server) writeProposalWithChecks(w http.ResponseWriter, ctx context.Context, prop kernel.ProposalRecord, branch kernel.BranchRecord, cap auth.Capability) {
	if checks, err := s.store.ListExternalChecks(ctx, prop.ProposalID); s.ok(w, err, "List external checks failed.") {
		s.writeJSON(w, 200, formatProposalDTO(prop, fmt.Sprintf("%d@%d", branch.BranchID, branch.LastSnapshotSeq), 0, checks, cap))
	}
}
func (s *Server) handleGetBranchProposal(w http.ResponseWriter, r *http.Request) {
	id, cap, ok := s.branchCtx(w, r)
	if !ok || !s.mustAllowOp(w, cap, "read", "proposal.get", "proposal.read", "branch.get", "branch.read") {
		return
	}
	if branch, ok := s.mustAllowBranch(w, r.Context(), cap, id); ok {
		if prop, found, err := s.store.GetBranchProposal(r.Context(), id); s.ok(w, err, "Proposal lookup failed.") && (found || !s.notFound(w, "", "No proposal exists for this branch.", "Submit a proposal with POST /v1/branches/{id}/proposal.")) {
			s.writeProposalWithChecks(w, r.Context(), prop, branch, cap)
		}
	}
}
func (s *Server) handleCreateBranchProposal(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TargetBranchID int64  `json:"target_branch_id"`
		Rationale      string `json:"rationale,omitempty"`
		RationaleRef   string `json:"rationale_ref,omitempty"`
	}
	id, cap, ok := s.branchCtx(w, r)
	if !ok || !s.readOptionalStrictJSON(w, r, &req) || (id == 0 && s.rejectMain(w, cap, "Cannot create a proposal for main.")) {
		return
	}
	rat := cmpOr(strings.TrimSpace(req.Rationale), strings.TrimSpace(req.RationaleRef))
	if (req.TargetBranchID < 0 || req.TargetBranchID == id || len(rat) > 512) && s.badReq(w, "Invalid target_branch_id or rationale > 512 bytes.", "Supply target_branch_id >= 0 distinct from branch_id and rationale <= 512 bytes.") {
		return
	}
	if !s.mustAllowOp(w, cap, "write", "commit", "proposal.submit", "proposal.create", "propose") {
		return
	}
	srcBranch, ok := s.mustAllowBranch(w, r.Context(), cap, id)
	if !ok {
		return
	}
	tgtBundle, ok := s.allowProposalTarget(w, r.Context(), cap, req.TargetBranchID)
	if !ok || !s.evalDiffOwnership(w, r.Context(), cap, id, req.TargetBranchID) {
		return
	}
	if prop, err := s.store.CreateProposal(r.Context(), kernel.ProposalRecord{BranchID: id, BaseSnapshotSeq: srcBranch.BaseSnapshotSeq, TargetSchemaBundleID: tgtBundle, PrincipalID: cap.PrincipalID, PrincipalType: cap.PrincipalType, RationaleRef: rat}); s.ok(w, err, "Create proposal failed.") {
		s.writeJSON(w, 201, formatProposalDTO(prop, fmt.Sprintf("%d@%d", srcBranch.BranchID, srcBranch.LastSnapshotSeq), req.TargetBranchID, nil, cap))
	}
}
func (s *Server) handleGetProposal(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	if s.mustAllowOp(w, cap, "read", "proposal.get", "proposal.read") {
		if prop, branch, ok := s.loadAuthorizedProposal(w, r, cap); ok {
			s.writeProposalWithChecks(w, r.Context(), prop, branch, cap)
		}
	}
}
func (s *Server) handleListProposalChecks(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	if s.mustAllowOp(w, cap, "read", "proposal.get", "proposal.read", "proposal.checks.list", "check.list") {
		if prop, branch, ok := s.loadAuthorizedProposal(w, r, cap); ok {
			if checks, err := s.store.ListExternalChecks(r.Context(), prop.ProposalID); s.ok(w, err, "List external checks failed.") {
				cur := fmt.Sprintf("%d@%d", branch.BranchID, branch.LastSnapshotSeq)
				s.writeJSON(w, 200, map[string]any{"proposal_id": prop.ProposalID, "current_snapshot_id": cur, "items": mapSlice(checks, func(chk kernel.ExternalCheckRecord) map[string]any { return formatCheckDTO(chk, cur, cap) })})
			}
		}
	}
}
func (s *Server) handleRecordProposalCheck(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	if !s.mustAllowOp(w, cap, "write", "commit", "proposal.check", "proposal.checks.create", "check.report", "check.create") {
		return
	}
	var wire struct {
		Name             string `json:"name"`
		Status           string `json:"status"`
		SnapshotID       string `json:"snapshot_id,omitempty"`
		RequiredForMerge bool   `json:"required_for_merge,omitempty"`
		Summary          string `json:"summary"`
		ArtifactURI      string `json:"artifact_uri,omitempty"`
		SignedDigest     string `json:"signed_digest,omitempty"`
	}
	if _, ok := s.readStrictJSON(w, r, s.maxBodyBytes, &wire); !ok || ((strings.TrimSpace(wire.Name) == "" || len(wire.Summary) > 256 || !slices.Contains([]string{"pass", "fail", "pending", "stale"}, wire.Status)) && s.badReq(w, "Valid check name, status (pass|fail|pending|stale), and summary <= 256 bytes are required.", "Fix external check fields and retry.")) {
		return
	}
	if prop, branch, ok := s.loadAuthorizedProposal(w, r, cap); ok {
		if chk, err := s.store.RecordExternalCheck(r.Context(), kernel.ExternalCheckRecord{ProposalID: prop.ProposalID, SnapshotID: strings.TrimSpace(wire.SnapshotID), ProducerPrincipal: cap.PrincipalID, Name: strings.TrimSpace(wire.Name), Status: wire.Status, RequiredForMerge: wire.RequiredForMerge, Summary: wire.Summary, ArtifactURI: strings.TrimSpace(wire.ArtifactURI), SignedDigest: strings.TrimSpace(wire.SignedDigest)}); s.ok(w, err, "Record external check failed.") {
			s.writeJSON(w, 201, formatCheckDTO(chk, fmt.Sprintf("%d@%d", branch.BranchID, branch.LastSnapshotSeq), cap))
		}
	}
}
func (s *Server) handleValidateMerge(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TargetBranchID      int64  `json:"target_branch_id"`
		ExpectedBundleID    string `json:"expected_bundle_id,omitempty"`
		ExpectedIntendedSeq *int64 `json:"expected_intended_seq,omitempty"`
	}
	id, cap, ok := s.branchCtx(w, r)
	if !ok || !s.readOptionalStrictJSON(w, r, &req) || ((id <= 0 || req.TargetBranchID < 0 || id == req.TargetBranchID) && s.badReq(w, "Invalid source or target branch id.", "Specify source branch > 0 distinct from non-negative target_branch_id.")) || !s.mustAllowOp(w, cap, "read", "merge", "branch.merge", "branch.validate_merge", "branch.diff", "proposal.submit") {
		return
	}
	if _, ok := s.mustAllowBranch(w, r.Context(), cap, id); !ok {
		return
	}
	if _, ok := s.allowProposalTarget(w, r.Context(), cap, req.TargetBranchID); !ok {
		return
	}
	res, err := s.store.DryRunMerge(r.Context(), kernel.MergeRequest{SourceBranchID: id, TargetBranchID: req.TargetBranchID, ExpectedBundleID: req.ExpectedBundleID, ExpectedIntendedSeq: req.ExpectedIntendedSeq, PrincipalID: cap.PrincipalID, PrincipalType: cap.PrincipalType, CausalRequestID: reqIDFromCtx(r.Context()), TokenIssuedAt: cap.IssuedAt, SecretFields: s.secretFields})
	if !s.ok(w, err, "Validate merge failed.") {
		return
	}
	if res.ErrorCode == "DRY_RUN_BUSY" || res.ErrorCode == "PRINCIPAL_REVOKED" {
		s.deny(w, map[bool]int{true: res.HTTPStatus, false: 401}[res.ErrorCode == "DRY_RUN_BUSY"], res.ErrorCode, "", res.Message, res.FixHint, res.ErrorCode == "DRY_RUN_BUSY")
		return
	}
	conflicts, trunc := s.filterAndRedactConflicts(res.Conflicts, cap, maxConflictWitnesses)
	traceDeltas := make([]string, 0)
	for _, c := range conflicts {
		if c.Kind == "schema_delta_violation" && c.Message != "" {
			traceDeltas = append(traceDeltas, c.Message)
		}
	}
	mergeable := res.HTTPStatus < 400
	s.writeJSON(w, 200, map[string]any{"mergeable": mergeable, "status": map[bool]string{true: "clean", false: cmpOr(res.ErrorCode, "conflict")}[mergeable], "conflicts": conflicts, "trace_a_deltas": traceDeltas, "truncated_witnesses": trunc})
}
func (s *Server) handleRebaseBranch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TargetBranchID int64 `json:"target_branch_id"`
	}
	id, cap, ok := s.branchCtx(w, r)
	if !ok || !s.readOptionalStrictJSON(w, r, &req) || (id == 0 && s.rejectMain(w, cap, "Cannot rebase main.")) || (req.TargetBranchID != 0 && s.badReq(w, "Rebase only supports target_branch_id=0.", "Rebase onto main (0).")) || !s.mustAllowOp(w, cap, "write", "commit", "rebase", "rebase_branch", "branch.rebase") {
		return
	}
	if _, ok := s.mustAllowBranch(w, r.Context(), cap, id); !ok || !s.evalDiffOwnership(w, r.Context(), cap, id, 0) {
		return
	}
	rec, err := s.store.RebaseBranch(r.Context(), id, cap.PrincipalID, cap.IssuedAt)
	s.finish(w, 200, err, rec, "Rebase branch failed.")
}
func (s *Server) handleListBranchProvenance(w http.ResponseWriter, r *http.Request) {
	id, cap, ok := s.branchCtx(w, r)
	limit, okL := parseInt64Q(r, "limit", 25)
	if !ok || ((!okL || limit < 1 || limit > 50) && s.badReq(w, "limit must be between 1 and 50.", "Provide 1 <= limit <= 50.")) || !s.mustAllowOp(w, cap, "read", "provenance.list", "provenance.get", "provenance.read") {
		return
	}
	if _, ok := s.mustAllowBranch(w, r.Context(), cap, id); ok {
		if recs, err := s.store.ListBranchProvenance(r.Context(), id, int(limit)); s.ok(w, err, "List branch provenance failed.") {
			s.writeJSON(w, 200, map[string]any{"branch_id": id, "items": mapSlice(recs, func(rec kernel.ProvenanceRecord) map[string]any { return s.formatProvenanceDTO(rec, cap) })})
		}
	}
}
func (s *Server) handleRevertProvenance(w http.ResponseWriter, r *http.Request) {
	cap, provID := capFromCtx(r.Context()), strings.TrimSpace(r.PathValue("id"))
	var req struct {
		StagingBranchID int64  `json:"staging_branch_id"`
		Force           bool   `json:"force"`
		Rationale       string `json:"rationale,omitempty"`
		RationaleRef    string `json:"rationale_ref,omitempty"`
		BranchName      string `json:"branch_name,omitempty"`
	}
	if (provID == "" && s.badReq(w, "Missing provenance id.", "Supply a valid provenance_id.")) || !s.readOptionalStrictJSON(w, r, &req) {
		return
	}
	rat := cmpOr(strings.TrimSpace(req.Rationale), strings.TrimSpace(req.RationaleRef))
	if (req.StagingBranchID < 0 || len(rat) > 512) && s.badReq(w, "Invalid staging_branch_id or rationale > 512 bytes.", "Supply staging_branch_id >= 0 and rationale <= 512 bytes.") {
		return
	}
	if req.Force && (cap.PrincipalType != "human" || !cap.AllowsOperation("revert:force")) {
		s.errJSON(w, 403, "FIELD_OWNER_VIOLATION", "Force revert requires a human principal with revert:force.", "Retry without force or escalate to a human operator with revert:force.")
		return
	}
	if !s.mustAllowOp(w, cap, "write", "commit", "revert", "proposal.revert", "provenance.revert", "revert:force") || !s.mustAllowPlane(w, cap, "intended") {
		return
	}
	branchName := cmpOr(strings.TrimSpace(req.BranchName), "b/revert-"+strings.TrimPrefix(provID, "prov_"))
	if req.StagingBranchID > 0 {
		if _, ok := s.mustAllowBranch(w, r.Context(), cap, req.StagingBranchID); !ok {
			return
		}
	} else if !cap.AllowsBranch(branchName, -1) {
		s.errJSON(w, 403, "BRANCH_FORBIDDEN", "Capability denies creating staging branch for revert.", "Request a capability covering the staging branch.")
		return
	}
	prov, found, err := s.store.GetProvenance(r.Context(), provID)
	if !s.ok(w, err, "Provenance lookup failed.") || (!found && s.notFound(w, provID, "Provenance record not found.", "Verify provenance_id.")) {
		return
	}
	if changes, _ := prov.DiffSummary["changes"].([]any); len(changes) > 0 {
		var synth []kernel.EntityMutation
		for _, rawCh := range changes {
			if cm, _ := rawCh.(map[string]any); cm != nil && cmpOr(scalarString(cm["plane"]), "intended") == "intended" && scalarString(cm["kind_id"]) != "" {
				fs, _ := cm["fields"].(map[string]any)
				op := cmpOr(scalarString(cm["op"]), "update")
				if op == "delete" && len(fs) == 0 {
					op = "delete"
				} else {
					op = "update"
				}
				synth = append(synth, kernel.EntityMutation{Op: op, NamespaceID: defaultNamespaceID, KindID: scalarString(cm["kind_id"]), EntityID: scalarString(cm["entity_id"]), Plane: "intended", Fields: fs})
			}
		}
		if _, stop := s.evalOwnership(w, r.Context(), cap, kernel.BranchRecord{BranchID: 0}, "strict_atomic", synth); stop {
			return
		}
	}
	res, err := s.store.PrepareRevert(r.Context(), kernel.RevertRequest{TargetProvenanceID: provID, BranchName: branchName, TargetBranchID: req.StagingBranchID, PrincipalID: cap.PrincipalID, PrincipalType: cap.PrincipalType, HasRevertForceCap: req.Force, RationaleRef: rat, SecretFields: s.secretFields})
	if err != nil && len(res.Conflicts) > 0 {
		conflicts, trunc := s.filterAndRedactConflicts(res.Conflicts, cap, maxConflictWitnesses)
		code, msg, hint := "REVERT_CONFLICT", "Revert conflicts with later main commits.", "Resolve conflicting fields or retry with human revert:force."
		var ce *kernel.ConstraintError
		if errors.As(err, &ce) {
			code, msg, hint = ce.Code, ce.Message, ce.FixHint
		}
		s.writeErr(w, 409, errorResponse{Code: code, ConstraintKind: "revert", EntityID: provID, Message: msg, FixHint: hint, Witness: map[string]any{"provenance_id": provID, "count": len(res.Conflicts), "conflicts": conflicts, "truncated_witnesses": trunc}})
		return
	}
	if !s.ok(w, err, "Prepare revert failed.") {
		return
	}
	if res.BranchID == 0 {
		nb, cErr := s.store.CreateBranch(r.Context(), kernel.BranchSpec{BranchID: randomBranchID(), Name: branchName})
		if !s.ok(w, cErr, "Create revert staging branch failed.") {
			return
		}
		res.BranchID, res.SnapshotID = nb.BranchID, fmt.Sprintf("%d@%d", nb.BranchID, nb.LastSnapshotSeq)
	}
	s.writeJSON(w, 200, map[string]any{"staging_branch_id": res.BranchID, "snapshot_id": res.SnapshotID, "provenance_id": res.ProvenanceID, "forced": res.Forced})
}
