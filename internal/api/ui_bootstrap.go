package api

import (
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/ownership"
	"github.com/marrow-nsot/marrow/internal/schema"
)

func (s *Server) handleUIBootstrap(w http.ResponseWriter, r *http.Request) {
	ctx, cap, bp := r.Context(), capFromCtx(r.Context()), s.currentOverlay().bootstrapPayload()
	bp.Principal = &bootstrapPrincipal{PrincipalID: redactLogString(cap.PrincipalID), PrincipalType: redactLogString(cap.PrincipalType), CanRevertForce: cap.PrincipalType == "human" && cap.AllowsOperation("revert:force")}
	byKind, bundleByKind := make(map[string]schema.KindDescriptor, len(bp.Kinds)), map[string]string{}
	for _, kd := range bp.Kinds {
		byKind[kd.KindID] = cloneKindDesc(kd)
	}
	if s.store != nil {
		if dbKinds, err := s.store.ListActiveKinds(ctx); err == nil {
			for _, kr := range dbKinds {
				bundleByKind[kr.KindID] = kr.SchemaBundleID
				kd, ok := byKind[kr.KindID]
				if !ok {
					kd = schema.KindDescriptor{KindID: kr.KindID, PackID: kr.PackID, Name: kr.KindName}
				}
				kd.StorageEpoch, kd.Fields = kr.StorageEpoch, mergeRegistryFields(kd.Fields, kr)
				byKind[kr.KindID] = kd
			}
		}
		if dbBindings, err := s.store.ListConstraintBindings(ctx, "", ""); err == nil {
			for _, b := range dbBindings {
				kd, ok := byKind[b.TargetKind]
				if !ok || (bundleByKind[b.TargetKind] != "" && b.SchemaBundleID != "" && b.SchemaBundleID != bundleByKind[b.TargetKind]) {
					continue
				}
				if idx := slices.IndexFunc(kd.Constraints, func(c schema.ConstraintDescriptor) bool { return c.ID == b.ConstraintID }); idx >= 0 {
					kd.Constraints[idx].BindingID = b.BindingID
					if len(kd.Constraints[idx].Fields) == 0 && len(b.TargetFields) > 0 {
						kd.Constraints[idx].Fields = slices.Clone(b.TargetFields)
					}
				} else {
					kd.Constraints = append(kd.Constraints, schema.ConstraintDescriptor{ID: b.ConstraintID, Primitive: b.Primitive, Scope: slices.Clone(b.ScopeFields), Fields: append([]string{}, b.TargetFields...), BindingID: b.BindingID})
				}
				byKind[b.TargetKind] = kd
			}
		}
	}
	kindIDs := slices.Sorted(maps.Keys(byKind))
	for _, tid := range kindIDs {
		tKind := byKind[tid]
		for _, aid := range kindIDs {
			aKind := byKind[aid]
			if aid == tid || !ownership.AllowsReadScope(cap, aid) {
				continue
			}
			for _, f := range aKind.Fields {
				tk := f.TargetKind
				if tk != "" && aKind.PackID != "" && !strings.Contains(tk, ".") {
					tk = aKind.PackID + "." + tk
				}
				if f.Type == "entity_ref" && tk == tid && (f.Plane == "intended" || f.Plane == "paired") && fieldAllowedByReadScope(cap, aid, f.Name) {
					if idx := slices.IndexFunc(aKind.Constraints, func(c schema.ConstraintDescriptor) bool {
						return c.Primitive == "unique_tuple" && len(c.Scope) == 0 && len(c.Fields) == 1 && c.Fields[0] == f.Name
					}); idx >= 0 {
						tKind.SidecarAspects = append(tKind.SidecarAspects, schema.SidecarAspect{KindID: aid, PackID: aKind.PackID, Name: aKind.Name, JoinField: f.Name, ConstraintID: aKind.Constraints[idx].ID})
					}
				}
			}
		}
		byKind[tid] = tKind
	}
	outKinds := make([]schema.KindDescriptor, 0, len(kindIDs))
	for _, kid := range kindIDs {
		if ownership.AllowsReadScope(cap, kid) {
			outKinds = append(outKinds, filterKindDesc(byKind[kid], cap))
		}
	}
	outRels := make([]schema.RelationDescriptor, 0, len(bp.Relations))
	for _, rel := range bp.Relations {
		if (rel.FromKind == "" || ownership.AllowsReadScope(cap, rel.FromKind)) && (rel.ToKind == "" || ownership.AllowsReadScope(cap, rel.ToKind)) {
			outRels = append(outRels, rel)
		}
	}
	for k, kv := range bp.Views.Kinds {
		if !ownership.AllowsReadScope(cap, k) {
			delete(bp.Views.Kinds, k)
			continue
		}
		kv.ListColumns = keepAllowedFields(cap, k, kv.ListColumns)
		if kv.DefaultSort != nil && !fieldAllowedByReadScope(cap, k, kv.DefaultSort.Field) {
			kv.DefaultSort = nil
		}
		bp.Views.Kinds[k] = kv
	}
	bp.Kinds, bp.Relations = outKinds, outRels
	if len(bp.Blueprints) > 0 {
		outBPs := make([]schema.BlueprintDescriptor, 0, len(bp.Blueprints))
		for _, b := range bp.Blueprints {
			if !ownership.AllowsReadScope(cap, b.RootKind) {
				continue
			}
			if slices.ContainsFunc(b.EmittedKinds, func(ek schema.BlueprintEmitSummary) bool {
				return !ownership.AllowsReadScope(cap, ek.KindID)
			}) {
				continue
			}
			outBPs = append(outBPs, b)
		}
		bp.Blueprints = outBPs
	}
	for i := range bp.Plugins {
		bp.Plugins[i] = authorizeBootstrapPlugin(bp.Plugins[i], cap, outKinds)
	}
	s.writeJSON(w, http.StatusOK, bp)
}

func authorizeBootstrapPlugin(p bootstrapPlugin, cap auth.Capability, readableKinds []schema.KindDescriptor) bootstrapPlugin {
	var granted []string
	if p.ClipboardWrite {
		granted = append(granted, "clipboard_write")
	}
	if in := p.RequestedCapabilities; in != nil {
		rc := &schema.PluginCapabilities{ClipboardWrite: in.ClipboardWrite}
		planeOK := cap.AllowsPlane("intended") || cap.AllowsPlane("observed")
		if len(in.Planes) > 0 {
			for _, pl := range in.Planes {
				if pl == "*" && !cap.AllowsPlane("*") {
					for _, cand := range []string{"intended", "observed"} {
						if cap.AllowsPlane(cand) {
							rc.Planes = appendUnique(rc.Planes, cand)
						}
					}
				} else if cap.AllowsPlane(pl) {
					rc.Planes = appendUnique(rc.Planes, pl)
				}
			}
			planeOK = len(rc.Planes) > 0
		}
		kindOK := ownership.AllowsReadScope(cap, "*") || slices.ContainsFunc(cap.SchemaScopes, func(s auth.SchemaScope) bool { return strings.TrimSpace(s.Kind) != "" })
		if len(in.SchemaKinds) > 0 {
			for _, k := range in.SchemaKinds {
				if k == "*" && !ownership.AllowsReadScope(cap, "*") {
					for _, kd := range readableKinds {
						rc.SchemaKinds = appendUnique(rc.SchemaKinds, kd.KindID)
					}
					for _, sc := range cap.SchemaScopes {
						if qk := concreteScopeKind(sc); qk != "" && ownership.AllowsReadScope(cap, qk) {
							rc.SchemaKinds = appendUnique(rc.SchemaKinds, qk)
						}
					}
				} else if ownership.AllowsReadScope(cap, k) {
					rc.SchemaKinds = appendUnique(rc.SchemaKinds, k)
				}
			}
			kindOK = len(rc.SchemaKinds) > 0
		}
		intendedOK := cap.AllowsPlane("intended") && (len(in.Planes) == 0 || slices.Contains(rc.Planes, "intended") || slices.Contains(rc.Planes, "*"))
		for _, op := range in.Operations {
			if pluginOpAllowed(op, cap, planeOK, kindOK, intendedOK, p.ClipboardWrite) {
				rc.Operations = appendUnique(rc.Operations, op)
				granted = append(granted, op)
			}
		}
		p.RequestedCapabilities = rc
	}
	slices.Sort(granted)
	p.GrantedCapabilities = slices.Compact(granted)
	if p.GrantedCapabilities == nil {
		p.GrantedCapabilities = []string{}
	}
	return p
}

func concreteScopeKind(s auth.SchemaScope) string {
	k := strings.TrimSpace(s.Kind)
	if k == "" || k == "*" {
		return ""
	}
	if pk := strings.TrimSpace(s.PackID); pk != "" && pk != "*" && !strings.Contains(k, ".") {
		return pk + "." + k
	}
	return k
}

func pluginOpAllowed(op string, cap auth.Capability, planeOK, kindOK, intendedOK, clipboardWrite bool) bool {
	switch op {
	case "read_entities":
		return planeOK && kindOK && (cap.AllowsOperation("read") || cap.AllowsOperation("entity.query"))
	case "read_relations":
		return planeOK && kindOK && (cap.AllowsOperation("read") || cap.AllowsOperation("graph.neighborhood"))
	case "read_drift":
		return planeOK && kindOK && (cap.AllowsOperation("read") || cap.AllowsOperation("drift.list"))
	case "propose_mutation":
		return kindOK && intendedOK && (cap.AllowsOperation("write") || cap.AllowsOperation("commit") || cap.AllowsOperation("branch.patch") || cap.AllowsOperation("propose") || cap.AllowsOperation("proposal.submit"))
	case "clipboard_write":
		return clipboardWrite
	default:
		return false
	}
}
func keepAllowedFields(cap auth.Capability, kindID string, in []string) []string {
	out := make([]string, 0, len(in))
	for _, f := range in {
		if fieldAllowedByReadScope(cap, kindID, f) {
			out = append(out, f)
		}
	}
	return out
}
func cloneKindDesc(kd schema.KindDescriptor) schema.KindDescriptor {
	kd.Fields, kd.Constraints, kd.SidecarAspects = slices.Clone(kd.Fields), slices.Clone(kd.Constraints), slices.Clone(kd.SidecarAspects)
	if kd.UIHints != nil {
		h := *kd.UIHints
		h.ListColumns, h.FieldSections, h.StatusMapping, h.UnitSuffix = slices.Clone(h.ListColumns), slices.Clone(h.FieldSections), maps.Clone(h.StatusMapping), maps.Clone(h.UnitSuffix)
		kd.UIHints = &h
	}
	return kd
}
func mergeRegistryFields(existing []schema.FieldDescriptor, kr kernel.KindTableRecord) []schema.FieldDescriptor {
	out, rules, planes := append([]schema.FieldDescriptor{}, existing...), make(map[string]kernel.FieldConstraintSpec, len(kr.FieldConstraints)), map[string]string{}
	for _, fc := range kr.FieldConstraints {
		rules[fc.Field] = fc
	}
	for _, c := range kr.SpecColumns {
		planes[c] = "intended"
	}
	for _, c := range kr.ObsColumns {
		planes[c] = map[bool]string{true: "paired", false: "observed"}[planes[c] == "intended"]
	}
	for _, n := range slices.Sorted(maps.Keys(planes)) {
		if slices.ContainsFunc(out, func(f schema.FieldDescriptor) bool { return f.Name == n }) {
			continue
		}
		pl, fc := planes[n], rules[n]
		ft, tk := "string", fc.TargetKind
		if tk != "" && kr.PackID != "" && !strings.Contains(tk, ".") {
			tk = kr.PackID + "." + tk
		}
		switch {
		case fc.IsSecretRef:
			ft = "secret_ref"
		case tk != "":
			ft = "entity_ref"
		case len(fc.AllowedValues) > 0:
			ft = "enum"
		case fc.Min != nil || fc.Max != nil:
			ft = "float64"
		}
		out = append(out, schema.FieldDescriptor{Name: n, Type: ft, Plane: pl, Required: fc.Required, Values: slices.Clone(fc.AllowedValues), TargetKind: tk, Min: fc.Min, Max: fc.Max, UntrustedObserved: pl != "intended", ObservedConstraint: fc.ObservedConstraint != ""})
	}
	return out
}
func filterKindDesc(kd schema.KindDescriptor, cap auth.Capability) schema.KindDescriptor {
	kd.Fields = slices.DeleteFunc(append([]schema.FieldDescriptor{}, kd.Fields...), func(f schema.FieldDescriptor) bool { return !fieldAllowedByReadScope(cap, kd.KindID, f.Name) })
	if len(kd.Constraints) > 0 {
		kd.Constraints = slices.DeleteFunc(append([]schema.ConstraintDescriptor{}, kd.Constraints...), func(c schema.ConstraintDescriptor) bool {
			return slices.ContainsFunc(append(slices.Clone(c.Fields), c.Scope...), func(f string) bool { return !fieldAllowedByReadScope(cap, kd.KindID, f) })
		})
	}
	if kd.UIHints != nil {
		h := *kd.UIHints
		if h.DisplayField != "" && !fieldAllowedByReadScope(cap, kd.KindID, h.DisplayField) {
			h.DisplayField = ""
		}
		h.ListColumns = keepAllowedFields(cap, kd.KindID, h.ListColumns)
		var secs []schema.FieldSectionDescriptor
		for _, sec := range h.FieldSections {
			if sfs := keepAllowedFields(cap, kd.KindID, sec.Fields); len(sfs) > 0 {
				secs = append(secs, schema.FieldSectionDescriptor{Label: sec.Label, Fields: sfs})
			}
		}
		h.FieldSections = secs
		if len(h.UnitSuffix) > 0 {
			us := maps.Clone(h.UnitSuffix)
			maps.DeleteFunc(us, func(f, _ string) bool { return !fieldAllowedByReadScope(cap, kd.KindID, f) })
			h.UnitSuffix = us
		}
		if h.DefaultSort != nil && !fieldAllowedByReadScope(cap, kd.KindID, h.DefaultSort.Field) {
			h.DefaultSort = nil
		}
		kd.UIHints = &h
	}
	return kd
}
