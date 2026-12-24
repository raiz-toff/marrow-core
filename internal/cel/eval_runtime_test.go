package cel

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"cel.dev/cel-go/cel"
)

func mustEvaluator(t *testing.T) *Evaluator {
	t.Helper()
	ev, err := NewEvaluator()
	if err != nil {
		t.Fatalf("NewEvaluator: %v", err)
	}
	return ev
}

func TestEvalGate_HappyPathSelfRefNeighborsSum(t *testing.T) {
	ev := mustEvaluator(t)
	self := map[string]any{
		"intended": map[string]any{
			"id":        "node-1",
			"target_id": "parent-1",
			"capacity":  int64(100),
		},
	}
	host := HostBindings{
		ResolveRef: func(_ context.Context, entityID string) (map[string]any, bool, error) {
			if entityID != "parent-1" {
				return nil, false, nil
			}
			return map[string]any{
				"intended": map[string]any{"max_capacity": int64(200)},
			}, true, nil
		},
		ResolveNeighbors: func(_ context.Context, entityID, direction, relKind string, limit int) ([]map[string]any, error) {
			if entityID != "node-1" || relKind != "link" || limit < 1 || limit > 500 {
				return nil, fmt.Errorf("unexpected args: %s %s %s %d", entityID, direction, relKind, limit)
			}
			if direction == "incoming" {
				return []map[string]any{
					{"intended": map[string]any{"weight": int64(40), "ratio": 1.25}},
					{"intended": map[string]any{"weight": int64(60), "ratio": 2.75}},
				}, nil
			}
			return []map[string]any{
				{"intended": map[string]any{"weight": int64(25)}},
			}, nil
		},
	}

	expr := `self.intended.capacity <= ref(self.intended.target_id).intended.max_capacity && ` +
		`sum(incoming(self.intended.id, "link", 16).map(e, int(e.intended.weight))) == 100 && ` +
		`sum(incoming(self.intended.id, "link", 16).map(e, double(e.intended.ratio))) == 4.0 && ` +
		`sum(outgoing(self.intended.id, "link", 8).map(e, int(e.intended.weight))) == 25`

	out := ev.EvalGate(context.Background(), expr, 5000, self, host)
	if !out.Allowed || out.ErrorCode != "" {
		t.Fatalf("expected Allowed=true with no error, got %+v", out)
	}
	if out.CostUsed == 0 {
		t.Fatalf("expected non-zero CostUsed, got %+v", out)
	}
}

func TestEvalGate_FalsePredicateDenies(t *testing.T) {
	ev := mustEvaluator(t)
	out := ev.EvalGate(context.Background(), `self.intended.x > 10`, 100, map[string]any{
		"intended": map[string]any{"x": int64(5)},
	}, HostBindings{})
	if out.Allowed || out.ErrorCode != "" {
		t.Fatalf("expected Allowed=false with empty error code, got %+v", out)
	}
}

func TestEvalGate_TimeoutCancelsComprehension(t *testing.T) {
	ev := mustEvaluator(t)
	items := make([]int64, 500)
	for i := range items {
		items[i] = int64(i)
	}
	self := map[string]any{"items": items}
	expr := `self.items.all(x, x >= 0)`

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out := ev.EvalGate(ctx, expr, 10000, self, HostBindings{})
	if out.Allowed || out.ErrorCode != "CEL_EVAL_TIMEOUT" {
		t.Fatalf("expected CEL_EVAL_TIMEOUT on canceled ctx, got %+v", out)
	}

	out = ev.EvalGate(context.Background(), expr, 10000, self, HostBindings{
		EvalTimeout: 1 * time.Nanosecond,
	})
	if out.Allowed || out.ErrorCode != "CEL_EVAL_TIMEOUT" {
		t.Fatalf("expected CEL_EVAL_TIMEOUT on expired EvalTimeout, got %+v", out)
	}
}

func TestEvalGate_RuntimeCostOverflow(t *testing.T) {
	ev := mustEvaluator(t)
	items := make([]int64, 400)
	for i := range items {
		items[i] = int64(i)
	}
	self := map[string]any{"items": items}
	out := ev.EvalGate(context.Background(), `self.items.all(x, x >= 0)`, 500, self, HostBindings{})
	if out.Allowed || out.ErrorCode != "CONSTRAINT_BUDGET_EXCEEDED" {
		t.Fatalf("expected CONSTRAINT_BUDGET_EXCEEDED, got %+v", out)
	}
}

func TestEvalGate_RefLimitEnforcedBeforeNinthCallback(t *testing.T) {
	ev := mustEvaluator(t)
	calls := 0
	host := HostBindings{
		ResolveRef: func(_ context.Context, _ string) (map[string]any, bool, error) {
			calls++
			return map[string]any{"ok": true}, true, nil
		},
	}
	ids := []string{"e1", "e2", "e3", "e4", "e5", "e6", "e7", "e8", "e9", "e10"}
	out := ev.EvalGate(context.Background(), `self.ids.all(id, ref(id).ok == true)`, 10000, map[string]any{"ids": ids}, host)
	if out.Allowed || out.ErrorCode != "CONSTRAINT_BUDGET_EXCEEDED" {
		t.Fatalf("expected CONSTRAINT_BUDGET_EXCEEDED, got %+v", out)
	}
	if calls != maxRefCalls {
		t.Fatalf("expected host callback to stop at %d calls, got %d", maxRefCalls, calls)
	}
}

func TestEvalGate_NeighborCapEnforcedBeforeCallback(t *testing.T) {
	ev := mustEvaluator(t)
	for _, tc := range []struct {
		name string
		expr string
	}{
		{"incoming_over_500", `size(incoming("n1", "link", 501)) >= 0`},
		{"outgoing_zero", `size(outgoing("n1", "link", 0)) >= 0`},
		{"outgoing_negative", `size(outgoing("n1", "link", -1)) >= 0`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			host := HostBindings{
				ResolveNeighbors: func(_ context.Context, _, _, _ string, _ int) ([]map[string]any, error) {
					called = true
					return nil, nil
				},
			}
			out := ev.EvalGate(context.Background(), tc.expr, 10000, nil, host)
			if out.Allowed || out.ErrorCode != "CONSTRAINT_BUDGET_EXCEEDED" {
				t.Fatalf("expected CONSTRAINT_BUDGET_EXCEEDED, got %+v", out)
			}
			if called {
				t.Fatal("host ResolveNeighbors must not be invoked on invalid cap")
			}
		})
	}
	// Also test the late-bound closure guard directly in case static check is bypassed.
	calls := 0
	var refCalls int
	funcs := buildLateBindings(context.Background(), HostBindings{
		ResolveNeighbors: func(_ context.Context, _, _, _ string, _ int) ([]map[string]any, error) {
			calls++
			return nil, nil
		},
	}, &refCalls)
	ast, iss := ev.env.Compile(`size(incoming("n1", "link", 501)) >= 0`)
	if iss != nil && iss.Err() != nil {
		t.Fatalf("compile: %v", iss.Err())
	}
	prog, err := ev.env.Program(ast)
	if err != nil {
		t.Fatalf("program: %v", err)
	}
	vars, err := cel.FunctionVars(map[string]any{"self": map[string]any{}}, funcs)
	if err != nil {
		t.Fatalf("vars: %v", err)
	}
	if _, _, err := prog.Eval(vars); err == nil {
		t.Fatal("expected late-bound cap error")
	}
	if calls != 0 {
		t.Fatalf("expected 0 callbacks on cap violation, got %d", calls)
	}
}

func TestEvalGate_NilMissingAndErrorCallbacksFailClosed(t *testing.T) {
	ev := mustEvaluator(t)
	tests := []struct {
		name string
		expr string
		host HostBindings
	}{
		{"nil_ref_cb", `ref("a").ok == true`, HostBindings{}},
		{"missing_ref", `ref("a").ok == true`, HostBindings{
			ResolveRef: func(_ context.Context, _ string) (map[string]any, bool, error) {
				return nil, false, nil
			},
		}},
		{"ref_error", `ref("a").ok == true`, HostBindings{
			ResolveRef: func(_ context.Context, _ string) (map[string]any, bool, error) {
				return nil, false, errors.New("boom")
			},
		}},
		{"nil_neighbor_cb", `size(incoming("a", "link", 4)) == 0`, HostBindings{}},
		{"neighbor_error", `size(outgoing("a", "link", 4)) == 0`, HostBindings{
			ResolveNeighbors: func(_ context.Context, _, _, _ string, _ int) ([]map[string]any, error) {
				return nil, errors.New("boom")
			},
		}},
		{"neighbor_exceeds_limit", `size(incoming("a", "link", 1)) == 0`, HostBindings{
			ResolveNeighbors: func(_ context.Context, _, _, _ string, _ int) ([]map[string]any, error) {
				return []map[string]any{{"id": "1"}, {"id": "2"}}, nil
			},
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out := ev.EvalGate(context.Background(), tc.expr, 2000, nil, tc.host)
			if out.Allowed || out.ErrorCode == "" {
				t.Fatalf("expected fail-closed error, got %+v", out)
			}
		})
	}
}

func TestEvalGate_RegexNestingAndNodeLimits(t *testing.T) {
	ev := mustEvaluator(t)

	// Huge regex exceeding maxRegexProgramSize (512).
	bigRegex := strings.Repeat("a?", 300) + strings.Repeat("a", 300)
	out := ev.EvalGate(context.Background(), fmt.Sprintf(`"aaa".matches(%q)`, bigRegex), 1000, nil, HostBindings{})
	if out.Allowed || out.ErrorCode != "CEL_COMPILE_ERROR" || !strings.Contains(out.Message, "regex program size") {
		t.Fatalf("expected regex limit CEL_COMPILE_ERROR, got %+v", out)
	}

	// Nesting depth exceeding maxNestingDepth (64).
	deep := strings.Repeat("(", 70) + "true" + strings.Repeat(")", 70)
	out = ev.EvalGate(context.Background(), deep, 1000, nil, HostBindings{})
	if out.Allowed || out.ErrorCode != "CEL_COMPILE_ERROR" || !strings.Contains(out.Message, "recursion") {
		t.Fatalf("expected nesting limit CEL_COMPILE_ERROR, got %+v", out)
	}

	// Expression node count exceeding maxExpressionNodes (1024), kept shallow.
	manyNodes := "size([" + strings.Repeat("1,", 1050) + "1]) > 0"
	out = ev.EvalGate(context.Background(), manyNodes, 10000, nil, HostBindings{})
	if out.Allowed || out.ErrorCode != "CEL_COMPILE_ERROR" || !strings.Contains(out.Message, "expression node count") {
		t.Fatalf("expected node limit CEL_COMPILE_ERROR, got %+v", out)
	}
}

func TestEvalGate_EmptyNeighborChargesBaseCost(t *testing.T) {
	ev := mustEvaluator(t)
	host := HostBindings{
		ResolveNeighbors: func(_ context.Context, _, _, _ string, _ int) ([]map[string]any, error) {
			return []map[string]any{}, nil
		},
	}
	for _, expr := range []string{`size(incoming("n1", "link", 4)) == 0`, `size(outgoing("n1", "link", 4)) == 0`} {
		out := ev.EvalGate(context.Background(), expr, 1000, nil, host)
		if !out.Allowed || out.ErrorCode != "" || out.CostUsed < relRowCost {
			t.Fatalf("expr %q: expected Allowed=true and CostUsed>=%d, got %+v", expr, relRowCost, out)
		}
	}
}
