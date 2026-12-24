package cel

import (
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/cost"
	"cel.dev/cel-go/common/types"
)

const (
	// MaxGateCostUnits is the hard compile-time cost ceiling for CEL gates.
	MaxGateCostUnits uint64 = 10000

	maxExpressionBytes = 4096
	maxRefCalls        = 8
	maxRelCap          = 500
	maxSumFanIn        = 500
	refCallCost        = 50
	relRowCost         = 10
	defaultFieldMaxSz  = 64
)

type gateCostEstimator struct{}

func (gateCostEstimator) EstimateSize(element cost.AstNode) *cost.SizeEstimate {
	path := element.Path()
	if len(path) == 0 || path[0] != "self" {
		return nil
	}
	t := element.Type()
	if t == nil {
		return nil
	}
	if t.Kind() == types.ListKind {
		sz := cost.RangedSizeEstimate(0, maxSumFanIn)
		return &sz
	}
	sz := cost.RangedSizeEstimate(0, defaultFieldMaxSz)
	return &sz
}

func (g gateCostEstimator) EstimateCallCost(function, _ string, _ *cost.AstNode, args []cost.AstNode) *cost.CallEstimate {
	switch function {
	case "ref":
		sz := cost.MapSizeEstimate(
			cost.RangedSizeEstimate(0, defaultFieldMaxSz),
			cost.RangedSizeEstimate(0, 32),
			cost.RangedSizeEstimate(0, defaultFieldMaxSz),
		)
		return cost.NewCallEstimate(cost.FixedCostEstimate(refCallCost), &sz)

	case "incoming", "outgoing":
		if len(args) != 3 {
			u := cost.UnknownCostEstimate()
			return cost.NewCallEstimate(u, nil)
		}
		capVal, ok := literalInt(args[2].Expr())
		if !ok || capVal < 1 || capVal > maxRelCap {
			u := cost.UnknownCostEstimate()
			return cost.NewCallEstimate(u, nil)
		}
		c := uint64(capVal)
		sz := cost.ListSizeEstimate(
			cost.RangedSizeEstimate(0, c),
			cost.RangedSizeEstimate(0, 16),
		)
		return cost.NewListCallEstimate(cost.RangedCostEstimate(0, c*relRowCost), sz)

	case "sum":
		if len(args) != 1 {
			u := cost.UnknownCostEstimate()
			return cost.NewCallEstimate(u, nil)
		}
		sz := args[0].ComputedSize()
		if sz == nil {
			sz = g.EstimateSize(args[0])
		}
		if sz == nil || sz.IsUnknown() || sz.Max > maxSumFanIn {
			u := cost.UnknownCostEstimate()
			return cost.NewCallEstimate(u, nil)
		}
		return cost.NewCallEstimate(cost.RangedCostEstimate(0, sz.Max), nil)

	default:
		return nil
	}
}

func literalString(expr ast.Expr) (string, bool) {
	if expr == nil || expr.Kind() != ast.LiteralKind {
		return "", false
	}
	v := expr.AsLiteral()
	if v == nil || v.Type() != types.StringType {
		return "", false
	}
	s, ok := v.Value().(string)
	return s, ok
}

func literalInt(expr ast.Expr) (int64, bool) {
	if expr == nil || expr.Kind() != ast.LiteralKind {
		return 0, false
	}
	v := expr.AsLiteral()
	if v == nil || v.Type() != types.IntType {
		return 0, false
	}
	n, ok := v.Value().(int64)
	return n, ok
}
