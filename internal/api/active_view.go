package api

import (
	"container/list"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/ownership"
)

const (
	activeViewMaxEntries   = 64
	activeViewTTL          = 15 * time.Minute
	activeViewMaxBodyBytes = 8192
)

type (
	putActiveViewReq struct {
		BranchID           int64          `json:"branch_id"`
		BranchName         string         `json:"branch_name,omitempty"`
		SnapshotID         string         `json:"snapshot_id,omitempty"`
		Route              string         `json:"route,omitempty"`
		SelectedKindID     string         `json:"selected_kind_id,omitempty"`
		SelectedEntityIDs  []string       `json:"selected_entity_ids,omitempty"`
		CompareBranchRef   string         `json:"compare_branch_ref,omitempty"`
		FilterExpr         string         `json:"filter_expr,omitempty"`
		PluginModelContext map[string]any `json:"plugin_model_context,omitempty"`
	}

	activeViewEntry struct {
		principalID        string
		principalType      string
		branchID           int64
		branchName         string
		snapshotID         string
		route              string
		selectedKindID     string
		selectedEntityIDs  []string
		compareBranchRef   string
		filterExpr         string
		pluginModelContext map[string]any
		updatedAt          time.Time
	}

	activeViewRegistry struct {
		mu          sync.Mutex
		maxEntries  int
		ttl         time.Duration
		now         func() time.Time
		ll          *list.List
		byPrincipal map[string]*list.Element
	}
)

func newActiveViewRegistry(nowFn func() time.Time) *activeViewRegistry {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &activeViewRegistry{
		maxEntries:  activeViewMaxEntries,
		ttl:         activeViewTTL,
		now:         nowFn,
		ll:          list.New(),
		byPrincipal: make(map[string]*list.Element),
	}
}

func (r *activeViewRegistry) purgeExpiredLocked(now time.Time) {
	for el := r.ll.Back(); el != nil; {
		prev := el.Prev()
		ent := el.Value.(activeViewEntry)
		if !now.Before(ent.updatedAt.Add(r.ttl)) {
			delete(r.byPrincipal, ent.principalID)
			r.ll.Remove(el)
		}
		el = prev
	}
}

func (r *activeViewRegistry) put(ent activeViewEntry, secrets map[string][]string) time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now().UTC()
	r.purgeExpiredLocked(now)

	ent.principalID = redactLogString(strings.TrimSpace(ent.principalID))
	ent.principalType = redactLogString(strings.TrimSpace(ent.principalType))
	ent.branchName = redactLogString(strings.TrimSpace(ent.branchName))
	ent.snapshotID = redactLogString(strings.TrimSpace(ent.snapshotID))
	ent.route = redactLogString(strings.TrimSpace(ent.route))
	ent.selectedKindID = redactLogString(strings.TrimSpace(ent.selectedKindID))
	ent.compareBranchRef = redactLogString(strings.TrimSpace(ent.compareBranchRef))
	ent.filterExpr = redactLogString(ent.filterExpr)

	ids := make([]string, 0, len(ent.selectedEntityIDs))
	for _, id := range ent.selectedEntityIDs {
		if clean := redactLogString(strings.TrimSpace(id)); clean != "" {
			ids = append(ids, clean)
		}
	}
	ent.selectedEntityIDs = ids

	effSecrets := mergedSecretsForKind(ent.selectedKindID, secrets)
	if ent.pluginModelContext != nil {
		sanitized, _ := redactMap(cloneAnyMap(ent.pluginModelContext), ent.selectedKindID, false, effSecrets)
		ent.pluginModelContext = sanitized
	} else {
		ent.pluginModelContext = map[string]any{}
	}
	ent.updatedAt = now

	if el, ok := r.byPrincipal[ent.principalID]; ok {
		el.Value = ent
		r.ll.MoveToFront(el)
		return now
	}
	for r.ll.Len() >= r.maxEntries {
		tail := r.ll.Back()
		if tail == nil {
			break
		}
		old := tail.Value.(activeViewEntry)
		delete(r.byPrincipal, old.principalID)
		r.ll.Remove(tail)
	}
	r.byPrincipal[ent.principalID] = r.ll.PushFront(ent)
	return now
}

func (r *activeViewRegistry) read(callerPrincipalID string) (activeViewEntry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now().UTC()
	r.purgeExpiredLocked(now)

	if caller := strings.TrimSpace(callerPrincipalID); caller != "" {
		if el, ok := r.byPrincipal[caller]; ok {
			r.ll.MoveToFront(el)
			return el.Value.(activeViewEntry), true
		}
	}

	var best activeViewEntry
	var found bool
	for el := r.ll.Front(); el != nil; el = el.Next() {
		ent := el.Value.(activeViewEntry)
		if ent.principalType != "human" {
			continue
		}
		if !found || ent.updatedAt.After(best.updatedAt) {
			best = ent
			found = true
		}
	}
	return best, found
}

func (e activeViewEntry) toMap() map[string]any {
	ids := slices.Clone(e.selectedEntityIDs)
	if ids == nil {
		ids = []string{}
	}
	pmc := cloneAnyMap(e.pluginModelContext)
	if pmc == nil {
		pmc = map[string]any{}
	}
	return map[string]any{
		"principal_id":         e.principalID,
		"principal_type":       e.principalType,
		"branch_id":            e.branchID,
		"branch_name":          e.branchName,
		"snapshot_id":          e.snapshotID,
		"route":                e.route,
		"selected_kind_id":     e.selectedKindID,
		"selected_entity_ids":  ids,
		"compare_branch_ref":   e.compareBranchRef,
		"filter_expr":          e.filterExpr,
		"plugin_model_context": pmc,
		"updated_at":           e.updatedAt.UTC().Format(time.RFC3339Nano),
	}
}

// ReadActiveView returns a defensive copy of the caller's or latest active human workspace view.
func (s *Server) ReadActiveView(callerPrincipalID string) (map[string]any, bool) {
	if s == nil || s.activeViews == nil {
		return nil, false
	}
	ent, ok := s.activeViews.read(callerPrincipalID)
	if !ok {
		return nil, false
	}
	return ent.toMap(), true
}

func (s *Server) handlePutActiveView(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	if cap.PrincipalType == "reconciler" && !slices.Contains(cap.AllowedOperations, "ui.context") {
		s.errJSON(w, 403, "OPERATION_FORBIDDEN", "Reconciler capability cannot update UI context.", "Grant explicit ui.context operation or use a human capability.")
		return
	}
	if !s.mustAllowOp(w, cap, "ui.context", "read", "write") {
		return
	}
	var req putActiveViewReq
	if _, ok := s.readStrictJSON(w, r, activeViewMaxBodyBytes, &req); !ok {
		return
	}
	if req.BranchID < 0 {
		s.badReq(w, "Invalid branch_id.", "Supply a non-negative integer branch_id.")
		return
	}
	branch, ok := s.mustAllowBranch(w, r.Context(), cap, req.BranchID)
	if !ok {
		return
	}
	kindID := strings.TrimSpace(req.SelectedKindID)
	if kindID != "" && !ownership.AllowsReadScope(cap, kindID) {
		s.errJSON(w, 403, "SCOPE_FORBIDDEN", "Capability denies access to selected_kind_id.", "Request a schema scope covering selected_kind_id.")
		return
	}
	updatedAt := s.activeViews.put(activeViewEntry{
		principalID:        cap.PrincipalID,
		principalType:      cap.PrincipalType,
		branchID:           req.BranchID,
		branchName:         cmpOr(strings.TrimSpace(branch.Name), strings.TrimSpace(req.BranchName)),
		snapshotID:         req.SnapshotID,
		route:              req.Route,
		selectedKindID:     kindID,
		selectedEntityIDs:  req.SelectedEntityIDs,
		compareBranchRef:   req.CompareBranchRef,
		filterExpr:         req.FilterExpr,
		pluginModelContext: req.PluginModelContext,
	}, s.secretFields)
	s.writeJSON(w, 200, map[string]any{
		"status":     "ok",
		"updated_at": updatedAt.UTC().Format(time.RFC3339Nano),
	})
}

func (s *Server) handleGetActiveView(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	if !s.mustAllowOp(w, cap, "read", "read_snapshot", "ui.context") {
		return
	}
	view, ok := s.ReadActiveView(cap.PrincipalID)
	if !ok {
		s.writeJSON(w, 200, map[string]any{"active_view": nil})
		return
	}
	branchID, _ := view["branch_id"].(int64)
	branchName, _ := view["branch_name"].(string)
	if branchID == 0 && branchName == "" {
		branchName = "main"
	}
	kindID, _ := view["selected_kind_id"].(string)
	if !cap.AllowsBranch(branchName, branchID) || (kindID != "" && !ownership.AllowsReadScope(cap, kindID)) {
		s.writeJSON(w, 200, map[string]any{"active_view": nil})
		return
	}
	if isAgentRestricted(cap) {
		effSecrets := mergedSecretsForKind(kindID, s.secretFields)
		var feRed, pmcRed bool
		if fe, _ := view["filter_expr"].(string); fe != "" {
			masked := redactLogString(fe)
			if isStandaloneMaskedSecret(masked) {
				view["filter_expr"] = masked
			} else {
				view["filter_expr"] = redactedUntrustedObserved
				feRed = true
			}
		}
		if pmc, _ := view["plugin_model_context"].(map[string]any); pmc != nil {
			redPMC, r := redactContextMap(pmc, kindID, true, effSecrets)
			view["plugin_model_context"] = redPMC
			pmcRed = r
		}
		if feRed || pmcRed {
			view["untrusted_redacted"] = true
		}
	}
	s.writeJSON(w, 200, map[string]any{"active_view": view})
}

func mergedSecretsForKind(kindID string, secrets map[string][]string) map[string][]string {
	if len(secrets) == 0 {
		return nil
	}
	var all []string
	for _, fields := range secrets {
		all = appendUnique(all, fields...)
	}
	out := make(map[string][]string, len(secrets)+1)
	maps.Copy(out, secrets)
	out[kindID] = appendUnique(slices.Clone(secrets[kindID]), all...)
	return out
}

func redactContextMap(m map[string]any, kindID string, strip bool, secrets map[string][]string) (map[string]any, bool) {
	if m == nil {
		return nil, false
	}
	out := make(map[string]any, len(m))
	red := false
	for k, v := range m {
		rv, r := redactContextVal(v, kindID, k, strip, secrets)
		out[k] = rv
		red = red || r
	}
	return out, red
}

func redactContextVal(val any, kindID, field string, strip bool, secrets map[string][]string) (any, bool) {
	switch v := val.(type) {
	case string:
		if v == "" {
			return "", false
		}
		if field != "" && slices.Contains(secrets[kindID], field) {
			if isAlreadyMasked(v) {
				return v, false
			}
			return kernel.RedactSecretRef(v), false
		}
		masked := redactLogString(v)
		if isStandaloneMaskedSecret(masked) {
			return masked, false
		}
		if strip {
			return redactedUntrustedObserved, true
		}
		return masked, false
	case []string:
		out, red := make([]string, len(v)), false
		for i, item := range v {
			rv, r := redactContextVal(item, kindID, field, strip, secrets)
			out[i], red = rv.(string), red || r
		}
		return out, red
	case []any:
		out, red := make([]any, len(v)), false
		for i, item := range v {
			rv, r := redactContextVal(item, kindID, field, strip, secrets)
			out[i], red = rv, red || r
		}
		return out, red
	case map[string]any:
		subKind := kindID
		if k, _ := v["kind_id"].(string); strings.TrimSpace(k) != "" {
			subKind = strings.TrimSpace(k)
		}
		return redactContextMap(v, subKind, strip, mergedSecretsForKind(subKind, secrets))
	default:
		return redactValue(val, kindID, field, strip, secrets)
	}
}

func isStandaloneMaskedSecret(s string) bool {
	trimmed := strings.TrimSpace(s)
	return trimmed != "" && !strings.ContainsAny(trimmed, " \t\r\n") && isAlreadyMasked(trimmed)
}

func cloneAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneAnyVal(v)
	}
	return out
}

func cloneAnyVal(v any) any {
	switch tv := v.(type) {
	case map[string]any:
		return cloneAnyMap(tv)
	case []any:
		out := make([]any, len(tv))
		for i, item := range tv {
			out[i] = cloneAnyVal(item)
		}
		return out
	case []string:
		return slices.Clone(tv)
	default:
		return v
	}
}
