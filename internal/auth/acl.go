package auth

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"go.yaml.in/yaml/v3"
)

const (
	aclAPIVersion = "marrow.acl/v1"
	maxBatchLimit = 10000
	maxRateLimit  = 100000
	minBreakTTL   = 60
	maxBreakTTL   = 900
)

// ErrAuthPolicyViolation marks fail-closed authentication policy rejections.
var ErrAuthPolicyViolation = errors.New("AUTH_POLICY_VIOLATION")

var (
	roleNamePattern = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)
	validAdapters   = map[string]bool{
		"cli-login":   true,
		"passkey":     true,
		"bot-keypair": true,
		"oidc":        true,
		"iap":         true,
		"mtls":        true,
		"userpass":    true,
	}
	validPlanes = map[string]bool{"intended": true, "observed": true}
	validTypes  = map[string]bool{"human": true, "agent": true, "reconciler": true, "system": true}
)

type aclSchemaScope struct {
	PackID       string   `yaml:"pack_id" json:"pack_id"`
	Kind         string   `yaml:"kind" json:"kind"`
	FieldMask    []string `yaml:"field_mask,omitempty" json:"field_mask,omitempty"`
	EntityFilter string   `yaml:"entity_filter,omitempty" json:"entity_filter,omitempty"`
}

type aclMutationBudget struct {
	MaxEntitiesPerBatch   int `yaml:"max_entities_per_batch,omitempty" json:"max_entities_per_batch,omitempty"`
	MaxMutationsPerMinute int `yaml:"max_mutations_per_minute,omitempty" json:"max_mutations_per_minute,omitempty"`
}

type aclRole struct {
	Description       string             `yaml:"description,omitempty" json:"description,omitempty"`
	IsAdmin           bool               `yaml:"is_admin,omitempty" json:"is_admin,omitempty"`
	AllowedNamespaces []string           `yaml:"allowed_namespaces" json:"allowed_namespaces"`
	AllowedBranches   []string           `yaml:"allowed_branches" json:"allowed_branches"`
	AllowedPlanes     []string           `yaml:"allowed_planes" json:"allowed_planes"`
	AllowedOperations []string           `yaml:"allowed_operations" json:"allowed_operations"`
	SchemaScopes      []aclSchemaScope   `yaml:"schema_scopes,omitempty" json:"schema_scopes,omitempty"`
	MutationBudget    *aclMutationBudget `yaml:"mutation_budget,omitempty" json:"mutation_budget,omitempty"`
}

type aclBinding struct {
	PrincipalID   string   `yaml:"principal_id,omitempty" json:"principal_id,omitempty"`
	OIDCGroup     string   `yaml:"oidc_group,omitempty" json:"oidc_group,omitempty"`
	MTLSSAN       string   `yaml:"mtls_san,omitempty" json:"mtls_san,omitempty"`
	PrincipalType string   `yaml:"principal_type,omitempty" json:"principal_type,omitempty"`
	Roles         []string `yaml:"roles" json:"roles"`
	Namespaces    []string `yaml:"namespaces,omitempty" json:"namespaces,omitempty"`
}

type aclApprovalPolicy struct {
	Namespace               string `yaml:"namespace" json:"namespace"`
	Require4Eyes            bool   `yaml:"require_4eyes" json:"require_4eyes"`
	EnforceOnAdmins         bool   `yaml:"enforce_on_admins" json:"enforce_on_admins"`
	BreakGlassAllowed       bool   `yaml:"break_glass_allowed" json:"break_glass_allowed"`
	MaxBreakGlassTTLSeconds int    `yaml:"max_break_glass_ttl_seconds,omitempty" json:"max_break_glass_ttl_seconds,omitempty"`
}

// ACLPolicy holds a validated marrow.acl/v1 authorization policy document.
type ACLPolicy struct {
	APIVersion       string              `yaml:"api_version" json:"api_version"`
	PolicyProfile    string              `yaml:"policy_profile" json:"policy_profile"`
	EnabledAdapters  []string            `yaml:"enabled_adapters" json:"enabled_adapters"`
	Roles            map[string]aclRole  `yaml:"roles" json:"roles"`
	Bindings         []aclBinding        `yaml:"bindings" json:"bindings"`
	ApprovalPolicies []aclApprovalPolicy `yaml:"approval_policies,omitempty" json:"approval_policies,omitempty"`
}

// ACLStore atomically holds the active ACLPolicy and rejects invalid reloads.
type ACLStore struct {
	current atomic.Pointer[ACLPolicy]
}

// Load returns the active ACLPolicy, or nil if none has been loaded.
func (s *ACLStore) Load() *ACLPolicy {
	return s.current.Load()
}

// ReloadBytes validates raw YAML and swaps the active policy only on success.
func (s *ACLStore) ReloadBytes(raw []byte) error {
	p, err := ParseACL(raw)
	if err != nil {
		return err
	}
	s.current.Store(p)
	return nil
}

// ReloadFile reads path, validates marrow.acl/v1, and atomically swaps on success.
func (s *ACLStore) ReloadFile(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read ACL file %q: %w", path, err)
	}
	return s.ReloadBytes(raw)
}

// ParseACL strictly decodes and validates a marrow.acl/v1 YAML document.
func ParseACL(raw []byte) (*ACLPolicy, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, errors.New("ACL YAML is empty")
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	var p ACLPolicy
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("decode ACL YAML: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("ACL YAML must contain exactly one document")
	}
	if err := validateACLPolicy(&p); err != nil {
		return nil, err
	}
	return &p, nil
}

// AllowsAdapter reports whether name is enabled by this ACL policy.
func (p *ACLPolicy) AllowsAdapter(name string) bool {
	return p != nil && slices.Contains(p.EnabledAdapters, name)
}

// RolesForPrincipal returns matched sorted role names and whether any role is admin.
func (p *ACLPolicy) RolesForPrincipal(principalID, principalType string, groups, sans []string) ([]string, bool) {
	if p == nil {
		return nil, false
	}
	roleSet := make(map[string]bool)
	isAdmin := false
	for _, b := range p.Bindings {
		if !bindingMatches(b, principalID, principalType, groups, sans) {
			continue
		}
		for _, rn := range b.Roles {
			roleSet[rn] = true
			if p.Roles[rn].IsAdmin {
				isAdmin = true
			}
		}
	}
	out := make([]string, 0, len(roleSet))
	for rn := range roleSet {
		out = append(out, rn)
	}
	sort.Strings(out)
	return out, isAdmin
}

// ResolvePrincipalCapability computes a signed-ready Capability from matched bindings.
func (p *ACLPolicy) ResolvePrincipalCapability(principalID, principalType string, groups, sans []string, actorID string, ttl time.Duration) (Capability, bool, error) {
	if p == nil {
		return Capability{}, false, nil
	}
	pid := strings.TrimSpace(principalID)
	ptype := strings.TrimSpace(principalType)
	if pid == "" {
		return Capability{}, false, errors.New("principal_id is required")
	}
	if !validTypes[ptype] {
		return Capability{}, false, fmt.Errorf("unknown principal_type %q", ptype)
	}
	effTTL, err := resolveCapabilityTTL(ptype, ttl)
	if err != nil {
		return Capability{}, false, err
	}

	nsSet, brSet, plSet, opSet := make(map[string]bool), make(map[string]bool), make(map[string]bool), make(map[string]bool)
	scopes := make([]SchemaScope, 0)
	hasWildcardScope := false
	maxBatch := 0
	maxPerMin := 0
	matched := false
	for _, b := range p.Bindings {
		if !bindingMatches(b, pid, ptype, groups, sans) {
			continue
		}
		for _, rn := range b.Roles {
			role, ok := p.Roles[rn]
			if !ok {
				continue
			}
			matched = true
			addScopedStrings(nsSet, role.AllowedNamespaces, b.Namespaces)
			addStrings(brSet, role.AllowedBranches)
			addStrings(plSet, role.AllowedPlanes)
			addStrings(opSet, role.AllowedOperations)
			if role.IsAdmin && len(role.SchemaScopes) == 0 {
				if !hasWildcardScope {
					hasWildcardScope = true
					scopes = append(scopes, SchemaScope{PackID: "*", Kind: "*", FieldMask: []string{"*"}})
				}
			} else {
				for _, sc := range role.SchemaScopes {
					scopes = append(scopes, SchemaScope{
						PackID:       sc.PackID,
						Kind:         sc.Kind,
						FieldMask:    slices.Clone(sc.FieldMask),
						EntityFilter: sc.EntityFilter,
					})
				}
			}
			if role.MutationBudget != nil {
				if role.MutationBudget.MaxEntitiesPerBatch > maxBatch {
					maxBatch = role.MutationBudget.MaxEntitiesPerBatch
				}
				if role.MutationBudget.MaxMutationsPerMinute > maxPerMin {
					maxPerMin = role.MutationBudget.MaxMutationsPerMinute
				}
			}
		}
	}
	if !matched {
		return Capability{}, false, nil
	}
	if maxBatch == 0 {
		maxBatch = 100
	}
	tokUUID, err := newTokenUUIDv7()
	if err != nil {
		return Capability{}, false, err
	}
	now := time.Now().UTC()
	return Capability{
		CapVersion:            "1.0",
		TokenID:               "cap_" + tokUUID,
		PrincipalID:           pid,
		ActorID:               strings.TrimSpace(actorID),
		PrincipalType:         ptype,
		IssuedAt:              now,
		ExpiresAt:             now.Add(effTTL),
		AllowedNamespaces:     sortedKeys(nsSet),
		AllowedBranches:       sortedKeys(brSet),
		AllowedPlanes:         sortedKeys(plSet),
		AllowedOperations:     sortedKeys(opSet),
		SchemaScopes:          scopes,
		MaxEntitiesBatch:      maxBatch,
		MaxMutationsPerMinute: maxPerMin,
	}, true, nil
}

// Requires4Eyes reports whether namespace requires approver != proposer.
// Admins bypass 4-Eyes by default unless enforce_on_admins is true.
func (p *ACLPolicy) Requires4Eyes(namespace string, isAdmin bool) bool {
	ap, ok := p.approvalPolicyFor(namespace)
	if !ok || !ap.Require4Eyes {
		return false
	}
	if isAdmin && !ap.EnforceOnAdmins {
		return false
	}
	return true
}

func (p *ACLPolicy) approvalPolicyFor(namespace string) (aclApprovalPolicy, bool) {
	if p == nil {
		return aclApprovalPolicy{}, false
	}
	var wildcard aclApprovalPolicy
	hasWildcard := false
	for _, ap := range p.ApprovalPolicies {
		if ap.Namespace == namespace {
			return ap, true
		}
		if ap.Namespace == "*" {
			wildcard = ap
			hasWildcard = true
		}
	}
	return wildcard, hasWildcard
}

// GrantRoleYAML idempotently binds role to principalID in a marrow.acl/v1 document.
func GrantRoleYAML(raw []byte, principalID, role string) ([]byte, error) {
	pid := strings.TrimSpace(principalID)
	rn := strings.TrimSpace(role)
	if pid == "" || rn == "" {
		return nil, errors.New("principal_id and role are required")
	}
	p, err := ParseACL(raw)
	if err != nil {
		return nil, err
	}
	if _, ok := p.Roles[rn]; !ok {
		return nil, fmt.Errorf("unknown ACL role %q", rn)
	}
	updated := false
	for i := range p.Bindings {
		b := &p.Bindings[i]
		if b.PrincipalID == pid && b.OIDCGroup == "" && b.MTLSSAN == "" && b.PrincipalType == "" && len(b.Namespaces) == 0 {
			if !slices.Contains(b.Roles, rn) {
				b.Roles = append(b.Roles, rn)
			}
			updated = true
			break
		}
	}
	if !updated {
		p.Bindings = append(p.Bindings, aclBinding{PrincipalID: pid, Roles: []string{rn}})
	}
	out, err := yaml.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("marshal ACL YAML: %w", err)
	}
	if _, err := ParseACL(out); err != nil {
		return nil, fmt.Errorf("re-validate ACL YAML: %w", err)
	}
	return out, nil
}

func validateACLPolicy(p *ACLPolicy) error {
	if p.APIVersion != aclAPIVersion {
		return fmt.Errorf("api_version must be %q, got %q", aclAPIVersion, p.APIVersion)
	}
	if p.PolicyProfile != "standard" && p.PolicyProfile != "enterprise" {
		return fmt.Errorf("policy_profile must be standard or enterprise, got %q", p.PolicyProfile)
	}
	if len(p.EnabledAdapters) == 0 {
		return errors.New("enabled_adapters must not be empty")
	}
	seenAdapters := make(map[string]bool, len(p.EnabledAdapters))
	for _, a := range p.EnabledAdapters {
		if !validAdapters[a] {
			return fmt.Errorf("unknown auth adapter %q", a)
		}
		if seenAdapters[a] {
			return fmt.Errorf("duplicate auth adapter %q", a)
		}
		seenAdapters[a] = true
		if p.PolicyProfile == "enterprise" && a == "userpass" {
			return fmt.Errorf("%w: adapter userpass is forbidden under policy_profile enterprise", ErrAuthPolicyViolation)
		}
	}
	if len(p.Roles) == 0 {
		return errors.New("roles must not be empty")
	}
	for name, r := range p.Roles {
		if !roleNamePattern.MatchString(name) {
			return fmt.Errorf("invalid role name %q", name)
		}
		if err := validateACLRole(name, r); err != nil {
			return err
		}
	}
	for i, b := range p.Bindings {
		if err := validateACLBinding(i, b, p.Roles); err != nil {
			return err
		}
	}
	for i, ap := range p.ApprovalPolicies {
		if strings.TrimSpace(ap.Namespace) == "" || len(ap.Namespace) > 128 {
			return fmt.Errorf("approval_policies[%d].namespace is invalid", i)
		}
		if ap.MaxBreakGlassTTLSeconds != 0 && (ap.MaxBreakGlassTTLSeconds < minBreakTTL || ap.MaxBreakGlassTTLSeconds > maxBreakTTL) {
			return fmt.Errorf("approval_policies[%d].max_break_glass_ttl_seconds must be %d..%d", i, minBreakTTL, maxBreakTTL)
		}
	}
	return nil
}

func validateACLRole(name string, r aclRole) error {
	if len(r.Description) > 256 {
		return fmt.Errorf("role %q description exceeds 256 bytes", name)
	}
	if err := requireUniqueStrings(r.AllowedNamespaces, 128, "role "+name+".allowed_namespaces"); err != nil {
		return err
	}
	if err := requireUniqueStrings(r.AllowedBranches, 128, "role "+name+".allowed_branches"); err != nil {
		return err
	}
	if err := requireUniqueStrings(r.AllowedPlanes, 16, "role "+name+".allowed_planes"); err != nil {
		return err
	}
	for _, pl := range r.AllowedPlanes {
		if !validPlanes[pl] {
			return fmt.Errorf("role %q has invalid plane %q", name, pl)
		}
	}
	if err := requireUniqueStrings(r.AllowedOperations, 64, "role "+name+".allowed_operations"); err != nil {
		return err
	}
	for i, sc := range r.SchemaScopes {
		if sc.PackID == "" || len(sc.PackID) > 128 || sc.Kind == "" || len(sc.Kind) > 128 || len(sc.EntityFilter) > 1024 {
			return fmt.Errorf("role %q schema_scopes[%d] is invalid", name, i)
		}
		if err := optionalUniqueStrings(sc.FieldMask, 128, "role "+name+".schema_scopes.field_mask"); err != nil {
			return err
		}
	}
	if r.MutationBudget != nil {
		mb := r.MutationBudget
		if mb.MaxEntitiesPerBatch != 0 && (mb.MaxEntitiesPerBatch < 1 || mb.MaxEntitiesPerBatch > maxBatchLimit) {
			return fmt.Errorf("role %q max_entities_per_batch out of range", name)
		}
		if mb.MaxMutationsPerMinute != 0 && (mb.MaxMutationsPerMinute < 1 || mb.MaxMutationsPerMinute > maxRateLimit) {
			return fmt.Errorf("role %q max_mutations_per_minute out of range", name)
		}
	}
	return nil
}

func validateACLBinding(idx int, b aclBinding, roles map[string]aclRole) error {
	if b.PrincipalID == "" && b.OIDCGroup == "" && b.MTLSSAN == "" && b.PrincipalType == "" {
		return fmt.Errorf("bindings[%d] requires at least one selector", idx)
	}
	if b.PrincipalType != "" && !validTypes[b.PrincipalType] {
		return fmt.Errorf("bindings[%d] has unknown principal_type %q", idx, b.PrincipalType)
	}
	if err := requireUniqueStrings(b.Roles, 64, fmt.Sprintf("bindings[%d].roles", idx)); err != nil {
		return err
	}
	for _, rn := range b.Roles {
		if !roleNamePattern.MatchString(rn) {
			return fmt.Errorf("bindings[%d] has invalid role name %q", idx, rn)
		}
		if _, ok := roles[rn]; !ok {
			return fmt.Errorf("bindings[%d] references undeclared role %q", idx, rn)
		}
	}
	if len(b.Namespaces) > 0 {
		if err := requireUniqueStrings(b.Namespaces, 128, fmt.Sprintf("bindings[%d].namespaces", idx)); err != nil {
			return err
		}
	}
	return nil
}

func bindingMatches(b aclBinding, principalID, principalType string, groups, sans []string) bool {
	if b.PrincipalID != "" && b.PrincipalID != principalID {
		return false
	}
	if b.PrincipalType != "" && b.PrincipalType != principalType {
		return false
	}
	if b.OIDCGroup != "" && !slices.Contains(groups, b.OIDCGroup) {
		return false
	}
	if b.MTLSSAN != "" && !slices.Contains(sans, b.MTLSSAN) {
		return false
	}
	return true
}

func resolveCapabilityTTL(principalType string, ttl time.Duration) (time.Duration, error) {
	maxTTL := maxHumanTTL
	if principalType == "agent" || principalType == "reconciler" {
		maxTTL = maxAgentTTL
	}
	if ttl == 0 {
		return maxTTL, nil
	}
	if ttl < 0 || ttl > maxTTL {
		return 0, fmt.Errorf("TTL %s exceeds allowed limit %s for %s", ttl, maxTTL, principalType)
	}
	return ttl, nil
}

func requireUniqueStrings(items []string, maxLen int, label string) error {
	if len(items) == 0 {
		return fmt.Errorf("%s must not be empty", label)
	}
	return optionalUniqueStrings(items, maxLen, label)
}

func optionalUniqueStrings(items []string, maxLen int, label string) error {
	seen := make(map[string]bool, len(items))
	for _, s := range items {
		if s == "" || len(s) > maxLen {
			return fmt.Errorf("%s contains empty or oversized value", label)
		}
		if seen[s] {
			return fmt.Errorf("%s contains duplicate value %q", label, s)
		}
		seen[s] = true
	}
	return nil
}

func addStrings(dst map[string]bool, items []string) {
	for _, s := range items {
		dst[s] = true
	}
}

func addScopedStrings(dst map[string]bool, roleItems, bindingFilter []string) {
	if len(bindingFilter) == 0 {
		addStrings(dst, roleItems)
		return
	}
	if slices.Contains(roleItems, "*") {
		addStrings(dst, bindingFilter)
		return
	}
	if slices.Contains(bindingFilter, "*") {
		addStrings(dst, roleItems)
		return
	}
	for _, s := range roleItems {
		if slices.Contains(bindingFilter, s) {
			dst[s] = true
		}
	}
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func newTokenUUIDv7() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	var ts [8]byte
	binary.BigEndian.PutUint64(ts[:], uint64(time.Now().UnixMilli()))
	copy(b[0:6], ts[2:8])
	b[6] = (b[6] & 0x0f) | 0x70
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
