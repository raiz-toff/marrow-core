package cel

import (
	"strings"
	"testing"
)

func hasIssue(issues []GateIssue, code string) bool {
	for _, iss := range issues {
		if iss.Code == code {
			return true
		}
	}
	return false
}

func TestCheckGate_ValidRef(t *testing.T) {
	ev, err := NewEvaluator()
	if err != nil {
		t.Fatal(err)
	}
	expr := `self.intended.u_span.lower >= 1 && self.intended.u_span.upper <= ref(self.intended.rack_id).intended.u_height + 1`
	analysis, issues := ev.CheckGate(expr, 2000)
	if len(issues) > 0 {
		t.Fatalf("unexpected issues: %+v", issues)
	}
	if !analysis.UsesExternalRefs || len(analysis.RefCalls) != 1 {
		t.Fatalf("expected 1 ref call, got %+v", analysis)
	}
	rc := analysis.RefCalls[0]
	if rc.JoinField != "rack_id" || rc.AccessedField != "u_height" {
		t.Fatalf("unexpected ref extraction: %+v", rc)
	}
	if analysis.MaxCost == 0 || analysis.MaxCost > 2000 {
		t.Fatalf("unexpected max cost: %d", analysis.MaxCost)
	}
}

func TestCheckGate_ValidIncomingSum(t *testing.T) {
	ev, err := NewEvaluator()
	if err != nil {
		t.Fatal(err)
	}
	expr := `sum(incoming(self.intended.id, "uplink", 64).map(e, int(e.intended.bw))) <= 10000`
	analysis, issues := ev.CheckGate(expr, 5000)
	if len(issues) > 0 {
		t.Fatalf("unexpected issues: %+v", issues)
	}
	if len(analysis.RelCalls) != 1 || analysis.RelCalls[0].Direction != "incoming" || analysis.RelCalls[0].RelKind != "uplink" || analysis.RelCalls[0].Cap != 64 {
		t.Fatalf("unexpected rel calls: %+v", analysis.RelCalls)
	}
}

func TestCheckGate_RejectsViolations(t *testing.T) {
	ev, err := NewEvaluator()
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		expr     string
		maxCost  uint64
		wantCode string
	}{
		{
			name:     "expression_too_large",
			expr:     strings.Repeat("true && ", 600) + "true",
			maxCost:  1000,
			wantCode: "CEL_EXPRESSION_TOO_LARGE",
		},
		{
			name:     "non_bool_result",
			expr:     `1 + 2`,
			maxCost:  100,
			wantCode: "CEL_NON_BOOL_RESULT",
		},
		{
			name:     "too_many_ref_calls",
			expr:     `ref("a").x == 1 && ref("b").x == 1 && ref("c").x == 1 && ref("d").x == 1 && ref("e").x == 1 && ref("f").x == 1 && ref("g").x == 1 && ref("h").x == 1 && ref("i").x == 1`,
			maxCost:  5000,
			wantCode: "CONSTRAINT_BUDGET_EXCEEDED",
		},
		{
			name:     "non_literal_cap",
			expr:     `size(incoming(self.intended.id, "uplink", int(self.intended.lim))) <= 10`,
			maxCost:  5000,
			wantCode: "CONSTRAINT_BUDGET_EXCEEDED",
		},
		{
			name:     "cap_over_500",
			expr:     `size(outgoing(self.intended.id, "uplink", 501)) <= 10`,
			maxCost:  10000,
			wantCode: "CONSTRAINT_BUDGET_EXCEEDED",
		},
		{
			name:     "nested_comprehension_over_10000",
			expr:     `incoming(self.intended.id, "uplink", 200).all(a, outgoing(self.intended.id, "uplink", 200).all(b, a != b))`,
			maxCost:  10000,
			wantCode: "CONSTRAINT_BUDGET_EXCEEDED",
		},
		{
			name:     "max_cost_over_limit",
			expr:     `true`,
			maxCost:  10001,
			wantCode: "CONSTRAINT_BUDGET_EXCEEDED",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, issues := ev.CheckGate(tc.expr, tc.maxCost)
			if !hasIssue(issues, tc.wantCode) {
				t.Fatalf("expected %s, got %+v", tc.wantCode, issues)
			}
		})
	}
}
