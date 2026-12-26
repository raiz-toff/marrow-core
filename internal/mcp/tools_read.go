package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/ownership"
)

const maxDescribeKinds, maxQueryLimit, maxDriftLimit, maxDigestBytes = 5, 200, 200, 2048

func (s *Server) checkReadBranch(ctx context.Context, cap auth.Capability, id int64) *toolErr {
	if id < 0 {
		return invalidReqErr("branch_id must be >= 0.")
	}
	if id == 0 {
		if !cap.AllowsBranch("main", 0) {
			return &toolErr{Code: "FIELD_OWNER_VIOLATION", Message: "Capability does not allow accessing branch main.", FixHint: "Request a capability scoped to branch main or a permitted overlay branch."}
		}
		return nil
	}
	b, err := s.store.GetBranch(ctx, id)
	if err != nil {
		return kernelToToolErr(err)
	}
	if !cap.AllowsBranch(b.Name, b.BranchID) {
		return &toolErr{Code: "FIELD_OWNER_VIOLATION", Message: "Capability does not allow accessing this branch.", FixHint: "Request a capability scoped to this branch."}
	}
	return nil
}

func (s *Server) toolSchemaDigest(ctx context.Context, _ auth.Capability, raw json.RawMessage) (map[string]any, *toolErr) {
	if decodeStrictJSON(raw, &struct{}{}) != nil {
		return nil, invalidReqErr("schema.digest takes no arguments.")
	}
	kinds, err := s.store.ListActiveKinds(ctx)
	bundleID := ""
	if err == nil && len(kinds) > 0 {
		bundleID = kinds[0].SchemaBundleID
	}
	bindings, bErr := s.store.ListConstraintBindings(ctx, bundleID, "")
	if err = firstErr(err, bErr); err != nil {
		return nil, kernelToToolErr(err)
	}
	byKind, byPrim, items := make(map[string]int, len(kinds)), map[string]int{}, make([]map[string]any, 0, len(kinds))
	for _, b := range bindings {
		byKind[b.TargetKind]++
		byPrim[b.Primitive]++
	}
	for _, k := range kinds {
		items = append(items, map[string]any{"kind_id": k.KindID, "pack_id": k.PackID, "constraint_count": byKind[k.KindID], "intended_col_cnt": len(k.SpecColumns), "observed_col_cnt": len(k.ObsColumns)})
	}
	return enforceByteBudget(map[string]any{"schema_bundle_id": bundleID, "active_kind_count": len(kinds), "constraint_count": len(bindings), "constraints_by_prim": byPrim, "kinds": items}, maxDigestBytes, "kinds"), nil
}

func (s *Server) toolSchemaDescribe(ctx context.Context, _ auth.Capability, raw json.RawMessage) (map[string]any, *toolErr) {
	var a struct {
		Kinds []string `json:"kinds"`
	}
	if decodeStrictJSON(raw, &a) != nil || len(a.Kinds) < 1 || len(a.Kinds) > maxDescribeKinds {
		return nil, invalidReqErr("schema.describe requires 1 to 5 kind IDs.")
	}
	out := make([]map[string]any, 0, len(a.Kinds))
	for _, kid := range a.Kinds {
		tbl, err := s.store.ActiveKindTable(ctx, kid)
		if err != nil {
			return nil, kernelToToolErr(err)
		}
		bindings, err := s.store.ListConstraintBindings(ctx, tbl.SchemaBundleID, tbl.KindID)
		if err != nil {
			return nil, kernelToToolErr(err)
		}
		cs, rules := make([]map[string]any, 0, len(bindings)), map[string]map[string]string{}
		for _, b := range bindings {
			cs = append(cs, map[string]any{"constraint_id": b.ConstraintID, "primitive": b.Primitive, "plane": b.Plane, "scope_fields": b.ScopeFields, "target_fields": b.TargetFields})
		}
		for f, r := range s.fieldRules[tbl.KindID] {
			rules[f] = map[string]string{"plane": r.Plane, "owner": r.Owner}
		}
		out = append(out, map[string]any{"kind_id": tbl.KindID, "pack_id": tbl.PackID, "kind_name": tbl.KindName, "schema_bundle_id": tbl.SchemaBundleID, "intended_columns": tbl.SpecColumns, "observed_columns": tbl.ObsColumns, "field_rules": rules, "constraints": cs})
	}
	return enforceByteBudget(map[string]any{"kinds": out}, maxFrameBytesCap, "kinds"), nil
}

func (s *Server) toolEntityQuery(ctx context.Context, cap auth.Capability, raw json.RawMessage) (map[string]any, *toolErr) {
	var a struct {
		budgetArgs
		BranchID         int64          `json:"branch_id"`
		SnapshotSeq      *int64         `json:"snapshot_seq"`
		NamespaceID      string         `json:"namespace_id"`
		KindID           string         `json:"kind_id"`
		IncludeIntended  *bool          `json:"include_intended"`
		IncludeObserved  *bool          `json:"include_observed"`
		Equals           map[string]any `json:"equals"`
		AllowBoundedScan bool           `json:"allow_bounded_scan"`
		MaxScanRows      int            `json:"max_scan_rows"`
		Limit            int            `json:"limit"`
		Offset           int            `json:"offset"`
		Cursor           string         `json:"cursor"`
	}
	if decodeStrictJSON(raw, &a) != nil || a.KindID == "" || a.BranchID < 0 || a.Limit < 0 || a.MaxScanRows < 0 || a.MaxBytes < 0 || a.MaxFieldBytes < 0 {
		return nil, invalidReqErr("entity.query requires kind_id and non-negative numeric bounds.")
	}
	if a.Offset > 0 {
		return nil, &toolErr{Code: "CURSOR_INVALID", Message: "OFFSET pagination is forbidden.", FixHint: "Use opaque keyset cursor pagination instead."}
	}
	if te := s.checkReadBranch(ctx, cap, a.BranchID); te != nil {
		return nil, te
	}
	a.NamespaceID = firstNonEmpty(a.NamespaceID, defaultNS)
	incI, incO := (a.IncludeIntended == nil || *a.IncludeIntended) && cap.AllowsPlane("intended"), (a.IncludeObserved != nil && *a.IncludeObserved) && cap.AllowsPlane("observed")
	if (!incI && !incO) || !cap.AllowsNamespace(a.NamespaceID) {
		return nil, &toolErr{Code: "FIELD_OWNER_VIOLATION", Message: "Capability does not allow requested plane or namespace.", FixHint: "Request matching allowed_planes and allowed_namespaces."}
	}
	limit, maxScan := clampBound(a.Limit, maxQueryLimit), clampBound(a.MaxScanRows, defaultMaxScanRows)
	pg, err := s.store.QueryOverlay(ctx, kernel.OverlayQuery{BranchID: a.BranchID, SnapshotSeq: a.SnapshotSeq, NamespaceID: a.NamespaceID, KindID: a.KindID, IncludeIntended: incI, IncludeObserved: incO, EqualsFilters: a.Equals, AllowBoundedScan: a.AllowBoundedScan, MaxScanRows: maxScan, Limit: limit, Offset: a.Offset, Cursor: a.Cursor, SigningKeyID: s.cursorKeys[0].KID, CursorKeys: s.cursorKeys, Now: s.now()})
	if err != nil {
		return nil, kernelToToolErr(err)
	}
	maxF, items, truncF := clampBound(a.MaxFieldBytes, maxFieldBytesCap), make([]map[string]any, 0, len(pg.Items)), []string(nil)
	for _, ev := range pg.Items {
		if !ownership.AllowsReadScope(cap, ev.KindID) {
			continue
		}
		ev.Intended = ownership.FilterReadMap(cap, ev.KindID, ev.Intended)
		ev.Observed = ownership.FilterReadMap(cap, ev.KindID, ev.Observed)
		items = append(items, redactEntityView(ev, cap, a.IncludeUntrustedText, s.secretFields, maxF, &truncF, s.fieldSensitivities))
	}
	resp := map[string]any{"snapshot_id": pg.SnapshotID, "items": items, "next_cursor": pg.NextCursor, "truncated": pg.Truncated, "scanned_rows": pg.ScannedRows}
	if pg.Truncated {
		addTruncationReason(resp, map[bool]string{true: "max_scan_rows", false: "limit"}[pg.ScannedRows >= maxScan || (len(a.Equals) > 0 && len(items) == 0)])
	}
	return finishBudget(resp, truncF, a.MaxBytes, "items"), nil
}

func (s *Server) toolGraphNeighborhood(ctx context.Context, cap auth.Capability, raw json.RawMessage) (map[string]any, *toolErr) {
	var a struct {
		budgetArgs
		BranchID      int64    `json:"branch_id"`
		SnapshotSeq   int64    `json:"snapshot_seq"`
		SeedIDs       []string `json:"seed_ids"`
		RelationKinds []string `json:"relation_kinds"`
		Plane         string   `json:"plane"`
		MaxHops       int      `json:"max_hops"`
		MaxEntities   int      `json:"max_entities"`
		MaxRelations  int      `json:"max_relations"`
		Cursor        string   `json:"cursor"`
	}
	if decodeStrictJSON(raw, &a) != nil || a.BranchID < 0 || a.SnapshotSeq < 0 || a.MaxHops < 0 || a.MaxHops > 4 || a.MaxEntities < 0 || a.MaxRelations < 0 || a.MaxBytes < 0 || a.MaxFieldBytes < 0 {
		return nil, invalidReqErr("graph.neighborhood requires non-negative bounds and max_hops in 1..4.")
	}
	if a.MaxHops == 0 {
		a.MaxHops = 2
	}
	if a.Cursor != "" && a.MaxHops >= 2 {
		return nil, &toolErr{Code: "CURSOR_INVALID", Message: "Cursor pagination is not supported for max_hops >= 2.", FixHint: "Set max_hops=1 or omit cursor."}
	}
	if te := s.checkReadBranch(ctx, cap, a.BranchID); te != nil {
		return nil, te
	}
	if a.Plane != "" && !cap.AllowsPlane(a.Plane) {
		return nil, &toolErr{Code: "FIELD_OWNER_VIOLATION", Message: "Capability does not allow requested plane.", FixHint: "Request a capability permitting this plane."}
	}
	if a.Plane == "" {
		if !cap.AllowsPlane("intended") && !cap.AllowsPlane("observed") {
			return nil, &toolErr{Code: "FIELD_OWNER_VIOLATION", Message: "Capability does not allow reading any plane.", FixHint: "Request intended or observed in allowed_planes."}
		}
		if cap.AllowsPlane("intended") && !cap.AllowsPlane("observed") {
			a.Plane = "intended"
		} else if cap.AllowsPlane("observed") && !cap.AllowsPlane("intended") {
			a.Plane = "observed"
		}
	}
	pg, err := s.store.QueryNeighborhood(ctx, kernel.NeighborhoodQuery{BranchID: a.BranchID, SnapshotSeq: a.SnapshotSeq, SeedIDs: a.SeedIDs, RelationKinds: a.RelationKinds, Plane: a.Plane, Cursor: a.Cursor, MaxHops: a.MaxHops, MaxEntities: a.MaxEntities, MaxRelations: a.MaxRelations})
	if err != nil {
		return nil, kernelToToolErr(err)
	}
	maxF, strip, truncF := clampBound(a.MaxFieldBytes, maxFieldBytesCap), shouldStripUntrusted(cap, a.IncludeUntrustedText), []string(nil)
	allowInt, allowObs := cap.AllowsPlane("intended"), cap.AllowsPlane("observed")
	ents, rels := make([]map[string]any, 0, len(pg.Entities)), make([]map[string]any, 0, len(pg.Relations))
	for _, ev := range pg.Entities {
		if !ownership.AllowsReadScope(cap, ev.KindID) {
			continue
		}
		if !cap.AllowsNamespace(firstNonEmpty(ev.NamespaceID, defaultNS)) {
			continue
		}
		if !allowInt {
			ev.Intended = nil
		} else {
			ev.Intended = ownership.FilterReadMap(cap, ev.KindID, ev.Intended)
		}
		if !allowObs {
			ev.Observed = nil
		} else {
			ev.Observed = ownership.FilterReadMap(cap, ev.KindID, ev.Observed)
		}
		ents = append(ents, redactEntityView(ev, cap, a.IncludeUntrustedText, s.secretFields, maxF, &truncF, s.fieldSensitivities))
	}
	for _, rel := range pg.Relations {
		if !cap.AllowsPlane(rel.Plane) || !cap.AllowsNamespace(firstNonEmpty(rel.NamespaceID, defaultNS)) {
			continue
		}
		attrs, red := redactMap(rel.Attrs, "", rel.Plane == "observed" && strip, s.secretFields, maxF, &truncF)
		item := map[string]any{"relation_id": rel.RelationID, "namespace_id": rel.NamespaceID, "relation_kind": rel.RelationKind, "plane": rel.Plane, "src_id": rel.SrcID, "dst_id": rel.DstID, "attrs": attrs}
		if rel.Plane == "observed" {
			markUntrusted(item, red)
		}
		rels = append(rels, item)
	}
	resp := map[string]any{"snapshot_id": fmt.Sprintf("%d@%d", pg.BranchID, pg.SnapshotSeq), "entities": ents, "relations": rels, "truncated": pg.Truncated, "paginatable": pg.Paginatable, "frontier_truncated_ids": pg.FrontierTruncatedIDs, "next_cursor": pg.NextCursor}
	if pg.Truncated {
		addTruncationReason(resp, "neighborhood_budget")
	}
	return finishBudget(resp, truncF, a.MaxBytes, "entities"), nil
}

func (s *Server) toolDriftList(ctx context.Context, cap auth.Capability, raw json.RawMessage) (map[string]any, *toolErr) {
	var a struct {
		budgetArgs
		BranchID int64 `json:"branch_id"`
		Limit    int   `json:"limit"`
	}
	if decodeStrictJSON(raw, &a) != nil || a.BranchID < 0 || a.Limit < 0 || a.MaxBytes < 0 || a.MaxFieldBytes < 0 {
		return nil, invalidReqErr("drift.list requires valid non-negative bounds.")
	}
	if te := s.checkReadBranch(ctx, cap, a.BranchID); te != nil {
		return nil, te
	}
	allowInt, allowObs := cap.AllowsPlane("intended"), cap.AllowsPlane("observed")
	if !allowInt && !allowObs {
		return nil, &toolErr{Code: "FIELD_OWNER_VIOLATION", Message: "Capability does not allow reading any plane.", FixHint: "Request intended or observed in allowed_planes."}
	}
	limit, records, err := clampBound(a.Limit, maxDriftLimit), []kernel.DriftRecord(nil), error(nil)
	if records, err = s.store.ListOpenDrift(ctx, a.BranchID); err != nil {
		return nil, kernelToToolErr(err)
	}
	filtered := make([]kernel.DriftRecord, 0, len(records))
	for _, r := range records {
		if !ownership.AllowsReadScope(cap, r.KindID) {
			continue
		}
		if r.FieldName != "" && len(ownership.FilterReadMap(cap, r.KindID, map[string]any{r.FieldName: true})) == 0 {
			continue
		}
		filtered = append(filtered, r)
	}
	trunc, omitted := len(filtered) > limit, 0
	if trunc {
		omitted, filtered = len(filtered)-limit, filtered[:limit]
	}
	maxF, strip, truncF := clampBound(a.MaxFieldBytes, maxFieldBytesCap), shouldStripUntrusted(cap, a.IncludeUntrustedText), []string(nil)
	items := make([]map[string]any, 0, len(filtered))
	for _, r := range filtered {
		item := map[string]any{"drift_id": r.DriftID, "branch_id": r.BranchID, "entity_id": r.EntityID, "kind_id": r.KindID, "field_name": r.FieldName, "intended_snapshot_id": r.IntendedSnapshotID, "observed_snapshot_id": r.ObservedSnapshotID, "status": r.Status, "severity": r.Severity}
		pol := redactPolicy{secrets: s.secretFields, sens: s.fieldSensitivities, cap: cap}
		if allowInt {
			iv, _ := redactValueWithPolicy(r.IntendedValue, r.KindID, r.FieldName, false, pol, maxF, &truncF)
			item["intended_value"] = iv
		}
		if allowObs {
			ov, red := redactValueWithPolicy(r.ObservedValue, r.KindID, r.FieldName, strip, pol, maxF, &truncF)
			item["observed_value"] = ov
			markUntrusted(item, red)
		}
		items = append(items, item)
	}
	resp := map[string]any{"branch_id": a.BranchID, "items": items, "truncated": trunc}
	if trunc {
		resp["omitted_count_lower_bound"] = omitted
		addTruncationReason(resp, "limit")
	}
	return finishBudget(resp, truncF, a.MaxBytes, "items"), nil
}

func finishBudget(resp map[string]any, truncF []string, maxB int, sliceKey string) map[string]any {
	if len(truncF) > 0 {
		resp["truncated_fields"] = truncF
		addTruncationReason(resp, "max_field_bytes")
	}
	return enforceByteBudget(resp, maxB, sliceKey)
}
func invalidReqErr(msg string) *toolErr {
	return &toolErr{Code: "INVALID_REQUEST", Message: msg, FixHint: "Check tool inputSchema and retry."}
}
func kernelToToolErr(err error) *toolErr {
	var ce *kernel.ConstraintError
	if !errors.As(err, &ce) {
		return &toolErr{Code: "INTERNAL_ERROR", Message: redactLogString(err.Error()), FixHint: "Inspect inputs and retry."}
	}
	var w map[string]any
	if ce.WitnessEntityID != "" || len(ce.WitnessPath) > 0 || ce.EntityID != "" {
		w = map[string]any{"entity_id": ce.EntityID, "witness_entity_id": ce.WitnessEntityID, "witness_path": ce.WitnessPath}
	}
	return &toolErr{Code: ce.Code, Message: redactLogString(ce.Message), FixHint: redactLogString(ce.FixHint), Witness: w, Retryable: slices.Contains([]string{"DRY_RUN_BUSY", "STALE_SNAPSHOT"}, ce.Code)}
}
