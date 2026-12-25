package schema

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/marrow-nsot/marrow/internal/kernel"
)

var (
	fieldIdentRe  = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	reservedNames = map[string]bool{"branch_id": true, "entity_id": true, "sys_range": true, "template_origin_ref": true}
	fieldTypeToPG = map[string]string{
		"string": "text", "enum": "text", "secret_ref": "text", "int32": "integer", "int64": "bigint",
		"float64": "double precision", "bool": "boolean", "timestamp": "timestamptz", "uuid": "uuid",
		"entity_ref": "uuid", "cidr": "cidr", "int4range": "int4range", "int8range": "int8range",
		"tstzrange": "tstzrange", "list<string>": "text[]",
	}
)

// KindDelta classifies the DDL evolution tier between two Schema Kind plans.
type KindDelta struct {
	KindID   string
	Tier     string
	AddSpec  []kernel.ColumnDef
	AddObs   []kernel.ColumnDef
	NextPlan *kernel.KindDDLPlan
}

// CompilePackDDL validates a Schema Pack and compiles typed dual-plane DDL metadata.
// It emits zero PostgreSQL ENUM types and zero raw SQL strings.
func CompilePackDDL(target string, storageEpoch int64) (kernel.BundleDDLPlan, []Diagnostic, error) {
	if storageEpoch < 1 {
		return kernel.BundleDDLPlan{}, nil, fmt.Errorf("storageEpoch must be >= 1, got %d", storageEpoch)
	}

	packFile := target
	info, err := os.Stat(target)
	if err != nil {
		return kernel.BundleDDLPlan{}, nil, fmt.Errorf("stat %s: %w", target, err)
	}
	if info.IsDir() {
		packFile = filepath.Join(target, "pack.yaml")
	}

	raw, err := os.ReadFile(packFile)
	if err != nil {
		return kernel.BundleDDLPlan{}, nil, fmt.Errorf("read %s: %w", packFile, err)
	}

	var manifest packManifest
	diags := decodeYAMLStrict("pack.yaml", raw, &manifest, true)
	if hasBlockingParseError(diags) {
		return kernel.BundleDDLPlan{}, diags, nil
	}
	diags = append(diags, validatePack("pack.yaml", &manifest)...)
	if len(diags) > 0 {
		return kernel.BundleDDLPlan{}, diags, nil
	}

	packSum := sha256.Sum256(raw)
	packDigest := "sha256:" + hex.EncodeToString(packSum[:])
	bundleID := "bndl_" + hex.EncodeToString(packSum[:])[:16]

	plan := kernel.BundleDDLPlan{BundleID: bundleID, CompatibilityClass: "additive_compatible", PackDigests: map[string]string{manifest.ID: packDigest}, Kinds: make([]kernel.KindDDLPlan, 0, len(manifest.SchemaKinds)), RelationBindings: make([]kernel.ConstraintBindingSpec, 0)}

	for i, kind := range manifest.SchemaKinds {
		kindPlan, kDiags, err := compileKindPlan(manifest.ID, bundleID, storageEpoch, i, kind)
		if err != nil {
			return kernel.BundleDDLPlan{}, nil, err
		}
		if len(kDiags) > 0 {
			diags = append(diags, kDiags...)
			continue
		}
		plan.Kinds = append(plan.Kinds, kindPlan)
	}

	for _, rel := range manifest.RelationKinds {
		targetRel := manifest.ID + "." + rel.Name
		for _, c := range rel.Constraints {
			binding, err := compileConstraintBinding(manifest.ID, targetRel, rel.Plane, c)
			if err != nil {
				return kernel.BundleDDLPlan{}, nil, err
			}
			plan.RelationBindings = append(plan.RelationBindings, binding)
		}
	}

	if len(diags) > 0 {
		return kernel.BundleDDLPlan{}, diags, nil
	}
	return plan, nil, nil
}

// ClassifyKindDelta classifies schema evolution between prev and next KindDDLPlan.
// It returns Tier "none", "add_column", or "bump_epoch".
func ClassifyKindDelta(prev, next kernel.KindDDLPlan) KindDelta {
	prevSpec := columnTypeMap(prev.SpecColumns)
	prevObs := columnTypeMap(prev.ObsColumns)

	typeChanged := hasTypeChange(prevSpec, next.SpecColumns) || hasTypeChange(prevObs, next.ObsColumns)
	if typeChanged {
		nextEpoch := prev.StorageEpoch + 1
		specTable, obsTable := kindTableNames(next.PackID, next.KindName, nextEpoch)
		cloned := next
		cloned.StorageEpoch, cloned.SpecTable, cloned.ObsTable = nextEpoch, specTable, obsTable
		return KindDelta{KindID: next.KindID, Tier: "bump_epoch", NextPlan: &cloned}
	}
	addSpec, addObs := diffAddedColumns(prevSpec, next.SpecColumns), diffAddedColumns(prevObs, next.ObsColumns)
	if len(addSpec) > 0 || len(addObs) > 0 {
		return KindDelta{KindID: next.KindID, Tier: "add_column", AddSpec: addSpec, AddObs: addObs}
	}
	return KindDelta{KindID: next.KindID, Tier: "none"}
}

func compileKindPlan(packID, bundleID string, storageEpoch int64, idx int, kind schemaKindSpec) (kernel.KindDDLPlan, []Diagnostic, error) {
	kindID := packID + "." + kind.Name
	specTable, obsTable := kindTableNames(packID, kind.Name, storageEpoch)

	fieldNames := make([]string, 0, len(kind.Fields))
	for name := range kind.Fields {
		fieldNames = append(fieldNames, name)
	}
	sort.Strings(fieldNames)

	var diags []Diagnostic
	var specCols, obsCols []kernel.ColumnDef
	var fieldConstraints []kernel.FieldConstraintSpec
	for _, name := range fieldNames {
		fp := fmt.Sprintf("pack.yaml:schema_kinds[%d].fields.%s", idx, name)
		if len(name) == 0 || len(name) > 63 || !fieldIdentRe.MatchString(name) || reservedNames[name] {
			diags = append(diags, newError("INVALID_FIELD_NAME", fp, "schema_kind",
				fmt.Sprintf("Field name %q is reserved or invalid for storage.", name),
				"Use lowercase letters, digits, or underscores within 63 bytes.", nil))
			continue
		}
		f := kind.Fields[name]
		pgType, ok := fieldTypeToPG[f.Type]
		if !ok {
			diags = append(diags, newError("INVALID_FIELD_TYPE", fp, "schema_kind",
				fmt.Sprintf("Field type %q has no PostgreSQL mapping.", f.Type),
				"Use a ratified marrow.pack/v1 field type.", nil))
			continue
		}
		col := kernel.ColumnDef{Name: name, SQLType: pgType}
		switch f.Plane {
		case "intended":
			specCols = append(specCols, col)
		case "observed":
			obsCols = append(obsCols, col)
		case "paired":
			specCols = append(specCols, col)
			obsCols = append(obsCols, col)
		}
		fc := kernel.FieldConstraintSpec{KindID: kindID, Field: name, Plane: f.Plane, ObservedConstraint: f.ObservedConstraint, Required: f.Required, IsSecretRef: f.Type == "secret_ref"}
		if req, ok := f.IntendedConstraints["required"].(bool); ok && req {
			fc.Required = true
		}
		if f.Type == "enum" && len(f.Values) > 0 {
			fc.AllowedValues = append([]string(nil), f.Values...)
		}
		if b, ok := f.IntendedConstraints["range"].([]any); ok && len(b) == 2 {
			if lo, ok := asFloat64(b[0]); ok {
				fc.Min = &lo
			}
			if hi, ok := asFloat64(b[1]); ok {
				fc.Max = &hi
			}
		}
		if f.Type == "entity_ref" && f.TargetKind != "" {
			tk := f.TargetKind
			if packID != "" && !strings.Contains(tk, ".") {
				tk = packID + "." + tk
			}
			fc.TargetKind = tk
		}
		if fc.IsSecretRef || fc.Required || len(fc.AllowedValues) > 0 || fc.Min != nil || fc.Max != nil || fc.ObservedConstraint != "" || fc.TargetKind != "" {
			fieldConstraints = append(fieldConstraints, fc)
		}
	}

	bindings := make([]kernel.ConstraintBindingSpec, 0, len(kind.Constraints))
	for _, c := range kind.Constraints {
		binding, err := compileConstraintBinding(packID, kindID, "intended", c)
		if err != nil {
			return kernel.KindDDLPlan{}, nil, err
		}
		bindings = append(bindings, binding)
	}

	return kernel.KindDDLPlan{PackID: packID, KindName: kind.Name, KindID: kindID, SchemaBundleID: bundleID, StorageEpoch: storageEpoch, SpecTable: specTable, ObsTable: obsTable, SpecColumns: specCols, ObsColumns: obsCols, FieldConstraints: fieldConstraints, Bindings: bindings}, diags, nil
}

func compileConstraintBinding(packID, targetKind, plane string, c constraintSpec) (kernel.ConstraintBindingSpec, error) {
	scope := append([]string(nil), c.Scope...)
	var target []string
	if len(c.Fields) > 0 {
		target = append([]string(nil), c.Fields...)
	} else if c.Field != "" {
		target = []string{c.Field}
	}
	cfg := map[string]any{"enforcement": c.Enforcement}
	for k, v := range map[string]string{"null_semantics": c.NullSemantics, "operator": c.Operator, "mode": c.Mode, "role_field": c.RoleField} {
		if v != "" {
			cfg[k] = v
		}
	}
	if len(c.ContainerRoles) > 0 {
		cfg["container_roles"] = c.ContainerRoles
	}
	if len(c.LeafRoles) > 0 {
		cfg["leaf_roles"] = c.LeafRoles
	}
	if c.MaxTraversalNodes > 0 {
		cfg["max_traversal_nodes"] = c.MaxTraversalNodes
	}
	if c.MaxWitnessHops > 0 {
		cfg["max_witness_hops"] = c.MaxWitnessHops
	}
	cfgJSON, err := json.Marshal(cfg)
	if err != nil {
		return kernel.ConstraintBindingSpec{}, err
	}
	digestPayload, err := json.Marshal(struct {
		PackID       string   `json:"pack_id"`
		TargetKind   string   `json:"target_kind"`
		ConstraintID string   `json:"constraint_id"`
		Primitive    string   `json:"primitive"`
		Plane        string   `json:"plane"`
		Scope        []string `json:"scope"`
		Target       []string `json:"target"`
		Config       string   `json:"config"`
	}{packID, targetKind, c.ID, c.Primitive, plane, scope, target, string(cfgJSON)})
	if err != nil {
		return kernel.ConstraintBindingSpec{}, err
	}
	sum := sha256.Sum256(digestPayload)
	return kernel.ConstraintBindingSpec{PackID: packID, TargetKind: targetKind, ConstraintID: c.ID, Primitive: c.Primitive, Plane: plane, ScopeFields: scope, TargetFields: target, ConfigJSON: cfgJSON, DefinitionDigest: "sha256:" + hex.EncodeToString(sum[:])}, nil
}

func kindTableNames(packID, kindName string, storageEpoch int64) (string, string) {
	canon := packID + "\x00" + kindName
	body := packID + "_" + camelToSnake(kindName)
	spec := kernel.BuildIdentifier("kind_", canon, body, fmt.Sprintf("_e%d_spec", storageEpoch))
	obs := kernel.BuildIdentifier("kind_", canon, body, fmt.Sprintf("_e%d_obs", storageEpoch))
	return spec, obs
}

func camelToSnake(s string) string {
	runes := []rune(s)
	var b strings.Builder
	for i, r := range runes {
		if unicode.IsUpper(r) && i > 0 {
			prev := runes[i-1]
			var next rune
			if i+1 < len(runes) {
				next = runes[i+1]
			}
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && unicode.IsLower(next)) {
				b.WriteByte('_')
			}
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

func columnTypeMap(cols []kernel.ColumnDef) map[string]string {
	m := make(map[string]string, len(cols))
	for _, c := range cols {
		m[c.Name] = c.SQLType
	}
	return m
}

func hasTypeChange(prev map[string]string, next []kernel.ColumnDef) bool {
	for _, c := range next {
		if oldType, ok := prev[c.Name]; ok && oldType != c.SQLType {
			return true
		}
	}
	return false
}

func diffAddedColumns(prev map[string]string, next []kernel.ColumnDef) []kernel.ColumnDef {
	var added []kernel.ColumnDef
	for _, c := range next {
		if _, ok := prev[c.Name]; !ok {
			added = append(added, c)
		}
	}
	return added
}
