package schema

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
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
	DSN     string
	PubKeys map[string]ed25519.PublicKey
}

type fixtureFile struct {
	ValidEntities   []fixtureEntity `yaml:"valid_entities"`
	InvalidEntities []fixtureEntity `yaml:"invalid_entities"`
}

type fixtureEntity struct {
	Kind              string         `yaml:"kind"`
	EntityID          string         `yaml:"entity_id"`
	Plane             string         `yaml:"plane"`
	Fields            map[string]any `yaml:"fields"`
	ExpectedErrorCode string         `yaml:"expected_error_code"`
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
	constraints := compileFieldConstraints(manifest)
	fixDiags, fErr := runPackFixtures(ctx, store, branch.BranchID, target, manifest.ID, constraints)
	if fErr != nil {
		return report, fErr
	}
	migDiags, mErr := runPackMigrations(ctx, store, branch, target, bundlePlan, constraints, opts.PubKeys)
	if mErr != nil {
		return report, mErr
	}
	return finish(append(fixDiags, migDiags...))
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

func runPackFixtures(ctx context.Context, store *kernel.PGStore, branchID int64, packDir, packID string, constraints []kernel.FieldConstraintSpec) (diags []Diagnostic, err error) {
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
			if code, msg := evalFixtureEntity(ctx, store, branchID, packID, ent, constraints, fmt.Sprintf("fv-%s-%d", yf.name, i)); code != "" {
				diags = append(diags, newError("FIXTURE_VALID_ENTITY_FAILED", fmt.Sprintf("fixtures/%s:valid_entities[%d]", yf.name, i), "fixture", msg, "Fix fixture fields to satisfy pack constraints.", map[string]any{"error_code": code}))
			}
		}
		for i, ent := range f.InvalidEntities {
			fp, code, msg := fmt.Sprintf("fixtures/%s:invalid_entities[%d]", yf.name, i), "", ""
			code, msg = evalFixtureEntity(ctx, store, branchID, packID, ent, constraints, fmt.Sprintf("fi-%s-%d", yf.name, i))
			if code == "" {
				diags = append(diags, newError("FIXTURE_INVALID_ENTITY_ACCEPTED", fp, "fixture", "Expected invalid fixture entity to fail validation, but it succeeded.", "Tighten pack constraints or fix the negative fixture case.", nil))
			} else if ent.ExpectedErrorCode != "" && code != ent.ExpectedErrorCode && !strings.Contains(msg, ent.ExpectedErrorCode) {
				diags = append(diags, newError("FIXTURE_ERROR_CODE_MISMATCH", fp, "fixture", fmt.Sprintf("Expected error_code %q, got %q (%s).", ent.ExpectedErrorCode, code, msg), "Change expected_error_code or the fixture payload.", map[string]any{"expected_error_code": ent.ExpectedErrorCode, "actual_error_code": code}))
			}
		}
	}
	return diags, nil
}

func evalFixtureEntity(ctx context.Context, store *kernel.PGStore, branchID int64, packID string, ent fixtureEntity, constraints []kernel.FieldConstraintSpec, reqID string) (string, string) {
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
			return "MISSING_REQUIRED_FIELD", fmt.Sprintf("required field %s.%s is missing", c.KindID, c.Field)
		}
		if val != nil && (c.Min != nil || c.Max != nil) {
			if n, ok := asFloat64(val); !ok || (c.Min != nil && n < *c.Min) || (c.Max != nil && n > *c.Max) {
				return "RANGE_VIOLATION", fmt.Sprintf("field %s.%s value %v violates bounds", c.KindID, c.Field, val)
			}
		}
		if val != nil && len(c.AllowedValues) > 0 && !slices.Contains(c.AllowedValues, fmt.Sprint(val)) {
			return "INVALID_ENUM_VALUE", fmt.Sprintf("field %s.%s value %v is not allowed", c.KindID, c.Field, val)
		}
	}
	if entID == "" {
		var err error
		if entID, err = newFixtureUUIDv7(); err != nil {
			return "UUID_ERROR", err.Error()
		}
	}
	_, err := store.CommitMutation(ctx, kernel.MutationBatch{
		BranchID: branchID, CommitPlane: plane, PrincipalID: "pack-test", PrincipalType: "system", CausalRequestID: reqID,
		Entities: []kernel.EntityMutation{{Op: "create", KindID: kindID, EntityID: entID, Plane: plane, Fields: ent.Fields}},
	})
	var ce *kernel.ConstraintError
	if errors.As(err, &ce) {
		return ce.Code, ce.Message
	}
	if err != nil {
		return "COMMIT_REJECTED", err.Error()
	}
	return "", ""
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
