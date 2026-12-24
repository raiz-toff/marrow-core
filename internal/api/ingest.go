package api

import (
	"crypto/sha256"
	"net/http"
	"strconv"
	"strings"

	"github.com/marrow-nsot/marrow/internal/kernel"
)

type ingestReq struct {
	BranchID            int64          `json:"branch_id"`
	BatchMode           string         `json:"batch_mode"`
	ExpectedBundleID    string         `json:"expected_bundle_id,omitempty"`
	ExpectedIntendedSeq *int64         `json:"expected_intended_seq,omitempty"`
	IdempotencyKey      string         `json:"idempotency_key,omitempty"`
	UpdateManagedFields bool           `json:"update_managed_fields,omitempty"`
	Entities            []entityMutDTO `json:"entities"`
	Relations           []relationDTO  `json:"relations,omitempty"`
}

func (s *Server) handleIngest(w http.ResponseWriter, r *http.Request) {
	var req ingestReq
	raw, ok := s.readStrictJSON(w, r, s.ingestMaxBytes, &req)
	if !ok || ((req.BranchID < 0 || (req.BatchMode != "strict_atomic" && req.BatchMode != "per_plane_partial")) && s.badReq(w, "Require branch_id >= 0 and valid batch_mode.", "Fix branch_id or batch_mode.")) {
		return
	}
	cap := capFromCtx(r.Context())
	if req.BranchID == 0 && cap.PrincipalType == "agent" {
		s.errJSON(w, 403, "DIRECT_MAIN_WRITE_FORBIDDEN", "Direct writes to main are forbidden.", "Open a Branch and merge.")
		return
	}
	if !s.mustAllowOp(w, cap, "ingest", "write", "commit") {
		return
	}
	if cap.MaxEntitiesBatch > 0 && len(req.Entities) > cap.MaxEntitiesBatch {
		s.deny(w, 400, "BATCH_LIMIT_EXCEEDED", "capability_batch_limit", "Batch exceeds max_entities_per_batch.", "Split the ingest request.", false)
		return
	}
	if _, ok := s.mustAllowBranch(w, r.Context(), cap, req.BranchID); !ok || !s.checkRelsAllowed(w, cap, req.Relations) {
		return
	}
	digest := sha256.Sum256([]byte(r.Method + "\n" + r.URL.Path + "\n" + strconv.FormatInt(req.BranchID, 10) + "\n" + req.BatchMode + "\n" + string(raw)))
	key := cmpOr(strings.TrimSpace(r.Header.Get("Idempotency-Key")), strings.TrimSpace(req.IdempotencyKey))
	dec, stop := s.evalOwnership(w, r.Context(), cap, req.BatchMode, toKernelMuts(req.Entities))
	if stop {
		return
	}
	rej := redactRejected(dec.Rejected)
	if len(dec.Accepted) == 0 && len(dec.Rejected) > 0 {
		s.writeJSON(w, 403, map[string]any{"code": "FIELD_OWNER_VIOLATION", "message": "All ingest mutations rejected by ownership policy.", "fix_hint": "Request an ownership handoff.", "retryable": false, "rejected": rej})
		return
	}
	res, err := s.store.MergeBranch(r.Context(), kernel.MergeRequest{SourceBranchID: 0, TargetBranchID: req.BranchID, ExpectedBundleID: req.ExpectedBundleID, ExpectedIntendedSeq: req.ExpectedIntendedSeq, PrincipalID: cap.PrincipalID, PrincipalType: cap.PrincipalType, CausalRequestID: reqIDFromCtx(r.Context()), IdempotencyKey: key, TokenIssuedAt: cap.IssuedAt, RequestDigest: digest[:], PartialRejected: len(dec.Rejected), RejectedSummary: rej, DirectEntities: dec.Accepted, SecretFields: s.secretFields, UpdateManagedFields: req.UpdateManagedFields})
	if !s.ok(w, err, "Ingest merge failed.") {
		return
	}
	if !res.Replayed && (res.HTTPStatus == 200 || res.HTTPStatus == 207) && len(req.Relations) > 0 {
		if _, rErr := s.stageRels(r.Context(), req.BranchID, req.Relations, cap); !s.ok(w, rErr, "Ingest relations staging failed.") {
			return
		}
	}
	s.writeMergeResult(w, res, cap, rej)
}
