package ownership

import (
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
)

const (
	codeFieldOwnerViolation = "FIELD_OWNER_VIOLATION"
	modeStrictAtomic        = "strict_atomic"
	modePerPlanePartial     = "per_plane_partial"
)

// FieldRule defines the plane and default owner of one schema field.
type FieldRule struct {
	Plane string // "intended", "observed", or "paired"
	Owner string
}

// RejectedField describes one authorization rejection with non-retryable guidance.
type RejectedField struct {
	EntityID  string
	KindID    string
	Plane     string
	Field     string
	Code      string
	Owner     string
	Message   string
	FixHint   string
	Retryable bool
}

// BatchDecision holds the HTTP status, accepted mutations, and rejected fields.
type BatchDecision struct {
	HTTPStatus int
	Accepted   []kernel.EntityMutation
	Rejected   []RejectedField
}

// AllowsReadScope reports whether cap grants read access to kindID.
func AllowsReadScope(cap auth.Capability, kindID string) bool {
	if len(cap.SchemaScopes) == 0 {
		return true
	}
	for _, s := range cap.SchemaScopes {
		if scopeMatchesKind(s, kindID) {
			return true
		}
	}
	return false
}

// FilterReadMap retains only keys in fields permitted by cap.SchemaScopes for kindID.
func FilterReadMap(cap auth.Capability, kindID string, fields map[string]any) map[string]any {
	if fields == nil || len(cap.SchemaScopes) == 0 {
		return fields
	}
	out := make(map[string]any, len(fields))
	for k, v := range fields {
		if fieldAllowedByScopes(cap.SchemaScopes, kindID, k) {
			out[k] = v
		}
	}
	return out
}

// EvaluateBatch checks capability scopes, plane rules, field ownership, and entity filters.
func EvaluateBatch(
	cap auth.Capability,
	batchMode string,
	mutations []kernel.EntityMutation,
	rulesByKind map[string]map[string]FieldRule,
	managedOwners map[string]string,
	entityFilter func(kindID, entityID string) (bool, error),
) (BatchDecision, error) {
	if batchMode != modeStrictAtomic && batchMode != modePerPlanePartial {
		return BatchDecision{}, fmt.Errorf("invalid batch_mode %q", batchMode)
	}
	if len(mutations) == 0 {
		return BatchDecision{HTTPStatus: http.StatusOK}, nil
	}

	var accepted []kernel.EntityMutation
	var rejected []RejectedField
	for _, ent := range mutations {
		if ent.Plane != "intended" && ent.Plane != "observed" {
			return BatchDecision{}, fmt.Errorf("invalid plane %q for entity %s", ent.Plane, ent.EntityID)
		}
		scopes, rej, denied, err := checkEntityGate(cap, ent, entityFilter)
		if err != nil {
			return BatchDecision{}, err
		}
		if denied {
			rejected = append(rejected, rej)
			continue
		}
		acc, rejs := evaluateFields(cap, ent, scopes, rulesByKind[ent.KindID], managedOwners)
		rejected = append(rejected, rejs...)
		if acc != nil {
			accepted = append(accepted, *acc)
		}
	}
	return buildDecision(batchMode, accepted, rejected), nil
}

func checkEntityGate(
	cap auth.Capability,
	ent kernel.EntityMutation,
	entityFilter func(kindID, entityID string) (bool, error),
) ([]auth.SchemaScope, RejectedField, bool, error) {
	if !cap.AllowsNamespace(ent.NamespaceID) {
		return nil, rejectField(ent, "*", "namespace",
			ownerMessage("namespace", ent.NamespaceID),
			"Request a capability with this namespace in allowed_namespaces."), true, nil
	}
	if !cap.AllowsPlane(ent.Plane) {
		return nil, rejectField(ent, "*", ent.Plane,
			ownerMessage(ent.Plane, ent.Plane),
			fmt.Sprintf("Request a capability with %s in allowed_planes.", ent.Plane)), true, nil
	}
	var scopes []auth.SchemaScope
	for _, s := range cap.SchemaScopes {
		if scopeMatchesKind(s, ent.KindID) {
			scopes = append(scopes, s)
		}
	}
	if len(scopes) == 0 {
		return nil, rejectField(ent, "*", "capability",
			ownerMessage("capability", ent.KindID),
			fmt.Sprintf("Add a schema scope covering %s.", ent.KindID)), true, nil
	}
	if entityFilter != nil {
		allowed, err := entityFilter(ent.KindID, ent.EntityID)
		if err != nil {
			return nil, RejectedField{}, false, fmt.Errorf("entity filter failed for %s/%s: %w", ent.KindID, ent.EntityID, err)
		}
		if !allowed {
			return nil, rejectField(ent, "*", "entity_filter",
				ownerMessage("entity_filter", ent.EntityID),
				"Request a capability whose entity_filter includes this entity."), true, nil
		}
	}
	return scopes, RejectedField{}, false, nil
}

func evaluateFields(
	cap auth.Capability,
	ent kernel.EntityMutation,
	scopes []auth.SchemaScope,
	kindRules map[string]FieldRule,
	managedOwners map[string]string,
) (*kernel.EntityMutation, []RejectedField) {
	if ent.Op == "delete" || len(ent.Fields) == 0 {
		if rejs := checkEntityManagedOwners(cap, ent, managedOwners); len(rejs) > 0 {
			return nil, rejs
		}
		if len(ent.Fields) == 0 {
			cloned := ent
			cloned.Slots = slices.Clone(ent.Slots)
			return &cloned, nil
		}
	}

	names := make([]string, 0, len(ent.Fields))
	for name := range ent.Fields {
		names = append(names, name)
	}
	sort.Strings(names)

	kept := make(map[string]any, len(names))
	var rejected []RejectedField
	for _, field := range names {
		if !fieldAllowedByScopes(scopes, ent.KindID, field) {
			rejected = append(rejected, rejectField(ent, field, "capability",
				ownerMessage("capability", field),
				fmt.Sprintf("Add %s to schema_scopes.field_mask or omit the field.", field)))
			continue
		}
		if rule, ok := kindRules[field]; ok && rule.Plane != "" && rule.Plane != "paired" && rule.Plane != ent.Plane {
			owner := rule.Owner
			if owner == "" {
				owner = rule.Plane
			}
			rejected = append(rejected, rejectField(ent, field, owner,
				ownerMessage(owner, field),
				fmt.Sprintf("Write %s on the %s plane instead of %s.", field, rule.Plane, ent.Plane)))
			continue
		}
		if rej, denied := checkManagedOwner(cap, ent, field, managedOwners[ent.EntityID+":"+ent.Plane+":"+field]); denied {
			rejected = append(rejected, rej)
			continue
		}
		kept[field] = ent.Fields[field]
	}
	if len(kept) == 0 {
		return nil, rejected
	}
	cloned := ent
	cloned.Fields = kept
	cloned.Slots = slices.Clone(ent.Slots)
	return &cloned, rejected
}

func checkEntityManagedOwners(
	cap auth.Capability,
	ent kernel.EntityMutation,
	managedOwners map[string]string,
) []RejectedField {
	if len(managedOwners) == 0 {
		return nil
	}
	prefix := ent.EntityID + ":" + ent.Plane + ":"
	var keys []string
	for k := range managedOwners {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var rejected []RejectedField
	for _, k := range keys {
		field := strings.TrimPrefix(k, prefix)
		if field == "" {
			field = "*"
		}
		if rej, denied := checkManagedOwner(cap, ent, field, managedOwners[k]); denied {
			rejected = append(rejected, rej)
		}
	}
	return rejected
}

func checkManagedOwner(cap auth.Capability, ent kernel.EntityMutation, field, owner string) (RejectedField, bool) {
	if owner == "" {
		return RejectedField{}, false
	}
	if owner == kernel.MarrowLocalOwnerSentinel {
		if cap.PrincipalType == "reconciler" {
			msg := fmt.Sprintf(
				"Field %s.%s has been cut over to local Marrow authority (%s); external reconciler %s cannot overwrite it.",
				ent.KindID, field, kernel.MarrowLocalOwnerSentinel, cap.PrincipalID,
			)
			return rejectField(
				ent,
				field,
				kernel.MarrowLocalOwnerSentinel,
				msg,
				"Stop syncing cut-over Intended fields from the external reconciler.",
			), true
		}
		return RejectedField{}, false
	}
	if owner != cap.PrincipalID {
		return rejectField(ent, field, owner, ownerMessage(owner, field), "Request an ownership handoff to edit."), true
	}
	return RejectedField{}, false
}

func scopeMatchesKind(s auth.SchemaScope, kindID string) bool {
	if s.Kind == "*" {
		return s.PackID == "" || s.PackID == "*" || strings.HasPrefix(kindID, s.PackID+".")
	}
	if s.PackID != "" {
		return s.PackID+"."+s.Kind == kindID || (strings.HasPrefix(s.Kind, s.PackID+".") && s.Kind == kindID)
	}
	return s.Kind == kindID
}

func fieldAllowedByScopes(scopes []auth.SchemaScope, kindID, field string) bool {
	for _, s := range scopes {
		if !scopeMatchesKind(s, kindID) {
			continue
		}
		if len(s.FieldMask) == 0 || slices.Contains(s.FieldMask, "*") || slices.Contains(s.FieldMask, field) {
			return true
		}
	}
	return false
}

func ownerMessage(owner, field string) string {
	return fmt.Sprintf("%s: %s owns %s. Request an ownership handoff to edit.", codeFieldOwnerViolation, owner, field)
}

func rejectField(ent kernel.EntityMutation, field, owner, msg, hint string) RejectedField {
	return RejectedField{
		EntityID: ent.EntityID, KindID: ent.KindID, Plane: ent.Plane,
		Field: field, Code: codeFieldOwnerViolation, Owner: owner,
		Message: msg, FixHint: hint, Retryable: false,
	}
}

func buildDecision(batchMode string, accepted []kernel.EntityMutation, rejected []RejectedField) BatchDecision {
	if len(rejected) == 0 {
		return BatchDecision{HTTPStatus: http.StatusOK, Accepted: accepted}
	}
	if batchMode == modeStrictAtomic || len(accepted) == 0 {
		return BatchDecision{HTTPStatus: http.StatusForbidden, Accepted: nil, Rejected: rejected}
	}
	return BatchDecision{HTTPStatus: http.StatusMultiStatus, Accepted: accepted, Rejected: rejected}
}
