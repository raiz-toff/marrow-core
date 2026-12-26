package schema

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/marrow-nsot/marrow/internal/cel"
)

const (
	maxBlueprintEntities = 256
	maxTraversalNodes    = 10000
	maxWitnessHops       = 64
	maxAffectedRows      = 256
	maxListColumns       = 8
	maxUnitSuffixLen     = 8
	maxSecretRefBytes    = 512
)

var (
	packIDRe       = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
	semverRe       = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)
	sha256DigestRe = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	secretRefURIRe = regexp.MustCompile(`^(vault|env|sops|k8s-secret)://[A-Za-z0-9._:/@=-]+$`)

	validFieldTypes = map[string]bool{
		"string": true, "int32": true, "int64": true, "float64": true, "bool": true,
		"timestamp": true, "uuid": true, "cidr": true, "int4range": true, "int8range": true,
		"tstzrange": true, "enum": true, "entity_ref": true, "secret_ref": true, "list<string>": true,
	}
	validSecretSchemes = map[string]bool{"vault": true, "env": true, "sops": true, "k8s-secret": true}
	validRangeTypes    = map[string]bool{"int4range": true, "int8range": true, "tstzrange": true}
	validPlanes        = map[string]bool{"intended": true, "observed": true, "paired": true}
	validSensitivities = map[string]bool{"": true, "public": true, "internal": true, "confidential": true, "pii": true}
	validStatusColors  = map[string]bool{"ok": true, "warn": true, "error": true, "muted": true}
	validGateVerdicts  = map[string]bool{"": true, "ALLOW": true, "REQUIRE_HUMAN": true, "DENY": true}
	validCIDRModes     = map[string]bool{"disjoint_flat": true, "hierarchy_disjoint_peers": true, "hierarchy_allow_overlap": true}
	secretFieldPhrases = [][]string{
		{"password"}, {"passwd"}, {"secret"}, {"psk"}, {"api", "key"}, {"private", "key"},
		{"access", "token"}, {"auth", "token"}, {"bearer", "token"}, {"client", "secret"},
		{"snmp", "community"}, {"pre", "shared", "key"},
	}
)

func validatePack(fileLabel string, p *packManifest) []Diagnostic {
	var d []Diagnostic
	add := func(code, path, kind, msg, hint string) { d = append(d, newError(code, path, kind, msg, hint, nil)) }

	if p.APIVersion != "marrow.pack/v1" {
		add("INVALID_API_VERSION", fileLabel+":api_version", "schema_manifest", "api_version must be marrow.pack/v1.", "Set api_version to marrow.pack/v1.")
	}
	if !packIDRe.MatchString(p.ID) {
		add("INVALID_PACK_ID", fileLabel+":id", "schema_manifest", fmt.Sprintf("Pack id %q is invalid.", p.ID), "Use a dotted lowercase id such as net.core.")
	}
	if !semverRe.MatchString(p.Version) {
		add("INVALID_SEMVER", fileLabel+":version", "schema_manifest", fmt.Sprintf("Version %q is not SemVer 2.0.0.", p.Version), "Use MAJOR.MINOR.PATCH format.")
	}
	if strings.TrimSpace(p.KernelAPIRange) == "" {
		add("MISSING_KERNEL_API_RANGE", fileLabel+":kernel_api_range", "schema_manifest", "kernel_api_range must not be empty.", "Specify a range such as '>=1.0.0 <2.0.0'.")
	}
	if p.Signature != nil && (p.Signature.Alg != "ed25519" || !strings.HasPrefix(p.Signature.Digest, "sha256:")) {
		add("INVALID_SIGNATURE_FORMAT", fileLabel+":signature", "schema_manifest", "Signature requires alg ed25519 and sha256: digest.", "Fix signature.alg and signature.digest.")
	}

	depPacks := make(map[string]bool, len(p.Dependencies))
	for _, dep := range p.Dependencies {
		depPacks[dep.ID] = true
	}
	localKinds := make(map[string]schemaKindSpec, len(p.SchemaKinds))
	for i, k := range p.SchemaKinds {
		path := fmt.Sprintf("%s:schema_kinds[%d]", fileLabel, i)
		if _, dup := localKinds[k.Name]; k.Name == "" || dup {
			add("INVALID_KIND_NAME", path, "schema_kind", fmt.Sprintf("Schema Kind %q is empty or duplicated.", k.Name), "Use unique non-empty Kind names.")
			continue
		}
		localKinds[k.Name] = k
		d = append(d, validateSchemaKind(path, k)...)
	}
	localRels := make(map[string]relKindSpec, len(p.RelationKinds))
	for i, r := range p.RelationKinds {
		path := fmt.Sprintf("%s:relation_kinds[%d]", fileLabel, i)
		if _, dup := localRels[r.Name]; r.Name == "" || dup {
			add("INVALID_RELATION_NAME", path, "relation_kind", fmt.Sprintf("Relation Kind %q is empty or duplicated.", r.Name), "Use unique non-empty Relation Kind names.")
			continue
		}
		localRels[r.Name] = r
		d = append(d, validateRelKind(path, p.ID, r, localKinds, depPacks)...)
	}
	d = append(d, validateBlueprints(fileLabel, p, localKinds, depPacks)...)
	if p.Extensions != nil && len(p.Extensions.CelGates) > 0 {
		d = append(d, validateCelGates(fileLabel, p, localKinds, localRels, depPacks)...)
	}
	return d
}

func validateSchemaKind(path string, k schemaKindSpec) []Diagnostic {
	var d []Diagnostic
	add := func(code, p, kind, msg, hint string) { d = append(d, newError(code, p, kind, msg, hint, nil)) }

	for fname, f := range k.Fields {
		fp := fmt.Sprintf("%s.fields.%s", path, fname)
		if !validFieldTypes[f.Type] {
			add("INVALID_FIELD_TYPE", fp, "schema_kind", fmt.Sprintf("Field type %q is not supported.", f.Type), "Use a ratified kernel field type.")
		}
		if !validPlanes[f.Plane] {
			add("INVALID_PLANE", fp, "schema_kind", fmt.Sprintf("Field plane %q is invalid.", f.Plane), "Set plane to intended, observed, or paired.")
		}
		if !validSensitivities[f.Sensitivity] {
			add("INVALID_FIELD_SENSITIVITY", fp, "schema_kind", fmt.Sprintf("Field sensitivity %q is invalid.", f.Sensitivity), "Set sensitivity to public, internal, confidential, or pii.")
		}
		if f.Plane == "paired" {
			if f.Owners["intended"] == "" || f.Owners["observed"] == "" {
				add("MISSING_PAIRED_OWNERS", fp, "ownership", "Paired field requires owners.intended and owners.observed.", "Add both owner keys.")
			}
			if f.ObservedConstraint != "" && f.ObservedConstraint != "warn_and_drift" && f.ObservedConstraint != "enforce" {
				add("INVALID_OBSERVED_CONSTRAINT", fp, "schema_kind", fmt.Sprintf("observed_constraint %q is invalid.", f.ObservedConstraint), "Use warn_and_drift or enforce.")
			}
		}
		if f.Type == "enum" && len(f.Values) == 0 {
			add("EMPTY_ENUM_VALUES", fp, "schema_kind", "Enum field must define non-empty values.", "Add one or more enum values.")
		}
		if f.Type == "entity_ref" && f.TargetKind == "" {
			add("MISSING_TARGET_KIND", fp, "schema_kind", "entity_ref field must declare target_kind.", "Set target_kind to a Schema Kind id.")
		}
		d = append(d, validateSecretField(fp, fname, f)...)
	}
	for i, c := range k.Constraints {
		d = append(d, validateKindConstraint(fmt.Sprintf("%s.constraints[%d]", path, i), k, c)...)
	}
	if k.UIHints != nil {
		d = append(d, validateUIHints(path+".ui_hints", k, k.UIHints)...)
	}
	return d
}

func validateSecretField(fp, fname string, f fieldSpec) []Diagnostic {
	var d []Diagnostic
	if f.Type == "secret_ref" {
		if f.Plane != "intended" {
			d = append(d, newError("INVALID_SECRET_REF_PLANE", fp, "secret_ref", "secret_ref fields must belong to the intended plane.", "Set plane to intended.", nil))
		}
		if len(f.Schemes) == 0 {
			d = append(d, newError("INVALID_SECRET_REF_SCHEME", fp, "secret_ref", "secret_ref must declare at least one URI scheme.", "Allow vault, env, sops, or k8s-secret.", nil))
		}
		for _, s := range f.Schemes {
			if !validSecretSchemes[s] {
				d = append(d, newError("INVALID_SECRET_REF_SCHEME", fp, "secret_ref", fmt.Sprintf("Scheme %q is not allowed.", s), "Use vault, env, sops, or k8s-secret.", map[string]any{"scheme": s}))
			}
		}
		if defStr, ok := f.Default.(string); ok && defStr != "" && !isValidSecretRefURI(defStr, f.Schemes) {
			d = append(d, newError("PLAINTEXT_SECRET_DEFAULT", fp, "secret_ref", "secret_ref default is not a valid allowed URI.", "Use vault://, env://, sops://, or k8s-secret:// syntax.", nil))
		}
		return d
	}
	if (f.Type == "string" || f.Type == "list<string>") && isSuspiciousSecretName(fname) {
		if defStr, ok := f.Default.(string); ok && defStr != "" && !isValidSecretRefURI(defStr, nil) {
			d = append(d, newError("PLAINTEXT_SECRET_DEFAULT", fp, "secret_ref",
				fmt.Sprintf("Field %q looks like a secret with a plaintext default.", fname),
				"Change type to secret_ref and store secrets outside Marrow.", map[string]any{"field": fname}))
		}
	}
	return d
}

func isSuspiciousSecretName(name string) bool {
	tokens := strings.Split(strings.ToLower(name), "_")
	for _, phrase := range secretFieldPhrases {
		for i := 0; i+len(phrase) <= len(tokens); i++ {
			if slices.Equal(tokens[i:i+len(phrase)], phrase) {
				return true
			}
		}
	}
	return false
}

func isValidSecretRefURI(uri string, allowed []string) bool {
	if len(uri) > maxSecretRefBytes || !secretRefURIRe.MatchString(uri) {
		return false
	}
	scheme, _, _ := strings.Cut(uri, "://")
	return (len(allowed) == 0 && validSecretSchemes[scheme]) || slices.Contains(allowed, scheme)
}

func validateKindConstraint(cp string, k schemaKindSpec, c constraintSpec) []Diagnostic {
	var d []Diagnostic
	add := func(code, msg, hint string) { d = append(d, newError(code, cp, c.Primitive, msg, hint, nil)) }

	if c.Enforcement != "write_time_invariant" {
		add("INVALID_CONSTRAINT_ENFORCEMENT", fmt.Sprintf("Constraint %q must use write_time_invariant.", c.ID), "Set enforcement to write_time_invariant.")
	}
	for _, sf := range c.Scope {
		if _, ok := k.Fields[sf]; !ok {
			add("UNKNOWN_CONSTRAINT_FIELD", fmt.Sprintf("Scope field %q does not exist on %s.", sf, k.Name), "Reference an existing field.")
		}
	}
	switch c.Primitive {
	case "unique_tuple":
		if len(c.Fields) == 0 {
			add("INVALID_CONSTRAINT_BINDING", "unique_tuple requires non-empty fields.", "Specify one or more unique fields.")
		}
		for _, uf := range c.Fields {
			if _, ok := k.Fields[uf]; !ok {
				add("UNKNOWN_CONSTRAINT_FIELD", fmt.Sprintf("Field %q does not exist on %s.", uf, k.Name), "Reference an existing field.")
			}
		}
		if c.NullSemantics != "" && c.NullSemantics != "nulls_not_distinct" && c.NullSemantics != "nulls_distinct" {
			add("INVALID_CONSTRAINT_BINDING", fmt.Sprintf("Invalid null_semantics %q.", c.NullSemantics), "Use nulls_not_distinct or nulls_distinct.")
		}
	case "range_non_overlap":
		if f, ok := k.Fields[c.Field]; !ok || !validRangeTypes[f.Type] {
			add("INVALID_CONSTRAINT_BINDING", fmt.Sprintf("Field %q must be int4range, int8range, or tstzrange.", c.Field), "Bind a typed range field.")
		}
		if c.Operator != "&&" {
			add("INVALID_CONSTRAINT_BINDING", fmt.Sprintf("Operator %q must be &&.", c.Operator), "Set operator to '&&'.")
		}
	case "prefix_containment_or_disjoint":
		if f, ok := k.Fields[c.Field]; !ok || f.Type != "cidr" {
			add("INVALID_CONSTRAINT_BINDING", fmt.Sprintf("Field %q must be cidr.", c.Field), "Bind a cidr field.")
		}
		if !validCIDRModes[c.Mode] {
			add("INVALID_CONSTRAINT_BINDING", fmt.Sprintf("CIDR mode %q is invalid.", c.Mode), "Use disjoint_flat, hierarchy_disjoint_peers, or hierarchy_allow_overlap.")
		}
		if c.Mode == "hierarchy_disjoint_peers" || c.Mode == "hierarchy_allow_overlap" {
			rf, ok := k.Fields[c.RoleField]
			if !ok || rf.Type != "enum" || len(c.ContainerRoles) == 0 || len(c.LeafRoles) == 0 {
				add("INVALID_CONSTRAINT_BINDING", "Hierarchy mode requires enum role_field plus container_roles and leaf_roles.", "Declare valid role_field, container_roles, and leaf_roles.")
			} else {
				for _, cr := range c.ContainerRoles {
					if !slices.Contains(rf.Values, cr) || slices.Contains(c.LeafRoles, cr) {
						add("INVALID_CONSTRAINT_BINDING", fmt.Sprintf("container_role %q must be a disjoint enum value.", cr), "Fix container_roles and leaf_roles.")
					}
				}
				for _, lr := range c.LeafRoles {
					if !slices.Contains(rf.Values, lr) {
						add("INVALID_CONSTRAINT_BINDING", fmt.Sprintf("leaf_role %q is missing from %s enum.", lr, c.RoleField), "List only defined enum values.")
					}
				}
			}
		}
	default:
		add("INVALID_CONSTRAINT_PRIMITIVE", fmt.Sprintf("Constraint primitive %q is invalid on Schema Kind.", c.Primitive), "Use unique_tuple, range_non_overlap, or prefix_containment_or_disjoint.")
	}
	return d
}

func validateRelKind(path, packID string, r relKindSpec, localKinds map[string]schemaKindSpec, depPacks map[string]bool) []Diagnostic {
	var d []Diagnostic
	add := func(code, p, kind, msg, hint string) { d = append(d, newError(code, p, kind, msg, hint, nil)) }

	if !validPlanes[r.Plane] {
		add("INVALID_PLANE", path+".plane", "relation_kind", fmt.Sprintf("Relation plane %q is invalid.", r.Plane), "Set plane to intended, observed, or paired.")
	}
	for _, fk := range r.FromKinds {
		if !kindExists(fk, packID, localKinds, depPacks) {
			add("UNKNOWN_REFERENCE_TARGET", path+".from_kinds", "relation_kind", fmt.Sprintf("Kind %q is not declared.", fk), "Declare the Kind or add its pack to dependencies.")
		}
	}
	for _, tk := range r.ToKinds {
		if !kindExists(tk, packID, localKinds, depPacks) {
			add("UNKNOWN_REFERENCE_TARGET", path+".to_kinds", "relation_kind", fmt.Sprintf("Kind %q is not declared.", tk), "Declare the Kind or add its pack to dependencies.")
		}
	}
	for i, c := range r.Constraints {
		cp := fmt.Sprintf("%s.constraints[%d]", path, i)
		if c.Primitive != "dag_acyclic" {
			add("INVALID_CONSTRAINT_PRIMITIVE", cp, c.Primitive, fmt.Sprintf("Relation primitive %q is invalid.", c.Primitive), "Use dag_acyclic.")
			continue
		}
		if c.Enforcement != "write_time_invariant" || c.Mode != "indexed_walk" {
			add("INVALID_CONSTRAINT_BINDING", cp, "dag_acyclic", "dag_acyclic requires write_time_invariant and indexed_walk.", "Set enforcement and mode properly.")
		}
		if c.MaxTraversalNodes < 1 || c.MaxTraversalNodes > maxTraversalNodes || c.MaxWitnessHops < 1 || c.MaxWitnessHops > maxWitnessHops {
			add("CONSTRAINT_BUDGET_EXCEEDED", cp, "dag_acyclic", "dag_acyclic bounds exceed max_traversal_nodes=10000 or max_witness_hops=64.", "Clamp bounds inside 1..10000 and 1..64.")
		}
	}
	return d
}

func validateUIHints(path string, k schemaKindSpec, h *uiHintsSpec) []Diagnostic {
	var d []Diagnostic
	add := func(sub, msg, hint string) {
		d = append(d, newError("INVALID_UI_HINT_VALUE", path+sub, "ui_hints", msg, hint, nil))
	}

	if len(h.ListColumns) > maxListColumns {
		add(".list_columns", fmt.Sprintf("list_columns has %d items; limit is %d.", len(h.ListColumns), maxListColumns), "List at most 8 columns.")
	}
	for _, col := range h.ListColumns {
		if _, ok := k.Fields[col]; !ok {
			add(".list_columns", fmt.Sprintf("Unknown field %q.", col), "Use an existing field.")
		}
	}
	for _, sec := range h.FieldSections {
		if strings.TrimSpace(sec.Label) == "" {
			add(".field_sections", "Section label must not be empty.", "Set a non-empty label.")
		}
		for _, sf := range sec.Fields {
			if _, ok := k.Fields[sf]; !ok {
				add(".field_sections", fmt.Sprintf("Unknown field %q.", sf), "Use an existing field.")
			}
		}
	}
	for _, color := range h.StatusMapping {
		if !validStatusColors[color] {
			add(".status_mapping", fmt.Sprintf("Color %q is invalid.", color), "Use ok, warn, error, or muted.")
		}
	}
	for fld, suffix := range h.UnitSuffix {
		if _, ok := k.Fields[fld]; !ok || len(suffix) > maxUnitSuffixLen {
			add(".unit_suffix", fmt.Sprintf("Invalid unit_suffix entry for %q.", fld), "Use an existing field and <= 8 chars.")
		}
	}
	if h.DefaultSort != nil {
		if h.DefaultSort.Dir != "asc" && h.DefaultSort.Dir != "desc" {
			add(".default_sort", fmt.Sprintf("Sort dir %q must be asc or desc.", h.DefaultSort.Dir), "Use asc or desc.")
		}
		if h.DefaultSort.Field != "" {
			if _, ok := k.Fields[h.DefaultSort.Field]; !ok {
				add(".default_sort", fmt.Sprintf("Unknown sort field %q.", h.DefaultSort.Field), "Use an existing field.")
			}
		}
	}
	return d
}

func validateBlueprints(fileLabel string, p *packManifest, localKinds map[string]schemaKindSpec, depPacks map[string]bool) []Diagnostic {
	var d []Diagnostic
	seen := make(map[string]bool, len(p.Blueprints))
	for i, bp := range p.Blueprints {
		path := fmt.Sprintf("%s:blueprints[%d]", fileLabel, i)
		if strings.TrimSpace(bp.ID) == "" || seen[bp.ID] {
			d = append(d, newError("INVALID_BLUEPRINT_ID", path, "blueprint", fmt.Sprintf("Blueprint id %q is empty or duplicated.", bp.ID), "Set a unique blueprint id.", nil))
		}
		seen[bp.ID] = true
		d = append(d, validateSingleBlueprint(path, p.ID, bp, localKinds, depPacks)...)
	}
	return d
}

func validateSingleBlueprint(path, packID string, bp blueprintSpec, localKinds map[string]schemaKindSpec, depPacks map[string]bool) []Diagnostic {
	var d []Diagnostic
	if !kindExists(bp.RootKind, packID, localKinds, depPacks) {
		d = append(d, newError("UNKNOWN_REFERENCE_TARGET", path+".root_kind", "blueprint", fmt.Sprintf("root_kind %q is not declared.", bp.RootKind), "Declare the Kind or add its pack to dependencies.", nil))
	}
	for _, paramName := range slices.Sorted(maps.Keys(bp.Params)) {
		paramType := bp.Params[paramName]
		pp := fmt.Sprintf("%s.params.%s", path, paramName)
		if len(paramName) == 0 || len(paramName) > 63 || !fieldIdentRe.MatchString(paramName) {
			d = append(d, newError("INVALID_FIELD_NAME", pp, "blueprint", fmt.Sprintf("Parameter name %q is invalid.", paramName), "Use lowercase letters, digits, or underscores within 63 bytes.", nil))
		}
		if !validFieldTypes[paramType] {
			d = append(d, newError("INVALID_FIELD_TYPE", pp, "blueprint", fmt.Sprintf("Parameter type %q is not supported.", paramType), "Use a ratified marrow.pack/v1 field type.", nil))
		}
	}
	if len(bp.Emit) == 0 {
		d = append(d, newError("EMPTY_BLUEPRINT_EMIT", path+".emit", "blueprint", fmt.Sprintf("Blueprint %q must emit at least one entity.", bp.ID), "Add one or more emit entries.", nil))
		return d
	}

	seenAliases := make(map[string]bool, len(bp.Emit))
	priorAliases := make(map[string]bool, len(bp.Emit))
	total := 0
	fanoutExceeded := false

	for j, em := range bp.Emit {
		ep := fmt.Sprintf("%s.emit[%d]", path, j)
		if !kindExists(em.Kind, packID, localKinds, depPacks) {
			d = append(d, newError("UNKNOWN_REFERENCE_TARGET", ep+".kind", "blueprint", fmt.Sprintf("Emit kind %q is not declared.", em.Kind), "Declare the Kind or add its pack to dependencies.", nil))
		}
		aliasValid := false
		if em.Alias != "" {
			ap := ep + ".alias"
			if em.Repeat != nil {
				d = append(d, newError("INVALID_BLUEPRINT_ALIAS", ap, "blueprint", fmt.Sprintf("Alias %q is forbidden on a repeated emit rule.", em.Alias), "Remove alias from repeat emit entries.", nil))
			} else if len(em.Alias) > 63 || !fieldIdentRe.MatchString(em.Alias) {
				d = append(d, newError("INVALID_BLUEPRINT_ALIAS", ap, "blueprint", fmt.Sprintf("Alias %q is not a valid identifier.", em.Alias), "Use lowercase letters, digits, or underscores.", nil))
			} else if seenAliases[em.Alias] {
				d = append(d, newError("DUPLICATE_BLUEPRINT_ALIAS", ap, "blueprint", fmt.Sprintf("Alias %q is duplicated in blueprint %q.", em.Alias, bp.ID), "Use distinct alias names per emit entry.", nil))
			} else {
				seenAliases[em.Alias] = true
				aliasValid = true
			}
		}

		count := 1
		if em.Repeat != nil {
			rp := ep + ".repeat"
			if len(em.Repeat.Var) == 0 || len(em.Repeat.Var) > 63 || !fieldIdentRe.MatchString(em.Repeat.Var) || em.Repeat.Var == "params" || em.Repeat.Var == "ref" {
				d = append(d, newError("INVALID_BLUEPRINT_REPEAT", rp, "blueprint", fmt.Sprintf("Repeat variable %q is invalid.", em.Repeat.Var), "Use a lowercase identifier other than params or ref.", nil))
			}
			if em.Repeat.From > em.Repeat.To {
				d = append(d, newError("INVALID_BLUEPRINT_REPEAT", rp, "blueprint", "repeat requires from <= to.", "Fix repeat bounds.", nil))
				count = 0
			} else if diff := uint64(em.Repeat.To) - uint64(em.Repeat.From); diff >= uint64(maxBlueprintEntities) {
				count = maxBlueprintEntities + 1
			} else {
				count = int(diff) + 1
			}
		}
		if total += count; !fanoutExceeded && total > maxBlueprintEntities {
			fanoutExceeded = true
			d = append(d, newError("BLUEPRINT_FANOUT_EXCEEDED", path, "blueprint",
				fmt.Sprintf("Blueprint %q emits more than %d entities.", bp.ID, maxBlueprintEntities),
				"Split into blueprints of at most 256 entities.", map[string]any{"blueprint_id": bp.ID, "max_entities": maxBlueprintEntities}))
		}

		shortKind, isLocal := localName(em.Kind, packID, localKinds)
		for _, fk := range slices.Sorted(maps.Keys(em.Intended)) {
			fp := fmt.Sprintf("%s.intended.%s", ep, fk)
			if isLocal {
				f, ok := localKinds[shortKind].Fields[fk]
				if !ok {
					d = append(d, newError("UNKNOWN_FIELD", fp, "blueprint", fmt.Sprintf("Field %q does not exist on %s.", fk, em.Kind), "Reference an existing Intended or Paired field.", nil))
				} else if f.Plane != "intended" && f.Plane != "paired" {
					d = append(d, newError("INVALID_PLANE", fp, "blueprint", fmt.Sprintf("Field %q on %s has plane %q and cannot be set by a blueprint.", fk, em.Kind, f.Plane), "Set only intended or paired fields in blueprints.", nil))
				}
			}
			d = append(d, validateBlueprintIntendedValue(fp, em.Intended[fk], bp.Params, priorAliases, em.Repeat)...)
		}

		if aliasValid {
			priorAliases[em.Alias] = true
		}
	}
	return d
}

func validateBlueprintIntendedValue(fp string, val any, params map[string]string, priorAliases map[string]bool, rep *blueprintRepeatSpec) []Diagnostic {
	var d []Diagnostic
	switch v := val.(type) {
	case string:
		for _, tok := range scanBlueprintTokens(v) {
			switch tok.kind {
			case bpTokenParam:
				if tok.ident == "" {
					d = append(d, newError("UNKNOWN_BLUEPRINT_PARAM", fp, "blueprint", "Empty parameter reference in blueprint template.", "Reference a declared parameter via $params.<name>.", nil))
				} else if _, ok := params[tok.ident]; !ok {
					d = append(d, newError("UNKNOWN_BLUEPRINT_PARAM", fp, "blueprint", fmt.Sprintf("Parameter %q is not declared in params.", tok.ident), "Declare the parameter in params or fix the reference.", map[string]any{"param": tok.ident}))
				}
			case bpTokenRef:
				if tok.ident == "" || !priorAliases[tok.ident] {
					d = append(d, newError("UNKNOWN_BLUEPRINT_REF", fp, "blueprint", fmt.Sprintf("Alias reference %q does not match a prior emit alias.", tok.ident), "Reference an alias declared on an earlier emit rule.", map[string]any{"alias": tok.ident}))
				}
			case bpTokenVar:
				if rep == nil || tok.ident == "" || tok.ident != rep.Var {
					d = append(d, newError("UNKNOWN_BLUEPRINT_VAR", fp, "blueprint", fmt.Sprintf("Template variable %q does not match repeat.var.", tok.ident), "Use the active repeat.var or $params.<name> / $ref.<alias>.", map[string]any{"var": tok.ident}))
				}
			}
		}
	case []any:
		for _, item := range v {
			d = append(d, validateBlueprintIntendedValue(fp, item, params, priorAliases, rep)...)
		}
	case []string:
		for _, item := range v {
			d = append(d, validateBlueprintIntendedValue(fp, item, params, priorAliases, rep)...)
		}
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(v)) {
			d = append(d, validateBlueprintIntendedValue(fp+"."+k, v[k], params, priorAliases, rep)...)
		}
	}
	return d
}

func validateCelGates(fileLabel string, p *packManifest, localKinds map[string]schemaKindSpec, localRels map[string]relKindSpec, depPacks map[string]bool) []Diagnostic {
	ev, err := cel.NewEvaluator()
	if err != nil {
		return []Diagnostic{newError("CEL_INIT_ERROR", fileLabel, "cel_static_cost", err.Error(), "Check CEL config.", nil)}
	}
	var d []Diagnostic
	for i, gate := range p.Extensions.CelGates {
		path := fmt.Sprintf("%s:extensions.cel_gates[%d]", fileLabel, i)
		if gate.Enforcement != "pre_merge_gate" {
			d = append(d, newError("INVALID_GATE_ENFORCEMENT", path, "cel_static_cost", "CEL gate must use enforcement pre_merge_gate.", "Set enforcement to pre_merge_gate.", nil))
		}
		if !validGateVerdicts[gate.Verdict] {
			d = append(d, newError("INVALID_GATE_VERDICT", path+".verdict", "cel_static_cost",
				fmt.Sprintf("Invalid CEL gate verdict %q.", gate.Verdict),
				"Use ALLOW, REQUIRE_HUMAN, or DENY.", map[string]any{"verdict": gate.Verdict}))
		}
		if len(gate.AppliesToKinds) == 0 {
			d = append(d, newError("MISSING_APPLIES_TO_KINDS", path, "cel_static_cost", "CEL gate must declare applies_to_kinds.", "List at least one target Kind.", nil))
		}
		for _, tk := range gate.AppliesToKinds {
			if !kindExists(tk, p.ID, localKinds, depPacks) {
				d = append(d, newError("UNKNOWN_REFERENCE_TARGET", path+".applies_to_kinds", "cel_static_cost", fmt.Sprintf("Kind %q is not declared.", tk), "Declare the Kind or add its pack to dependencies.", nil))
			}
		}
		for j, rev := range gate.ReverseDependencies {
			rp := fmt.Sprintf("%s.reverse_dependencies[%d]", path, j)
			if !kindExists(rev.Kind, p.ID, localKinds, depPacks) {
				d = append(d, newError("UNKNOWN_REFERENCE_TARGET", rp+".kind", "cel_static_cost", fmt.Sprintf("Kind %q is not declared.", rev.Kind), "Use an existing Kind.", map[string]any{"kind": rev.Kind}))
			} else if short, isLocal := localName(rev.Kind, p.ID, localKinds); isLocal {
				if _, ok := localKinds[short].Fields[rev.Field]; !ok {
					d = append(d, newError("UNKNOWN_REFERENCE_TARGET", rp+".field", "cel_static_cost", fmt.Sprintf("Field %q does not exist on %s.", rev.Field, rev.Kind), "Reference an existing field.", map[string]any{"kind": rev.Kind, "field": rev.Field}))
				}
			}
			if !strings.HasPrefix(rev.JoinVia, "field:") && !strings.HasPrefix(rev.JoinVia, "relation:") {
				d = append(d, newError("INVALID_REVERSE_DEP", rp+".join_via", "cel_static_cost", fmt.Sprintf("join_via %q must start with field: or relation:.", rev.JoinVia), "Use field:<name> or relation:<name>.", nil))
			}
			if rev.MaxAffectedRows < 1 || rev.MaxAffectedRows > maxAffectedRows {
				d = append(d, newError("CONSTRAINT_BUDGET_EXCEEDED", rp+".max_affected_rows", "cel_static_cost", fmt.Sprintf("max_affected_rows %d is outside 1..%d.", rev.MaxAffectedRows, maxAffectedRows), "Set max_affected_rows in 1..256.", nil))
			}
		}
		analysis, issues := ev.CheckGate(gate.Expression, gate.MaxCostUnits)
		for _, iss := range issues {
			d = append(d, newError(iss.Code, path, "cel_static_cost", iss.Message, iss.FixHint, iss.Witness))
		}
		d = append(d, checkReverseDepCoverage(path, p.ID, gate, analysis, localKinds, localRels, depPacks)...)
	}
	return d
}

func checkReverseDepCoverage(path, packID string, gate celGateSpec, analysis cel.GateAnalysis, localKinds map[string]schemaKindSpec, localRels map[string]relKindSpec, depPacks map[string]bool) []Diagnostic {
	var d []Diagnostic
	for _, rc := range analysis.RefCalls {
		if rc.JoinField == "" {
			if len(gate.ReverseDependencies) == 0 {
				d = append(d, newError("CONSTRAINT_BUDGET_EXCEEDED", path, "cel_static_cost", "The CEL gate omits reverse_dependencies for ref().", "Add matching reverse_dependencies with max_affected_rows <= 256.", nil))
			}
			continue
		}
		for _, ak := range gate.AppliesToKinds {
			short, isLocal := localName(ak, packID, localKinds)
			if !isLocal {
				continue
			}
			field, ok := localKinds[short].Fields[rc.JoinField]
			if !ok || field.Type != "entity_ref" {
				d = append(d, newError("UNKNOWN_REFERENCE_TARGET", path, "cel_static_cost", fmt.Sprintf("ref(self.%s) requires an entity_ref field on %s.", rc.JoinField, ak), "Bind ref() to an entity_ref field.", map[string]any{"field": rc.JoinField}))
				continue
			}
			if !kindExists(field.TargetKind, packID, localKinds, depPacks) {
				d = append(d, newError("UNKNOWN_REFERENCE_TARGET", path, "cel_static_cost", fmt.Sprintf("target_kind %q is not declared.", field.TargetKind), "Declare the target Kind.", nil))
				continue
			}
			if !hasMatchingFieldRevDep(gate.ReverseDependencies, packID, field.TargetKind, rc.JoinField, rc.AccessedField) {
				d = append(d, newError("CONSTRAINT_BUDGET_EXCEEDED", path, "cel_static_cost",
					fmt.Sprintf("Missing reverse_dependencies for ref(self.%s) -> %s.%s.", rc.JoinField, field.TargetKind, rc.AccessedField),
					"Add matching kind, field, and join_via: field:<name>.",
					map[string]any{"referenced_kind": field.TargetKind, "field": rc.AccessedField, "join_via": "field:" + rc.JoinField}))
			}
		}
	}
	for _, rel := range analysis.RelCalls {
		if rel.RelKind == "" {
			continue
		}
		short, isLocal := localName(rel.RelKind, packID, localRels)
		if !isLocal && !hasDepPrefix(rel.RelKind, depPacks) {
			d = append(d, newError("UNKNOWN_REFERENCE_TARGET", path, "cel_static_cost", fmt.Sprintf("%s() references unknown relation %q.", rel.Direction, rel.RelKind), "Declare the Relation Kind or add its pack to dependencies.", map[string]any{"relation_kind": rel.RelKind}))
			continue
		}
		wantShort := rel.RelKind
		if isLocal {
			wantShort = short
		}
		if !hasMatchingRelRevDep(gate.ReverseDependencies, rel.RelKind, wantShort) {
			d = append(d, newError("CONSTRAINT_BUDGET_EXCEEDED", path, "cel_static_cost", fmt.Sprintf("Missing reverse_dependencies for %s(%q).", rel.Direction, rel.RelKind), "Add join_via: relation:<name>.", map[string]any{"relation_kind": rel.RelKind}))
		}
	}
	return d
}

func hasMatchingFieldRevDep(revs []reverseDepSpec, packID, targetKind, joinField, accessedField string) bool {
	for _, r := range revs {
		if r.JoinVia == "field:"+joinField && sameKindID(r.Kind, targetKind, packID) && (accessedField == "" || r.Field == accessedField) {
			return true
		}
	}
	return false
}

func hasMatchingRelRevDep(revs []reverseDepSpec, fullRel, shortRel string) bool {
	for _, r := range revs {
		if r.JoinVia == "relation:"+fullRel || r.JoinVia == "relation:"+shortRel {
			return true
		}
	}
	return false
}

func kindExists(id, packID string, localKinds map[string]schemaKindSpec, depPacks map[string]bool) bool {
	_, ok := localName(id, packID, localKinds)
	return ok || hasDepPrefix(id, depPacks)
}

func localName[T any](id, packID string, table map[string]T) (string, bool) {
	if _, ok := table[id]; ok {
		return id, true
	}
	if s, ok := strings.CutPrefix(id, packID+"."); ok {
		if _, ok := table[s]; ok {
			return s, true
		}
	}
	return "", false
}

func sameKindID(a, b, packID string) bool {
	return strings.TrimPrefix(a, packID+".") == strings.TrimPrefix(b, packID+".")
}

func hasDepPrefix(id string, depPacks map[string]bool) bool {
	for dep := range depPacks {
		if strings.HasPrefix(id, dep+".") {
			return true
		}
	}
	return false
}
