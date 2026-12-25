package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
)

type ownershipCutoverReq struct {
	NamespaceID    string         `json:"namespace_id,omitempty"`
	KindID         string         `json:"kind_id"`
	EntityIDs      []string       `json:"entity_ids,omitempty"`
	EqualsFilters  map[string]any `json:"equals_filters,omitempty"`
	Fields         []string       `json:"fields,omitempty"`
	Plane          string         `json:"plane,omitempty"` // default "intended"
	FromPrincipal  string         `json:"from_principal"`
	ToPrincipal    string         `json:"to_principal,omitempty"` // default "@marrow" in transfer mode
	Mode           string         `json:"mode,omitempty"`         // "transfer" (default) or "release"
	IdempotencyKey string         `json:"idempotency_key,omitempty"`
	Rationale      string         `json:"rationale,omitempty"`
}

func (s *Server) handleOwnershipCutover(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	if cap.PrincipalType == "agent" || cap.PrincipalType == "reconciler" {
		s.errJSON(w, 403, "DIRECT_MAIN_WRITE_FORBIDDEN", "Agent and reconciler principals cannot execute ownership cutover on main.", "Escalate ownership cutover to a human operator.")
		return
	}
	if !s.mustAllowOp(w, cap, "ownership.cutover") {
		return
	}
	var req ownershipCutoverReq
	if _, ok := s.readStrictJSON(w, r, s.maxBodyBytes, &req); !ok {
		return
	}
	kindID := strings.TrimSpace(req.KindID)
	fromPrincipal := strings.TrimSpace(req.FromPrincipal)
	plane := cmpOr(strings.TrimSpace(req.Plane), "intended")
	mode := cmpOr(strings.TrimSpace(req.Mode), "transfer")
	toPrincipal := strings.TrimSpace(req.ToPrincipal)
	if mode == "transfer" && toPrincipal == "" {
		toPrincipal = kernel.MarrowLocalOwnerSentinel
	}
	key := cmpOr(strings.TrimSpace(req.IdempotencyKey), strings.TrimSpace(r.Header.Get("Idempotency-Key")))
	rationale := strings.TrimSpace(req.Rationale)
	if kindID == "" || fromPrincipal == "" {
		s.badReq(w, "kind_id and from_principal are required.", "Supply non-empty kind_id and from_principal.")
		return
	}
	if mode != "transfer" && mode != "release" {
		s.badReq(w, "mode must be transfer or release.", "Set mode to transfer or release.")
		return
	}
	if plane != "intended" && plane != "observed" {
		s.badReq(w, "plane must be intended or observed.", "Set plane to intended or observed.")
		return
	}
	if len(key) > 256 || len(rationale) > 512 {
		s.badReq(w, "idempotency_key <= 256 bytes and rationale <= 512 bytes are required.", "Shorten idempotency_key or rationale.")
		return
	}
	if _, ok := s.mustAllowBranch(w, r.Context(), cap, 0); !ok {
		return
	}
	nsID, ok := s.mustAllowNamespace(w, cap, req.NamespaceID)
	if !ok || !s.mustAllowPlane(w, cap, plane) {
		return
	}

	fields := make([]string, 0, len(req.Fields))
	for _, rf := range req.Fields {
		f := strings.TrimSpace(rf)
		if f == "" {
			s.badReq(w, "fields entries must be non-empty.", "Remove blank field names from fields.")
			return
		}
		if !slices.Contains(fields, f) {
			fields = append(fields, f)
		}
	}
	entityIDs := make([]string, 0, len(req.EntityIDs))
	for _, reid := range req.EntityIDs {
		eid := strings.TrimSpace(reid)
		if eid == "" {
			s.badReq(w, "entity_ids entries must be non-empty.", "Provide canonical UUIDs in entity_ids.")
			return
		}
		entityIDs = append(entityIDs, eid)
	}

	eqFilters, okEq := s.validateCutoverEqualsFilters(w, r.Context(), cap, kindID, req.EqualsFilters)
	if !okEq {
		return
	}
	if !s.authorizeCutoverScopes(w, r.Context(), cap, nsID, kindID, entityIDs, eqFilters, fields) {
		return
	}

	res, err := s.store.CutoverManagedFields(r.Context(), kernel.OwnershipCutoverRequest{
		NamespaceID:     nsID,
		KindID:          kindID,
		EntityIDs:       entityIDs,
		EqualsFilters:   eqFilters,
		Fields:          fields,
		Plane:           plane,
		FromPrincipalID: fromPrincipal,
		ToPrincipalID:   toPrincipal,
		Mode:            mode,
		PrincipalID:     cap.PrincipalID,
		PrincipalType:   cap.PrincipalType,
		CapabilityID:    cap.TokenID,
		TokenIssuedAt:   cap.IssuedAt,
		CausalRequestID: reqIDFromCtx(r.Context()),
		IdempotencyKey:  key,
		RationaleRef:    rationale,
	})
	if !s.ok(w, err, "Ownership cutover failed.") {
		return
	}
	if res.HTTPStatus >= 400 || res.ErrorCode != "" {
		status := res.HTTPStatus
		if status < 400 {
			status = map[bool]int{true: storeErrStatus[res.ErrorCode], false: 422}[storeErrStatus[res.ErrorCode] > 0]
		}
		s.errJSON(w, status, cmpOr(res.ErrorCode, "INVALID_REQUEST"), cmpOr(res.Message, "Ownership cutover rejected."), cmpOr(res.FixHint, "Inspect cutover parameters and retry."))
		return
	}
	status := res.HTTPStatus
	if status == 0 {
		status = http.StatusOK
	}
	s.writeJSON(w, status, map[string]any{
		"mode":              cmpOr(res.Mode, mode),
		"kind_id":           cmpOr(res.KindID, kindID),
		"from_principal":    redactLogString(cmpOr(res.FromPrincipalID, fromPrincipal)),
		"to_principal":      redactLogString(res.ToPrincipalID),
		"affected_entities": res.AffectedEntities,
		"affected_fields":   res.AffectedFields,
		"snapshot_seq":      res.SnapshotSeq,
		"snapshot_id":       res.SnapshotID,
		"provenance_id":     res.ProvenanceID,
		"outbox_seq":        res.OutboxSeq,
		"replayed":          res.Replayed,
	})
}

func (s *Server) validateCutoverEqualsFilters(w http.ResponseWriter, ctx context.Context, cap auth.Capability, kindID string, in map[string]any) (map[string]any, bool) {
	if len(in) == 0 {
		return nil, true
	}
	if len(in) > 8 {
		s.badReq(w, "equals_filters supports at most 8 fields.", "Supply at most 8 equals_filters entries.")
		return nil, false
	}
	var tbl kernel.KindTableRecord
	var tblLoaded bool
	loadTbl := func() kernel.KindTableRecord {
		if !tblLoaded && s.store != nil {
			tbl, _ = s.store.ActiveKindTable(ctx, kindID)
			tblLoaded = true
		}
		return tbl
	}
	out := make(map[string]any, len(in))
	for rawKey, val := range in {
		field := strings.TrimSpace(rawKey)
		if field == "" {
			s.badReq(w, "equals_filters keys must be non-empty.", "Remove blank keys from equals_filters.")
			return nil, false
		}
		switch v := val.(type) {
		case map[string]any, []any:
			s.badReq(w, fmt.Sprintf("equals_filters[%q] must be a scalar value.", field), "Use scalar string, number, or boolean filter values.")
			return nil, false
		case string:
			if isUUIDLike(v) {
				val = strings.ToLower(v)
			}
		}
		if field == "template_origin_ref" {
			out[field] = val
			continue
		}
		if val == nil {
			s.badReq(w, fmt.Sprintf("equals_filters[%q] must not be null.", field), "Supply a non-null scalar filter value.")
			return nil, false
		}
		fd, hasKind, hasField := s.findOverlayField(kindID, field)
		isSec := slices.Contains(s.secretFields[kindID], field) || (hasField && fd.Type == "secret_ref") || (!hasKind && slices.ContainsFunc(loadTbl().FieldConstraints, func(fc kernel.FieldConstraintSpec) bool { return fc.Field == field && fc.IsSecretRef }))
		if isSec {
			s.badReq(w, fmt.Sprintf("Filtering on secret_ref field %q is forbidden.", field), "Remove secret_ref fields from equals_filters.")
			return nil, false
		}
		if !fieldAllowedByReadScope(cap, kindID, field) {
			s.errJSON(w, 403, "SCOPE_FORBIDDEN", fmt.Sprintf("Capability denies read access to field %q.", field), "Add the field to schema_scopes.field_mask.")
			return nil, false
		}
		out[field] = val
	}
	return out, true
}

func (s *Server) authorizeCutoverScopes(w http.ResponseWriter, ctx context.Context, cap auth.Capability, nsID, kindID string, entityIDs []string, eqFilters map[string]any, fields []string) bool {
	var matching []auth.SchemaScope
	for _, sc := range cap.SchemaScopes {
		if schemaScopeMatchesKind(sc, kindID) {
			matching = append(matching, sc)
		}
	}
	if len(matching) == 0 {
		s.errJSON(w, 403, "SCOPE_FORBIDDEN", "Capability denies write access to this kind.", "Request a schema scope covering this kind.")
		return false
	}
	eligible := make([]auth.SchemaScope, 0, len(matching))
	var mainSeq int64
	var mainLoaded bool
	for _, sc := range matching {
		ef := strings.TrimSpace(sc.EntityFilter)
		if ef == "" || ef == "*" {
			eligible = append(eligible, sc)
			continue
		}
		if len(eqFilters) > 0 {
			if ok, err := evalEntityFilterExpr(ef, "", nsID, eqFilters); err == nil && ok {
				eligible = append(eligible, sc)
				continue
			}
		}
		if len(entityIDs) > 0 {
			if !mainLoaded {
				mainLoaded = true
				if b, err := s.store.GetBranch(ctx, 0); err == nil {
					mainSeq = b.LastSnapshotSeq
				}
			}
			allOK := true
			for _, eid := range entityIDs {
				ev, found, err := s.store.ReadEntity(ctx, 0, mainSeq, kindID, eid)
				if err != nil {
					s.writeStoreErr(w, err, "Evaluate cutover entity_filter failed.")
					return false
				}
				if !found {
					allOK = false
					break
				}
				if ok, fErr := evalEntityFilterExpr(ef, eid, cmpOr(ev.NamespaceID, nsID), ev.Intended); fErr != nil || !ok {
					allOK = false
					break
				}
			}
			if allOK {
				eligible = append(eligible, sc)
			}
		}
	}
	if len(eligible) == 0 {
		s.errJSON(w, 403, "SCOPE_FORBIDDEN", "Capability entity_filter does not cover the requested cutover scope.", "Constrain equals_filters or entity_ids to match schema_scopes.entity_filter.")
		return false
	}
	if len(fields) == 0 {
		if !slices.ContainsFunc(eligible, func(sc auth.SchemaScope) bool {
			return len(sc.FieldMask) == 0 || slices.Contains(sc.FieldMask, "*")
		}) {
			s.errJSON(w, 403, "SCOPE_FORBIDDEN", "Field-restricted capability must list explicit cutover fields within field_mask.", "Specify fields covered by schema_scopes.field_mask.")
			return false
		}
		return true
	}
	for _, f := range fields {
		if !slices.ContainsFunc(eligible, func(sc auth.SchemaScope) bool {
			return len(sc.FieldMask) == 0 || slices.Contains(sc.FieldMask, "*") || slices.Contains(sc.FieldMask, f)
		}) {
			s.errJSON(w, 403, "SCOPE_FORBIDDEN", fmt.Sprintf("Capability field_mask denies cutover on field %q.", f), "Remove fields outside schema_scopes.field_mask or widen capability scope.")
			return false
		}
	}
	return true
}
