package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
)

const (
	redactedUntrustedObserved = "[REDACTED_UNTRUSTED_OBSERVED]"
	redactedConfidential      = "[REDACTED:CONFIDENTIAL]"
	redactedPII               = "[REDACTED:PII]"
	maxFrameBytesCap          = 65536
	maxFieldBytesCap          = 1024
	defaultMaxScanRows        = 5000
)

type redactPolicy struct {
	secrets map[string][]string
	sens    map[string]map[string]string
	cap     auth.Capability
}

func sensitivityPlaceholder(kindID, field string, p redactPolicy) (string, bool) {
	if kindID == "" || field == "" || len(p.sens) == 0 {
		return "", false
	}
	switch p.sens[kindID][field] {
	case "confidential":
		if !p.cap.AllowsOperation("read:confidential") {
			return redactedConfidential, true
		}
	case "pii":
		if !p.cap.AllowsOperation("read:pii") {
			return redactedPII, true
		}
	}
	return "", false
}

var secretRefRe = regexp.MustCompile(`(?i)(?:vault|env|sops|k8s-secret)://[^\s"',);\]{}>]+`)

type redactingHandler struct{ next slog.Handler }

func wrapRedactingLogger(b *slog.Logger) *slog.Logger {
	if b == nil {
		b = slog.Default()
	}
	return slog.New(&redactingHandler{next: b.Handler()})
}
func (h *redactingHandler) Enabled(c context.Context, l slog.Level) bool { return h.next.Enabled(c, l) }
func (h *redactingHandler) WithGroup(n string) slog.Handler {
	return &redactingHandler{next: h.next.WithGroup(n)}
}
func (h *redactingHandler) WithAttrs(as []slog.Attr) slog.Handler {
	return &redactingHandler{next: h.next.WithAttrs(redactAttrs(as))}
}
func (h *redactingHandler) Handle(c context.Context, r slog.Record) error {
	cp := slog.NewRecord(r.Time, r.Level, redactLogString(r.Message), r.PC)
	r.Attrs(func(a slog.Attr) bool { cp.AddAttrs(redactAttrs([]slog.Attr{a})[0]); return true })
	return h.next.Handle(c, cp)
}
func redactAttrs(in []slog.Attr) []slog.Attr {
	out := make([]slog.Attr, len(in))
	for i, a := range in {
		if a.Value.Kind() == slog.KindString {
			a = slog.String(a.Key, redactLogString(a.Value.String()))
		} else if a.Value.Kind() == slog.KindGroup {
			a = slog.Attr{Key: a.Key, Value: slog.GroupValue(redactAttrs(a.Value.Group())...)}
		}
		out[i] = a
	}
	return out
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
func shouldStripUntrusted(c auth.Capability, inc bool) bool {
	return !(c.AllowsOperation("read:untrusted_text") && inc)
}
func clampBound(n, capV int) int {
	if n <= 0 || n > capV {
		return capV
	}
	return n
}
func appendUnique(dst []string, s string) []string {
	if s == "" || slices.Contains(dst, s) {
		return dst
	}
	return append(dst, s)
}
func truncateUTF8(s string, maxB int) (string, bool) {
	if maxB <= 0 || len(s) <= maxB {
		return s, false
	}
	for maxB > 0 && !utf8.RuneStart(s[maxB]) {
		maxB--
	}
	return s[:maxB], true
}
func redactValue(val any, kindID, field string, strip bool, secrets map[string][]string, maxF int, trunc *[]string) (any, bool) {
	return redactValueWithPolicy(val, kindID, field, strip, redactPolicy{secrets: secrets}, maxF, trunc)
}
func redactValueWithPolicy(val any, kindID, field string, strip bool, p redactPolicy, maxF int, trunc *[]string) (any, bool) {
	if val != nil {
		if mask, blocked := sensitivityPlaceholder(kindID, field, p); blocked {
			return mask, false
		}
	}
	switch v := val.(type) {
	case string:
		if v != "" && field != "" && slices.Contains(p.secrets[kindID], field) {
			if isAlreadyMasked(v) {
				return v, false
			}
			return kernel.RedactSecretRef(v), false
		}
		if v = redactLogString(v); strip {
			return redactedUntrustedObserved, true
		}
		tv, cut := truncateUTF8(v, maxF)
		if cut && trunc != nil {
			*trunc = appendUnique(*trunc, field)
		}
		return tv, false
	case [16]byte:
		return fmt.Sprintf("%x-%x-%x-%x-%x", v[0:4], v[4:6], v[6:8], v[8:10], v[10:16]), false
	case time.Time:
		return v.UTC().Format(time.RFC3339Nano), false
	case []string:
		return redactSeq(v, kindID, field, strip, p, maxF, trunc)
	case []any:
		return redactSeq(v, kindID, field, strip, p, maxF, trunc)
	case map[string]any:
		return redactMapWithPolicy(v, kindID, strip, p, maxF, trunc)
	}
	return val, false
}
func redactSeq[T any](in []T, kindID, field string, strip bool, p redactPolicy, maxF int, trunc *[]string) ([]T, bool) {
	out, red := make([]T, len(in)), false
	for i, x := range in {
		rv, r := redactValueWithPolicy(x, kindID, field, strip, p, maxF, trunc)
		out[i], red = rv.(T), red || r
	}
	return out, red
}
func redactMap(m map[string]any, kindID string, strip bool, secrets map[string][]string, maxF int, trunc *[]string) (map[string]any, bool) {
	return redactMapWithPolicy(m, kindID, strip, redactPolicy{secrets: secrets}, maxF, trunc)
}
func redactMapWithPolicy(m map[string]any, kindID string, strip bool, p redactPolicy, maxF int, trunc *[]string) (map[string]any, bool) {
	if m == nil {
		return nil, false
	}
	out, red := make(map[string]any, len(m)), false
	for k, v := range m {
		rv, r := redactValueWithPolicy(v, kindID, k, strip, p, maxF, trunc)
		out[k], red = rv, red || r
	}
	return out, red
}
func markUntrusted(out map[string]any, red bool) {
	out["trust"], out["untrusted_observed"] = "untrusted_observed", true
	if red {
		out["untrusted_redacted"] = true
	}
}
func redactEntityView(ev kernel.EntityView, c auth.Capability, inc bool, secrets map[string][]string, maxF int, trunc *[]string, sens ...map[string]map[string]string) map[string]any {
	var sm map[string]map[string]string
	if len(sens) > 0 {
		sm = sens[0]
	}
	p := redactPolicy{secrets: secrets, sens: sm, cap: c}
	i, _ := redactMapWithPolicy(ev.Intended, ev.KindID, false, p, maxF, trunc)
	o, r := redactMapWithPolicy(ev.Observed, ev.KindID, shouldStripUntrusted(c, inc), p, maxF, trunc)
	out := map[string]any{"branch_id": ev.BranchID, "snapshot_id": fmt.Sprintf("%d@%d", ev.BranchID, ev.SnapshotSeq), "namespace_id": ev.NamespaceID, "kind_id": ev.KindID, "entity_id": ev.EntityID, "intended": i, "observed": o}
	if ev.TemplateOriginRef != "" {
		out["template_origin_ref"] = ev.TemplateOriginRef
	}
	if ev.Observed != nil {
		markUntrusted(out, r)
	}
	return out
}
func redactConflict(cf kernel.MergeConflict, c auth.Capability, inc bool, secrets map[string][]string, maxF int, trunc *[]string, sens ...map[string]map[string]string) map[string]any {
	var sm map[string]map[string]string
	if len(sens) > 0 {
		sm = sens[0]
	}
	p := redactPolicy{secrets: secrets, sens: sm, cap: c}
	st := cf.Plane == "observed" && shouldStripUntrusted(c, inc)
	bv, br := redactValueWithPolicy(cf.BaseValue, cf.KindID, cf.Field, st, p, maxF, trunc)
	sv, sr := redactValueWithPolicy(cf.SourceValue, cf.KindID, cf.Field, st, p, maxF, trunc)
	tv, tr := redactValueWithPolicy(cf.TargetValue, cf.KindID, cf.Field, st, p, maxF, trunc)
	out := map[string]any{"kind": cf.Kind, "message": redactLogString(cf.Message), "fix_hint": redactLogString(cf.FixHint), "retryable": false}
	for k, v := range map[string]any{"entity_id": cf.EntityID, "kind_id": cf.KindID, "plane": cf.Plane, "field": cf.Field, "witness_id": cf.WitnessID, "base_value": bv, "source_value": sv, "target_value": tv} {
		if v != nil && v != "" {
			out[k] = v
		}
	}
	if cf.Plane == "observed" {
		markUntrusted(out, br || sr || tr)
	}
	return out
}
func redactUntrustedText(s, field string, c auth.Capability, inc bool, maxF int, trunc *[]string, asNote bool) (any, bool) {
	if s == "" {
		if asNote {
			return nil, false
		}
		return "", false
	}
	if shouldStripUntrusted(c, inc) {
		if asNote {
			sum := sha256.Sum256([]byte(s))
			return map[string]any{"trust": "untrusted_actor_note", "bytes": len(s), "sha256": hex.EncodeToString(sum[:])[:16], "untrusted_redacted": true}, true
		}
		return redactedUntrustedObserved, true
	}
	tv, cut := truncateUTF8(redactLogString(s), maxF)
	if cut && trunc != nil {
		*trunc = appendUnique(*trunc, field)
	}
	return tv, false
}
func addTruncationReason(p map[string]any, reason string) {
	prev, _ := p["truncation_reasons"].([]string)
	p["truncated"], p["truncation_reasons"] = true, appendUnique(prev, reason)
}
func enforceByteBudget(p map[string]any, maxB int, sliceKey string) map[string]any {
	limit := clampBound(maxB, maxFrameBytesCap)
	if raw, err := json.Marshal(p); err == nil && len(raw) <= limit {
		return p
	}
	items, ok := p[sliceKey].([]map[string]any)
	for orig := len(items); ok && sliceKey != "" && len(items) > 0; {
		items = items[:len(items)-1]
		p[sliceKey], p["omitted_count_lower_bound"] = items, orig-len(items)
		addTruncationReason(p, "max_bytes")
		if raw, err := json.Marshal(p); err == nil && len(raw) <= limit {
			return p
		}
	}
	addTruncationReason(p, "max_bytes")
	return p
}
