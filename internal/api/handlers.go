package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/ownership"
	"github.com/marrow-nsot/marrow/internal/schema"
)

const defaultNamespaceID = "00000000-0000-0000-0000-000000000000"

type (
	createBranchReq struct {
		BranchID         int64  `json:"branch_id"`
		Name             string `json:"name"`
		ParentBranchID   int64  `json:"parent_branch_id"`
		HotPinTTLSeconds int64  `json:"hot_pin_ttl_seconds"`
	}
	relationDTO struct {
		Op           string         `json:"op"`
		RelationID   string         `json:"relation_id"`
		NamespaceID  string         `json:"namespace_id,omitempty"`
		RelationKind string         `json:"relation_kind"`
		Plane        string         `json:"plane"`
		SrcID        string         `json:"src_id"`
		DstID        string         `json:"dst_id"`
		Attrs        map[string]any `json:"attrs,omitempty"`
		UntrustedObs bool           `json:"untrusted_observed,omitempty"`
		UntrustedRed bool           `json:"untrusted_redacted,omitempty"`
	}
	entityMutDTO struct {
		Op          string             `json:"op"`
		NamespaceID string             `json:"namespace_id,omitempty"`
		KindID      string             `json:"kind_id"`
		EntityID    string             `json:"entity_id"`
		Plane       string             `json:"plane"`
		Fields      map[string]any     `json:"fields,omitempty"`
		Slots       []kernel.SlotWrite `json:"slots,omitempty"`
	}
	branchMutationsReq struct {
		Entities  []entityMutDTO `json:"entities"`
		Relations []relationDTO  `json:"relations,omitempty"`
	}
	adoptDriftReq struct {
		DriftIDs       []string `json:"drift_ids"`
		BranchName     string   `json:"branch_name,omitempty"`
		TargetBranchID *int64   `json:"target_branch_id,omitempty"`
	}
	mergeBranchReq struct {
		TargetBranchID      int64  `json:"target_branch_id"`
		ExpectedBundleID    string `json:"expected_bundle_id,omitempty"`
		ExpectedIntendedSeq *int64 `json:"expected_intended_seq,omitempty"`
		ProposalID          string `json:"proposal_id,omitempty"`
		IdempotencyKey      string `json:"idempotency_key,omitempty"`
		UpdateManagedFields bool   `json:"update_managed_fields,omitempty"`
		BreakGlass          bool   `json:"break_glass,omitempty"`
		BreakGlassRationale string `json:"break_glass_rationale,omitempty"`
	}
)

var storeErrStatus = map[string]int{"DIRECT_MAIN_WRITE_FORBIDDEN": 403, "NAMESPACE_FORBIDDEN": 403, "PLANE_FORBIDDEN": 403, "BRANCH_FORBIDDEN": 403, "OPERATION_FORBIDDEN": 403, "SCOPE_FORBIDDEN": 403, "FIELD_OWNER_VIOLATION": 403, "PRINCIPAL_REVOKED": 401, "BRANCH_NOT_OPEN": 409, "SHADOW_ENTITY_CONFLICT": 409, "POOL_EXHAUSTED": 409, "REVERT_CONFLICT": 409, "MERGE_CONFLICT": 409, "STALE_SNAPSHOT": 409, "IDEMPOTENCY_KEY_REUSED": 409, "SCHEMA_INCOMPATIBLE": 409, "EXTERNAL_CHECK_BLOCKED": 409, "LEASE_PREEMPTED": 409, "DUPLICATE_FAILED_STATE": 409, "RETRY_LIMIT_EXCEEDED": 409, "DRY_RUN_BUSY": 503, "CURSOR_INVALID": 400, "CURSOR_EXPIRED": 400, "INVALID_REQUEST": 400}

func mapSlice[A, B any](in []A, fn func(A) B) []B {
	out := make([]B, len(in))
	for i, v := range in {
		out[i] = fn(v)
	}
	return out
}

func (s *Server) handleListKinds(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	if s.mustAllowOp(w, cap, "read", "kind.list") {
		if v, err := s.store.ListActiveKinds(r.Context()); s.ok(w, err, "List active kinds failed.") {
			s.writeJSON(w, 200, map[string]any{"kinds": slices.DeleteFunc(append([]kernel.KindTableRecord{}, v...), func(k kernel.KindTableRecord) bool { return !ownership.AllowsReadScope(cap, k.KindID) })})
		}
	}
}
func (s *Server) handleListBranches(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	if s.mustAllowOp(w, cap, "read", "branch.list") {
		if v, err := s.store.ListBranches(r.Context()); s.ok(w, err, "List branches failed.") {
			s.writeJSON(w, 200, map[string]any{"branches": slices.DeleteFunc(append([]kernel.BranchRecord{}, v...), func(b kernel.BranchRecord) bool { return !cap.AllowsBranch(b.Name, b.BranchID) })})
		}
	}
}
func (s *Server) handleGetBranch(w http.ResponseWriter, r *http.Request) {
	id, cap, ok := s.branchCtx(w, r)
	if !ok || !s.mustAllowOp(w, cap, "read", "branch.get", "branch.read", "branch.list") {
		return
	}
	if _, ok := s.mustAllowBranch(w, r.Context(), cap, id); !ok {
		return
	}
	rec, err := s.store.GetBranch(r.Context(), id)
	s.finish(w, 200, err, rec, "Branch lookup failed.")
}
func (s *Server) handleCreateBranch(w http.ResponseWriter, r *http.Request) {
	var req createBranchReq
	if _, ok := s.readStrictJSON(w, r, s.maxBodyBytes, &req); !ok || ((strings.TrimSpace(req.Name) == "" || req.BranchID < 0) && s.badReq(w, "Valid name and non-negative branch_id required.", "Provide name and branch_id > 0 or omit.")) {
		return
	}
	cap := capFromCtx(r.Context())
	if !s.mustAllowOp(w, cap, "write", "commit", "branch.open", "branch.create") {
		return
	}
	spec, rec, err := kernel.BranchSpec{BranchID: req.BranchID, Name: strings.TrimSpace(req.Name), ParentBranchID: req.ParentBranchID, HotPinTTL: time.Duration(req.HotPinTTLSeconds) * time.Second}, kernel.BranchRecord{}, error(nil)
	for i := 0; i < 5; i++ {
		if req.BranchID == 0 {
			spec.BranchID = randomBranchID()
		}
		if rec, err = s.store.CreateBranch(r.Context(), spec); req.BranchID > 0 || err == nil || !strings.Contains(err.Error(), "23505") {
			break
		}
	}
	s.finish(w, 201, err, rec, "Create branch failed.")
}
func (s *Server) handleAbortBranch(w http.ResponseWriter, r *http.Request) {
	id, cap, ok := s.branchCtx(w, r)
	if !ok || (id == 0 && s.rejectMain(w, cap, "Cannot abort main.")) || !s.mustAllowOp(w, cap, "write", "commit", "branch.abort", "abort") {
		return
	}
	if _, ok := s.mustAllowBranch(w, r.Context(), cap, id); !ok {
		return
	}
	rec, err := s.store.AbortBranch(r.Context(), id, cap.PrincipalID, cap.IssuedAt)
	s.finish(w, 200, err, rec, "Abort branch failed.")
}
func (s *Server) handleBranchMutations(w http.ResponseWriter, r *http.Request) {
	var req branchMutationsReq
	id, cap, _, ok := s.branchJSON(w, r, &req)
	if !ok {
		return
	}
	if id == 0 && (cap.PrincipalType == "agent" || slices.ContainsFunc(req.Entities, func(m entityMutDTO) bool { return m.Plane == "" || m.Plane == "intended" }) || slices.ContainsFunc(req.Relations, func(rl relationDTO) bool { return rl.Plane == "" || rl.Plane == "intended" })) {
		s.errJSON(w, 403, "DIRECT_MAIN_WRITE_FORBIDDEN", "Direct writes to main are forbidden.", "Open a Branch and merge.")
		return
	}
	if !s.mustAllowOp(w, cap, "write", "commit", "branch.patch", "create", "update", "delete", "patch") {
		return
	}
	if len(req.Entities)+len(req.Relations) == 0 {
		s.badReq(w, "Mutation batch is empty.", "Provide an entity or relation.")
		return
	}
	if !s.allowMutationRate(w, cap, len(req.Entities)+len(req.Relations)) {
		return
	}
	branch, ok := s.mustAllowBranch(w, r.Context(), cap, id)
	if !ok || !s.checkRelsAllowed(w, cap, req.Relations) {
		return
	}
	if receipts, ok := s.commitChecked(w, r.Context(), cap, branch, toKernelMuts(req.Entities)); ok {
		relSeq, err := s.stageRels(r.Context(), id, req.Relations, cap)
		s.finish(w, 200, err, map[string]any{"branch_id": id, "receipts": receipts, "relations_snapshot_seq": relSeq}, "Stage relations failed.")
	}
}
func (s *Server) handleBranchDiff(w http.ResponseWriter, r *http.Request) {
	id, cap, ok := s.branchCtx(w, r)
	targetID, okT := parseInt64Q(r, "target_branch_id", 0)
	if !ok || ((!okT || targetID < 0) && s.badReq(w, "Invalid target_branch_id.", "Provide a non-negative integer.")) || !s.mustAllowOp(w, cap, "read", "branch.diff") {
		return
	}
	if _, ok := s.mustAllowBranch(w, r.Context(), cap, id); !ok {
		return
	}
	if _, ok := s.mustAllowBranch(w, r.Context(), cap, targetID); !ok {
		return
	}
	d, err := s.store.DiffBranch(r.Context(), id, targetID, s.secretFields)
	if !s.ok(w, err, "Branch diff failed.") {
		return
	}
	muts := make([]map[string]any, 0, len(d.Mutations))
	for _, m := range d.Mutations {
		ns := cmpOr(strings.TrimSpace(m.NamespaceID), defaultNamespaceID)
		if !cap.AllowsNamespace(ns) || !cap.AllowsPlane(m.Plane) || !ownership.AllowsReadScope(cap, m.KindID) {
			continue
		}
		f, red := redactMapWithPolicy(filterMapByScope(cap, m.KindID, m.Fields), m.KindID, m.Plane == "observed" && isAgentRestricted(cap), redactPolicy{secrets: s.secretFields, sens: s.fieldSensitivities, cap: cap})
		item := map[string]any{"op": m.Op, "namespace_id": ns, "kind_id": m.KindID, "entity_id": m.EntityID, "plane": m.Plane, "fields": f, "untrusted_observed": m.Plane == "observed", "untrusted_redacted": red}
		if m.TemplateOriginRef != "" {
			item["template_origin_ref"] = m.TemplateOriginRef
		}
		muts = append(muts, item)
	}
	conflicts, _ := s.filterAndRedactConflicts(d.Conflicts, cap, 0)
	s.writeJSON(w, 200, map[string]any{"source_branch_id": d.SourceBranchID, "target_branch_id": d.TargetBranchID, "base_snapshot_seq": d.BaseSnapshotSeq, "source_snapshot_seq": d.SourceSnapshotSeq, "target_snapshot_seq": d.TargetSnapshotSeq, "mutations": muts, "dag_edges": d.DAGEdges, "conflicts": conflicts})
}
func (s *Server) handleListEntities(w http.ResponseWriter, r *http.Request) {
	id, cap, ok := s.branchCtx(w, r)
	if !ok || !s.mustAllowOp(w, cap, "read", "entity.query", "entity.list") {
		return
	}
	q, kind := r.URL.Query(), strings.TrimSpace(r.URL.Query().Get("kind"))
	limit, ok1 := parseInt64Q(r, "limit", 50)
	maxScan, ok2 := parseInt64Q(r, "max_scan_rows", 500)
	seq, ok3 := parseInt64Q(r, "snapshot_seq", -1)
	if kind == "" || !ok1 || !ok2 || !ok3 || (q.Get("snapshot_seq") != "" && seq < 0) {
		s.badReq(w, "kind and valid integer params required.", "Supply ?kind=<pack.Kind>.")
		return
	}
	if _, ok := s.mustAllowBranch(w, r.Context(), cap, id); !ok {
		return
	}
	nsID, ok := s.mustAllowNamespace(w, cap, q.Get("namespace_id"))
	if !ok {
		return
	}
	if !ownership.AllowsReadScope(cap, kind) {
		s.errJSON(w, 403, "SCOPE_FORBIDDEN", "Capability denies read access to this kind.", "Request a schema scope covering this kind.")
		return
	}
	rawIncInt, rawIncObs := q.Get("include_intended"), q.Get("include_observed")
	if rawIncInt == "true" && !s.mustAllowPlane(w, cap, "intended") {
		return
	}
	if rawIncObs == "true" && !s.mustAllowPlane(w, cap, "observed") {
		return
	}
	incInt := rawIncInt != "false" && cap.AllowsPlane("intended")
	incObs := rawIncObs != "false" && cap.AllowsPlane("observed")
	if !incInt && !incObs {
		s.errJSON(w, 403, "PLANE_FORBIDDEN", "Capability denies access to requested planes.", "Add intended or observed to allowed_planes.")
		return
	}
	snapPtr := map[bool]*int64{true: &seq}[q.Get("snapshot_seq") != ""]
	eqFilters, okEq := s.parseEqualsFilters(w, r.Context(), cap, kind, q)
	if !okEq {
		return
	}
	if page, err := s.store.QueryOverlay(r.Context(), kernel.OverlayQuery{BranchID: id, SnapshotSeq: snapPtr, NamespaceID: nsID, KindID: kind, IncludeIntended: incInt, IncludeObserved: incObs, EqualsFilters: eqFilters, AllowBoundedScan: len(eqFilters) > 0, Limit: int(limit), MaxScanRows: int(maxScan), Cursor: q.Get("cursor"), CursorKeys: s.cursorKeys, Now: s.now()}); s.ok(w, err, "Query entities failed.") {
		var owners map[string]string
		if len(page.Items) > 0 && cap.AllowsPlane("intended") {
			pageIDs := mapSlice(page.Items, func(ev kernel.EntityView) string { return ev.EntityID })
			owners, _ = s.store.LoadManagedOwners(r.Context(), kind, pageIDs)
		}
		items := mapSlice(page.Items, func(ev kernel.EntityView) entityDTO {
			dto := filterEntityDTO(ev, cap, s.secretFields, s.fieldSensitivities)
			dto.ManagedFields = projectIntendedManagedFields(owners, ev.EntityID, kind, cap, s.currentOverlay())
			return dto
		})
		s.writeJSON(w, 200, map[string]any{"snapshot_id": page.SnapshotID, "items": items, "next_cursor": page.NextCursor, "truncated": page.Truncated, "scanned_rows": page.ScannedRows})
	}
}
func (s *Server) handleGetEntity(w http.ResponseWriter, r *http.Request) {
	id, cap, ok := s.branchCtx(w, r)
	if !ok || !s.mustAllowOp(w, cap, "read", "entity.read", "entity.get", "entity.query") {
		return
	}
	if _, ok := s.mustAllowBranch(w, r.Context(), cap, id); !ok {
		return
	}
	kind, eid := r.PathValue("kind"), r.PathValue("entity_id")
	if !ownership.AllowsReadScope(cap, kind) {
		s.errJSON(w, 403, "SCOPE_FORBIDDEN", "Capability denies read access to this kind.", "Request a schema scope covering this kind.")
		return
	}
	b, err := s.store.GetBranch(r.Context(), id)
	seq, okS := parseInt64Q(r, "snapshot_seq", b.LastSnapshotSeq)
	if !s.ok(w, err, "Branch lookup failed.") || ((!okS || seq < 0) && s.badReq(w, "Invalid snapshot_seq.", "Provide a non-negative integer.")) {
		return
	}
	ev, found, err := s.store.ReadEntity(r.Context(), id, seq, kind, eid)
	if !s.ok(w, err, "Entity read failed.") || (!found && s.notFound(w, eid, "Entity not found at snapshot.", "Verify branch_id, kind, entity_id, and snapshot_seq.")) {
		return
	}
	if _, ok := s.mustAllowNamespace(w, cap, ev.NamespaceID); !ok {
		return
	}
	if !cap.AllowsPlane("intended") && !cap.AllowsPlane("observed") {
		s.errJSON(w, 403, "PLANE_FORBIDDEN", "Capability denies access to requested planes.", "Add intended or observed to allowed_planes.")
		return
	}
	dto := filterEntityDTO(ev, cap, s.secretFields, s.fieldSensitivities)
	if cap.AllowsPlane("intended") {
		if owners, oErr := s.store.LoadManagedOwners(r.Context(), kind, []string{eid}); oErr == nil && len(owners) > 0 {
			dto.ManagedFields = projectIntendedManagedFields(owners, eid, kind, cap, s.currentOverlay())
		}
	}
	s.writeJSON(w, 200, dto)
}

func projectIntendedManagedFields(owners map[string]string, entityID, kind string, cap auth.Capability, ov *Overlay) map[string]string {
	if len(owners) == 0 || !cap.AllowsPlane("intended") {
		return nil
	}
	var out map[string]string
	setField := func(f, owner string) {
		if out == nil {
			out = map[string]string{}
		}
		out[f] = redactLogString(owner)
	}
	for k, owner := range owners {
		p := strings.SplitN(k, ":", 3)
		if len(p) != 3 || !strings.EqualFold(p[0], entityID) || p[1] != "intended" || p[2] != "*" {
			continue
		}
		expanded := false
		if ov != nil {
			for _, kd := range ov.kinds {
				if kd.KindID == kind {
					expanded = true
					for _, fd := range kd.Fields {
						if (fd.Plane == "" || fd.Plane == "intended" || fd.Plane == "paired") && fieldAllowedByReadScope(cap, kind, fd.Name) {
							setField(fd.Name, owner)
						}
					}
					break
				}
			}
		}
		if !expanded {
			setField("*", owner)
		}
	}
	for k, owner := range owners {
		p := strings.SplitN(k, ":", 3)
		if len(p) == 3 && strings.EqualFold(p[0], entityID) && p[1] == "intended" && p[2] != "*" && fieldAllowedByReadScope(cap, kind, p[2]) {
			setField(p[2], owner)
		}
	}
	return out
}
func (s *Server) handleNeighborhood(w http.ResponseWriter, r *http.Request) {
	id, cap, ok := s.branchCtx(w, r)
	if !ok || !s.mustAllowOp(w, cap, "read", "graph.neighborhood") {
		return
	}
	if _, ok := s.mustAllowBranch(w, r.Context(), cap, id); !ok {
		return
	}
	q := r.URL.Query()
	hops, ok1 := parseInt64Q(r, "max_hops", 2)
	maxE, ok2 := parseInt64Q(r, "max_entities", 50)
	maxR, ok3 := parseInt64Q(r, "max_relations", 100)
	seq, ok4 := parseInt64Q(r, "snapshot_seq", 0)
	if !ok1 || !ok2 || !ok3 || !ok4 || hops < 1 || hops > 4 || maxE < 1 || maxE > 200 || maxR < 1 || maxR > 500 || seq < 0 {
		s.badReq(w, "Neighborhood bounds exceed limits (max_hops<=4, max_entities<=200, max_relations<=500).", "Lower query bounds.")
		return
	}
	plane := strings.TrimSpace(q.Get("plane"))
	if plane != "" && plane != "both" && plane != "all" {
		if !s.mustAllowPlane(w, cap, plane) {
			return
		}
	} else if allowInt, allowObs := cap.AllowsPlane("intended"), cap.AllowsPlane("observed"); !allowInt && !allowObs {
		s.errJSON(w, 403, "PLANE_FORBIDDEN", "Capability denies access to requested planes.", "Add intended or observed to allowed_planes.")
		return
	} else if plane == "" && allowInt != allowObs {
		plane = map[bool]string{true: "intended", false: "observed"}[allowInt]
	}
	if q.Get("snapshot_seq") == "" {
		if b, err := s.store.GetBranch(r.Context(), id); err == nil {
			seq = b.LastSnapshotSeq
		}
	}
	page, err := s.store.QueryNeighborhood(r.Context(), kernel.NeighborhoodQuery{BranchID: id, SnapshotSeq: seq, SeedIDs: splitQueryList(q["seed_ids"]), RelationKinds: splitQueryList(q["relation_kinds"]), Plane: plane, MaxHops: int(hops), MaxEntities: int(maxE), MaxRelations: int(maxR), Cursor: q.Get("cursor")})
	if !s.ok(w, err, "Neighborhood query failed.") {
		return
	}
	strip := isAgentRestricted(cap)
	entities := make([]entityDTO, 0, len(page.Entities))
	for _, ev := range page.Entities {
		if !cap.AllowsNamespace(cmpOr(strings.TrimSpace(ev.NamespaceID), defaultNamespaceID)) || !ownership.AllowsReadScope(cap, ev.KindID) {
			continue
		}
		entities = append(entities, filterEntityDTO(ev, cap, s.secretFields, s.fieldSensitivities))
	}
	rels := make([]relationDTO, 0, len(page.Relations))
	for _, rel := range page.Relations {
		ns := cmpOr(strings.TrimSpace(rel.NamespaceID), defaultNamespaceID)
		if !cap.AllowsNamespace(ns) || !cap.AllowsPlane(rel.Plane) {
			continue
		}
		attrs, red := redactMap(rel.Attrs, "", rel.Plane == "observed" && strip, s.secretFields)
		rels = append(rels, relationDTO{Op: rel.Op, RelationID: rel.RelationID, NamespaceID: ns, RelationKind: rel.RelationKind, Plane: rel.Plane, SrcID: rel.SrcID, DstID: rel.DstID, Attrs: attrs, UntrustedObs: rel.Plane == "observed", UntrustedRed: red})
	}
	s.writeJSON(w, 200, map[string]any{"branch_id": page.BranchID, "snapshot_id": fmt.Sprintf("%d@%d", page.BranchID, page.SnapshotSeq), "entities": entities, "relations": rels, "truncated": page.Truncated, "frontier_truncated_ids": page.FrontierTruncatedIDs, "paginatable": page.Paginatable, "next_cursor": page.NextCursor})
}
func (s *Server) handleListDrift(w http.ResponseWriter, r *http.Request) {
	id, cap, ok := s.branchCtx(w, r)
	if !ok || !s.mustAllowOp(w, cap, "read", "drift.list") {
		return
	}
	if _, ok := s.mustAllowBranch(w, r.Context(), cap, id); !ok {
		return
	}
	allowInt, allowObs := cap.AllowsPlane("intended"), cap.AllowsPlane("observed")
	if !allowInt && !allowObs {
		s.errJSON(w, 403, "PLANE_FORBIDDEN", "Capability denies access to drift planes.", "Add intended or observed to allowed_planes.")
		return
	}
	recs, err := s.store.ListOpenDrift(r.Context(), id)
	if !s.ok(w, err, "List drift failed.") {
		return
	}
	filtered := slices.DeleteFunc(slices.Clone(recs), func(d kernel.DriftRecord) bool {
		return !ownership.AllowsReadScope(cap, d.KindID) || !fieldAllowedByReadScope(cap, d.KindID, d.FieldName)
	})
	trunc, strip := len(filtered) > 200, isAgentRestricted(cap)
	if trunc {
		filtered = filtered[:200]
	}
	items := mapSlice(filtered, func(d kernel.DriftRecord) map[string]any {
		var iv, ov any
		var red bool
		pol := redactPolicy{secrets: s.secretFields, sens: s.fieldSensitivities, cap: cap}
		if allowInt {
			iv, _ = redactValueWithPolicy(d.IntendedValue, d.KindID, d.FieldName, false, pol)
		}
		if allowObs {
			ov, red = redactValueWithPolicy(d.ObservedValue, d.KindID, d.FieldName, strip, pol)
		}
		return map[string]any{"drift_id": d.DriftID, "branch_id": d.BranchID, "entity_id": d.EntityID, "kind_id": d.KindID, "field_name": d.FieldName, "intended_value": iv, "observed_value": ov, "intended_snapshot_id": d.IntendedSnapshotID, "observed_snapshot_id": d.ObservedSnapshotID, "status": d.Status, "severity": d.Severity, "detected_snap_seq": d.DetectedSnapSeq, "untrusted_observed": allowObs, "untrusted_redacted": red}
	})
	s.writeJSON(w, 200, map[string]any{"branch_id": id, "items": items, "truncated": trunc})
}
func (s *Server) handleAdoptDrift(w http.ResponseWriter, r *http.Request) {
	var req adoptDriftReq
	srcID, cap, _, ok := s.branchJSON(w, r, &req)
	if !ok || (len(req.DriftIDs) == 0 && s.badReq(w, "drift_ids must not be empty.", "Select open drift_id values.")) {
		return
	}
	if req.TargetBranchID != nil && *req.TargetBranchID <= 0 {
		s.errJSON(w, 403, "DIRECT_MAIN_WRITE_FORBIDDEN", "Cannot adopt drift directly onto main.", "Omit target_branch_id or specify > 0.")
		return
	}
	if !s.mustAllowOp(w, cap, "write", "commit", "branch.patch", "drift.adopt", "drift.adopt_to_branch") {
		return
	}
	if !s.mustAllowPlane(w, cap, "intended") {
		return
	}
	srcBranch, ok := s.mustAllowBranch(w, r.Context(), cap, srcID)
	if !ok {
		return
	}
	var targetBranch kernel.BranchRecord
	if req.TargetBranchID != nil {
		var tOK bool
		if targetBranch, tOK = s.mustAllowBranch(w, r.Context(), cap, *req.TargetBranchID); !tOK {
			return
		}
	}
	open, err := s.store.ListOpenDrift(r.Context(), srcID)
	if !s.ok(w, err, "List open drift failed.") {
		return
	}
	byID := make(map[string]kernel.DriftRecord, len(open))
	for _, d := range open {
		byID[d.DriftID] = d
	}
	seqCache := map[int64]int64{}
	if req.TargetBranchID != nil {
		seqCache[*req.TargetBranchID] = targetBranch.LastSnapshotSeq
	}
	lookupNS := func(d kernel.DriftRecord) (string, bool) {
		cands := []int64{}
		if req.TargetBranchID != nil {
			cands = append(cands, *req.TargetBranchID)
		}
		for _, bid := range []int64{d.BranchID, srcID, 0} {
			if !slices.Contains(cands, bid) {
				cands = append(cands, bid)
			}
		}
		for _, bid := range cands {
			seq, hit := seqCache[bid]
			if !hit {
				b, bErr := s.store.GetBranch(r.Context(), bid)
				if !s.ok(w, bErr, "Branch lookup failed.") {
					return "", false
				}
				seq, seqCache[bid] = b.LastSnapshotSeq, b.LastSnapshotSeq
			}
			ev, found, rErr := s.store.ReadEntity(r.Context(), bid, seq, d.KindID, d.EntityID)
			if !s.ok(w, rErr, "Read target entity failed.") || found {
				return cmpOr(strings.TrimSpace(ev.NamespaceID), defaultNamespaceID), rErr == nil
			}
		}
		return defaultNamespaceID, true
	}
	idx, nsCache, muts := map[string]int{}, map[string]string{}, []kernel.EntityMutation{}
	for _, did := range req.DriftIDs {
		d, exists := byID[did]
		if !exists {
			s.errJSON(w, 404, "NOT_FOUND", fmt.Sprintf("Open drift %q not found on branch %d.", did, srcID), "Refresh open drift and retry.")
			return
		}
		key := d.KindID + "\x00" + d.EntityID
		if _, cached := nsCache[key]; !cached {
			nsID, nsOK := lookupNS(d)
			if !nsOK {
				return
			}
			nsCache[key] = nsID
		}
		if _, ok := s.mustAllowNamespace(w, cap, nsCache[key]); !ok {
			return
		}
		if i, seen := idx[key]; seen {
			muts[i].Fields[d.FieldName] = d.ObservedValue
		} else {
			idx[key], muts = len(muts), append(muts, kernel.EntityMutation{Op: "update", NamespaceID: nsCache[key], KindID: d.KindID, EntityID: d.EntityID, Plane: "intended", Fields: map[string]any{d.FieldName: d.ObservedValue}, Slots: nil})
		}
	}
	evalBranch := srcBranch
	if req.TargetBranchID != nil {
		evalBranch = targetBranch
	}
	dec, stop := s.evalOwnership(w, r.Context(), cap, evalBranch, "strict_atomic", muts)
	if stop {
		return
	}
	targetID, created := srcID, false
	if req.TargetBranchID != nil {
		targetID = *req.TargetBranchID
	} else if srcID == 0 {
		nb, err := s.store.CreateBranch(r.Context(), kernel.BranchSpec{BranchID: randomBranchID(), Name: cmpOr(strings.TrimSpace(req.BranchName), fmt.Sprintf("adopt-drift-%d", s.now().Unix()))})
		if !s.ok(w, err, "Create branch for drift adoption failed.") {
			return
		}
		targetID, created = nb.BranchID, true
	}
	rcpt, err := s.store.CommitMutation(r.Context(), kernel.MutationBatch{BranchID: targetID, CommitPlane: "intended", PrincipalID: cap.PrincipalID, PrincipalType: cap.PrincipalType, ActorID: cap.ActorID, CausalRequestID: reqIDFromCtx(r.Context()), Entities: dec.Accepted})
	if !s.ok(w, err, "Commit mutation failed.") {
		if created {
			_, _ = s.store.AbortBranch(r.Context(), targetID, cap.PrincipalID, cap.IssuedAt)
		}
		return
	}
	s.writeJSON(w, map[bool]int{true: 201, false: 200}[created], map[string]any{"branch_id": targetID, "created_branch": created, "receipt": rcpt})
}
func (s *Server) handleMergeBranch(w http.ResponseWriter, r *http.Request) {
	var req mergeBranchReq
	id, cap, raw, ok := s.branchJSON(w, r, &req)
	if !ok {
		return
	}
	if (id == 0 || req.TargetBranchID == 0) && cap.PrincipalType == "agent" {
		s.errJSON(w, 403, "DIRECT_MAIN_WRITE_FORBIDDEN", "Direct writes to main are forbidden.", "Open a Branch and merge.")
		return
	}
	if req.TargetBranchID < 0 || id == 0 || id == req.TargetBranchID {
		s.badReq(w, "Invalid merge source or target branch id.", "Specify source branch > 0 distinct from non-negative target_branch_id.")
		return
	}
	if !s.mustAllowOp(w, cap, "merge", "branch.merge", "write", "commit") {
		return
	}
	srcBranch, ok := s.mustAllowBranch(w, r.Context(), cap, id)
	if !ok {
		return
	}
	if _, ok := s.mustAllowBranch(w, r.Context(), cap, req.TargetBranchID); !ok {
		return
	}
	if srcBranch.Status == "open" && !s.evalDiffOwnership(w, r.Context(), cap, id, req.TargetBranchID) {
		return
	}
	if !s.check4EyesMerge(w, r, cap, id, req.ProposalID, req.BreakGlass, req.BreakGlassRationale) {
		return
	}
	sum := sha256.Sum256([]byte(r.Method + "\n" + r.URL.Path + "\n" + strconv.FormatInt(id, 10) + "\n" + string(raw)))
	if res, err := s.store.MergeBranch(r.Context(), kernel.MergeRequest{SourceBranchID: id, TargetBranchID: req.TargetBranchID, ExpectedBundleID: req.ExpectedBundleID, PrincipalID: cap.PrincipalID, PrincipalType: cap.PrincipalType, ActorID: cap.ActorID, CausalRequestID: reqIDFromCtx(r.Context()), ProposalID: req.ProposalID, IdempotencyKey: cmpOr(strings.TrimSpace(r.Header.Get("Idempotency-Key")), strings.TrimSpace(req.IdempotencyKey)), ExpectedIntendedSeq: req.ExpectedIntendedSeq, TokenIssuedAt: cap.IssuedAt, RequestDigest: sum[:], SecretFields: s.secretFields, UpdateManagedFields: req.UpdateManagedFields}); s.ok(w, err, "Merge branch failed.") {
		s.writeMergeResult(w, res, cap, nil)
	}
}
func (s *Server) handleAllocatePool(w http.ResponseWriter, r *http.Request) {
	var wire struct {
		BranchID     int64                     `json:"branch_id"`
		BindingID    int64                     `json:"binding_id"`
		NamespaceID  string                    `json:"namespace_id,omitempty"`
		SupernetCIDR string                    `json:"supernet_cidr,omitempty"`
		ScopeValues  []kernel.UniqueFieldValue `json:"scope_values,omitempty"`
		ScopeKey     string                    `json:"scope_key,omitempty"`
		PrefixLen    int                       `json:"prefix_len,omitempty"`
		RangeKind    string                    `json:"range_kind,omitempty"`
		PoolMin      int64                     `json:"pool_min,omitempty"`
		PoolMax      int64                     `json:"pool_max,omitempty"`
		SpanSize     int64                     `json:"span_size,omitempty"`
		RangeSize    int64                     `json:"range_size,omitempty"`
		TTLSeconds   int64                     `json:"ttl_seconds,omitempty"`
	}
	if _, ok := s.readStrictJSON(w, r, s.maxBodyBytes, &wire); !ok {
		return
	}
	span, scopeVals := map[bool]int64{true: wire.SpanSize, false: wire.RangeSize}[wire.SpanSize != 0], wire.ScopeValues
	if len(scopeVals) == 0 && strings.TrimSpace(wire.ScopeKey) != "" {
		for _, part := range strings.Split(wire.ScopeKey, ",") {
			_, v, hasEq := strings.Cut(strings.TrimSpace(part), "=")
			scopeVals = append(scopeVals, encodeUniqueFieldVal(map[bool]string{true: v, false: strings.TrimSpace(part)}[hasEq]))
		}
	}
	supernet, rKind, pMin, pMax := strings.TrimSpace(wire.SupernetCIDR), strings.TrimSpace(wire.RangeKind), wire.PoolMin, wire.PoolMax
	if supernet == "" && wire.PrefixLen > 0 {
		supernet = map[bool]string{true: "fd00::/48", false: "10.0.0.0/8"}[wire.PrefixLen > 32]
	} else if supernet == "" && rKind == "" && span > 0 {
		rKind = "int4range"
		if bs, err := s.store.ListConstraintBindings(r.Context(), "", ""); err == nil {
			for _, b := range bs {
				if b.BindingID == wire.BindingID {
					rKind = s.resolveRangeKind(b.TargetKind, cmpOr(firstStr(b.TargetFields), ""), b.Config)
				}
			}
		}
	}
	if rKind != "" && pMin == 0 && pMax == 0 {
		pMin, pMax = 1, map[bool]int64{true: math.MaxInt32, false: math.MaxInt64 - 1}[rKind == "int4range"]
	}
	req := kernel.PoolAllocRequest{BranchID: wire.BranchID, BindingID: wire.BindingID, NamespaceID: wire.NamespaceID, SupernetCIDR: supernet, ScopeValues: scopeVals, PrefixLen: wire.PrefixLen, RangeKind: rKind, PoolMin: pMin, PoolMax: pMax, SpanSize: span, TTL: time.Duration(wire.TTLSeconds) * time.Second}
	cap := capFromCtx(r.Context())
	if req.BranchID == 0 && cap.PrincipalType == "agent" {
		s.rejectMain(w, cap, "")
		return
	}
	if !s.mustAllowOp(w, cap, "write", "commit", "pool.allocate_next", "allocate") || !s.mustAllowPlane(w, cap, "intended") {
		return
	}
	if _, ok := s.mustAllowBranch(w, r.Context(), cap, req.BranchID); !ok {
		return
	}
	nsID, ok := s.mustAllowNamespace(w, cap, req.NamespaceID)
	if !ok {
		return
	}
	req.NamespaceID = nsID
	lease, err := s.store.AllocateFromPool(r.Context(), req)
	s.finish(w, 200, err, lease, "Pool allocation failed.")
}
func (s *Server) handleReleaseLease(w http.ResponseWriter, r *http.Request) {
	id, cap, ok := s.branchCtx(w, r)
	if !ok || (id == 0 && cap.PrincipalType == "agent" && s.rejectMain(w, cap, "")) {
		return
	}
	if !s.mustAllowOp(w, cap, "write", "commit", "pool.release", "pool.allocate_next", "delete") {
		return
	}
	if _, ok := s.mustAllowBranch(w, r.Context(), cap, id); !ok {
		return
	}
	lid := r.PathValue("lease_id")
	s.finish(w, 200, s.store.ReleasePoolLease(r.Context(), id, lid), map[string]any{"released": true, "branch_id": id, "lease_id": lid}, "Release pool lease failed.")
}
func (s *Server) handleGetProvenance(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	if !s.mustAllowOp(w, cap, "read", "provenance.get", "provenance.read") {
		return
	}
	rec, found, err := s.store.GetProvenance(r.Context(), r.PathValue("id"))
	if !s.ok(w, err, "Provenance lookup failed.") || (!found && s.notFound(w, "", "Provenance record not found.", "Verify provenance_id.")) {
		return
	}
	if _, ok := s.mustAllowBranch(w, r.Context(), cap, rec.BranchID); !ok {
		return
	}
	s.writeJSON(w, 200, s.formatProvenanceDTO(rec, cap))
}
func (s *Server) notFound(w http.ResponseWriter, eid, msg, hint string) bool {
	s.writeErr(w, 404, errorResponse{Code: "NOT_FOUND", EntityID: eid, Message: msg, FixHint: hint})
	return true
}
func (s *Server) badReq(w http.ResponseWriter, msg, hint string) bool {
	s.errJSON(w, 400, "INVALID_REQUEST", msg, hint)
	return true
}
func (s *Server) ok(w http.ResponseWriter, err error, fb string) bool {
	if err != nil {
		s.writeStoreErr(w, err, fb)
		return false
	}
	return true
}
func (s *Server) finish(w http.ResponseWriter, status int, err error, body any, fb string) {
	if s.ok(w, err, fb) {
		s.writeJSON(w, status, body)
	}
}
func (s *Server) branchCtx(w http.ResponseWriter, r *http.Request) (int64, auth.Capability, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 0 {
		s.badReq(w, "Invalid branch id.", "Supply a non-negative integer branch id.")
		return 0, auth.Capability{}, false
	}
	return id, capFromCtx(r.Context()), true
}
func (s *Server) branchJSON(w http.ResponseWriter, r *http.Request, dst any) (int64, auth.Capability, []byte, bool) {
	id, cap, ok := s.branchCtx(w, r)
	if !ok {
		return 0, cap, nil, false
	}
	raw, ok := s.readStrictJSON(w, r, s.maxBodyBytes, dst)
	return id, cap, raw, ok
}
func (s *Server) rejectMain(w http.ResponseWriter, cap auth.Capability, msg string) bool {
	if cap.PrincipalType == "agent" {
		s.errJSON(w, 403, "DIRECT_MAIN_WRITE_FORBIDDEN", "Direct writes to main are forbidden.", "Open a Branch and merge.")
	} else {
		s.badReq(w, msg, "Specify a branch id > 0.")
	}
	return true
}
func (s *Server) commitChecked(w http.ResponseWriter, ctx context.Context, cap auth.Capability, branch kernel.BranchRecord, muts []kernel.EntityMutation) ([]kernel.CommitReceipt, bool) {
	if len(muts) == 0 {
		return nil, true
	}
	dec, stop := s.evalOwnership(w, ctx, cap, branch, "strict_atomic", muts)
	if stop {
		return nil, false
	}
	var receipts []kernel.CommitReceipt
	for _, p := range []string{"intended", "observed"} {
		var g []kernel.EntityMutation
		for _, m := range dec.Accepted {
			if m.Plane == p {
				g = append(g, m)
			}
		}
		if len(g) == 0 {
			continue
		}
		var dagEdges []kernel.DAGEdgeWrite
		if p == "intended" {
			var ok bool
			if g, dagEdges, ok = s.synthesizeIntendedSlots(w, ctx, branch, g); !ok {
				return nil, false
			}
		}
		rcpt, err := s.store.CommitMutation(ctx, kernel.MutationBatch{BranchID: branch.BranchID, CommitPlane: p, PrincipalID: cap.PrincipalID, PrincipalType: cap.PrincipalType, ActorID: cap.ActorID, CausalRequestID: reqIDFromCtx(ctx), Entities: g, DAGEdges: dagEdges, SecretFields: s.secretFields})
		if !s.ok(w, err, "Commit mutation failed.") {
			return nil, false
		}
		receipts = append(receipts, rcpt)
	}
	return receipts, true
}
func (s *Server) evalOwnership(w http.ResponseWriter, ctx context.Context, cap auth.Capability, branch kernel.BranchRecord, mode string, muts []kernel.EntityMutation) (ownership.BatchDecision, bool) {
	byKind, owners := map[string][]string{}, map[string]string{}
	for _, m := range muts {
		byKind[m.KindID] = append(byKind[m.KindID], m.EntityID)
	}
	for k, ids := range byKind {
		part, err := s.store.LoadManagedOwners(ctx, k, ids)
		if !s.ok(w, err, "Load managed field owners failed.") {
			return ownership.BatchDecision{}, true
		}
		maps.Copy(owners, part)
	}
	var filterFn func(string, string) (bool, error)
	if slices.ContainsFunc(cap.SchemaScopes, func(sc auth.SchemaScope) bool { return strings.TrimSpace(sc.EntityFilter) != "" }) {
		filterFn = s.buildEntityFilter(ctx, cap, branch, muts)
	}
	var filterStoreErr error
	wrappedFilter := filterFn
	if filterFn != nil {
		wrappedFilter = func(kindID, entityID string) (bool, error) {
			ok, err := filterFn(kindID, entityID)
			if err != nil {
				filterStoreErr = err
			}
			return ok, err
		}
	}
	dec, err := ownership.EvaluateBatch(cap, mode, muts, s.fieldRules, owners, wrappedFilter)
	if err != nil {
		if filterStoreErr != nil {
			s.writeStoreErr(w, filterStoreErr, "Evaluate entity_filter failed.")
			return dec, true
		}
		return dec, s.badReq(w, err.Error(), "Verify plane values, field names, and entity_filter syntax.")
	}
	if mode == "strict_atomic" && len(dec.Rejected) > 0 {
		s.writeJSON(w, 403, map[string]any{"code": "FIELD_OWNER_VIOLATION", "message": "Mutation rejected by ownership policy.", "fix_hint": "Request an ownership handoff or adjust field_mask.", "retryable": false, "rejected": redactRejected(dec.Rejected)})
		return dec, true
	}
	return dec, false
}

func (s *Server) buildEntityFilter(ctx context.Context, cap auth.Capability, branch kernel.BranchRecord, muts []kernel.EntityMutation) func(string, string) (bool, error) {
	incomingIntended := make(map[string]map[string]any, len(muts))
	incomingNS := make(map[string]string, len(muts))
	for _, m := range muts {
		ek := m.KindID + "\x00" + m.EntityID
		if incomingNS[ek] == "" && m.NamespaceID != "" {
			incomingNS[ek] = m.NamespaceID
		}
		if m.Plane == "intended" && len(m.Fields) > 0 {
			cur := incomingIntended[ek]
			if cur == nil {
				cur = make(map[string]any, len(m.Fields))
				incomingIntended[ek] = cur
			}
			maps.Copy(cur, m.Fields)
		}
	}
	type cachedEntity struct {
		ev    kernel.EntityView
		found bool
	}
	cache := map[string]cachedEntity{}
	branchResolved := branch.BranchID != 0 || branch.LastSnapshotSeq > 0
	return func(kindID, entityID string) (bool, error) {
		var scopes []auth.SchemaScope
		for _, sc := range cap.SchemaScopes {
			if schemaScopeMatchesKind(sc, kindID) {
				if strings.TrimSpace(sc.EntityFilter) == "" || strings.TrimSpace(sc.EntityFilter) == "*" {
					return true, nil
				}
				scopes = append(scopes, sc)
			}
		}
		if len(scopes) == 0 {
			return false, nil
		}
		if !branchResolved {
			branchResolved = true
			if b, err := s.store.GetBranch(ctx, 0); err == nil {
				branch = b
			}
		}
		ek := kindID + "\x00" + entityID
		ce, hit := cache[ek]
		if !hit {
			ev, found, err := s.store.ReadEntity(ctx, branch.BranchID, branch.LastSnapshotSeq, kindID, entityID)
			if err != nil {
				return false, err
			}
			ce = cachedEntity{ev: ev, found: found}
			cache[ek] = ce
		}
		nsID := cmpOr(ce.ev.NamespaceID, cmpOr(incomingNS[ek], defaultNamespaceID))
		inc := incomingIntended[ek]
		for _, sc := range scopes {
			if ce.found {
				okLive, err := evalEntityFilterExpr(sc.EntityFilter, entityID, nsID, ce.ev.Intended)
				if err != nil {
					return false, nil
				}
				if !okLive {
					continue
				}
				if len(inc) > 0 {
					merged := make(map[string]any, len(ce.ev.Intended)+len(inc))
					maps.Copy(merged, ce.ev.Intended)
					maps.Copy(merged, inc)
					if okPost, err := evalEntityFilterExpr(sc.EntityFilter, entityID, nsID, merged); err != nil || !okPost {
						continue
					}
				}
				return true, nil
			}
			if okNew, err := evalEntityFilterExpr(sc.EntityFilter, entityID, nsID, inc); err == nil && okNew {
				return true, nil
			}
		}
		return false, nil
	}
}

func schemaScopeMatchesKind(sc auth.SchemaScope, kindID string) bool {
	if sc.Kind == "*" {
		return sc.PackID == "" || sc.PackID == "*" || strings.HasPrefix(kindID, sc.PackID+".")
	}
	if sc.PackID != "" {
		return sc.PackID+"."+sc.Kind == kindID || (strings.HasPrefix(sc.Kind, sc.PackID+".") && sc.Kind == kindID)
	}
	return sc.Kind == kindID
}

func evalEntityFilterExpr(expr, entityID, nsID string, fields map[string]any) (bool, error) {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" || trimmed == "*" {
		return true, nil
	}
	for _, rawClause := range strings.Split(trimmed, "&&") {
		clause := strings.TrimSpace(rawClause)
		if clause == "" {
			return false, errors.New("empty entity_filter clause")
		}
		neg := false
		lhs, rhs, ok := strings.Cut(clause, "==")
		if !ok {
			if lhs, rhs, ok = strings.Cut(clause, "!="); ok {
				neg = true
			} else if lhs, rhs, ok = strings.Cut(clause, "="); !ok {
				return false, fmt.Errorf("unsupported entity_filter clause %q", clause)
			}
		}
		key := strings.TrimPrefix(strings.TrimSpace(lhs), "intended.")
		if key == "" {
			return false, fmt.Errorf("empty entity_filter key in %q", clause)
		}
		want := unquoteFilterLiteral(strings.TrimSpace(rhs))
		var got string
		var present bool
		switch key {
		case "entity_id", "id":
			got, present = entityID, entityID != ""
		case "namespace_id":
			got, present = nsID, nsID != ""
		default:
			if fields != nil {
				rawVal, exists := fields[key]
				present = exists && rawVal != nil
				if present {
					got = scalarString(rawVal)
				}
			}
		}
		matched := present && (got == want || (isUUIDLike(want) && strings.EqualFold(got, want)))
		if neg {
			matched = !matched
		}
		if !matched {
			return false, nil
		}
	}
	return true, nil
}

func unquoteFilterLiteral(s string) string {
	if len(s) >= 2 && ((s[0] == '\'' && s[len(s)-1] == '\'') || (s[0] == '"' && s[len(s)-1] == '"')) {
		return s[1 : len(s)-1]
	}
	return s
}
func (s *Server) writeStoreErr(w http.ResponseWriter, err error, fb string) {
	var ce *kernel.ConstraintError
	if errors.As(err, &ce) {
		var witness map[string]any
		if ce.WitnessEntityID != "" || len(ce.WitnessPath) > 0 || ce.BindingID != 0 || len(ce.FreeGapsHint) > 0 {
			witness = map[string]any{"entity_id": ce.WitnessEntityID, "path": ce.WitnessPath, "binding_id": ce.BindingID}
			if len(ce.WitnessPath) > 0 {
				witness["cycle_witness_path"] = ce.WitnessPath
			}
			if len(ce.FreeGapsHint) > 0 {
				witness["free_gaps_hint"] = ce.FreeGapsHint
			}
		}
		s.writeErr(w, map[bool]int{true: storeErrStatus[ce.Code], false: 422}[storeErrStatus[ce.Code] > 0], errorResponse{Code: ce.Code, ConstraintKind: ce.ConstraintKind, EntityID: ce.EntityID, Message: ce.Message, Witness: witness, FixHint: ce.FixHint, Retryable: ce.Code == "DRY_RUN_BUSY" || ce.Code == "STALE_SNAPSHOT"})
		return
	}
	if strings.Contains(err.Error(), "no rows in result set") {
		s.notFound(w, "", "Requested record was not found.", "Verify the identifier and retry.")
	} else {
		s.deny(w, 500, "INTERNAL_ERROR", "", fb, "Inspect server logs and retry.", true)
	}
}
func (s *Server) writeMergeResult(w http.ResponseWriter, res kernel.MergeResult, cap auth.Capability, rejected []map[string]any) {
	out := map[string]any{"code": res.ErrorCode, "message": redactLogString(res.Message), "fix_hint": redactLogString(res.FixHint), "replayed": res.Replayed, "branch_id": res.BranchID, "snapshot_seq": res.SnapshotSeq, "snapshot_id": res.SnapshotID, "provenance_id": res.ProvenanceID, "outbox_seq": res.OutboxSeq, "drift_ids": res.DriftIDs, "conflicts": mapSlice(res.Conflicts, func(c kernel.MergeConflict) conflictDTO {
		return redactConflict(c, cap, s.secretFields, s.fieldSensitivities)
	})}
	if len(rejected) > 0 {
		out["rejected"] = rejected
	}
	s.writeJSON(w, res.HTTPStatus, out)
}
func (s *Server) checkRelsAllowed(w http.ResponseWriter, cap auth.Capability, rels []relationDTO) bool {
	for _, r := range rels {
		p := cmpOr(strings.TrimSpace(r.Plane), "intended")
		if !s.mustAllowPlane(w, cap, p) {
			return false
		}
		if _, ok := s.mustAllowNamespace(w, cap, r.NamespaceID); !ok {
			return false
		}
	}
	return true
}
func (s *Server) prepareDirectRelations(w http.ResponseWriter, ctx context.Context, branch kernel.BranchRecord, rels []relationDTO) ([]kernel.RelationEdge, []kernel.DAGEdgeWrite, bool) {
	if len(rels) == 0 {
		return nil, nil, true
	}
	out := make([]kernel.RelationEdge, 0, len(rels))
	var dagEdges []kernel.DAGEdgeWrite
	seen := make(map[string]bool, len(rels))
	bindingsCache := map[string][]kernel.ConstraintBindingRecord{}
	for _, r := range rels {
		op := strings.TrimSpace(r.Op)
		relID := strings.TrimSpace(r.RelationID)
		relKind := strings.TrimSpace(r.RelationKind)
		srcID := strings.TrimSpace(r.SrcID)
		dstID := strings.TrimSpace(r.DstID)
		plane := cmpOr(strings.TrimSpace(r.Plane), "intended")
		ns := cmpOr(strings.TrimSpace(r.NamespaceID), defaultNamespaceID)
		if (op != "create" && op != "update" && op != "delete") || relID == "" || relKind == "" || srcID == "" || dstID == "" || (plane != "intended" && plane != "observed") || seen[relID] {
			s.badReq(w, "Invalid or duplicate relation in ingest batch.", "Supply unique relation_id, src_id, dst_id, relation_kind, valid plane, and op create|update|delete.")
			return nil, nil, false
		}
		seen[relID] = true
		out = append(out, kernel.RelationEdge{Op: op, RelationID: relID, NamespaceID: ns, RelationKind: relKind, Plane: plane, SrcID: srcID, DstID: dstID, Attrs: r.Attrs})
		if plane != "intended" {
			continue
		}
		bs, cached := bindingsCache[relKind]
		if !cached {
			var err error
			bs, err = s.store.ListConstraintBindings(ctx, branch.PinnedSchemaBundleID, relKind)
			if err == nil && len(bs) == 0 && branch.PinnedSchemaBundleID != "" {
				bs, err = s.store.ListConstraintBindings(ctx, "", relKind)
			}
			if !s.ok(w, err, "Load relation constraint bindings failed.") {
				return nil, nil, false
			}
			bindingsCache[relKind] = bs
		}
		for _, b := range bs {
			if b.Primitive != "dag_acyclic" {
				continue
			}
			scopeVals := encodeUniqueFields(r.Attrs, b.ScopeFields)
			if op == "delete" || op == "update" {
				dagEdges = append(dagEdges, kernel.DAGEdgeWrite{Op: "delete", BindingID: b.BindingID, NamespaceID: ns, EdgeID: relID, SrcID: srcID, DstID: dstID, ScopeValues: scopeVals})
			}
			if op == "create" || op == "update" {
				dagEdges = append(dagEdges, kernel.DAGEdgeWrite{Op: "insert", BindingID: b.BindingID, NamespaceID: ns, EdgeID: relID, SrcID: srcID, DstID: dstID, ScopeValues: scopeVals, MaxTraversalNodes: cfgInt(b.Config, "max_traversal_nodes"), MaxWitnessHops: cfgInt(b.Config, "max_witness_hops")})
			}
		}
	}
	return out, dagEdges, true
}
func (s *Server) stageRels(ctx context.Context, branchID int64, rels []relationDTO, cap auth.Capability) (*int64, error) {
	var last *int64
	for _, plane := range []string{"intended", "observed"} {
		var batch []kernel.RelationEdge
		for _, r := range rels {
			if p := cmpOr(strings.TrimSpace(r.Plane), "intended"); p == plane {
				ns := cmpOr(strings.TrimSpace(r.NamespaceID), defaultNamespaceID)
				if !cap.AllowsNamespace(ns) {
					return nil, &kernel.ConstraintError{Code: "NAMESPACE_FORBIDDEN", ConstraintKind: "capability_namespace", Message: "Capability denies access to relation namespace.", FixHint: "Add the namespace to allowed_namespaces."}
				}
				batch = append(batch, kernel.RelationEdge{Op: r.Op, RelationID: r.RelationID, NamespaceID: ns, RelationKind: r.RelationKind, Plane: p, SrcID: r.SrcID, DstID: r.DstID, Attrs: r.Attrs})
			}
		}
		if len(batch) == 0 {
			continue
		}
		if !cap.AllowsPlane(plane) {
			return nil, &kernel.ConstraintError{Code: "PLANE_FORBIDDEN", ConstraintKind: "capability_plane", Message: fmt.Sprintf("Capability cannot write %s relations.", plane), FixHint: fmt.Sprintf("Add %s to allowed_planes.", plane)}
		}
		seq, err := s.store.StageRelations(ctx, branchID, plane, batch)
		if err != nil {
			return nil, err
		}
		last = &seq
	}
	return last, nil
}
func randomBranchID() int64 {
	var b [8]byte
	_, _ = rand.Read(b[:])
	// Keep within IEEE-754 float64 safe integer range (<= 2^52) for JS/JSON clients.
	return max(int64(binary.BigEndian.Uint64(b[:])&0x000fffffffffffff), 1)
}
func toKernelMuts(in []entityMutDTO) []kernel.EntityMutation {
	return mapSlice(in, func(e entityMutDTO) kernel.EntityMutation {
		return kernel.EntityMutation{Op: e.Op, NamespaceID: cmpOr(e.NamespaceID, defaultNamespaceID), KindID: e.KindID, EntityID: e.EntityID, Plane: cmpOr(strings.TrimSpace(e.Plane), "intended"), Fields: e.Fields, Slots: e.Slots}
	})
}

func (s *Server) synthesizeIntendedSlots(w http.ResponseWriter, ctx context.Context, branch kernel.BranchRecord, muts []kernel.EntityMutation) ([]kernel.EntityMutation, []kernel.DAGEdgeWrite, bool) {
	bindingsCache, batchState := map[string][]kernel.ConstraintBindingRecord{}, map[string]map[string]any{}
	var dagEdges []kernel.DAGEdgeWrite
	for i := range muts {
		ent := &muts[i]
		if ent.Op == "delete" || ent.Slots != nil {
			continue
		}
		bs, cached := bindingsCache[ent.KindID]
		if !cached {
			bundleID := ""
			if tbl, tErr := s.store.ActiveKindTable(ctx, ent.KindID); tErr == nil {
				bundleID = tbl.SchemaBundleID
			}
			var err error
			if bs, err = s.store.ListConstraintBindings(ctx, bundleID, ent.KindID); err == nil && len(bs) == 0 && bundleID != "" {
				bs, err = s.store.ListConstraintBindings(ctx, "", ent.KindID)
			}
			if !s.ok(w, err, "Load constraint bindings failed.") {
				return nil, nil, false
			}
			bindingsCache[ent.KindID] = bs
		}
		if len(bs) == 0 || (ent.Op == "update" && !touchesConstrainedCol(ent.Fields, bs)) {
			continue
		}
		fields, ek := map[string]any{}, ent.KindID+"\x00"+ent.EntityID
		if ent.Op == "update" {
			if prev, ok := batchState[ek]; ok {
				maps.Copy(fields, prev)
			} else if ev, found, err := s.store.ReadEntity(ctx, branch.BranchID, branch.LastSnapshotSeq, ent.KindID, ent.EntityID); !s.ok(w, err, "Read entity for slot synthesis failed.") {
				return nil, nil, false
			} else if found && ev.Intended != nil {
				maps.Copy(fields, ev.Intended)
			}
		}
		maps.Copy(fields, ent.Fields)
		batchState[ek] = fields
		slots := make([]kernel.SlotWrite, 0, len(bs))
		for _, b := range bs {
			if b.Plane != "" && b.Plane != "intended" && b.Plane != "paired" {
				continue
			}
			scopeVals, tf0 := encodeUniqueFields(fields, b.ScopeFields), ""
			if len(b.TargetFields) > 0 {
				tf0 = scalarString(fields[b.TargetFields[0]])
			}
			switch b.Primitive {
			case "unique_tuple":
				ns, _ := b.Config["null_semantics"].(string)
				slots = append(slots, kernel.SlotWrite{BindingID: b.BindingID, Primitive: "unique_tuple", NullSemantics: cmpOr(ns, "nulls_distinct"), ScopeValues: scopeVals, TupleValues: encodeUniqueFields(fields, b.TargetFields)})
			case "range_non_overlap":
				if tf0 != "" {
					slots = append(slots, kernel.SlotWrite{BindingID: b.BindingID, Primitive: "range_non_overlap", RangeKind: s.resolveRangeKind(ent.KindID, b.TargetFields[0], b.Config), RangeLiteral: tf0, ScopeValues: scopeVals})
				}
			case "prefix_containment_or_disjoint":
				if tf0 != "" {
					mode, _ := b.Config["mode"].(string)
					slots = append(slots, kernel.SlotWrite{BindingID: b.BindingID, Primitive: "prefix_containment_or_disjoint", CIDRMode: cmpOr(mode, "hierarchy_disjoint_peers"), PrefixRole: resolvePrefixRole(fields, mode, b.Config), CIDR: tf0, ScopeValues: scopeVals})
				}
			case "dag_acyclic":
				src, dst := ent.EntityID, tf0
				if len(b.TargetFields) >= 2 {
					src, dst = tf0, scalarString(fields[b.TargetFields[1]])
				}
				if src != "" && dst != "" {
					dagEdges = append(dagEdges, kernel.DAGEdgeWrite{Op: "insert", BindingID: b.BindingID, NamespaceID: ent.NamespaceID, EdgeID: ent.EntityID, SrcID: src, DstID: dst, ScopeValues: scopeVals, MaxTraversalNodes: cfgInt(b.Config, "max_traversal_nodes"), MaxWitnessHops: cfgInt(b.Config, "max_witness_hops")})
				}
			}
		}
		ent.Slots = slots
	}
	return muts, dagEdges, true
}

func touchesConstrainedCol(fields map[string]any, bs []kernel.ConstraintBindingRecord) bool {
	for _, b := range bs {
		rf, _ := b.Config["role_field"].(string)
		for _, col := range append(append(slices.Clone(b.ScopeFields), b.TargetFields...), rf) {
			if _, ok := fields[col]; col != "" && ok {
				return true
			}
		}
	}
	return false
}

func encodeUniqueFields(fields map[string]any, cols []string) []kernel.UniqueFieldValue {
	return mapSlice(cols, func(c string) kernel.UniqueFieldValue { return encodeUniqueFieldVal(fields[c]) })
}
func encodeUniqueFieldVal(val any) kernel.UniqueFieldValue {
	switch v := val.(type) {
	case nil:
		return kernel.UniqueFieldValue{IsNull: true}
	case [16]byte:
		return kernel.UniqueFieldValue{Tag: 1, Bytes: []byte(fmt.Sprintf("%x-%x-%x-%x-%x", v[0:4], v[4:6], v[6:8], v[8:10], v[10:16]))}
	case string:
		return kernel.UniqueFieldValue{Tag: 1, Bytes: []byte(map[bool]string{true: strings.ToLower(v), false: v}[isUUIDLike(v)])}
	case bool:
		return kernel.UniqueFieldValue{Tag: 2, Bytes: []byte{map[bool]byte{true: 1}[v]}}
	case int, int32, int64:
		return kernel.UniqueFieldValue{Tag: 3, Bytes: []byte(fmt.Sprint(v))}
	case float64:
		if !math.IsNaN(v) && !math.IsInf(v, 0) && math.Trunc(v) == v && v >= math.MinInt64 && v < float64(math.MaxInt64) {
			return kernel.UniqueFieldValue{Tag: 3, Bytes: []byte(strconv.FormatInt(int64(v), 10))}
		}
		return kernel.UniqueFieldValue{Tag: 3, Bytes: []byte(strconv.FormatFloat(v, 'g', -1, 64))}
	case time.Time:
		return kernel.UniqueFieldValue{Tag: 1, Bytes: []byte(v.UTC().Format(time.RFC3339Nano))}
	default:
		return kernel.UniqueFieldValue{Tag: 1, Bytes: []byte(fmt.Sprint(v))}
	}
}
func isUUIDLike(s string) bool {
	return len(s) == 36 && s[8] == '-' && s[13] == '-' && s[18] == '-' && s[23] == '-'
}
func scalarString(v any) string {
	if v == nil {
		return ""
	}
	if b, ok := v.([16]byte); ok {
		return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
	}
	return strings.TrimSpace(fmt.Sprint(v))
}
func (s *Server) findOverlayField(kindID, field string) (schema.FieldDescriptor, bool, bool) {
	if ov := s.currentOverlay(); ov != nil {
		for _, kd := range ov.kinds {
			if kd.KindID == kindID {
				i := slices.IndexFunc(kd.Fields, func(f schema.FieldDescriptor) bool { return f.Name == field })
				if i >= 0 {
					return kd.Fields[i], true, true
				}
				return schema.FieldDescriptor{}, true, false
			}
		}
	}
	return schema.FieldDescriptor{}, false, false
}
func (s *Server) resolveRangeKind(kindID, field string, cfg map[string]any) string {
	if rk, _ := cfg["range_kind"].(string); rk == "int4range" || rk == "int8range" || rk == "tstzrange" {
		return rk
	}
	if fd, _, ok := s.findOverlayField(kindID, field); ok && (fd.Type == "int4range" || fd.Type == "int8range" || fd.Type == "tstzrange") {
		return fd.Type
	}
	return "int4range"
}
func resolvePrefixRole(fields map[string]any, mode string, cfg map[string]any) string {
	rf, _ := cfg["role_field"].(string)
	if mode == "disjoint_flat" || rf == "" {
		return "leaf"
	}
	rv := scalarString(fields[rf])
	hasRole := func(key string) bool {
		switch items := cfg[key].(type) {
		case []any:
			return slices.ContainsFunc(items, func(it any) bool { return fmt.Sprint(it) == rv })
		case []string:
			return slices.Contains(items, rv)
		}
		return false
	}
	return map[bool]string{true: "container", false: "leaf"}[hasRole("container_roles") || (!hasRole("leaf_roles") && rv == "container")]
}
func cfgInt(cfg map[string]any, key string) int {
	if f, ok := cfg[key].(float64); ok {
		return int(f)
	}
	v, _ := cfg[key].(int)
	return v
}
func (s *Server) parseEqualsFilters(w http.ResponseWriter, ctx context.Context, cap auth.Capability, kindID string, q map[string][]string) (map[string]any, bool) {
	var out map[string]any
	var tbl kernel.KindTableRecord
	var tblLoaded bool
	loadTbl := func() kernel.KindTableRecord {
		if !tblLoaded && s.store != nil {
			tbl, _ = s.store.ActiveKindTable(ctx, kindID)
			tblLoaded = true
		}
		return tbl
	}
	for k, vals := range q {
		if !strings.HasPrefix(k, "eq.") {
			continue
		}
		field := strings.TrimSpace(strings.TrimPrefix(k, "eq."))
		if field == "" || len(vals) != 1 || len(out) >= 8 {
			return nil, !s.badReq(w, "Invalid eq.<field> query filter or more than 8 filters.", "Supply at most 8 single-valued eq.<field>=<value> parameters.")
		}
		if field == "template_origin_ref" {
			if out == nil {
				out = map[string]any{}
			}
			out[field] = vals[0]
			continue
		}
		fd, hasKind, hasField := s.findOverlayField(kindID, field)
		isSec := slices.Contains(s.secretFields[kindID], field) || (hasField && fd.Type == "secret_ref") || (!hasKind && slices.ContainsFunc(loadTbl().FieldConstraints, func(fc kernel.FieldConstraintSpec) bool { return fc.Field == field && fc.IsSecretRef }))
		if isSec {
			return nil, !s.badReq(w, fmt.Sprintf("Filtering on secret_ref field %q is forbidden.", field), "Remove secret_ref fields from eq.<field> filters.")
		}
		if !fieldAllowedByReadScope(cap, kindID, field) {
			s.errJSON(w, 403, "SCOPE_FORBIDDEN", fmt.Sprintf("Capability denies read access to field %q.", field), "Add the field to schema_scopes.field_mask.")
			return nil, false
		}
		coerced, ok := coerceScalarForField(fd, hasKind, hasField, loadTbl().FieldConstraints, field, vals[0])
		if !ok {
			return nil, !s.badReq(w, fmt.Sprintf("Invalid scalar filter value for %s.%s.", kindID, field), "Supply a value matching the declared field type.")
		}
		if out == nil {
			out = map[string]any{}
		}
		out[field] = coerced
	}
	return out, true
}
func coerceScalarForField(fd schema.FieldDescriptor, hasKind, hasField bool, rules []kernel.FieldConstraintSpec, field, raw string) (any, bool) {
	if hasKind {
		if !hasField {
			return nil, false
		}
		return parseTypedScalar(fd.Type, raw)
	}
	for _, fc := range rules {
		if fc.Field == field {
			switch {
			case fc.TargetKind != "":
				return strings.ToLower(raw), true
			case len(fc.AllowedValues) > 0:
				return raw, true
			case fc.Min != nil || fc.Max != nil:
				if i, err := strconv.ParseInt(raw, 10, 64); err == nil {
					return i, true
				}
				return parseTypedScalar("float64", raw)
			}
		}
	}
	if raw == "true" || raw == "false" {
		return raw == "true", true
	}
	if i, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return i, true
	}
	if strings.ContainsAny(raw, ".eE") {
		if v, ok := parseTypedScalar("float64", raw); ok {
			return v, true
		}
	}
	return map[bool]string{true: strings.ToLower(raw), false: raw}[isUUIDLike(raw)], true
}
func parseTypedScalar(ft, raw string) (any, bool) {
	switch ft {
	case "int32", "int64":
		v, err := strconv.ParseInt(raw, 10, 64)
		return v, err == nil
	case "float64":
		v, err := strconv.ParseFloat(raw, 64)
		return v, err == nil && !math.IsNaN(v) && !math.IsInf(v, 0)
	case "bool":
		return raw == "true", raw == "true" || raw == "false"
	case "uuid", "entity_ref":
		return strings.ToLower(raw), true
	default:
		return raw, true
	}
}
func redactRejected(in []ownership.RejectedField) []map[string]any {
	return mapSlice(in, func(r ownership.RejectedField) map[string]any {
		return map[string]any{"entity_id": r.EntityID, "kind_id": r.KindID, "plane": r.Plane, "field": r.Field, "code": r.Code, "owner": r.Owner, "message": redactLogString(r.Message), "fix_hint": redactLogString(r.FixHint), "retryable": r.Retryable}
	})
}
func parseInt64Q(r *http.Request, key string, def int64) (int64, bool) {
	if raw := strings.TrimSpace(r.URL.Query().Get(key)); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		return v, err == nil
	}
	return def, true
}
func cmpOr(a, b string) string { return map[bool]string{true: a, false: b}[a != ""] }
func firstStr(s []string) string {
	if len(s) > 0 {
		return s[0]
	}
	return ""
}
func splitQueryList(vals []string) []string {
	return strings.FieldsFunc(strings.Join(vals, ","), func(r rune) bool { return r == ',' || r == ' ' || r == '\t' })
}
