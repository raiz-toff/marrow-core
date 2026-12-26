package api

import (
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
)

type schemaUpgradeReq struct {
	Action       string                `json:"action"`
	UpgradeID    string                `json:"upgrade_id,omitempty"`
	FromBundleID string                `json:"from_bundle_id,omitempty"`
	ToBundleID   string                `json:"to_bundle_id,omitempty"`
	BatchSize    int                   `json:"batch_size,omitempty"`
	BundlePlan   *kernel.BundleDDLPlan `json:"bundle_plan,omitempty"`
}

func (s *Server) canManageSchema(cap auth.Capability) bool {
	if cap.AllowsOperation("manage_schema") || cap.AllowsOperation("*") {
		return true
	}
	if acl := s.activeACLPolicy(); acl != nil {
		_, isAdmin := acl.RolesForPrincipal(cap.PrincipalID, cap.PrincipalType, nil, nil)
		return isAdmin
	}
	return false
}

func (s *Server) recordTrackedUpgrade(rec kernel.UpgradeRecord) {
	s.upgradesMu.Lock()
	defer s.upgradesMu.Unlock()
	if s.trackedUpgrades == nil {
		s.trackedUpgrades = map[string]kernel.UpgradeRecord{}
	}
	s.trackedUpgrades[rec.UpgradeID] = rec
}

func (s *Server) handleListSchemaUpgrades(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	if !s.mustAllowOp(w, cap, "read", "manage_schema", "ui.bootstrap") {
		return
	}
	s.upgradesMu.Lock()
	items := make([]kernel.UpgradeRecord, 0, len(s.trackedUpgrades))
	for _, rec := range s.trackedUpgrades {
		items = append(items, rec)
	}
	s.upgradesMu.Unlock()
	sort.Slice(items, func(i, j int) bool { return items[i].UpgradeID < items[j].UpgradeID })
	s.writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleGetSchemaUpgrade(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	if !s.mustAllowOp(w, cap, "read", "manage_schema", "ui.bootstrap") {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		s.badReq(w, "Missing upgrade_id.", "Pass upgrade_id in path.")
		return
	}
	violations, err := s.store.ListUpgradeViolations(r.Context(), id)
	if !s.ok(w, err, "List upgrade violations failed.") {
		return
	}
	s.upgradesMu.Lock()
	rec, ok := s.trackedUpgrades[id]
	s.upgradesMu.Unlock()
	if !ok {
		rec = kernel.UpgradeRecord{UpgradeID: id, PendingViolationsCount: int64(len(violations))}
	} else {
		rec.PendingViolationsCount = int64(len(violations))
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"upgrade_id":               rec.UpgradeID,
		"from_bundle_id":           rec.FromBundleID,
		"to_bundle_id":             rec.ToBundleID,
		"status":                   rec.Status,
		"pending_violations_count": rec.PendingViolationsCount,
		"violations":               violations,
	})
}

func (s *Server) handleSchemaUpgradeAction(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	if !s.canManageSchema(cap) {
		s.errJSON(w, http.StatusForbidden, "OPERATION_FORBIDDEN", "Schema upgrades require manage_schema or admin.", "Request manage_schema capability.")
		return
	}
	var req schemaUpgradeReq
	if _, ok := s.readStrictJSON(w, r, s.maxBodyBytes, &req); !ok {
		return
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "start":
		if strings.TrimSpace(req.FromBundleID) == "" || req.BundlePlan == nil {
			s.badReq(w, "from_bundle_id and bundle_plan are required.", "Provide from_bundle_id and bundle_plan.")
			return
		}
		rec, err := s.store.StartSchemaUpgrade(r.Context(), kernel.UpgradeSpec{
			TargetBranchID: 0,
			FromBundleID:   strings.TrimSpace(req.FromBundleID),
			ToBundlePlan:   *req.BundlePlan,
		})
		if !s.ok(w, err, "Start schema upgrade failed.") {
			return
		}
		s.recordTrackedUpgrade(rec)
		s.recordSecurityAuditDetail(r.Context(), "schema_upgrade_start", cap.PrincipalID, cap.ActorID, "allow", "", r, map[string]any{"upgrade_id": rec.UpgradeID, "to_bundle_id": rec.ToBundleID})
		s.writeJSON(w, http.StatusCreated, rec)
	case "backfill":
		id := strings.TrimSpace(req.UpgradeID)
		if id == "" {
			s.badReq(w, "upgrade_id is required.", "Provide upgrade_id.")
			return
		}
		bs := req.BatchSize
		if bs <= 0 {
			bs = 500
		}
		rec, processed, err := s.store.RunUpgradeBackfillBatch(r.Context(), id, bs)
		if !s.ok(w, err, "Run upgrade backfill failed.") {
			return
		}
		s.recordTrackedUpgrade(rec)
		s.recordSecurityAuditDetail(r.Context(), "schema_upgrade_backfill", cap.PrincipalID, cap.ActorID, "allow", "", r, map[string]any{"upgrade_id": rec.UpgradeID, "processed": processed})
		s.writeJSON(w, http.StatusOK, map[string]any{"upgrade": rec, "processed": processed})
	case "cutover":
		id := strings.TrimSpace(req.UpgradeID)
		if id == "" {
			s.badReq(w, "upgrade_id is required.", "Provide upgrade_id.")
			return
		}
		rec, err := s.store.CutoverSchemaUpgrade(r.Context(), id)
		if err != nil {
			var ce *kernel.ConstraintError
			if errors.As(err, &ce) {
				violations, _ := s.store.ListUpgradeViolations(r.Context(), id)
				s.recordSecurityAuditDetail(r.Context(), "schema_upgrade_cutover", cap.PrincipalID, cap.ActorID, "deny", ce.Code, r, map[string]any{"upgrade_id": id, "violations": len(violations)})
				s.writeJSON(w, http.StatusConflict, map[string]any{"code": ce.Code, "message": ce.Message, "violations": violations})
				return
			}
			s.ok(w, err, "Cutover schema upgrade failed.")
			return
		}
		s.recordTrackedUpgrade(rec)
		s.recordSecurityAuditDetail(r.Context(), "schema_upgrade_cutover", cap.PrincipalID, cap.ActorID, "allow", "", r, map[string]any{"upgrade_id": rec.UpgradeID})
		s.writeJSON(w, http.StatusOK, rec)
	default:
		s.badReq(w, "action must be start, backfill, or cutover.", "Set action to start, backfill, or cutover.")
	}
}
