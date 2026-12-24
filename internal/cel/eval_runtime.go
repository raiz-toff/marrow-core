package cel

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
	"cel.dev/cel-go/interpreter"
)

const (
	defaultEvalTimeout     = 50 * time.Millisecond
	evalInterruptCheckFreq = uint(64)
	maxEvalMemoryElements  = uint32(1 << 16)
	maxRegexProgramSize    = 512
	maxNestingDepth        = 64
	maxExpressionNodes     = 1024
)

// HostBindings provides scoped runtime resolvers and timeout for CEL gate evaluation.
type HostBindings struct {
	ResolveRef       func(ctx context.Context, entityID string) (map[string]any, bool, error)
	ResolveNeighbors func(ctx context.Context, entityID, direction, relKind string, limit int) ([]map[string]any, error)
	EvalTimeout      time.Duration
}

// EvalOutcome captures the fail-closed result of evaluating one CEL gate.
type EvalOutcome struct {
	Allowed   bool
	CostUsed  uint64
	ErrorCode string
	Message   string
	FixHint   string
	Witness   map[string]any
}

type runtimeCostEstimator struct{}

func (runtimeCostEstimator) CallCost(function, _ string, args []ref.Val, result ref.Val) *uint64 {
	var c uint64
	switch function {
	case "ref":
		c = refCallCost
	case "incoming", "outgoing":
		c = relRowCost
		if sz, ok := result.(traits.Sizer); ok {
			if n, ok := sz.Size().(types.Int); ok && n > 0 {
				c = uint64(n) * relRowCost
			}
		}
	case "sum":
		if len(args) != 1 {
			return nil
		}
		if sz, ok := args[0].(traits.Sizer); ok {
			if n, ok := sz.Size().(types.Int); ok && n >= 0 {
				c = uint64(n)
				return &c
			}
		}
		return nil
	default:
		return nil
	}
	return &c
}

func failOutcome(costUsed uint64, code, msg, hint string, witness map[string]any) EvalOutcome {
	return EvalOutcome{CostUsed: costUsed, ErrorCode: code, Message: msg, FixHint: hint, Witness: witness}
}

// EvalGate statically checks, compiles, and evaluates one CEL gate with fail-closed bounds.
func (e *Evaluator) EvalGate(ctx context.Context, expr string, maxCost uint64, self map[string]any, host HostBindings) EvalOutcome {
	ast, _, issues := e.checkGateAST(expr, maxCost)
	if len(issues) > 0 {
		iss := issues[0]
		return failOutcome(0, iss.Code, iss.Message, iss.FixHint, iss.Witness)
	}
	prog, err := e.env.Program(
		ast,
		cel.EvalOptions(cel.OptOptimize, cel.OptTrackCost),
		cel.CostLimit(maxCost),
		cel.CostTracking(runtimeCostEstimator{}),
		cel.InterruptCheckFrequency(evalInterruptCheckFreq),
		cel.MemoryLimit(maxEvalMemoryElements),
	)
	if err != nil {
		return failOutcome(0, "CEL_COMPILE_ERROR", fmt.Sprintf("CEL program build failed: %s.", err.Error()), "Simplify the expression or fix host helper usage.", nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := host.EvalTimeout
	if timeout <= 0 {
		timeout = defaultEvalTimeout
	}
	evalCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if self == nil {
		self = map[string]any{}
	}
	var refCalls int
	vars, err := cel.FunctionVars(map[string]any{"self": self}, buildLateBindings(evalCtx, host, &refCalls))
	if err != nil {
		return failOutcome(0, "CEL_EVAL_ERROR", fmt.Sprintf("CEL binding setup failed: %s.", err.Error()), "Verify host binding configuration.", nil)
	}
	val, details, err := prog.ContextEval(evalCtx, vars)
	var costUsed uint64
	if details != nil && details.ActualCost() != nil {
		costUsed = *details.ActualCost()
	}
	if err != nil {
		return classifyEvalError(evalCtx, err, costUsed, maxCost, refCalls)
	}
	if types.IsError(val) {
		return classifyEvalError(evalCtx, val.(*types.Err), costUsed, maxCost, refCalls)
	}
	if allowed, ok := val.(types.Bool); ok {
		return EvalOutcome{Allowed: bool(allowed), CostUsed: costUsed}
	}
	return failOutcome(costUsed, "CEL_NON_BOOL_RESULT", fmt.Sprintf("CEL gate evaluated to %T; expected bool.", val), "Return a boolean predicate.", nil)
}

func relBinding(ctx context.Context, host HostBindings, dir string) cel.LateBoundFunction {
	return func(_ string, args ...ref.Val) ref.Val {
		if len(args) != 3 {
			return types.NewErr("%s() expects 3 arguments", dir)
		}
		id, ok1 := args[0].(types.String)
		kind, ok2 := args[1].(types.String)
		lim, ok3 := args[2].(types.Int)
		if !ok1 || !ok2 || !ok3 {
			return types.NewErr("%s() argument types must be (string, string, int)", dir)
		}
		if lim < 1 || int64(lim) > maxRelCap {
			return types.NewErr("%s() limit %d outside 1..%d", dir, lim, maxRelCap)
		}
		if host.ResolveNeighbors == nil {
			return types.NewErr("%s() host binding is nil", dir)
		}
		if err := ctx.Err(); err != nil {
			return types.NewErr("operation interrupted: %v", err)
		}
		rows, err := host.ResolveNeighbors(ctx, string(id), dir, string(kind), int(lim))
		if err != nil {
			return types.NewErr("%s(%q, %q) failed: %v", dir, id, kind, err)
		}
		if len(rows) > int(lim) {
			return types.NewErr("%s() returned %d rows, exceeding limit %d", dir, len(rows), lim)
		}
		if rows == nil {
			rows = []map[string]any{}
		}
		return types.DefaultTypeAdapter.NativeToValue(rows)
	}
}

func buildLateBindings(ctx context.Context, host HostBindings, refCalls *int) map[string]cel.LateBoundFunction {
	return map[string]cel.LateBoundFunction{
		"ref": func(_ string, args ...ref.Val) ref.Val {
			if len(args) != 1 {
				return types.NewErr("ref() expects 1 argument")
			}
			if *refCalls >= maxRefCalls {
				return types.NewErr("ref() call limit exceeded: max %d", maxRefCalls)
			}
			*refCalls++
			if host.ResolveRef == nil {
				return types.NewErr("ref() host binding is nil")
			}
			if err := ctx.Err(); err != nil {
				return types.NewErr("operation interrupted: %v", err)
			}
			id, ok := args[0].(types.String)
			if !ok {
				return types.NewErr("ref() expects string entity ID")
			}
			row, found, err := host.ResolveRef(ctx, string(id))
			if err != nil {
				return types.NewErr("ref(%q) failed: %v", id, err)
			}
			if !found {
				return types.NewErr("ref(%q) not found", id)
			}
			if row == nil {
				row = map[string]any{}
			}
			return types.DefaultTypeAdapter.NativeToValue(row)
		},
		"incoming": relBinding(ctx, host, "incoming"),
		"outgoing": relBinding(ctx, host, "outgoing"),
		"sum":      evalSum,
	}
}

func evalSum(overloadID string, args ...ref.Val) ref.Val {
	if len(args) != 1 {
		return types.NewErr("sum() expects 1 list argument")
	}
	list, ok := args[0].(traits.Lister)
	if !ok {
		return types.NewErr("sum() expects a list argument")
	}
	it := list.Iterator()
	switch overloadID {
	case "sum_list_int":
		var total int64
		for it.HasNext() == types.True {
			v, ok := it.Next().(types.Int)
			if !ok {
				return types.NewErr("sum() list element must be int")
			}
			n := int64(v)
			if (n > 0 && total > math.MaxInt64-n) || (n < 0 && total < math.MinInt64-n) {
				return types.NewErr("sum() int64 overflow")
			}
			total += n
		}
		return types.Int(total)
	case "sum_list_double":
		var total float64
		for it.HasNext() == types.True {
			v, ok := it.Next().(types.Double)
			if !ok {
				return types.NewErr("sum() list element must be double")
			}
			total += float64(v)
		}
		return types.Double(total)
	default:
		return types.NewErr("unsupported sum overload %q", overloadID)
	}
}

func classifyEvalError(ctx context.Context, err error, costUsed, maxCost uint64, refCalls int) EvalOutcome {
	msg := err.Error()
	var cancelErr interpreter.EvalCancelledError
	if errors.As(err, &cancelErr) {
		switch cancelErr.Cause {
		case interpreter.CostLimitExceeded:
			return failOutcome(costUsed, "CONSTRAINT_BUDGET_EXCEEDED", fmt.Sprintf("CEL runtime cost exceeded max_cost_units %d.", maxCost), "Reduce comprehension fan-in or host helper calls.", map[string]any{"max_cost_units": maxCost, "cost_used": costUsed})
		case interpreter.MemoryLimitExceeded:
			return failOutcome(costUsed, "CONSTRAINT_BUDGET_EXCEEDED", "CEL runtime memory limit exceeded.", "Lower cap arguments or reduce intermediate list sizes.", map[string]any{"memory_limit": maxEvalMemoryElements})
		case interpreter.ContextCancelled:
			return failOutcome(costUsed, "CEL_EVAL_TIMEOUT", "CEL evaluation cancelled or timed out.", "Simplify the expression or reduce comprehension work.", nil)
		}
	}
	switch {
	case ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || strings.Contains(msg, "operation interrupted"):
		return failOutcome(costUsed, "CEL_EVAL_TIMEOUT", fmt.Sprintf("CEL evaluation interrupted: %s.", msg), "Simplify the expression or reduce comprehension work.", nil)
	case strings.Contains(msg, "ref() call limit exceeded"):
		return failOutcome(costUsed, "CONSTRAINT_BUDGET_EXCEEDED", fmt.Sprintf("CEL evaluation exceeded runtime ref() limit of %d.", maxRefCalls), "Keep runtime ref() invocations at or below 8.", map[string]any{"ref_calls": refCalls, "max_ref_calls": maxRefCalls})
	case strings.Contains(msg, "actual cost limit exceeded") || strings.Contains(msg, "memory limit exceeded") || strings.Contains(msg, "outside 1.."):
		return failOutcome(costUsed, "CONSTRAINT_BUDGET_EXCEEDED", fmt.Sprintf("CEL budget violation: %s.", msg), "Stay within max_cost_units and relation cap bounds.", map[string]any{"max_cost_units": maxCost, "cost_used": costUsed})
	default:
		return failOutcome(costUsed, "CEL_EVAL_ERROR", fmt.Sprintf("CEL evaluation failed: %s.", msg), "Fix missing fields, type errors, or host resolver failures.", nil)
	}
}
