package api

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/schema"
)

type expandBlueprintReq struct {
	BlueprintID string         `json:"blueprint_id"`
	NamespaceID string         `json:"namespace_id,omitempty"`
	Params      map[string]any `json:"params,omitempty"`
}

func (s *Server) handleBranchBlueprintExpand(w http.ResponseWriter, r *http.Request) {
	branchID, cap, ok := s.branchCtx(w, r)
	if !ok {
		return
	}
	if branchID == 0 {
		s.errJSON(w, http.StatusForbidden, "DIRECT_MAIN_WRITE_FORBIDDEN", "Blueprints emit Intended-plane entities and cannot target main directly.", "Open an isolated Branch and expand the blueprint there.")
		return
	}
	if !s.mustAllowOp(w, cap, "write", "commit", "branch.patch", "create", "update", "delete", "patch") {
		return
	}
	branch, ok := s.mustAllowBranch(w, r.Context(), cap, branchID)
	if !ok {
		return
	}
	var body expandBlueprintReq
	if _, ok := s.readStrictJSON(w, r, s.maxBodyBytes, &body); !ok {
		return
	}
	bpID := strings.TrimSpace(body.BlueprintID)
	if bpID == "" {
		s.badReq(w, "blueprint_id is required.", "Supply a non-empty blueprint_id.")
		return
	}
	ov := s.currentOverlay()
	if ov == nil {
		s.errJSON(w, http.StatusNotFound, "BLUEPRINT_NOT_FOUND", "No active pack blueprints are loaded.", "Load a workspace pack declaring blueprints.")
		return
	}
	nsID := cmpOr(strings.TrimSpace(body.NamespaceID), defaultNamespaceID)
	res, found, err := ov.ExpandBlueprint(schema.BlueprintExpandRequest{
		BlueprintID: bpID,
		NamespaceID: nsID,
		Params:      body.Params,
	})
	if !found {
		s.errJSON(w, http.StatusNotFound, "BLUEPRINT_NOT_FOUND", fmt.Sprintf("Blueprint %q was not found in active packs.", bpID), "Check GET /v1/ui/bootstrap for active blueprint IDs.")
		return
	}
	if err != nil {
		s.errJSON(w, http.StatusBadRequest, "INVALID_BLUEPRINT_PARAMS", err.Error(), "Supply valid parameters matching the blueprint declaration.")
		return
	}
	if len(res.Entities) == 0 {
		s.errJSON(w, http.StatusBadRequest, "INVALID_BLUEPRINT_PARAMS", "Blueprint expansion produced zero entities.", "Declare at least one emit block in the blueprint.")
		return
	}
	if cap.MaxEntitiesBatch > 0 && len(res.Entities) > cap.MaxEntitiesBatch {
		s.deny(w, http.StatusForbidden, "CAPABILITY_LIMIT_EXCEEDED", "capability_batch_limit", fmt.Sprintf("Blueprint expands to %d entities, exceeding max_entities_per_batch=%d.", len(res.Entities), cap.MaxEntitiesBatch), "Request a capability with a higher max_entities_per_batch limit.", false)
		return
	}
	if !s.allowMutationRate(w, cap, len(res.Entities)) {
		return
	}
	for i := range res.Entities {
		res.Entities[i].Op = cmpOr(strings.TrimSpace(res.Entities[i].Op), "create")
		res.Entities[i].NamespaceID = cmpOr(strings.TrimSpace(res.Entities[i].NamespaceID), nsID)
		res.Entities[i].Plane = cmpOr(strings.TrimSpace(res.Entities[i].Plane), "intended")
		res.Entities[i].TemplateOriginRef = cmpOr(strings.TrimSpace(res.Entities[i].TemplateOriginRef), res.TemplateOriginRef)
	}
	receipts, ok := s.commitChecked(w, r.Context(), cap, branch, res.Entities)
	if !ok {
		return
	}
	var rcpt kernel.CommitReceipt
	if len(receipts) > 0 {
		rcpt = receipts[0]
	}
	aliases := res.Aliases
	if aliases == nil {
		aliases = map[string]string{}
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"branch_id":           branchID,
		"blueprint_id":        cmpOr(res.BlueprintID, bpID),
		"template_origin_ref": res.TemplateOriginRef,
		"root_kind":           res.RootKind,
		"root_entity_id":      res.RootEntityID,
		"emitted_count":       len(res.Entities),
		"aliases":             aliases,
		"snapshot_id":         rcpt.SnapshotID,
		"snapshot_seq":        rcpt.SnapshotSeq,
		"provenance_id":       rcpt.ProvenanceID,
	})
}
