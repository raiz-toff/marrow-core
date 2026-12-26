package schema

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
)

type (
	// KindDescriptor describes one Schema Kind, its fields, constraints, UI hints, and 1:1 sidecar aspects.
	KindDescriptor struct {
		KindID         string                 `json:"kind_id"`
		PackID         string                 `json:"pack_id"`
		Name           string                 `json:"name"`
		StorageEpoch   int64                  `json:"storage_epoch,omitempty"`
		Fields         []FieldDescriptor      `json:"fields"`
		Constraints    []ConstraintDescriptor `json:"constraints,omitempty"`
		UIHints        *UIHintsDescriptor     `json:"ui_hints,omitempty"`
		SidecarAspects []SidecarAspect        `json:"sidecar_aspects,omitempty"`
	}
	// FieldDescriptor describes one typed field on a Schema Kind.
	FieldDescriptor struct {
		Name               string      `json:"name"`
		Type               string      `json:"type"`
		Plane              string      `json:"plane"`
		Sensitivity        string      `json:"sensitivity,omitempty"`
		FieldOwner         string      `json:"field_owner,omitempty"`
		Owners             []string    `json:"owners,omitempty"`
		Required           bool        `json:"required,omitempty"`
		Values             []string    `json:"values,omitempty"`
		TargetKind         string      `json:"target_kind,omitempty"`
		Bounds             *[2]float64 `json:"bounds,omitempty"`
		Family             string      `json:"family,omitempty"`
		MaxLen             int         `json:"max_len,omitempty"`
		Schemes            []string    `json:"schemes,omitempty"`
		Min                *float64    `json:"min,omitempty"`
		Max                *float64    `json:"max,omitempty"`
		UntrustedObserved  bool        `json:"untrusted_observed,omitempty"`
		ObservedConstraint bool        `json:"observed_constraint,omitempty"`
	}
	// ConstraintDescriptor describes one Constraint Primitive declared on a Schema Kind.
	ConstraintDescriptor struct {
		ID          string   `json:"id"`
		Primitive   string   `json:"primitive"`
		Scope       []string `json:"scope,omitempty"`
		Fields      []string `json:"fields"`
		BindingID   int64    `json:"binding_id,omitempty"`
		ParentKind  string   `json:"parent_kind,omitempty"`
		ParentField string   `json:"parent_field,omitempty"`
	}
	// UIHintsDescriptor holds the 6 declarative UI hint keys for a Schema Kind.
	UIHintsDescriptor struct {
		DisplayField  string                   `json:"display_field,omitempty"`
		ListColumns   []string                 `json:"list_columns,omitempty"`
		FieldSections []FieldSectionDescriptor `json:"field_sections,omitempty"`
		StatusMapping map[string]string        `json:"status_mapping,omitempty"`
		UnitSuffix    map[string]string        `json:"unit_suffix,omitempty"`
		DefaultSort   *SortDescriptor          `json:"default_sort,omitempty"`
	}
	// FieldSectionDescriptor groups a labeled subset of fields on Entity Detail views.
	FieldSectionDescriptor struct {
		Label  string   `json:"label"`
		Fields []string `json:"fields"`
	}
	// SortDescriptor specifies the default list sort field and direction.
	SortDescriptor struct {
		Field string `json:"field"`
		Dir   string `json:"dir"`
	}
	// SidecarAspect describes a discovered 1:1 Sidecar Aspect Kind attached to a target Kind.
	SidecarAspect struct {
		KindID       string `json:"kind_id"`
		PackID       string `json:"pack_id"`
		Name         string `json:"name"`
		JoinField    string `json:"join_field"`
		ConstraintID string `json:"constraint_id"`
	}
	// RelationDescriptor describes one typed Relation Kind declared in a Schema Pack.
	RelationDescriptor struct {
		Name        string `json:"name"`
		PackID      string `json:"pack_id"`
		FromKind    string `json:"from_kind"`
		ToKind      string `json:"to_kind"`
		Cardinality string `json:"cardinality,omitempty"`
		DAGAcyclic  bool   `json:"dag_acyclic,omitempty"`
	}
	// BlueprintParamDescriptor describes one typed parameter of a declarative blueprint.
	BlueprintParamDescriptor struct {
		Name       string   `json:"name"`
		Type       string   `json:"type"`
		TargetKind string   `json:"target_kind,omitempty"`
		Schemes    []string `json:"schemes,omitempty"`
		Values     []string `json:"values,omitempty"`
	}
	// BlueprintEmitSummary summarizes how many entities of a Kind a blueprint emits.
	BlueprintEmitSummary struct {
		KindID string `json:"kind_id"`
		Count  int    `json:"count"`
	}
	// BlueprintDescriptor describes one declarative expand-on-create blueprint for UI/API discovery.
	BlueprintDescriptor struct {
		ID                string                     `json:"id"`
		PackID            string                     `json:"pack_id"`
		PackVersion       string                     `json:"pack_version"`
		TemplateOriginRef string                     `json:"template_origin_ref"`
		RootKind          string                     `json:"root_kind"`
		Params            []BlueprintParamDescriptor `json:"params"`
		EmittedKinds      []BlueprintEmitSummary     `json:"emitted_kinds"`
		TotalEntities     int                        `json:"total_entities"`
	}
)

func canonKind(packID, ref string) string {
	if ref = strings.TrimSpace(ref); ref == "" || packID == "" || strings.Contains(ref, ".") {
		return ref
	}
	return packID + "." + ref
}

// ExtractPackDescriptors extracts Schema Kind and Relation Kind UI descriptors from a pack path or archive.
func ExtractPackDescriptors(target string) ([]KindDescriptor, []RelationDescriptor, error) {
	label, raw, err := readPackManifestFromTarget(target)
	if err != nil {
		return nil, nil, err
	}
	var p packManifest
	if diags := decodeYAMLStrict(label, raw, &p, true); hasBlockingParseError(diags) {
		return nil, nil, fmt.Errorf("%s: %s", label, diags[0].Message)
	}
	kinds := make([]KindDescriptor, 0, len(p.SchemaKinds))
	for _, k := range p.SchemaKinds {
		fnames := slices.Sorted(maps.Keys(k.Fields))
		fields := make([]FieldDescriptor, 0, len(fnames))
		for _, fn := range fnames {
			f := k.Fields[fn]
			req, _ := f.IntendedConstraints["required"].(bool)
			fd := FieldDescriptor{Name: fn, Type: f.Type, Plane: f.Plane, Sensitivity: cmp.Or(f.Sensitivity, "public"), FieldOwner: cmp.Or(f.FieldOwner, f.Owners["intended"]), Required: f.Required || req, Values: slices.Clone(f.Values), TargetKind: canonKind(p.ID, f.TargetKind), Family: f.Family, MaxLen: f.MaxLen, Schemes: slices.Clone(f.Schemes), UntrustedObserved: f.Plane == "observed" || f.Plane == "paired", ObservedConstraint: f.ObservedConstraint != ""}
			for _, pl := range []string{"intended", "observed"} {
				if ow := f.Owners[pl]; ow != "" && !slices.Contains(fd.Owners, ow) {
					fd.Owners = append(fd.Owners, ow)
				}
			}
			if b, ok := f.IntendedConstraints["range"].([]any); ok && len(b) == 2 {
				if lo, okLo := asFloat64(b[0]); okLo {
					fd.Min = &lo
					if hi, okHi := asFloat64(b[1]); okHi {
						pair := [2]float64{lo, hi}
						fd.Max, fd.Bounds = &hi, &pair
					}
				}
			}
			fields = append(fields, fd)
		}
		cs := make([]ConstraintDescriptor, len(k.Constraints))
		for i, c := range k.Constraints {
			cf := append([]string{}, c.Fields...)
			if len(cf) == 0 && c.Field != "" {
				cf = []string{c.Field}
			}
			cs[i] = ConstraintDescriptor{ID: c.ID, Primitive: c.Primitive, Scope: slices.Clone(c.Scope), Fields: cf}
		}
		var hints *UIHintsDescriptor
		if k.UIHints != nil {
			secs := make([]FieldSectionDescriptor, len(k.UIHints.FieldSections))
			for i, sec := range k.UIHints.FieldSections {
				secs[i] = FieldSectionDescriptor{Label: sec.Label, Fields: slices.Clone(sec.Fields)}
			}
			var sd *SortDescriptor
			if k.UIHints.DefaultSort != nil && k.UIHints.DefaultSort.Field != "" {
				sd = &SortDescriptor{Field: k.UIHints.DefaultSort.Field, Dir: k.UIHints.DefaultSort.Dir}
			}
			hints = &UIHintsDescriptor{DisplayField: k.UIHints.DisplayField, ListColumns: slices.Clone(k.UIHints.ListColumns), FieldSections: secs, StatusMapping: maps.Clone(k.UIHints.StatusMapping), UnitSuffix: maps.Clone(k.UIHints.UnitSuffix), DefaultSort: sd}
		}
		kinds = append(kinds, KindDescriptor{KindID: p.ID + "." + k.Name, PackID: p.ID, Name: k.Name, Fields: fields, Constraints: cs, UIHints: hints})
	}
	var rels []RelationDescriptor
	for _, r := range p.RelationKinds {
		dag := slices.ContainsFunc(r.Constraints, func(c constraintSpec) bool { return c.Primitive == "dag_acyclic" })
		fks := map[bool][]string{true: r.FromKinds, false: {""}}[len(r.FromKinds) > 0]
		tks := map[bool][]string{true: r.ToKinds, false: {""}}[len(r.ToKinds) > 0]
		for _, fk := range fks {
			for _, tk := range tks {
				rels = append(rels, RelationDescriptor{Name: r.Name, PackID: p.ID, FromKind: canonKind(p.ID, fk), ToKind: canonKind(p.ID, tk), Cardinality: r.Cardinality, DAGAcyclic: dag})
			}
		}
	}
	return kinds, rels, nil
}

// ExtractPackFieldSensitivity extracts non-public field sensitivity tags keyed by "<pack_id>.<kind_name>".
func ExtractPackFieldSensitivity(target string) (map[string]map[string]string, error) {
	label, raw, err := readPackManifestFromTarget(target)
	if err != nil {
		return nil, err
	}
	var p packManifest
	if diags := decodeYAMLStrict(label, raw, &p, true); hasBlockingParseError(diags) {
		return nil, fmt.Errorf("%s: %s", label, diags[0].Message)
	}
	out := map[string]map[string]string{}
	for _, k := range p.SchemaKinds {
		sens := map[string]string{}
		for fname, f := range k.Fields {
			if f.Sensitivity != "" && f.Sensitivity != "public" {
				sens[fname] = f.Sensitivity
			}
		}
		if len(sens) > 0 {
			out[p.ID+"."+k.Name] = sens
		}
	}
	return out, nil
}
