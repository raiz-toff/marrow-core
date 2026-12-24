package cel

import (
	"fmt"
	"math"
	"strings"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/cost"
)

// RefCall describes one static ref(...) lookup extracted from a CEL gate.
type RefCall struct {
	JoinField     string
	AccessedField string
}

// RelCall describes one static incoming(...) or outgoing(...) lookup.
type RelCall struct {
	Direction string
	RelKind   string
	Cap       int64
}

// GateAnalysis holds static cost and reference facts for one CEL gate.
type GateAnalysis struct {
	MaxCost          uint64
	RefCalls         []RefCall
	RelCalls         []RelCall
	UsesExternalRefs bool
}

// GateIssue describes one static CEL validation failure.
type GateIssue struct {
	Code    string
	Message string
	Witness map[string]any
	FixHint string
}

// Evaluator compiles and statically bounds CEL gate expressions.
type Evaluator struct {
	env *cel.Env
}

// NewEvaluator builds a CEL environment with Marrow's bounded host helpers.
func NewEvaluator() (*Evaluator, error) {
	dynMap := cel.MapType(cel.StringType, cel.DynType)
	env, err := cel.NewEnv(
		cel.ParserExpressionSizeLimit(maxExpressionBytes),
		cel.ParserRecursionLimit(maxNestingDepth),
		cel.ExpressionNestingDepthLimit(maxNestingDepth),
		cel.ExpressionNodeLimit(maxExpressionNodes),
		cel.RegexProgramSizeLimit(maxRegexProgramSize),
		cel.Variable("self", dynMap),
		cel.Function("ref",
			cel.Overload("ref_string", []*cel.Type{cel.StringType}, dynMap, cel.LateFunctionBinding()),
		),
		cel.Function("incoming",
			cel.Overload("incoming_string_string_int", []*cel.Type{cel.StringType, cel.StringType, cel.IntType}, cel.ListType(dynMap), cel.LateFunctionBinding()),
		),
		cel.Function("outgoing",
			cel.Overload("outgoing_string_string_int", []*cel.Type{cel.StringType, cel.StringType, cel.IntType}, cel.ListType(dynMap), cel.LateFunctionBinding()),
		),
		cel.Function("sum",
			cel.Overload("sum_list_int", []*cel.Type{cel.ListType(cel.IntType)}, cel.IntType, cel.LateFunctionBinding()),
			cel.Overload("sum_list_double", []*cel.Type{cel.ListType(cel.DoubleType)}, cel.DoubleType, cel.LateFunctionBinding()),
		),
	)
	if err != nil {
		return nil, fmt.Errorf("create CEL env: %w", err)
	}
	return &Evaluator{env: env}, nil
}

// CheckGate validates syntax, result type, reference bounds, and static cost.
func (e *Evaluator) CheckGate(expr string, maxCost uint64) (GateAnalysis, []GateIssue) {
	_, analysis, issues := e.checkGateAST(expr, maxCost)
	return analysis, issues
}

func (e *Evaluator) checkGateAST(expr string, maxCost uint64) (*cel.Ast, GateAnalysis, []GateIssue) {
	var analysis GateAnalysis
	issue := func(code, msg, hint string, w map[string]any) GateIssue {
		return GateIssue{Code: code, Message: msg, Witness: w, FixHint: hint}
	}
	if len(expr) > maxExpressionBytes {
		return nil, analysis, []GateIssue{issue("CEL_EXPRESSION_TOO_LARGE",
			fmt.Sprintf("CEL expression has %d bytes; limit is %d.", len(expr), maxExpressionBytes),
			"Shorten the expression to at most 4096 bytes.", map[string]any{"bytes": len(expr), "max_bytes": maxExpressionBytes})}
	}
	if strings.TrimSpace(expr) == "" {
		return nil, analysis, []GateIssue{issue("CEL_COMPILE_ERROR", "CEL expression must not be empty.", "Provide a boolean CEL expression.", nil)}
	}
	if maxCost == 0 || maxCost > MaxGateCostUnits {
		return nil, analysis, []GateIssue{issue("CONSTRAINT_BUDGET_EXCEEDED",
			fmt.Sprintf("max_cost_units %d is outside 1..%d.", maxCost, MaxGateCostUnits),
			"Set max_cost_units between 1 and 10000.", map[string]any{"max_cost_units": maxCost, "limit": MaxGateCostUnits})}
	}
	compiled, iss := e.env.Compile(expr)
	if iss != nil && iss.Err() != nil {
		return nil, analysis, []GateIssue{issue("CEL_COMPILE_ERROR", fmt.Sprintf("CEL compile failed: %s.", iss.Err().Error()), "Fix expression syntax or argument types.", nil)}
	}
	var issues []GateIssue
	if compiled.OutputType() != cel.BoolType {
		issues = append(issues, issue("CEL_NON_BOOL_RESULT",
			fmt.Sprintf("CEL gate returns %s; expected bool.", compiled.OutputType().String()),
			"Return a boolean predicate.", map[string]any{"output_type": compiled.OutputType().String()}))
	}
	native := compiled.NativeRep()
	walkExprRefs(native.Expr(), nil, &analysis, &issues)
	analysis.UsesExternalRefs = len(analysis.RefCalls) > 0 || len(analysis.RelCalls) > 0
	if len(analysis.RefCalls) > maxRefCalls {
		issues = append(issues, issue("CONSTRAINT_BUDGET_EXCEEDED",
			fmt.Sprintf("CEL gate calls ref() %d times; limit is %d.", len(analysis.RefCalls), maxRefCalls),
			"Reduce ref() calls to at most 8.", map[string]any{"ref_calls": len(analysis.RefCalls), "max_ref_calls": maxRefCalls}))
	}
	est, err := cost.Cost(native, gateCostEstimator{}, cost.PresenceTestHasCost(true))
	if err != nil {
		return nil, analysis, append(issues, issue("CEL_COMPILE_ERROR", fmt.Sprintf("Static cost check failed: %s.", err.Error()), "Simplify the expression.", nil))
	}
	analysis.MaxCost = est.Max
	if est.IsUnknown() || est.Max == math.MaxUint64 || est.Max > maxCost {
		var w any = est.Max
		if est.IsUnknown() || est.Max == math.MaxUint64 {
			w = "unbounded"
		}
		issues = append(issues, issue("CONSTRAINT_BUDGET_EXCEEDED",
			fmt.Sprintf("Estimated static cost exceeds max_cost_units %d.", maxCost),
			"Lower cap arguments or remove nested comprehensions.", map[string]any{"max_cost_units": maxCost, "estimated_max_cost": w}))
	}
	return compiled, analysis, issues
}

func walkExprRefs(expr ast.Expr, parents []ast.Expr, analysis *GateAnalysis, issues *[]GateIssue) {
	if expr == nil {
		return
	}
	nextParents := append(parents, expr)
	switch expr.Kind() {
	case ast.CallKind:
		call := expr.AsCall()
		fn := call.FunctionName()
		args := call.Args()
		if !call.IsMemberFunction() {
			switch fn {
			case "ref":
				rc := RefCall{}
				if len(args) == 1 {
					rc.JoinField = extractSelfField(args[0])
				}
				rc.AccessedField = extractRefAccessedField(parents)
				analysis.RefCalls = append(analysis.RefCalls, rc)
			case "incoming", "outgoing":
				if len(args) == 3 {
					relKind, okStr := literalString(args[1])
					capVal, okInt := literalInt(args[2])
					if !okStr || relKind == "" {
						*issues = append(*issues, GateIssue{
							Code:    "CONSTRAINT_BUDGET_EXCEEDED",
							Message: fmt.Sprintf("%s() requires a string literal relation kind.", fn),
							FixHint: "Pass a constant relation kind name as argument 2.",
						})
					}
					if !okInt || capVal < 1 || capVal > maxRelCap {
						*issues = append(*issues, GateIssue{
							Code:    "CONSTRAINT_BUDGET_EXCEEDED",
							Message: fmt.Sprintf("%s() requires a literal cap in 1..%d.", fn, maxRelCap),
							Witness: map[string]any{"helper": fn, "max_cap": maxRelCap},
							FixHint: "Pass an integer literal between 1 and 500 as argument 3.",
						})
					}
					analysis.RelCalls = append(analysis.RelCalls, RelCall{
						Direction: fn,
						RelKind:   relKind,
						Cap:       capVal,
					})
				}
			}
		}
		if call.Target() != nil {
			walkExprRefs(call.Target(), nextParents, analysis, issues)
		}
		for _, a := range args {
			walkExprRefs(a, nextParents, analysis, issues)
		}

	case ast.SelectKind:
		walkExprRefs(expr.AsSelect().Operand(), nextParents, analysis, issues)

	case ast.ListKind:
		for _, elem := range expr.AsList().Elements() {
			walkExprRefs(elem, nextParents, analysis, issues)
		}

	case ast.MapKind:
		for _, entry := range expr.AsMap().Entries() {
			me := entry.AsMapEntry()
			walkExprRefs(me.Key(), nextParents, analysis, issues)
			walkExprRefs(me.Value(), nextParents, analysis, issues)
		}

	case ast.StructKind:
		for _, field := range expr.AsStruct().Fields() {
			walkExprRefs(field.AsStructField().Value(), nextParents, analysis, issues)
		}

	case ast.ComprehensionKind:
		comp := expr.AsComprehension()
		walkExprRefs(comp.IterRange(), nextParents, analysis, issues)
		walkExprRefs(comp.AccuInit(), nextParents, analysis, issues)
		walkExprRefs(comp.LoopCondition(), nextParents, analysis, issues)
		walkExprRefs(comp.LoopStep(), nextParents, analysis, issues)
		walkExprRefs(comp.Result(), nextParents, analysis, issues)
	}
}

// extractSelfField matches self.<plane>.<field> and returns <field>.
func extractSelfField(expr ast.Expr) string {
	if expr == nil || expr.Kind() != ast.SelectKind {
		return ""
	}
	fieldSel := expr.AsSelect()
	if fieldSel.Operand() == nil || fieldSel.Operand().Kind() != ast.SelectKind {
		return ""
	}
	planeSel := fieldSel.Operand().AsSelect()
	plane := planeSel.FieldName()
	if plane != "intended" && plane != "observed" {
		return ""
	}
	if planeSel.Operand() == nil || planeSel.Operand().Kind() != ast.IdentKind {
		return ""
	}
	if planeSel.Operand().AsIdent() != "self" {
		return ""
	}
	return fieldSel.FieldName()
}

// extractRefAccessedField matches ref(...).<plane>.<field> from parent select nodes.
func extractRefAccessedField(parents []ast.Expr) string {
	n := len(parents)
	if n < 2 {
		return ""
	}
	p1 := parents[n-1]
	p2 := parents[n-2]
	if p1.Kind() != ast.SelectKind || p2.Kind() != ast.SelectKind {
		return ""
	}
	plane := p1.AsSelect().FieldName()
	if plane != "intended" && plane != "observed" {
		return ""
	}
	return p2.AsSelect().FieldName()
}
