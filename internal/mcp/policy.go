package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/marrow-nsot/marrow/internal/cel"
	"github.com/marrow-nsot/marrow/internal/kernel"
)

const verdictAllow, verdictRequireHuman, verdictDeny = "ALLOW", "REQUIRE_HUMAN", "DENY"

var validVerdicts = []string{verdictAllow, verdictRequireHuman, verdictDeny}

// PolicyInput holds immutable context passed to PolicyEvaluatorSeam during proposal submission.
type PolicyInput struct {
	PrincipalID, PrincipalType, CapabilityID, ProposalID, TargetSchemaBundleID string
	BranchID, SnapshotSeq                                                      int64
	Mutations                                                                  []kernel.EntityMutation
	ProposedEntities                                                           []map[string]any
}

// PolicyDecision holds the deterministic verdict and audit digest from PolicyEvaluatorSeam.
type PolicyDecision struct {
	Verdict, RuleID, Code, Message, FixHint string
	PolicyEvalDigest                        []byte
	Witness                                 map[string]any
	Retryable                               bool
}

// PolicyEvaluatorSeam evaluates deterministic pre-merge policy gates for agent proposals.
type PolicyEvaluatorSeam interface {
	EvaluatePolicy(ctx context.Context, input PolicyInput) (PolicyDecision, error)
}

// PolicyRule defines one CEL predicate and its verdict action ("ALLOW", "REQUIRE_HUMAN", "DENY").
type PolicyRule struct {
	ID, Expression, Verdict string
	MaxCost                 uint64
}

// CELPolicyEvaluator evaluates PolicyRule lists using the bounded embedded CEL engine.
type CELPolicyEvaluator struct {
	eval    *cel.Evaluator
	store   kernel.KernelStore
	rules   []PolicyRule
	timeout time.Duration
}

var _ PolicyEvaluatorSeam = (*CELPolicyEvaluator)(nil)

// NewCELPolicyEvaluator validates rules and constructs a fail-closed CELPolicyEvaluator.
func NewCELPolicyEvaluator(eval *cel.Evaluator, store kernel.KernelStore, rules []PolicyRule, timeout time.Duration) (*CELPolicyEvaluator, error) {
	if eval == nil {
		return nil, errors.New("cel policy evaluator requires non-nil Evaluator")
	}
	if timeout <= 0 {
		timeout = 50 * time.Millisecond
	}
	copied := make([]PolicyRule, len(rules))
	for i, r := range rules {
		mc := r.MaxCost
		if mc == 0 {
			mc = cel.MaxGateCostUnits
		}
		if strings.TrimSpace(r.ID) == "" || strings.TrimSpace(r.Expression) == "" || !slices.Contains(validVerdicts, r.Verdict) {
			return nil, fmt.Errorf("policy rule[%d] requires valid ID, Expression, and Verdict", i)
		}
		if _, iss := eval.CheckGate(r.Expression, mc); len(iss) > 0 {
			return nil, fmt.Errorf("policy rule %q invalid: %s: %s", r.ID, iss[0].Code, iss[0].Message)
		}
		copied[i] = PolicyRule{ID: r.ID, Expression: r.Expression, Verdict: r.Verdict, MaxCost: mc}
	}
	sort.Slice(copied, func(i, j int) bool { return copied[i].ID < copied[j].ID })
	return &CELPolicyEvaluator{eval: eval, store: store, rules: copied, timeout: timeout}, nil
}

// EvaluatePolicy evaluates all configured CEL rules with fail-closed timeout and panic guards.
func (e *CELPolicyEvaluator) EvaluatePolicy(ctx context.Context, in PolicyInput) (dec PolicyDecision, err error) {
	if e == nil || e.eval == nil {
		return denyDecision(in, nil, "", "POLICY_DENIED", "Policy evaluator is not initialized."), nil
	}
	defer func() {
		if recover() != nil {
			dec, err = denyDecision(in, e.rules, "", "POLICY_DENIED", "Policy evaluation panicked; denied by default."), nil
		}
	}()
	if ctx == nil {
		ctx = context.Background()
	}
	evalCtx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	host, entities := e.buildHostBindings(in.BranchID, in.SnapshotSeq, in.Mutations), in.ProposedEntities
	if len(entities) == 0 {
		entities = []map[string]any{{"branch_id": in.BranchID, "proposal_id": in.ProposalID, "principal_id": in.PrincipalID, "principal_type": in.PrincipalType}}
	}
	reqHuman := ""
	for _, r := range e.rules {
		for _, self := range entities {
			if evalCtx.Err() != nil {
				return denyDecision(in, e.rules, r.ID, "POLICY_EVAL_TIMEOUT", "Policy evaluation timed out; denied by default."), nil
			}
			out := e.eval.EvalGate(evalCtx, r.Expression, r.MaxCost, self, host)
			if out.ErrorCode != "" {
				return PolicyDecision{Verdict: verdictDeny, PolicyEvalDigest: computePolicyDigest(in, e.rules, verdictDeny, r.ID), RuleID: r.ID, Code: out.ErrorCode, Message: redactLogString(out.Message), FixHint: redactLogString(out.FixHint), Witness: out.Witness}, nil
			}
			if (r.Verdict == verdictAllow && !out.Allowed) || (r.Verdict == verdictDeny && out.Allowed) {
				return denyDecision(in, e.rules, r.ID, "POLICY_DENIED", fmt.Sprintf("Policy rule %s denied the proposal.", r.ID)), nil
			}
			if r.Verdict == verdictRequireHuman && out.Allowed && reqHuman == "" {
				reqHuman = r.ID
			}
		}
	}
	if reqHuman != "" {
		return PolicyDecision{Verdict: verdictRequireHuman, PolicyEvalDigest: computePolicyDigest(in, e.rules, verdictRequireHuman, reqHuman), RuleID: reqHuman, Code: "POLICY_REQUIRE_HUMAN", Message: fmt.Sprintf("Policy rule %s requires human approval.", reqHuman), FixHint: "Wait for a human operator to approve."}, nil
	}
	return PolicyDecision{Verdict: verdictAllow, PolicyEvalDigest: computePolicyDigest(in, e.rules, verdictAllow, "")}, nil
}

func (e *CELPolicyEvaluator) buildHostBindings(branchID, snapSeq int64, muts []kernel.EntityMutation) cel.HostBindings {
	if e.store == nil {
		return cel.HostBindings{EvalTimeout: e.timeout}
	}
	kinds := map[string]string{}
	for _, m := range muts {
		kinds[m.EntityID] = m.KindID
	}
	return cel.HostBindings{
		EvalTimeout: e.timeout,
		ResolveRef: func(ctx context.Context, id string) (map[string]any, bool, error) {
			if k := kinds[id]; k != "" {
				ev, ok, err := e.store.ReadEntity(ctx, branchID, snapSeq, k, id)
				return mergeEntityFields(ev), ok && err == nil, err
			}
			pg, err := e.store.QueryNeighborhood(ctx, kernel.NeighborhoodQuery{BranchID: branchID, SnapshotSeq: snapSeq, SeedIDs: []string{id}, MaxHops: 1, MaxEntities: 1, MaxRelations: 1})
			for _, ent := range pg.Entities {
				if err == nil && ent.EntityID == id {
					return mergeEntityFields(ent), true, nil
				}
			}
			return nil, false, err
		},
		ResolveNeighbors: func(ctx context.Context, id, dir, relKind string, limit int) ([]map[string]any, error) {
			var rk []string
			if relKind != "" {
				rk = []string{relKind}
			}
			pg, err := e.store.QueryNeighborhood(ctx, kernel.NeighborhoodQuery{BranchID: branchID, SnapshotSeq: snapSeq, SeedIDs: []string{id}, RelationKinds: rk, MaxHops: 1, MaxEntities: 200, MaxRelations: 500})
			byID, out := map[string]kernel.EntityView{}, []map[string]any{}
			for _, ent := range pg.Entities {
				byID[ent.EntityID] = ent
			}
			for _, rel := range pg.Relations {
				t := ""
				if dir == "outgoing" && rel.SrcID == id {
					t = rel.DstID
				} else if dir == "incoming" && rel.DstID == id {
					t = rel.SrcID
				}
				if t == "" || len(out) >= limit {
					continue
				}
				row := mergeEntityFields(byID[t])
				row["entity_id"], row["relation_id"], row["relation_kind"] = t, rel.RelationID, rel.RelationKind
				out = append(out, row)
			}
			return out, err
		},
	}
}
func mergeEntityFields(ev kernel.EntityView) map[string]any {
	out := map[string]any{"entity_id": ev.EntityID, "kind_id": ev.KindID, "namespace_id": ev.NamespaceID}
	for k, v := range ev.Intended {
		out[k] = v
	}
	return out
}
func evaluatePolicySafe(ctx context.Context, seam PolicyEvaluatorSeam, in PolicyInput) (dec PolicyDecision) {
	defer func() {
		if recover() != nil {
			dec = denyDecision(in, nil, "", "POLICY_DENIED", "Policy evaluation panicked; denied by default.")
		}
	}()
	if seam == nil {
		return denyDecision(in, nil, "", "POLICY_DENIED", "Policy evaluator is not configured; denied by default.")
	}
	res, err := seam.EvaluatePolicy(ctx, in)
	if err != nil || !slices.Contains(validVerdicts, res.Verdict) {
		return denyDecision(in, nil, res.RuleID, "POLICY_DENIED", "Policy evaluation failed or returned unknown verdict; denied by default.")
	}
	if len(res.PolicyEvalDigest) == 0 {
		res.PolicyEvalDigest = computePolicyDigest(in, nil, res.Verdict, res.RuleID)
	}
	res.Message, res.FixHint, res.Retryable = redactLogString(res.Message), redactLogString(res.FixHint), res.Retryable && res.Verdict == verdictAllow
	return res
}
func denyDecision(in PolicyInput, rules []PolicyRule, ruleID, code, msg string) PolicyDecision {
	return PolicyDecision{Verdict: verdictDeny, PolicyEvalDigest: computePolicyDigest(in, rules, verdictDeny, ruleID), RuleID: ruleID, Code: code, Message: msg, FixHint: "Update branch changes or policy configuration."}
}
func computePolicyDigest(in PolicyInput, rules []PolicyRule, verdict, ruleID string) []byte {
	h, b := sha256.New(), [8]byte{}
	wp := func(s string) { binary.BigEndian.PutUint64(b[:], uint64(len(s))); h.Write(b[:]); h.Write([]byte(s)) }
	wp(in.TargetSchemaBundleID)
	wp(verdict)
	wp(ruleID)
	for _, r := range rules {
		wp(r.ID)
		wp(r.Verdict)
		wp(r.Expression)
	}
	return h.Sum(nil)
}
