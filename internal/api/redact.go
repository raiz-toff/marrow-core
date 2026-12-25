package api

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
)

const redactedUntrustedObserved = "[REDACTED_UNTRUSTED_OBSERVED]"

var secretRefRe = regexp.MustCompile(`(?i)(?:vault|env|sops|k8s-secret)://[^\s"',);\]{}>]+`)

type (
	entityDTO struct {
		BranchID          int64             `json:"branch_id"`
		SnapshotID        string            `json:"snapshot_id"`
		NamespaceID       string            `json:"namespace_id,omitempty"`
		KindID            string            `json:"kind_id"`
		EntityID          string            `json:"entity_id"`
		TemplateOriginRef string            `json:"template_origin_ref,omitempty"`
		Intended          map[string]any    `json:"intended"`
		Observed          map[string]any    `json:"observed"`
		UntrustedObserved bool              `json:"untrusted_observed,omitempty"`
		UntrustedRedacted bool              `json:"untrusted_redacted,omitempty"`
		ManagedFields     map[string]string `json:"managed_fields,omitempty"`
	}
	conflictDTO struct {
		Kind              string `json:"kind"`
		EntityID          string `json:"entity_id,omitempty"`
		KindID            string `json:"kind_id,omitempty"`
		Plane             string `json:"plane,omitempty"`
		Field             string `json:"field,omitempty"`
		WitnessID         string `json:"witness_id,omitempty"`
		BaseValue         any    `json:"base_value,omitempty"`
		SourceValue       any    `json:"source_value,omitempty"`
		TargetValue       any    `json:"target_value,omitempty"`
		Message           string `json:"message"`
		FixHint           string `json:"fix_hint"`
		UntrustedObserved bool   `json:"untrusted_observed,omitempty"`
		UntrustedRedacted bool   `json:"untrusted_redacted,omitempty"`
	}
)

func isAgentRestricted(c auth.Capability) bool {
	return c.PrincipalType == "agent" && !c.AllowsOperation("read:untrusted_text")
}
func isAlreadyMasked(s string) bool {
	i := strings.LastIndexByte(s, '#')
	return i > 0 && len(s)-i-1 == 6 && (strings.Contains(s[:i], "://\u2026") || s[:i] == "<redacted>") && !strings.ContainsFunc(s[i+1:], func(r rune) bool { return !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) })
}
func redactLogString(s string) string {
	return secretRefRe.ReplaceAllStringFunc(s, func(m string) string {
		if isAlreadyMasked(m) {
			return m
		}
		return kernel.RedactSecretRef(m)
	})
}

func redactValue(val any, kindID, field string, strip bool, secrets map[string][]string) (any, bool) {
	switch v := val.(type) {
	case string:
		if v != "" && (field != "" && slices.Contains(secrets[kindID], field)) {
			if isAlreadyMasked(v) {
				return v, false
			}
			return kernel.RedactSecretRef(v), false
		}
		if secretRefRe.MatchString(v) {
			return redactLogString(v), false
		}
		if strip {
			return redactedUntrustedObserved, true
		}
	case [16]byte:
		return fmt.Sprintf("%x-%x-%x-%x-%x", v[0:4], v[4:6], v[6:8], v[8:10], v[10:16]), false
	case time.Time:
		return v.UTC().Format(time.RFC3339Nano), false
	case []string:
		return redactSlice(v, kindID, field, strip, secrets)
	case []any:
		return redactSlice(v, kindID, field, strip, secrets)
	case map[string]any:
		return redactMap(v, kindID, strip, secrets)
	}
	return val, false
}

func redactSlice[T any](in []T, kindID, field string, strip bool, secrets map[string][]string) ([]T, bool) {
	out, red := make([]T, len(in)), false
	for i, item := range in {
		rv, r := redactValue(item, kindID, field, strip, secrets)
		out[i], red = rv.(T), red || r
	}
	return out, red
}

func redactMap(m map[string]any, kindID string, strip bool, secrets map[string][]string) (map[string]any, bool) {
	if m == nil {
		return nil, false
	}
	out, red := make(map[string]any, len(m)), false
	for k, v := range m {
		rv, r := redactValue(v, kindID, k, strip, secrets)
		out[k], red = rv, red || r
	}
	return out, red
}

func redactEntityView(ev kernel.EntityView, c auth.Capability, secrets map[string][]string) entityDTO {
	i, _ := redactMap(ev.Intended, ev.KindID, false, secrets)
	o, r := redactMap(ev.Observed, ev.KindID, isAgentRestricted(c), secrets)
	return entityDTO{BranchID: ev.BranchID, SnapshotID: fmt.Sprintf("%d@%d", ev.BranchID, ev.SnapshotSeq), NamespaceID: ev.NamespaceID, KindID: ev.KindID, EntityID: ev.EntityID, TemplateOriginRef: ev.TemplateOriginRef, Intended: i, Observed: o, UntrustedObserved: ev.Observed != nil, UntrustedRedacted: r}
}

func redactConflict(c kernel.MergeConflict, cap auth.Capability, secrets map[string][]string) conflictDTO {
	strip := c.Plane == "observed" && isAgentRestricted(cap)
	bv, br := redactValue(c.BaseValue, c.KindID, c.Field, strip, secrets)
	sv, sr := redactValue(c.SourceValue, c.KindID, c.Field, strip, secrets)
	tv, tr := redactValue(c.TargetValue, c.KindID, c.Field, strip, secrets)
	return conflictDTO{Kind: c.Kind, EntityID: c.EntityID, KindID: c.KindID, Plane: c.Plane, Field: c.Field, WitnessID: c.WitnessID, BaseValue: bv, SourceValue: sv, TargetValue: tv, Message: c.Message, FixHint: c.FixHint, UntrustedObserved: c.Plane == "observed", UntrustedRedacted: br || sr || tr}
}
