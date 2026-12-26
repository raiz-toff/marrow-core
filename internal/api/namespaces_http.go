package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
)

type (
	namespaceDTO struct {
		NamespaceID          string `json:"namespace_id"`
		Name                 string `json:"name"`
		Description          string `json:"description,omitempty"`
		Enforce4EyesOnAdmins bool   `json:"enforce_4eyes_on_admins"`
		ArchivedAt           string `json:"archived_at,omitempty"`
		CreatedAt            string `json:"created_at"`
	}
	createNamespaceReq struct {
		Name                 string `json:"name"`
		Description          string `json:"description,omitempty"`
		Enforce4EyesOnAdmins bool   `json:"enforce_4eyes_on_admins,omitempty"`
	}
	updateNamespaceReq struct {
		Description          *string `json:"description,omitempty"`
		Enforce4EyesOnAdmins *bool   `json:"enforce_4eyes_on_admins,omitempty"`
		Archived             *bool   `json:"archived,omitempty"`
	}
)

func formatNamespaceDTO(n kernel.NamespaceRecord) namespaceDTO {
	dto := namespaceDTO{
		NamespaceID:          n.NamespaceID,
		Name:                 n.Name,
		Description:          n.Description,
		Enforce4EyesOnAdmins: n.Enforce4EyesOnAdmins,
		CreatedAt:            n.CreatedAt.UTC().Format(time.RFC3339),
	}
	if n.ArchivedAt != nil {
		dto.ArchivedAt = n.ArchivedAt.UTC().Format(time.RFC3339)
	}
	return dto
}

func (s *Server) canManageNamespaces(cap auth.Capability) bool {
	if cap.AllowsOperation("manage_namespaces") || cap.AllowsOperation("*") {
		return true
	}
	if acl := s.activeACLPolicy(); acl != nil {
		_, isAdmin := acl.RolesForPrincipal(cap.PrincipalID, cap.PrincipalType, nil, nil)
		return isAdmin
	}
	return false
}

func (s *Server) handleListNamespaces(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	if !s.mustAllowOp(w, cap, "read", "namespaces.list", "manage_namespaces", "ui.bootstrap") {
		return
	}
	includeArchived := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("include_archived")), "true")
	recs, err := s.store.ListNamespaces(r.Context(), includeArchived)
	if !s.ok(w, err, "List namespaces failed.") {
		return
	}
	isAdmin := s.canManageNamespaces(cap)
	items := make([]namespaceDTO, 0, len(recs))
	for _, n := range recs {
		if !isAdmin && !cap.AllowsNamespace(n.NamespaceID) && !cap.AllowsNamespace(n.Name) {
			continue
		}
		items = append(items, formatNamespaceDTO(n))
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleCreateNamespace(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	if !s.canManageNamespaces(cap) {
		s.errJSON(w, http.StatusForbidden, "OPERATION_FORBIDDEN", "Namespace creation requires manage_namespaces or admin.", "Request manage_namespaces capability.")
		return
	}
	var req createNamespaceReq
	if _, ok := s.readStrictJSON(w, r, s.maxBodyBytes, &req); !ok {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		s.badReq(w, "Namespace name is required.", "Provide a non-empty namespace name.")
		return
	}
	rec, err := s.store.CreateNamespace(r.Context(), kernel.NamespaceRecord{
		Name:                 name,
		Description:          strings.TrimSpace(req.Description),
		Enforce4EyesOnAdmins: req.Enforce4EyesOnAdmins,
	})
	if err != nil {
		var ce *kernel.ConstraintError
		if errors.As(err, &ce) && ce.Code == "NAMESPACE_EXISTS" {
			s.errJSON(w, http.StatusConflict, ce.Code, ce.Message, "Choose a different namespace name.")
			return
		}
		s.ok(w, err, "Create namespace failed.")
		return
	}
	s.recordSecurityAuditDetail(r.Context(), "namespace_created", cap.PrincipalID, cap.ActorID, "allow", "", r, map[string]any{
		"namespace_id":            rec.NamespaceID,
		"name":                    rec.Name,
		"enforce_4eyes_on_admins": rec.Enforce4EyesOnAdmins,
	})
	s.writeJSON(w, http.StatusCreated, formatNamespaceDTO(rec))
}

func (s *Server) handleUpdateNamespace(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	if !s.canManageNamespaces(cap) {
		s.errJSON(w, http.StatusForbidden, "OPERATION_FORBIDDEN", "Namespace update requires manage_namespaces or admin.", "Request manage_namespaces capability.")
		return
	}
	idOrName := strings.TrimSpace(r.PathValue("id"))
	if idOrName == "" {
		s.badReq(w, "Namespace id is required.", "Pass a namespace UUID or name in the path.")
		return
	}
	var req updateNamespaceReq
	if _, ok := s.readStrictJSON(w, r, s.maxBodyBytes, &req); !ok {
		return
	}
	rec, err := s.store.UpdateNamespace(r.Context(), idOrName, req.Description, req.Enforce4EyesOnAdmins, req.Archived)
	if err != nil {
		var ce *kernel.ConstraintError
		if errors.As(err, &ce) && ce.Code == "DEFAULT_NAMESPACE_PROTECTED" {
			s.errJSON(w, http.StatusBadRequest, ce.Code, ce.Message, "The default namespace cannot be archived.")
			return
		}
		s.ok(w, err, "Update namespace failed.")
		return
	}
	s.recordSecurityAuditDetail(r.Context(), "namespace_updated", cap.PrincipalID, cap.ActorID, "allow", "", r, map[string]any{
		"namespace_id":            rec.NamespaceID,
		"name":                    rec.Name,
		"enforce_4eyes_on_admins": rec.Enforce4EyesOnAdmins,
		"archived":                rec.ArchivedAt != nil,
	})
	s.writeJSON(w, http.StatusOK, formatNamespaceDTO(rec))
}
