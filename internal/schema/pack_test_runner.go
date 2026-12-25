package schema

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/marrow-nsot/marrow/internal/kernel"
)

// PackTestOptions configures live sandbox execution for RunPackTest.
type PackTestOptions struct {
	DSN          string
	PubKeys      map[string]ed25519.PublicKey
	WorkspaceDir string
}

type fixtureFile struct {
	ValidEntities     []fixtureEntity        `yaml:"valid_entities"`
	InvalidEntities   []fixtureEntity        `yaml:"invalid_entities"`
	ValidRelations    []fixtureRelation      `yaml:"valid_relations"`
	InvalidRelations  []fixtureRelation      `yaml:"invalid_relations"`
	ValidBlueprints   []blueprintFixtureSpec `yaml:"valid_blueprints"`
	InvalidBlueprints []blueprintFixtureSpec `yaml:"invalid_blueprints"`
}

type blueprintFixtureSpec struct {
	BlueprintID       string         `yaml:"blueprint_id"`
	Params            map[string]any `yaml:"params"`
	ExpectedErrorCode string         `yaml:"expected_error_code"`
}

type fixtureEntity struct {
	Kind              string         `yaml:"kind"`
	EntityID          string         `yaml:"entity_id"`
	Plane             string         `yaml:"plane"`
	Fields            map[string]any `yaml:"fields"`
	ExpectedErrorCode string         `yaml:"expected_error_code"`
}

type fixtureRelation struct {
	RelationKind      string `yaml:"relation_kind"`
	RelationID        string `yaml:"relation_id"`
	SrcID             string `yaml:"src_id"`
	DstID             string `yaml:"dst_id"`
	Plane             string `yaml:"plane"`
	ExpectedErrorCode string `yaml:"expected_error_code"`
}

type declaredRelSpec struct {
	packID string
	spec   relKindSpec
}

type namedYAML struct {
	name string
	raw  []byte
}

// RunPackTest lints, compiles, and verifies a Schema Pack inside an isolated temp schema.
func RunPackTest(ctx context.Context, target string, opts PackTestOptions) (LintReport, error) {
	start := time.Now()
	report := LintReport{Tool: "marrow pack test", Status: "pass", Diagnostics: []Diagnostic{}}
	finish := func(diags []Diagnostic) (LintReport, error) {
		if diags == nil {
			diags = []Diagnostic{}
		}
		report.Diagnostics, report.ElapsedMs = diags, time.Since(start).Milliseconds()
		if len(diags) > 0 {
			report.Status = "fail"
		}
		return report, nil
	}
	lintRep, err := LintPath(target, LintOptions{PubKeys: opts.PubKeys, RequirePubKeys: true})
	if err != nil {
		return report, err
	}
	if len(lintRep.Diagnostics) > 0 {
		return finish(lintRep.Diagnostics)
	}
	bundlePlan, compileDiags, err := CompilePackDDL(target, 1)
	if err != nil {
		return report, err
	}
	if len(compileDiags) > 0 {
		return finish(compileDiags)
	}
	info, err := os.Stat(target)
	if err != nil {
		return report, fmt.Errorf("stat %s: %w", target, err)
	}
	var manifest packManifest
	if info.IsDir() {
		rawPack, rErr := os.ReadFile(filepath.Join(target, "pack.yaml"))
		if rErr != nil {
			return report, fmt.Errorf("read pack.yaml: %w", rErr)
		}
		if diags := decodeYAMLStrict("pack.yaml", rawPack, &manifest, true); hasBlockingParseError(diags) {
			return report, fmt.Errorf("parse pack.yaml: %s", diags[0].Message)
		}
	} else if rawPack, rErr := os.ReadFile(target); rErr == nil && peekAPIVersion(rawPack) == "marrow.pack/v1" {
		if diags := decodeYAMLStrict(filepath.Base(target), rawPack, &manifest, true); hasBlockingParseError(diags) {
			return report, fmt.Errorf("parse %s: %s", filepath.Base(target), diags[0].Message)
		}
	}

	constraints := compileFieldConstraints(manifest)
	relSpecs := map[string]declaredRelSpec{}
	addDeclaredRels(relSpecs, manifest.ID, manifest.RelationKinds)
	if strings.TrimSpace(opts.WorkspaceDir) != "" || len(manifest.Dependencies) > 0 {
		var depDiags []Diagnostic
		bundlePlan, constraints, relSpecs, depDiags, err = resolvePackTestBundle(target, info.IsDir(), manifest, opts)
		if err != nil {
			return report, err
		}
		if len(depDiags) > 0 {
			return finish(depDiags)
		}
	}

	store, ts, err := kernel.OpenTempSchemaStore(ctx, opts.DSN)
	if err != nil {
		return report, err
	}
	defer func() { store.Close(); _ = kernel.DropTempSchema(context.WithoutCancel(ctx), ts) }()
	if err = errors.Join(store.Bootstrap(ctx), store.ApplyBundleDDL(ctx, bundlePlan)); err != nil {
		return report, err
	}
	branch, err := store.CreateBranch(ctx, kernel.BranchSpec{BranchID: 1, Name: "pack-test", ParentBranchID: 0})
	if err != nil {
		return report, err
	}
	if !info.IsDir() {
		return finish(report.Diagnostics)
	}
	allBindings, err := store.ListConstraintBindings(ctx, "", "")
	if err != nil {
		return report, err
	}
	bindingsByTarget := make(map[string][]kernel.ConstraintBindingRecord, len(allBindings))
	for _, b := range allBindings {
		bindingsByTarget[b.TargetKind] = append(bindingsByTarget[b.TargetKind], b)
	}
	fixDiags, fErr := runPackFixtures(ctx, store, branch.BranchID, target, manifest.ID, constraints, bindingsByTarget, relSpecs)
	if fErr != nil {
		return report, fErr
	}
	migDiags, mErr := runPackMigrations(ctx, store, branch, target, bundlePlan, constraints, opts.PubKeys)
	if mErr != nil {
		return report, mErr
	}
	return finish(append(fixDiags, migDiags...))
}

func resolvePackTestBundle(target string, isDir bool, manifest packManifest, opts PackTestOptions) (kernel.BundleDDLPlan, []kernel.FieldConstraintSpec, map[string]declaredRelSpec, []Diagnostic, error) {
	_, targetCand := loadPackCand("", target, filepath.Base(target), isDir, opts.PubKeys)
	if !targetCand.okID && manifest.ID != "" {
		targetCand.okID, targetCand.manifest = true, manifest
	}
	wsDir := strings.TrimSpace(opts.WorkspaceDir)
	active := map[string]extCand{}
	var diags []Diagnostic

	if wsDir != "" {
		_, wsDiags, err := ResolveWorkspaceBundle(wsDir, "", opts.PubKeys)
		if err != nil {
			return kernel.BundleDDLPlan{}, nil, nil, nil, err
		}
		if len(wsDiags) > 0 {
			return kernel.BundleDDLPlan{}, nil, nil, wsDiags, nil
		}
		active = loadWorkspaceActivePacks(wsDir, opts.PubKeys)
		if manifest.ID != "" {
			active[manifest.ID] = targetCand
		}
	} else {
		siblings := discoverSiblingPacks(target, opts.PubKeys)
		if manifest.ID != "" {
			active[manifest.ID] = targetCand
		}
		queue := []packManifest{manifest}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, dep := range cur.Dependencies {
				if _, seen := active[dep.ID]; seen {
					continue
				}
				if cand, ok := siblings[dep.ID]; ok {
					diags = append(diags, cand.diags...)
					active[dep.ID] = cand
					queue = append(queue, cand.manifest)
				}
			}
		}
		if len(diags) > 0 {
			return kernel.BundleDDLPlan{}, nil, nil, finishDiags(diags), nil
		}
	}

	ids, _, order, pDiags := evalPackGraph(active)
	for _, id := range ids {
		diags = append(diags, pDiags[id]...)
	}
	if len(diags) > 0 {
		return kernel.BundleDDLPlan{}, nil, nil, finishDiags(diags), nil
	}
	plan, cDiags, err := compileOrderedPacks(order, active, nil)
	if err != nil || len(cDiags) > 0 {
		return kernel.BundleDDLPlan{}, nil, nil, finishDiags(cDiags), err
	}
	var constraints []kernel.FieldConstraintSpec
	relSpecs := map[string]declaredRelSpec{}
	for _, id := range order {
		m := active[id].manifest
		constraints = append(constraints, compileFieldConstraints(m)...)
		addDeclaredRels(relSpecs, id, m.RelationKinds)
	}
	return plan, constraints, relSpecs, nil, nil
}

func loadWorkspaceActivePacks(wsDir string, pubKeys map[string]ed25519.PublicKey) map[string]extCand {
	layered := map[string]extCand{}
	for i, dir := range [2]string{"/etc/marrow", wsDir} {
		fi, sErr := os.Stat(dir)
		root, eErr := filepath.EvalSymlinks(dir)
		if (i == 0 && errors.Is(sErr, os.ErrNotExist)) || sErr != nil || eErr != nil || !fi.IsDir() {
			continue
		}
		subDir, _, err := containedStat(root, filepath.Join(root, "packs"))
		if err != nil {
			continue
		}
		entries, _ := os.ReadDir(subDir)
		for _, e := range entries {
			name, low := e.Name(), strings.ToLower(e.Name())
			ep, efi, rErr := containedStat(root, filepath.Join(subDir, name))
			okFile := rErr == nil && (efi.IsDir() || strings.HasSuffix(low, ".yaml") || strings.HasSuffix(low, ".yml") || strings.HasSuffix(low, ".tar") || strings.HasSuffix(low, ".tar.gz") || strings.HasSuffix(low, ".tgz"))
			if okFile {
				k, pc := loadPackCand(root, ep, name, efi.IsDir(), pubKeys)
				layered[k] = pc
			}
		}
	}
	active := make(map[string]extCand, len(layered))
	for _, c := range layered {
		if !c.disabled && c.okID {
			active[c.ext.ID] = c
		}
	}
	return active
}

func discoverSiblingPacks(target string, pubKeys map[string]ed25519.PublicKey) map[string]extCand {
	out := map[string]extCand{}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		absTarget = filepath.Clean(target)
	}
	realTarget := absTarget
	if r, eErr := filepath.EvalSymlinks(absTarget); eErr == nil {
		realTarget = r
	}
	parentDir := filepath.Dir(absTarget)
	entries, err := os.ReadDir(parentDir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		ep := filepath.Join(parentDir, e.Name())
		realEP := ep
		if r, eErr := filepath.EvalSymlinks(ep); eErr == nil {
			realEP = r
		}
		if filepath.Clean(realEP) == filepath.Clean(realTarget) {
			continue
		}
		fi, sErr := os.Stat(ep)
		if sErr != nil {
			continue
		}
		low := strings.ToLower(e.Name())
		isPack := false
		if fi.IsDir() {
			_, pErr := os.Stat(filepath.Join(ep, "pack.yaml"))
			isPack = pErr == nil
		} else if strings.HasSuffix(low, ".tar") || strings.HasSuffix(low, ".tar.gz") || strings.HasSuffix(low, ".tgz") {
			isPack = true
		} else if strings.HasSuffix(low, ".yaml") || strings.HasSuffix(low, ".yml") {
			raw, rErr := os.ReadFile(ep)
			isPack = rErr == nil && peekAPIVersion(raw) == "marrow.pack/v1"
		}
		if !isPack {
			continue
		}
		id, pc := loadPackCand("", ep, e.Name(), fi.IsDir(), pubKeys)
		if !pc.disabled && pc.okID {
			out[id] = pc
		}
	}
	return out
}

func addDeclaredRels(dst map[string]declaredRelSpec, packID string, rels []relKindSpec) {
	if packID == "" {
		return
	}
	for _, r := range rels {
		if r.Name != "" {
			dst[packID+"."+r.Name] = declaredRelSpec{packID: packID, spec: r}
		}
	}
}

func compileFieldConstraints(m packManifest) (out []kernel.FieldConstraintSpec) {
	for _, k := range m.SchemaKinds {
		for name, f := range k.Fields {
			if f.Plane == "observed" {
				continue
			}
			c := kernel.FieldConstraintSpec{KindID: m.ID + "." + k.Name, Field: name, Plane: f.Plane, ObservedConstraint: f.ObservedConstraint, Required: f.Required}
			if f.Type == "enum" && len(f.Values) > 0 {
				c.AllowedValues = append([]string(nil), f.Values...)
			}
			if req, ok := f.IntendedConstraints["required"].(bool); ok && req {
				c.Required = true
			}
			if b, ok := f.IntendedConstraints["range"].([]any); ok && len(b) == 2 {
				if lo, ok := asFloat64(b[0]); ok {
					c.Min = &lo
				}
				if hi, ok := asFloat64(b[1]); ok {
					c.Max = &hi
				}
			}
			if c.Required || c.Min != nil || c.Max != nil || len(c.AllowedValues) > 0 {
				out = append(out, c)
			}
		}
	}
	return out
}

func runPackFixtures(ctx context.Context, store *kernel.PGStore, branchID int64, packDir, packID string, constraints []kernel.FieldConstraintSpec, bindingsByTarget map[string][]kernel.ConstraintBindingRecord, relSpecs map[string]declaredRelSpec) (diags []Diagnostic, err error) {
	files, err := readYAMLFiles(filepath.Join(packDir, "fixtures"))
	if err != nil {
		return nil, err
	}
	for _, yf := range files {
		var f fixtureFile
		if pDiags := decodeYAMLStrict("fixtures/"+yf.name, yf.raw, &f, false); len(pDiags) > 0 {
			diags = append(diags, pDiags...)
			continue
		}
		for i, ent := range f.ValidEntities {
			if code, cKind, msg := evalFixtureEntity(ctx, store, branchID, packID, ent, constraints, bindingsByTarget, fmt.Sprintf("fv-%s-%d", yf.name, i)); code != "" {
				diags = append(diags, newError("FIXTURE_VALID_ENTITY_FAILED", fmt.Sprintf("fixtures/%s:valid_entities[%d]", yf.name, i), cmp.Or(cKind, "fixture"), msg, "Fix fixture fields to satisfy pack constraints.", map[string]any{"error_code": code}))
			}
		}
		for i, ent := range f.InvalidEntities {
			fp := fmt.Sprintf("fixtures/%s:invalid_entities[%d]", yf.name, i)
			code, cKind, msg := evalFixtureEntity(ctx, store, branchID, packID, ent, constraints, bindingsByTarget, fmt.Sprintf("fi-%s-%d", yf.name, i))
			if code == "" {
				diags = append(diags, newError("FIXTURE_INVALID_ENTITY_ACCEPTED", fp, "fixture", "Expected invalid fixture entity to fail validation, but it succeeded.", "Tighten pack constraints or fix the negative fixture case.", nil))
			} else if !matchesExpectedErrorCode(ent.ExpectedErrorCode, code, cKind, msg) {
				diags = append(diags, newError("FIXTURE_ERROR_CODE_MISMATCH", fp, "fixture", fmt.Sprintf("Expected error_code %q, got %q (%s).", ent.ExpectedErrorCode, code, msg), "Change expected_error_code or the fixture payload.", map[string]any{"expected_error_code": ent.ExpectedErrorCode, "actual_error_code": code, "constraint_kind": cKind}))
			}
		}
		for i, rel := range f.ValidRelations {
			if code, cKind, msg := evalFixtureRelation(ctx, store, branchID, packID, rel, bindingsByTarget, relSpecs, fmt.Sprintf("frv-%s-%d", yf.name, i)); code != "" {
				diags = append(diags, newError("FIXTURE_VALID_RELATION_FAILED", fmt.Sprintf("fixtures/%s:valid_relations[%d]", yf.name, i), cmp.Or(cKind, "fixture"), msg, "Fix fixture relation endpoints or constraints.", map[string]any{"error_code": code, "constraint_kind": cKind}))
			}
		}
		for i, rel := range f.InvalidRelations {
			fp := fmt.Sprintf("fixtures/%s:invalid_relations[%d]", yf.name, i)
			code, cKind, msg := evalFixtureRelation(ctx, store, branchID, packID, rel, bindingsByTarget, relSpecs, fmt.Sprintf("fri-%s-%d", yf.name, i))
			if code == "" {
				diags = append(diags, newError("FIXTURE_INVALID_RELATION_ACCEPTED", fp, "fixture", "Expected invalid fixture relation to fail validation, but it succeeded.", "Tighten relation constraints or fix the negative fixture case.", nil))
			} else if !matchesExpectedErrorCode(rel.ExpectedErrorCode, code, cKind, msg) {
				diags = append(diags, newError("FIXTURE_ERROR_CODE_MISMATCH", fp, "fixture", fmt.Sprintf("Expected error_code %q, got %q (%s: %s).", rel.ExpectedErrorCode, code, cKind, msg), "Change expected_error_code or the fixture relation.", map[string]any{"expected_error_code": rel.ExpectedErrorCode, "actual_error_code": code, "constraint_kind": cKind}))
			}
		}
		for i, bp := range f.ValidBlueprints {
			if code, cKind, msg := evalFixtureBlueprint(ctx, store, branchID, packDir, bp, constraints, bindingsByTarget, fmt.Sprintf("fbv-%s-%d", yf.name, i)); code != "" {
				diags = append(diags, newError("FIXTURE_VALID_BLUEPRINT_FAILED", fmt.Sprintf("fixtures/%s:valid_blueprints[%d]", yf.name, i), cmp.Or(cKind, "fixture"), msg, "Fix blueprint parameters or constraints.", map[string]any{"error_code": code, "constraint_kind": cKind}))
			}
		}
		for i, bp := range f.InvalidBlueprints {
			fp := fmt.Sprintf("fixtures/%s:invalid_blueprints[%d]", yf.name, i)
			code, cKind, msg := evalFixtureBlueprint(ctx, store, branchID, packDir, bp, constraints, bindingsByTarget, fmt.Sprintf("fbi-%s-%d", yf.name, i))
			if code == "" {
				diags = append(diags, newError("FIXTURE_INVALID_BLUEPRINT_ACCEPTED", fp, "fixture", "Expected invalid fixture blueprint to fail validation, but it succeeded.", "Tighten pack constraints or fix the negative blueprint case.", nil))
			} else if !matchesExpectedErrorCode(bp.ExpectedErrorCode, code, cKind, msg) {
				diags = append(diags, newError("FIXTURE_ERROR_CODE_MISMATCH", fp, "fixture", fmt.Sprintf("Expected error_code %q, got %q (%s: %s).", bp.ExpectedErrorCode, code, cKind, msg), "Change expected_error_code or the fixture blueprint.", map[string]any{"expected_error_code": bp.ExpectedErrorCode, "actual_error_code": code, "constraint_kind": cKind}))
			}
		}
	}
	return diags, nil
}

func matchesExpectedErrorCode(expected, code, constraintKind, msg string) bool {
	return expected == "" || expected == code || (constraintKind != "" && expected == constraintKind) || strings.Contains(msg, expected)
}

func evalFixtureEntity(ctx context.Context, store *kernel.PGStore, branchID int64, packID string, ent fixtureEntity, constraints []kernel.FieldConstraintSpec, bindingsByTarget map[string][]kernel.ConstraintBindingRecord, reqID string) (string, string, string) {
	plane, kindID, entID := ent.Plane, ent.Kind, ent.EntityID
	if plane == "" {
		plane = "intended"
	}
	if !strings.Contains(kindID, ".") {
		kindID = packID + "." + kindID
	}
	for _, c := range constraints {
		if plane == "observed" || c.KindID != kindID {
			continue
		}
		val := ent.Fields[c.Field]
		if val == nil && c.Required {
			return "MISSING_REQUIRED_FIELD", "required_field", fmt.Sprintf("required field %s.%s is missing", c.KindID, c.Field)
		}
		if val != nil && (c.Min != nil || c.Max != nil) {
			if n, ok := asFloat64(val); !ok || (c.Min != nil && n < *c.Min) || (c.Max != nil && n > *c.Max) {
				return "RANGE_VIOLATION", "domain_range", fmt.Sprintf("field %s.%s value %v violates bounds", c.KindID, c.Field, val)
			}
		}
		if val != nil && len(c.AllowedValues) > 0 && !slices.Contains(c.AllowedValues, fmt.Sprint(val)) {
			return "INVALID_ENUM_VALUE", "domain_range", fmt.Sprintf("field %s.%s value %v is not allowed", c.KindID, c.Field, val)
		}
	}
	if entID == "" {
		var err error
		if entID, err = newFixtureUUIDv7(); err != nil {
			return "UUID_ERROR", "fixture", err.Error()
		}
	}
	var slots []kernel.SlotWrite
	if plane == "intended" {
		slots = buildFixtureSlots(ent.Fields, bindingsByTarget[kindID])
	}
	_, err := store.CommitMutation(ctx, kernel.MutationBatch{
		BranchID: branchID, CommitPlane: plane, PrincipalID: "pack-test", PrincipalType: "system", CausalRequestID: reqID,
		Entities: []kernel.EntityMutation{{Op: "create", KindID: kindID, EntityID: entID, Plane: plane, Fields: ent.Fields, Slots: slots}},
	})
	var ce *kernel.ConstraintError
	if errors.As(err, &ce) {
		return ce.Code, ce.ConstraintKind, ce.Message
	}
	if err != nil {
		return "COMMIT_REJECTED", "fixture", err.Error()
	}
	return "", "", ""
}

func evalFixtureBlueprint(ctx context.Context, store *kernel.PGStore, branchID int64, packDir string, bp blueprintFixtureSpec, constraints []kernel.FieldConstraintSpec, bindingsByTarget map[string][]kernel.ConstraintBindingRecord, reqID string) (string, string, string) {
	res, err := ExpandPackBlueprint(packDir, BlueprintExpandRequest{
		BlueprintID: bp.BlueprintID,
		Params:      bp.Params,
	})
	if err != nil {
		msg := err.Error()
		code, _, hasPrefix := strings.Cut(msg, ":")
		if !hasPrefix || strings.ContainsAny(code, " \t") {
			code = "BLUEPRINT_EXPAND_ERROR"
		}
		return code, "blueprint", msg
	}
	for i := range res.Entities {
		ent := &res.Entities[i]
		for _, c := range constraints {
			if ent.Plane == "observed" || c.KindID != ent.KindID {
				continue
			}
			val := ent.Fields[c.Field]
			if val == nil && c.Required {
				return "MISSING_REQUIRED_FIELD", "required_field", fmt.Sprintf("required field %s.%s is missing", c.KindID, c.Field)
			}
			if val != nil && (c.Min != nil || c.Max != nil) {
				if n, ok := asFloat64(val); !ok || (c.Min != nil && n < *c.Min) || (c.Max != nil && n > *c.Max) {
					return "RANGE_VIOLATION", "domain_range", fmt.Sprintf("field %s.%s value %v violates bounds", c.KindID, c.Field, val)
				}
			}
			if val != nil && len(c.AllowedValues) > 0 && !slices.Contains(c.AllowedValues, fmt.Sprint(val)) {
				return "INVALID_ENUM_VALUE", "domain_range", fmt.Sprintf("field %s.%s value %v is not allowed", c.KindID, c.Field, val)
			}
		}
		if ent.Plane == "intended" {
			ent.Slots = buildFixtureSlots(ent.Fields, bindingsByTarget[ent.KindID])
		}
	}
	_, err = store.CommitMutation(ctx, kernel.MutationBatch{
		BranchID: branchID, CommitPlane: "intended", PrincipalID: "pack-test", PrincipalType: "system", CausalRequestID: reqID,
		Entities: res.Entities,
	})
	var ce *kernel.ConstraintError
	if errors.As(err, &ce) {
		return ce.Code, ce.ConstraintKind, ce.Message
	}
	if err != nil {
		return "COMMIT_REJECTED", "fixture", err.Error()
	}
	return "", "", ""
}

func evalFixtureRelation(ctx context.Context, store *kernel.PGStore, branchID int64, packID string, rel fixtureRelation, bindingsByTarget map[string][]kernel.ConstraintBindingRecord, relSpecs map[string]declaredRelSpec, reqID string) (string, string, string) {
	relKind := strings.TrimSpace(rel.RelationKind)
	if relKind == "" {
		return "INVALID_REQUEST", "relation", "relation_kind is required"
	}
	if !strings.Contains(relKind, ".") {
		relKind = packID + "." + relKind
	}
	decl, hasDecl := relSpecs[relKind]
	if len(relSpecs) > 0 && !hasDecl {
		return "UNKNOWN_RELATION_KIND", "relation_kind", fmt.Sprintf("relation kind %q is not declared in active packs", relKind)
	}
	plane := strings.TrimSpace(rel.Plane)
	if plane == "" {
		plane = pick(decl.spec.Plane == "observed", "observed", "intended")
	}
	if plane != "intended" && plane != "observed" {
		return "INVALID_PLANE", "relation", fmt.Sprintf("invalid relation plane %q", plane)
	}
	relID := strings.TrimSpace(rel.RelationID)
	if relID == "" {
		var err error
		if relID, err = newFixtureUUIDv7(); err != nil {
			return "UUID_ERROR", "relation", err.Error()
		}
	}
	srcID, dstID := strings.TrimSpace(rel.SrcID), strings.TrimSpace(rel.DstID)
	if !isCanonicalUUID(relID) || !isCanonicalUUID(srcID) || !isCanonicalUUID(dstID) {
		return "INVALID_REQUEST", "relation", "relation_id, src_id, and dst_id must be valid canonical UUIDs"
	}
	if plane == "intended" {
		if code, cKind, msg := verifyFixtureRelationEndpoints(ctx, store, branchID, srcID, dstID, decl, hasDecl); code != "" {
			return code, cKind, msg
		}
	}

	var dagEdges []kernel.DAGEdgeWrite
	if plane == "intended" {
		for _, b := range bindingsByTarget[relKind] {
			if b.Primitive == "dag_acyclic" {
				dagEdges = append(dagEdges, kernel.DAGEdgeWrite{
					Op:                "insert",
					BindingID:         b.BindingID,
					EdgeID:            relID,
					RelationKind:      pick(len(dagEdges) == 0, relKind, ""),
					SrcID:             srcID,
					DstID:             dstID,
					MaxTraversalNodes: fixtureCfgInt(b.Config, "max_traversal_nodes"),
					MaxWitnessHops:    fixtureCfgInt(b.Config, "max_witness_hops"),
				})
			}
		}
	}

	var err error
	if len(dagEdges) > 0 {
		_, err = store.CommitMutation(ctx, kernel.MutationBatch{
			BranchID: branchID, CommitPlane: plane, PrincipalID: "pack-test", PrincipalType: "system", CausalRequestID: reqID,
			DAGEdges: dagEdges,
		})
	} else {
		_, err = store.StageRelations(ctx, branchID, plane, []kernel.RelationEdge{{
			Op: "create", RelationID: relID, RelationKind: relKind, Plane: plane, SrcID: srcID, DstID: dstID,
		}})
	}
	var ce *kernel.ConstraintError
	if errors.As(err, &ce) {
		return ce.Code, ce.ConstraintKind, ce.Message
	}
	if err != nil {
		return "RELATION_REJECTED", "relation", err.Error()
	}
	return "", "", ""
}

func verifyFixtureRelationEndpoints(ctx context.Context, store *kernel.PGStore, branchID int64, srcID, dstID string, decl declaredRelSpec, hasDecl bool) (string, string, string) {
	br, err := store.GetBranch(ctx, branchID)
	if err != nil {
		return "RELATION_REJECTED", "relation", err.Error()
	}
	seeds := []string{strings.ToLower(srcID)}
	if strings.ToLower(dstID) != seeds[0] {
		seeds = append(seeds, strings.ToLower(dstID))
	}
	nb, err := store.QueryNeighborhood(ctx, kernel.NeighborhoodQuery{
		BranchID: branchID, SnapshotSeq: br.LastSnapshotSeq, SeedIDs: seeds, MaxHops: 1, MaxEntities: 8, MaxRelations: 1,
	})
	if err != nil {
		var ce *kernel.ConstraintError
		if errors.As(err, &ce) {
			return ce.Code, ce.ConstraintKind, ce.Message
		}
		return "RELATION_REJECTED", "relation", err.Error()
	}
	liveKinds := make(map[string]string, len(nb.Entities))
	for _, ev := range nb.Entities {
		if ev.Intended != nil {
			liveKinds[strings.ToLower(ev.EntityID)] = ev.KindID
		}
	}
	for _, ep := range [2]string{strings.ToLower(srcID), strings.ToLower(dstID)} {
		if liveKinds[ep] == "" {
			return "CONSTRAINT_VIOLATION", "missing_entity_ref", fmt.Sprintf("relation endpoint %s is not active on branch %d", ep, branchID)
		}
	}
	if hasDecl && len(decl.spec.FromKinds) > 0 {
		allowed := mapSlice(decl.spec.FromKinds, func(k string) string { return canonKind(decl.packID, k) })
		if !slices.Contains(allowed, liveKinds[strings.ToLower(srcID)]) {
			return "CONSTRAINT_VIOLATION", "relation_endpoint_kind", fmt.Sprintf("src_id kind %s is not allowed by from_kinds", liveKinds[strings.ToLower(srcID)])
		}
	}
	if hasDecl && len(decl.spec.ToKinds) > 0 {
		allowed := mapSlice(decl.spec.ToKinds, func(k string) string { return canonKind(decl.packID, k) })
		if !slices.Contains(allowed, liveKinds[strings.ToLower(dstID)]) {
			return "CONSTRAINT_VIOLATION", "relation_endpoint_kind", fmt.Sprintf("dst_id kind %s is not allowed by to_kinds", liveKinds[strings.ToLower(dstID)])
		}
	}
	return "", "", ""
}

func buildFixtureSlots(fields map[string]any, bs []kernel.ConstraintBindingRecord) []kernel.SlotWrite {
	if len(bs) == 0 {
		return nil
	}
	slots := make([]kernel.SlotWrite, 0, len(bs))
	for _, b := range bs {
		if b.Plane != "" && b.Plane != "intended" && b.Plane != "paired" {
			continue
		}
		scopeVals := encodeFixtureFields(fields, b.ScopeFields)
		tf0 := ""
		if len(b.TargetFields) > 0 && fields[b.TargetFields[0]] != nil {
			tf0 = strings.TrimSpace(fmt.Sprint(fields[b.TargetFields[0]]))
		}
		switch b.Primitive {
		case "unique_tuple":
			ns, _ := b.Config["null_semantics"].(string)
			slots = append(slots, kernel.SlotWrite{
				BindingID: b.BindingID, Primitive: "unique_tuple", NullSemantics: cmp.Or(ns, "nulls_distinct"),
				ScopeValues: scopeVals, TupleValues: encodeFixtureFields(fields, b.TargetFields),
			})
		case "range_non_overlap":
			if tf0 != "" {
				rk, _ := b.Config["range_kind"].(string)
				slots = append(slots, kernel.SlotWrite{
					BindingID: b.BindingID, Primitive: "range_non_overlap", RangeKind: cmp.Or(rk, "int4range"),
					RangeLiteral: tf0, ScopeValues: scopeVals,
				})
			}
		case "prefix_containment_or_disjoint":
			if tf0 != "" {
				mode, _ := b.Config["mode"].(string)
				mode = cmp.Or(mode, "hierarchy_disjoint_peers")
				slots = append(slots, kernel.SlotWrite{
					BindingID: b.BindingID, Primitive: "prefix_containment_or_disjoint", CIDRMode: mode,
					PrefixRole: fixturePrefixRole(fields, mode, b.Config), CIDR: tf0, ScopeValues: scopeVals,
				})
			}
		}
	}
	return slots
}

func encodeFixtureFields(fields map[string]any, cols []string) []kernel.UniqueFieldValue {
	out := make([]kernel.UniqueFieldValue, len(cols))
	for i, c := range cols {
		out[i] = encodeFixtureFieldVal(fields[c])
	}
	return out
}

func encodeFixtureFieldVal(val any) kernel.UniqueFieldValue {
	switch v := val.(type) {
	case nil:
		return kernel.UniqueFieldValue{IsNull: true}
	case string:
		return kernel.UniqueFieldValue{Tag: 1, Bytes: []byte(pick(isCanonicalUUID(v), strings.ToLower(v), v))}
	case bool:
		return kernel.UniqueFieldValue{Tag: 2, Bytes: []byte{pick(v, byte(1), byte(0))}}
	case int, int32, int64, uint, uint64:
		return kernel.UniqueFieldValue{Tag: 3, Bytes: []byte(fmt.Sprint(v))}
	case float64:
		if !math.IsNaN(v) && !math.IsInf(v, 0) && math.Trunc(v) == v && v >= math.MinInt64 && v < float64(math.MaxInt64) {
			return kernel.UniqueFieldValue{Tag: 3, Bytes: []byte(strconv.FormatInt(int64(v), 10))}
		}
		return kernel.UniqueFieldValue{Tag: 3, Bytes: []byte(strconv.FormatFloat(v, 'g', -1, 64))}
	default:
		return kernel.UniqueFieldValue{Tag: 1, Bytes: []byte(fmt.Sprint(v))}
	}
}

func fixturePrefixRole(fields map[string]any, mode string, cfg map[string]any) string {
	rf, _ := cfg["role_field"].(string)
	if mode == "disjoint_flat" || rf == "" || fields[rf] == nil {
		return "leaf"
	}
	rv := strings.TrimSpace(fmt.Sprint(fields[rf]))
	hasRole := func(key string) bool {
		switch items := cfg[key].(type) {
		case []any:
			return slices.ContainsFunc(items, func(it any) bool { return fmt.Sprint(it) == rv })
		case []string:
			return slices.Contains(items, rv)
		}
		return false
	}
	return pick(hasRole("container_roles") || (!hasRole("leaf_roles") && rv == "container"), "container", "leaf")
}

func fixtureCfgInt(cfg map[string]any, key string) int {
	if f, ok := cfg[key].(float64); ok {
		return int(f)
	}
	v, _ := cfg[key].(int)
	return v
}

func isCanonicalUUID(s string) bool {
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			continue
		}
		ch := s[i]
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return false
		}
	}
	return true
}

func runPackMigrations(ctx context.Context, store *kernel.PGStore, branch kernel.BranchRecord, packDir string, bundlePlan kernel.BundleDDLPlan, constraints []kernel.FieldConstraintSpec, pubKeys map[string]ed25519.PublicKey) (diags []Diagnostic, err error) {
	files, err := readYAMLFiles(filepath.Join(packDir, "migrations"))
	if err != nil {
		return nil, err
	}
	for i, yf := range files {
		label, m := "migrations/"+yf.name, migrationBundle{}
		if pDiags := decodeYAMLStrict(label, yf.raw, &m, false); len(pDiags) > 0 {
			diags = append(diags, pDiags...)
			continue
		}
		payload, _, err := canonicalMigrationPayload(&m)
		if err != nil {
			return nil, err
		}
		var sigBytes []byte
		var keyID string
		if m.Signature != nil {
			keyID = m.Signature.KeyID
			sigBytes, _ = decodeFixedBytes(m.Signature.Sig, ed25519.SignatureSize)
		}
		rules := make([]kernel.MigrationRuleSpec, len(m.Rules))
		for j, r := range m.Rules {
			rules[j] = kernel.MigrationRuleSpec{Target: r.Target, Plane: r.Plane, Op: r.Op, Value: r.Value, Min: r.Min, Max: r.Max}
		}
		toPlan := bundlePlan
		toPlan.BundleID, toPlan.Kinds = bundlePlan.BundleID+"_m"+strconv.Itoa(i+1), append([]kernel.KindDDLPlan(nil), bundlePlan.Kinds...)
		for j := range toPlan.Kinds {
			toPlan.Kinds[j].SchemaBundleID = toPlan.BundleID
		}
		upg, err := store.StartSchemaUpgrade(ctx, kernel.UpgradeSpec{
			TargetBranchID: branch.BranchID, FromBundleID: branch.PinnedSchemaBundleID, ToBundlePlan: toPlan, FieldConstraints: constraints,
			MigrationID: label, MigrationKeyID: keyID, MigrationPayload: payload, MigrationSignature: sigBytes,
			TrustedPubKeys: pubKeys, MigrationRules: rules,
		})
		if err != nil {
			var ce *kernel.ConstraintError
			if errors.As(err, &ce) {
				diags = append(diags, newError(ce.Code, label, "migration", ce.Message, ce.FixHint, nil))
				continue
			}
			return nil, err
		}
		for processed := 1; processed > 0; {
			if _, processed, err = store.RunUpgradeBackfillBatch(ctx, upg.UpgradeID, 500); err != nil {
				return nil, err
			}
		}
	}
	return diags, nil
}

func readYAMLFiles(dir string) (out []namedYAML, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	for _, e := range entries {
		if ext := filepath.Ext(e.Name()); !e.IsDir() && (ext == ".yaml" || ext == ".yml") {
			raw, rErr := os.ReadFile(filepath.Join(dir, e.Name()))
			if rErr != nil {
				return nil, fmt.Errorf("read %s: %w", e.Name(), rErr)
			}
			out = append(out, namedYAML{name: e.Name(), raw: raw})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out, nil
}

func asFloat64(v any) (float64, bool) {
	if v == nil || v == true || v == false {
		return 0, false
	}
	b, err := json.Marshal(v)
	var f float64
	return f, err == nil && len(b) > 0 && b[0] != '"' && json.Unmarshal(b, &f) == nil
}

func newFixtureUUIDv7() (string, error) {
	var b, ts [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	binary.BigEndian.PutUint64(ts[:8], uint64(time.Now().UnixMilli()))
	copy(b[0:6], ts[2:8])
	b[6], b[8] = (b[6]&0x0f)|0x70, (b[8]&0x3f)|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
