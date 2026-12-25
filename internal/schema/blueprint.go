package schema

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/marrow-nsot/marrow/internal/kernel"
)

// BlueprintExpandRequest supplies parameters for expanding one pack blueprint into Intended entities.
type BlueprintExpandRequest struct {
	BlueprintID string
	NamespaceID string
	Params      map[string]any
}

// BlueprintExpandResult holds the atomic EntityMutation slice and alias map produced by blueprint expansion.
type BlueprintExpandResult struct {
	BlueprintID       string
	TemplateOriginRef string
	RootKind          string
	RootEntityID      string
	Aliases           map[string]string
	Entities          []kernel.EntityMutation
}

type bpTokenKind uint8

const (
	bpTokenParam bpTokenKind = iota + 1
	bpTokenRef
	bpTokenVar
)

type bpToken struct {
	kind  bpTokenKind
	ident string
	start int
	end   int
}

type bpParamConstraint struct {
	targetKind string
	schemes    []string
	values     []string
}

// ExtractPackBlueprints extracts BlueprintDescriptors from a pack directory, YAML file, or archive.
func ExtractPackBlueprints(target string) ([]BlueprintDescriptor, error) {
	label, raw, err := readPackManifestFromTarget(target)
	if err != nil {
		return nil, err
	}
	var p packManifest
	if diags := decodeYAMLStrict(label, raw, &p, true); hasBlockingParseError(diags) {
		return nil, fmt.Errorf("%s: %s", label, diags[0].Message)
	}
	localKinds := indexLocalKinds(p.SchemaKinds)
	out := make([]BlueprintDescriptor, 0, len(p.Blueprints))
	for _, bp := range p.Blueprints {
		bindings := collectBlueprintParamBindings(p.ID, bp, localKinds)
		paramNames := slices.Sorted(maps.Keys(bp.Params))
		params := make([]BlueprintParamDescriptor, 0, len(paramNames))
		for _, name := range paramNames {
			ptype := bp.Params[name]
			b := bindings[name]
			pd := BlueprintParamDescriptor{Name: name, Type: ptype}
			if ptype == "entity_ref" && b.targetKind != "" {
				pd.TargetKind = b.targetKind
			}
			if ptype == "secret_ref" && len(b.schemes) > 0 {
				pd.Schemes = slices.Clone(b.schemes)
			}
			if ptype == "enum" && len(b.values) > 0 {
				pd.Values = slices.Clone(b.values)
			}
			params = append(params, pd)
		}

		emitted := make([]BlueprintEmitSummary, 0, len(bp.Emit))
		kindIdx := make(map[string]int, len(bp.Emit))
		total := 0
		for _, em := range bp.Emit {
			cnt, ok := safeRepeatSpan(em.Repeat)
			if !ok {
				cnt = 0
			}
			total += cnt
			ck := canonKind(p.ID, em.Kind)
			if idx, exists := kindIdx[ck]; exists {
				emitted[idx].Count += cnt
			} else {
				kindIdx[ck] = len(emitted)
				emitted = append(emitted, BlueprintEmitSummary{KindID: ck, Count: cnt})
			}
		}

		out = append(out, BlueprintDescriptor{
			ID:                bp.ID,
			PackID:            p.ID,
			PackVersion:       p.Version,
			TemplateOriginRef: fmt.Sprintf("%s@%s/%s", p.ID, p.Version, bp.ID),
			RootKind:          canonKind(p.ID, bp.RootKind),
			Params:            params,
			EmittedKinds:      emitted,
			TotalEntities:     total,
		})
	}
	return out, nil
}

// ExpandPackBlueprint expands req.BlueprintID from a pack directory, YAML file, or archive into at most 256 Intended EntityMutations.
func ExpandPackBlueprint(target string, req BlueprintExpandRequest) (BlueprintExpandResult, error) {
	label, raw, err := readPackManifestFromTarget(target)
	if err != nil {
		return BlueprintExpandResult{}, err
	}
	var p packManifest
	if diags := decodeYAMLStrict(label, raw, &p, true); hasBlockingParseError(diags) {
		return BlueprintExpandResult{}, fmt.Errorf("%s: %s", label, diags[0].Message)
	}
	wantID := strings.TrimSpace(req.BlueprintID)
	if wantID == "" {
		return BlueprintExpandResult{}, fmt.Errorf("UNKNOWN_BLUEPRINT: blueprint_id is required")
	}
	bpIdx := -1
	var bp blueprintSpec
	for i, cand := range p.Blueprints {
		if cand.ID == wantID || (p.ID != "" && p.ID+"/"+cand.ID == wantID) {
			bpIdx, bp = i, cand
			break
		}
	}
	if bpIdx < 0 {
		return BlueprintExpandResult{}, fmt.Errorf("UNKNOWN_BLUEPRINT: blueprint %q not found in pack %s", wantID, p.ID)
	}

	localKinds := indexLocalKinds(p.SchemaKinds)
	depPacks := make(map[string]bool, len(p.Dependencies))
	for _, dep := range p.Dependencies {
		depPacks[dep.ID] = true
	}
	if diags := validateSingleBlueprint(fmt.Sprintf("%s:blueprints[%d]", label, bpIdx), p.ID, bp, localKinds, depPacks); len(diags) > 0 {
		return BlueprintExpandResult{}, fmt.Errorf("%s: %s", diags[0].Code, diags[0].Message)
	}

	for _, k := range slices.Sorted(maps.Keys(req.Params)) {
		if _, declared := bp.Params[k]; !declared {
			return BlueprintExpandResult{}, fmt.Errorf("UNKNOWN_BLUEPRINT_PARAM: parameter %q is not declared on blueprint %s", k, bp.ID)
		}
	}
	bindings := collectBlueprintParamBindings(p.ID, bp, localKinds)
	coercedParams := make(map[string]any, len(bp.Params))
	for _, name := range slices.Sorted(maps.Keys(bp.Params)) {
		ptype := bp.Params[name]
		rawVal, ok := req.Params[name]
		if !ok || rawVal == nil {
			return BlueprintExpandResult{}, fmt.Errorf("MISSING_BLUEPRINT_PARAM: required parameter %q (%s) is missing", name, ptype)
		}
		val, cErr := coerceBlueprintParam(name, ptype, rawVal, bindings[name])
		if cErr != nil {
			return BlueprintExpandResult{}, cErr
		}
		coercedParams[name] = val
	}

	originRef := fmt.Sprintf("%s@%s/%s", p.ID, p.Version, bp.ID)
	rootKind := canonKind(p.ID, bp.RootKind)
	aliases := make(map[string]string, len(bp.Emit))
	entities := make([]kernel.EntityMutation, 0, len(bp.Emit))
	var rootEntityID string
	nowMs := uint64(time.Now().UnixMilli())
	seq := uint16(0)

	for _, em := range bp.Emit {
		cnt, ok := safeRepeatSpan(em.Repeat)
		if !ok || len(entities)+cnt > maxBlueprintEntities {
			return BlueprintExpandResult{}, fmt.Errorf("BLUEPRINT_FANOUT_EXCEEDED: blueprint %q exceeds %d entities", bp.ID, maxBlueprintEntities)
		}
		kindID := canonKind(p.ID, em.Kind)
		shortKind, isLocal := localName(em.Kind, p.ID, localKinds)
		var localSpec schemaKindSpec
		if isLocal {
			localSpec = localKinds[shortKind]
		}

		from, to := 0, 0
		hasRepeat := em.Repeat != nil
		repeatVar := ""
		if hasRepeat {
			from, to, repeatVar = em.Repeat.From, em.Repeat.To, em.Repeat.Var
		}

		for iter := from; ; iter++ {
			entID, uErr := mintOrderedUUIDv7(nowMs, seq)
			if uErr != nil {
				return BlueprintExpandResult{}, fmt.Errorf("UUID_ERROR: %w", uErr)
			}
			seq++

			fields := make(map[string]any, len(em.Intended)+len(localSpec.Fields))
			for _, fk := range slices.Sorted(maps.Keys(em.Intended)) {
				var targetFieldType string
				if isLocal {
					targetFieldType = localSpec.Fields[fk].Type
				}
				resolved, iErr := interpolateBlueprintValue(em.Intended[fk], targetFieldType, coercedParams, aliases, hasRepeat, repeatVar, iter)
				if iErr != nil {
					return BlueprintExpandResult{}, iErr
				}
				fields[fk] = resolved
			}
			if isLocal {
				for _, fk := range slices.Sorted(maps.Keys(localSpec.Fields)) {
					f := localSpec.Fields[fk]
					if (f.Plane == "intended" || f.Plane == "paired") && f.Default != nil {
						if _, exists := fields[fk]; !exists {
							fields[fk] = normalizeBlueprintDefault(f.Type, f.Default)
						}
					}
				}
			}

			if em.Alias != "" {
				aliases[em.Alias] = entID
			}
			if rootEntityID == "" && kindID == rootKind {
				rootEntityID = entID
			}
			entities = append(entities, kernel.EntityMutation{
				Op:                "create",
				NamespaceID:       req.NamespaceID,
				KindID:            kindID,
				EntityID:          entID,
				Plane:             "intended",
				TemplateOriginRef: originRef,
				Fields:            fields,
			})

			if !hasRepeat || iter == to {
				break
			}
		}
	}
	if rootEntityID == "" && len(entities) > 0 {
		rootEntityID = entities[0].EntityID
	}

	return BlueprintExpandResult{
		BlueprintID:       bp.ID,
		TemplateOriginRef: originRef,
		RootKind:          rootKind,
		RootEntityID:      rootEntityID,
		Aliases:           aliases,
		Entities:          entities,
	}, nil
}

func indexLocalKinds(kinds []schemaKindSpec) map[string]schemaKindSpec {
	out := make(map[string]schemaKindSpec, len(kinds))
	for _, k := range kinds {
		if k.Name != "" {
			out[k.Name] = k
		}
	}
	return out
}

func collectBlueprintParamBindings(packID string, bp blueprintSpec, localKinds map[string]schemaKindSpec) map[string]bpParamConstraint {
	out := make(map[string]bpParamConstraint, len(bp.Params))
	for _, em := range bp.Emit {
		shortKind, isLocal := localName(em.Kind, packID, localKinds)
		if !isLocal {
			continue
		}
		sk := localKinds[shortKind]
		for _, fk := range slices.Sorted(maps.Keys(em.Intended)) {
			s, ok := em.Intended[fk].(string)
			if !ok {
				continue
			}
			tok, standalone := standaloneBlueprintToken(s)
			if !standalone || tok.kind != bpTokenParam || tok.ident == "" {
				continue
			}
			f, ok := sk.Fields[fk]
			if !ok {
				continue
			}
			cur := out[tok.ident]
			if cur.targetKind == "" && f.TargetKind != "" {
				cur.targetKind = canonKind(packID, f.TargetKind)
			}
			if len(cur.schemes) == 0 && len(f.Schemes) > 0 {
				cur.schemes = slices.Clone(f.Schemes)
			}
			if len(cur.values) == 0 && len(f.Values) > 0 {
				cur.values = slices.Clone(f.Values)
			}
			out[tok.ident] = cur
		}
	}
	return out
}

func safeRepeatSpan(rep *blueprintRepeatSpec) (int, bool) {
	if rep == nil {
		return 1, true
	}
	if rep.From > rep.To {
		return 0, false
	}
	diff := uint64(rep.To) - uint64(rep.From)
	if diff >= uint64(maxBlueprintEntities) {
		return maxBlueprintEntities + 1, false
	}
	return int(diff) + 1, true
}

func scanBlueprintTokens(s string) []bpToken {
	if !strings.Contains(s, "$") {
		return nil
	}
	var out []bpToken
	for i := 0; i < len(s); {
		if s[i] != '$' || i+1 >= len(s) {
			i++
			continue
		}
		if s[i+1] == '{' {
			closeRel := strings.IndexByte(s[i+2:], '}')
			if closeRel < 0 {
				out = append(out, bpToken{kind: bpTokenVar, ident: "", start: i, end: len(s)})
				break
			}
			end := i + 2 + closeRel + 1
			expr := s[i+2 : i+2+closeRel]
			out = append(out, classifyBracedExpr(expr, i, end))
			i = end
			continue
		}
		if !isIdentStart(s[i+1]) {
			i++
			continue
		}
		k := i + 2
		for k < len(s) && isIdentContinue(s[k]) {
			k++
		}
		first := s[i+1 : k]
		if first == "params" || first == "ref" {
			kind := pick(first == "params", bpTokenParam, bpTokenRef)
			if k < len(s) && s[k] == '.' {
				m := k + 1
				if m < len(s) && isIdentStart(s[m]) {
					m++
					for m < len(s) && isIdentContinue(s[m]) {
						m++
					}
					out = append(out, bpToken{kind: kind, ident: s[k+1 : m], start: i, end: m})
					i = m
					continue
				}
				out = append(out, bpToken{kind: kind, ident: "", start: i, end: k + 1})
				i = k + 1
				continue
			}
			out = append(out, bpToken{kind: kind, ident: "", start: i, end: k})
			i = k
			continue
		}
		out = append(out, bpToken{kind: bpTokenVar, ident: first, start: i, end: k})
		i = k
	}
	return out
}

func classifyBracedExpr(expr string, start, end int) bpToken {
	if expr == "params" || strings.HasPrefix(expr, "params.") {
		rest := strings.TrimPrefix(expr, "params.")
		if expr == "params" || !isValidSimpleIdent(rest) {
			return bpToken{kind: bpTokenParam, ident: "", start: start, end: end}
		}
		return bpToken{kind: bpTokenParam, ident: rest, start: start, end: end}
	}
	if expr == "ref" || strings.HasPrefix(expr, "ref.") {
		rest := strings.TrimPrefix(expr, "ref.")
		if expr == "ref" || !isValidSimpleIdent(rest) {
			return bpToken{kind: bpTokenRef, ident: "", start: start, end: end}
		}
		return bpToken{kind: bpTokenRef, ident: rest, start: start, end: end}
	}
	if !isValidSimpleIdent(expr) {
		return bpToken{kind: bpTokenVar, ident: "", start: start, end: end}
	}
	return bpToken{kind: bpTokenVar, ident: expr, start: start, end: end}
}

func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isIdentContinue(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}

func isValidSimpleIdent(s string) bool {
	if len(s) == 0 || !isIdentStart(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !isIdentContinue(s[i]) {
			return false
		}
	}
	return true
}

func standaloneBlueprintToken(s string) (bpToken, bool) {
	toks := scanBlueprintTokens(s)
	if len(toks) == 1 && toks[0].start == 0 && toks[0].end == len(s) {
		return toks[0], true
	}
	return bpToken{}, false
}

func interpolateBlueprintValue(val any, fieldType string, params map[string]any, aliases map[string]string, hasRepeat bool, repeatVar string, iterVal int) (any, error) {
	switch v := val.(type) {
	case string:
		if tok, standalone := standaloneBlueprintToken(v); standalone {
			switch tok.kind {
			case bpTokenParam:
				pv, ok := params[tok.ident]
				if !ok {
					return nil, fmt.Errorf("UNKNOWN_BLUEPRINT_PARAM: parameter %q is not bound", tok.ident)
				}
				return cloneBlueprintValue(pv), nil
			case bpTokenRef:
				av, ok := aliases[tok.ident]
				if !ok {
					return nil, fmt.Errorf("UNKNOWN_BLUEPRINT_REF: alias %q is not bound", tok.ident)
				}
				return av, nil
			case bpTokenVar:
				if !hasRepeat || tok.ident == "" || tok.ident != repeatVar {
					return nil, fmt.Errorf("UNKNOWN_BLUEPRINT_VAR: variable %q is not bound", tok.ident)
				}
				if fieldType == "int32" || fieldType == "int64" {
					return int64(iterVal), nil
				}
				return strconv.Itoa(iterVal), nil
			}
		}
		return interpolateBlueprintString(v, params, aliases, hasRepeat, repeatVar, iterVal)
	case []any:
		out := make([]any, len(v))
		allStrings := true
		for i, item := range v {
			res, err := interpolateBlueprintValue(item, "", params, aliases, hasRepeat, repeatVar, iterVal)
			if err != nil {
				return nil, err
			}
			out[i] = res
			if _, ok := res.(string); !ok {
				allStrings = false
			}
		}
		if allStrings {
			strs := make([]string, len(out))
			for i, item := range out {
				strs[i] = item.(string)
			}
			return strs, nil
		}
		return out, nil
	case []string:
		out := make([]string, len(v))
		for i, item := range v {
			s, err := interpolateBlueprintString(item, params, aliases, hasRepeat, repeatVar, iterVal)
			if err != nil {
				return nil, err
			}
			out[i] = s
		}
		return out, nil
	case map[string]any:
		out := make(map[string]any, len(v))
		for _, k := range slices.Sorted(maps.Keys(v)) {
			res, err := interpolateBlueprintValue(v[k], "", params, aliases, hasRepeat, repeatVar, iterVal)
			if err != nil {
				return nil, err
			}
			out[k] = res
		}
		return out, nil
	default:
		return cloneBlueprintValue(val), nil
	}
}

func interpolateBlueprintString(s string, params map[string]any, aliases map[string]string, hasRepeat bool, repeatVar string, iterVal int) (string, error) {
	toks := scanBlueprintTokens(s)
	if len(toks) == 0 {
		return s, nil
	}
	var b strings.Builder
	b.Grow(len(s) + 16)
	cursor := 0
	for _, tok := range toks {
		b.WriteString(s[cursor:tok.start])
		switch tok.kind {
		case bpTokenParam:
			pv, ok := params[tok.ident]
			if !ok {
				return "", fmt.Errorf("UNKNOWN_BLUEPRINT_PARAM: parameter %q is not bound", tok.ident)
			}
			b.WriteString(formatBlueprintScalar(pv))
		case bpTokenRef:
			av, ok := aliases[tok.ident]
			if !ok {
				return "", fmt.Errorf("UNKNOWN_BLUEPRINT_REF: alias %q is not bound", tok.ident)
			}
			b.WriteString(av)
		case bpTokenVar:
			if !hasRepeat || tok.ident == "" || tok.ident != repeatVar {
				return "", fmt.Errorf("UNKNOWN_BLUEPRINT_VAR: variable %q is not bound", tok.ident)
			}
			b.WriteString(strconv.Itoa(iterVal))
		}
		cursor = tok.end
	}
	b.WriteString(s[cursor:])
	return b.String(), nil
}

func formatBlueprintScalar(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case int64:
		return strconv.FormatInt(x, 10)
	case int32:
		return strconv.FormatInt(int64(x), 10)
	case int:
		return strconv.Itoa(x)
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	case []string:
		return strings.Join(x, ",")
	default:
		return fmt.Sprint(v)
	}
}

func cloneBlueprintValue(v any) any {
	switch x := v.(type) {
	case []string:
		return slices.Clone(x)
	case []any:
		return slices.Clone(x)
	case map[string]any:
		return maps.Clone(x)
	default:
		return v
	}
}

func normalizeBlueprintDefault(fieldType string, def any) any {
	switch fieldType {
	case "int32", "int64":
		if n, ok := asExactInt64(def); ok {
			return n
		}
	case "float64":
		if f, ok := asExactFloat64(def); ok {
			return f
		}
	case "list<string>":
		if strs, ok := def.([]string); ok {
			return slices.Clone(strs)
		}
		if items, ok := def.([]any); ok {
			strs := make([]string, 0, len(items))
			for _, it := range items {
				if s, okS := it.(string); okS {
					strs = append(strs, s)
				}
			}
			return strs
		}
	}
	return cloneBlueprintValue(def)
}

func coerceBlueprintParam(name, ptype string, raw any, bound bpParamConstraint) (any, error) {
	switch ptype {
	case "string":
		s, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("INVALID_BLUEPRINT_PARAM: parameter %q expects string", name)
		}
		return s, nil
	case "enum":
		s, ok := raw.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return nil, fmt.Errorf("INVALID_ENUM_VALUE: parameter %q expects non-empty enum string", name)
		}
		if len(bound.values) > 0 && !slices.Contains(bound.values, s) {
			return nil, fmt.Errorf("INVALID_ENUM_VALUE: parameter %q value %q is not in %v", name, s, bound.values)
		}
		return s, nil
	case "int32":
		n, ok := asExactInt64(raw)
		if !ok || n < math.MinInt32 || n > math.MaxInt32 {
			return nil, fmt.Errorf("INVALID_BLUEPRINT_PARAM: parameter %q expects int32", name)
		}
		return n, nil
	case "int64":
		n, ok := asExactInt64(raw)
		if !ok {
			return nil, fmt.Errorf("INVALID_BLUEPRINT_PARAM: parameter %q expects int64", name)
		}
		return n, nil
	case "float64":
		f, ok := asExactFloat64(raw)
		if !ok {
			return nil, fmt.Errorf("INVALID_BLUEPRINT_PARAM: parameter %q expects float64", name)
		}
		return f, nil
	case "bool":
		b, ok := raw.(bool)
		if !ok {
			return nil, fmt.Errorf("INVALID_BLUEPRINT_PARAM: parameter %q expects bool", name)
		}
		return b, nil
	case "uuid", "entity_ref":
		s, ok := raw.(string)
		s = strings.TrimSpace(s)
		if !ok || !isCanonicalUUID(s) {
			return nil, fmt.Errorf("INVALID_BLUEPRINT_PARAM: parameter %q expects canonical UUID", name)
		}
		return strings.ToLower(s), nil
	case "secret_ref":
		s, ok := raw.(string)
		if !ok || !isValidSecretRefURI(s, bound.schemes) {
			return nil, fmt.Errorf("INVALID_SECRET_REF: parameter %q must be a valid secret_ref URI", name)
		}
		return s, nil
	case "int4range":
		s, ok := raw.(string)
		s = strings.TrimSpace(s)
		if !ok || !isValidIntRangeLiteral(s, 32) {
			return nil, fmt.Errorf("INVALID_BLUEPRINT_PARAM: parameter %q expects int4range bracket literal", name)
		}
		return s, nil
	case "int8range":
		s, ok := raw.(string)
		s = strings.TrimSpace(s)
		if !ok || !isValidIntRangeLiteral(s, 64) {
			return nil, fmt.Errorf("INVALID_BLUEPRINT_PARAM: parameter %q expects int8range bracket literal", name)
		}
		return s, nil
	case "tstzrange":
		s, ok := raw.(string)
		s = strings.TrimSpace(s)
		if !ok || !isValidTstzRangeLiteral(s) {
			return nil, fmt.Errorf("INVALID_BLUEPRINT_PARAM: parameter %q expects tstzrange bracket literal", name)
		}
		return s, nil
	case "timestamp":
		if t, ok := raw.(time.Time); ok {
			return t.UTC().Format(time.RFC3339Nano), nil
		}
		s, ok := raw.(string)
		s = strings.TrimSpace(s)
		if !ok {
			return nil, fmt.Errorf("INVALID_BLUEPRINT_PARAM: parameter %q expects RFC3339 timestamp", name)
		}
		if _, err := time.Parse(time.RFC3339Nano, s); err != nil {
			return nil, fmt.Errorf("INVALID_BLUEPRINT_PARAM: parameter %q invalid RFC3339 timestamp: %w", name, err)
		}
		return s, nil
	case "cidr":
		s, ok := raw.(string)
		s = strings.TrimSpace(s)
		if !ok {
			return nil, fmt.Errorf("INVALID_BLUEPRINT_PARAM: parameter %q expects CIDR string", name)
		}
		if _, err := netip.ParsePrefix(s); err != nil {
			return nil, fmt.Errorf("INVALID_BLUEPRINT_PARAM: parameter %q invalid CIDR %q: %w", name, s, err)
		}
		return s, nil
	case "list<string>":
		if strs, ok := raw.([]string); ok {
			return slices.Clone(strs), nil
		}
		items, ok := raw.([]any)
		if !ok {
			return nil, fmt.Errorf("INVALID_BLUEPRINT_PARAM: parameter %q expects list<string>", name)
		}
		out := make([]string, len(items))
		for i, item := range items {
			s, okS := item.(string)
			if !okS {
				return nil, fmt.Errorf("INVALID_BLUEPRINT_PARAM: parameter %q element %d expects string", name, i)
			}
			out[i] = s
		}
		return out, nil
	default:
		return nil, fmt.Errorf("INVALID_FIELD_TYPE: parameter %q has unsupported type %q", name, ptype)
	}
}

func asExactInt64(raw any) (int64, bool) {
	switch v := raw.(type) {
	case int:
		return int64(v), true
	case int8:
		return int64(v), true
	case int16:
		return int64(v), true
	case int32:
		return int64(v), true
	case int64:
		return v, true
	case uint:
		if uint64(v) <= math.MaxInt64 {
			return int64(v), true
		}
		return 0, false
	case uint8:
		return int64(v), true
	case uint16:
		return int64(v), true
	case uint32:
		return int64(v), true
	case uint64:
		if v <= math.MaxInt64 {
			return int64(v), true
		}
		return 0, false
	case json.Number:
		n, err := v.Int64()
		return n, err == nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v || v < math.MinInt64 || v >= float64(math.MaxInt64) {
			return 0, false
		}
		return int64(v), true
	default:
		return 0, false
	}
}

func asExactFloat64(raw any) (float64, bool) {
	switch v := raw.(type) {
	case float64:
		return v, !math.IsNaN(v) && !math.IsInf(v, 0)
	case float32:
		f := float64(v)
		return f, !math.IsNaN(f) && !math.IsInf(f, 0)
	case json.Number:
		f, err := v.Float64()
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	default:
		if n, ok := asExactInt64(raw); ok {
			return float64(n), true
		}
		return 0, false
	}
}

func isValidIntRangeLiteral(s string, bitSize int) bool {
	if len(s) < 3 || (s[0] != '[' && s[0] != '(') || (s[len(s)-1] != ']' && s[len(s)-1] != ')') {
		return false
	}
	loStr, hiStr, ok := strings.Cut(s[1:len(s)-1], ",")
	if !ok || strings.Contains(hiStr, ",") {
		return false
	}
	loStr, hiStr = strings.TrimSpace(loStr), strings.TrimSpace(hiStr)
	if loStr == "" && hiStr == "" {
		return false
	}
	var lo, hi int64
	var hasLo, hasHi bool
	if loStr != "" {
		v, err := strconv.ParseInt(loStr, 10, bitSize)
		if err != nil {
			return false
		}
		lo, hasLo = v, true
	}
	if hiStr != "" {
		v, err := strconv.ParseInt(hiStr, 10, bitSize)
		if err != nil {
			return false
		}
		hi, hasHi = v, true
	}
	return !(hasLo && hasHi && lo > hi)
}

func isValidTstzRangeLiteral(s string) bool {
	if len(s) < 3 || (s[0] != '[' && s[0] != '(') || (s[len(s)-1] != ']' && s[len(s)-1] != ')') {
		return false
	}
	loStr, hiStr, ok := strings.Cut(s[1:len(s)-1], ",")
	if !ok || strings.Contains(hiStr, ",") {
		return false
	}
	loStr, hiStr = strings.Trim(strings.TrimSpace(loStr), `"`), strings.Trim(strings.TrimSpace(hiStr), `"`)
	if loStr == "" && hiStr == "" {
		return false
	}
	var lo, hi time.Time
	var hasLo, hasHi bool
	if loStr != "" {
		t, err := time.Parse(time.RFC3339Nano, loStr)
		if err != nil {
			return false
		}
		lo, hasLo = t, true
	}
	if hiStr != "" {
		t, err := time.Parse(time.RFC3339Nano, hiStr)
		if err != nil {
			return false
		}
		hi, hasHi = t, true
	}
	return !(hasLo && hasHi && lo.After(hi))
}

func mintOrderedUUIDv7(tsMs uint64, seq uint16) (string, error) {
	var b, ts [16]byte
	if _, err := rand.Read(b[8:]); err != nil {
		return "", err
	}
	binary.BigEndian.PutUint64(ts[:8], tsMs)
	copy(b[0:6], ts[2:8])
	b[6] = 0x70 | byte((seq>>8)&0x0f)
	b[7] = byte(seq & 0xff)
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
