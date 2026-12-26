package schema

import "crypto/ed25519"

// Diagnostic matches the contributor-governance JSON diagnostic envelope.
type Diagnostic struct {
	Severity       string         `json:"severity"`
	Code           string         `json:"code"`
	Path           string         `json:"path"`
	ConstraintKind string         `json:"constraint_kind"`
	Message        string         `json:"message"`
	Witness        map[string]any `json:"witness,omitempty"`
	FixHint        string         `json:"fix_hint"`
	Retryable      bool           `json:"retryable"`
}

// LintReport is the JSON output envelope emitted by LintPath.
type LintReport struct {
	Tool        string       `json:"tool"`
	Status      string       `json:"status"`
	ElapsedMs   int64        `json:"elapsed_ms"`
	Diagnostics []Diagnostic `json:"diagnostics"`
}

// LintOptions configures optional cryptographic verification during linting.
type LintOptions struct {
	PubKeys        map[string]ed25519.PublicKey
	RequirePubKeys bool
}

type signatureSpec struct {
	Alg    string `yaml:"alg" json:"alg"`
	KeyID  string `yaml:"key_id" json:"key_id"`
	Digest string `yaml:"digest" json:"digest"`
	Sig    string `yaml:"sig" json:"sig"`
}

type depSpec struct {
	ID           string `yaml:"id"`
	VersionRange string `yaml:"version_range"`
}

type packManifest struct {
	APIVersion     string           `yaml:"api_version"`
	ID             string           `yaml:"id"`
	Version        string           `yaml:"version"`
	KernelAPIRange string           `yaml:"kernel_api_range"`
	Signature      *signatureSpec   `yaml:"signature"`
	Dependencies   []depSpec        `yaml:"dependencies"`
	SchemaKinds    []schemaKindSpec `yaml:"schema_kinds"`
	RelationKinds  []relKindSpec    `yaml:"relation_kinds"`
	Blueprints     []blueprintSpec  `yaml:"blueprints"`
	Extensions     *extensionsSpec  `yaml:"extensions"`
}

type schemaKindSpec struct {
	Name        string               `yaml:"name"`
	Fields      map[string]fieldSpec `yaml:"fields"`
	Constraints []constraintSpec     `yaml:"constraints"`
	UIHints     *uiHintsSpec         `yaml:"ui_hints"`
}

type fieldSpec struct {
	Type                string            `yaml:"type"`
	Plane               string            `yaml:"plane"`
	Sensitivity         string            `yaml:"sensitivity" json:"sensitivity,omitempty"`
	FieldOwner          string            `yaml:"field_owner"`
	Owners              map[string]string `yaml:"owners"`
	Required            bool              `yaml:"required"`
	Default             any               `yaml:"default"`
	Values              []string          `yaml:"values"`
	TargetKind          string            `yaml:"target_kind"`
	Bounds              string            `yaml:"bounds"`
	Family              string            `yaml:"family"`
	MaxLen              int               `yaml:"max_len"`
	Schemes             []string          `yaml:"schemes"`
	IntendedConstraints map[string]any    `yaml:"intended_constraints"`
	ObservedConstraint  string            `yaml:"observed_constraint"`
	DriftPolicy         map[string]any    `yaml:"drift_policy"`
}

type uiHintsSpec struct {
	DisplayField  string            `yaml:"display_field"`
	ListColumns   []string          `yaml:"list_columns"`
	FieldSections []fieldSecSpec    `yaml:"field_sections"`
	StatusMapping map[string]string `yaml:"status_mapping"`
	UnitSuffix    map[string]string `yaml:"unit_suffix"`
	DefaultSort   *sortSpec         `yaml:"default_sort"`
}

type fieldSecSpec struct {
	Label  string   `yaml:"label"`
	Fields []string `yaml:"fields"`
}

type sortSpec struct {
	Field string `yaml:"field"`
	Dir   string `yaml:"dir"`
}

type relKindSpec struct {
	Name          string           `yaml:"name"`
	FromKinds     []string         `yaml:"from_kinds"`
	ToKinds       []string         `yaml:"to_kinds"`
	Cardinality   string           `yaml:"cardinality"`
	CascadeDelete string           `yaml:"cascade_delete"`
	Plane         string           `yaml:"plane"`
	Constraints   []constraintSpec `yaml:"constraints"`
}

type constraintSpec struct {
	ID                string   `yaml:"id"`
	Primitive         string   `yaml:"primitive"`
	Enforcement       string   `yaml:"enforcement"`
	Scope             []string `yaml:"scope"`
	Fields            []string `yaml:"fields"`
	Field             string   `yaml:"field"`
	NullSemantics     string   `yaml:"null_semantics"`
	Operator          string   `yaml:"operator"`
	Mode              string   `yaml:"mode"`
	RoleField         string   `yaml:"role_field"`
	ContainerRoles    []string `yaml:"container_roles"`
	LeafRoles         []string `yaml:"leaf_roles"`
	MaxTraversalNodes int      `yaml:"max_traversal_nodes"`
	MaxWitnessHops    int      `yaml:"max_witness_hops"`
}

type blueprintSpec struct {
	ID       string              `yaml:"id"`
	RootKind string              `yaml:"root_kind"`
	Params   map[string]string   `yaml:"params"`
	Emit     []blueprintEmitSpec `yaml:"emit"`
}

type blueprintEmitSpec struct {
	Alias    string               `yaml:"alias"`
	Kind     string               `yaml:"kind"`
	Intended map[string]any       `yaml:"intended"`
	Repeat   *blueprintRepeatSpec `yaml:"repeat"`
}

type blueprintRepeatSpec struct {
	Var  string `yaml:"var"`
	From int    `yaml:"from"`
	To   int    `yaml:"to"`
}

type extensionsSpec struct {
	CelGates []celGateSpec `yaml:"cel_gates"`
}

type celGateSpec struct {
	ID                  string           `yaml:"id"`
	Enforcement         string           `yaml:"enforcement"`
	AppliesToKinds      []string         `yaml:"applies_to_kinds"`
	ReverseDependencies []reverseDepSpec `yaml:"reverse_dependencies"`
	MaxCostUnits        uint64           `yaml:"max_cost_units"`
	Expression          string           `yaml:"expression"`
	Verdict             string           `yaml:"verdict"`
}

type reverseDepSpec struct {
	Kind            string `yaml:"kind"`
	Field           string `yaml:"field"`
	JoinVia         string `yaml:"join_via"`
	MaxAffectedRows int    `yaml:"max_affected_rows"`
}

type migrationBundle struct {
	APIVersion  string          `yaml:"api_version" json:"api_version"`
	PackID      string          `yaml:"pack_id" json:"pack_id"`
	FromVersion string          `yaml:"from_version" json:"from_version"`
	ToVersion   string          `yaml:"to_version" json:"to_version"`
	Signature   *signatureSpec  `yaml:"signature" json:"-"`
	Rules       []migrationRule `yaml:"rules" json:"rules"`
}

type migrationRule struct {
	Target string   `yaml:"target" json:"target"`
	Plane  string   `yaml:"plane,omitempty" json:"plane,omitempty"`
	Op     string   `yaml:"op" json:"op"`
	Value  any      `yaml:"value,omitempty" json:"value,omitempty"`
	Min    *float64 `yaml:"min,omitempty" json:"min,omitempty"`
	Max    *float64 `yaml:"max,omitempty" json:"max,omitempty"`
}

func newError(code, path, kind, msg, hint string, witness map[string]any) Diagnostic {
	return Diagnostic{
		Severity:       "error",
		Code:           code,
		Path:           path,
		ConstraintKind: kind,
		Message:        msg,
		Witness:        witness,
		FixHint:        hint,
		Retryable:      true,
	}
}
