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
	if !s.allowMutationRate(w, cap, len(req.Entities)+len(req.Relations)) {
		return
	}
	branch, ok := s.mustAllowBranch(w, r.Context(), cap, req.BranchID)
	if !ok || !s.checkRelsAllowed(w, cap, req.Relations) {
		return
	}
	if req.BranchID == 0 {
		if b, err := s.store.GetBranch(r.Context(), 0); err == nil {
			branch = b
		}
	}
	directRels, relDAGEdges, ok := s.prepareDirectRelations(w, r.Context(), branch, req.Relations)
	if !ok {
		return
	}
	digest := sha256.Sum256([]byte(r.Method + "\n" + r.URL.Path + "\n" + strconv.FormatInt(req.BranchID, 10) + "\n" + req.BatchMode + "\n" + string(raw)))
	key := cmpOr(strings.TrimSpace(r.Header.Get("Idempotency-Key")), strings.TrimSpace(req.IdempotencyKey))
	dec, stop := s.evalOwnership(w, r.Context(), cap, branch, req.BatchMode, toKernelMuts(req.Entities))
	if stop {
		return
	}
	rej := redactRejected(dec.Rejected)
	if len(dec.Accepted) == 0 && len(directRels) == 0 && len(dec.Rejected) > 0 {
		s.writeJSON(w, 403, map[string]any{"code": "FIELD_OWNER_VIOLATION", "message": "All ingest mutations rejected by ownership policy.", "fix_hint": "Request an ownership handoff.", "retryable": false, "rejected": rej})
		return
	}
	var intended []kernel.EntityMutation
	for _, m := range dec.Accepted {
		if m.Plane == "intended" {
			intended = append(intended, m)
		}
	}
	var dagEdges []kernel.DAGEdgeWrite
	if len(intended) > 0 {
		var synthOK bool
		if intended, dagEdges, synthOK = s.synthesizeIntendedSlots(w, r.Context(), branch, intended); !synthOK {
			return
		}
		idx := 0
		for i := range dec.Accepted {
			if dec.Accepted[i].Plane == "intended" {
				dec.Accepted[i] = intended[idx]
				idx++
			}
		}
	}
	dagEdges = append(dagEdges, relDAGEdges...)
	res, err := s.store.MergeBranch(r.Context(), kernel.MergeRequest{
		SourceBranchID:      0,
		TargetBranchID:      req.BranchID,
		ExpectedBundleID:    req.ExpectedBundleID,
		ExpectedIntendedSeq: req.ExpectedIntendedSeq,
		PrincipalID:         cap.PrincipalID,
		PrincipalType:       cap.PrincipalType,
		CapabilityID:        cap.TokenID,
		CausalRequestID:     reqIDFromCtx(r.Context()),
		IdempotencyKey:      key,
		TokenIssuedAt:       cap.IssuedAt,
		RequestDigest:       digest[:],
		PartialRejected:     len(dec.Rejected),
		RejectedSummary:     rej,
		DirectEntities:      dec.Accepted,
		DirectDAGEdges:      dagEdges,
		DirectRelations:     directRels,
		SecretFields:        s.secretFields,
		UpdateManagedFields: req.UpdateManagedFields,
	})
	if !s.ok(w, err, "Ingest merge failed.") {
		return
	}
	s.writeMergeResult(w, res, cap, rej)
}
