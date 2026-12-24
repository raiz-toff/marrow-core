package kernel

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"testing"
)

func f64ptr(v float64) *float64 { return &v }

func makeTestUpgradeSpec(rules []MigrationRuleSpec) UpgradeSpec {
	return UpgradeSpec{
		TargetBranchID: 0,
		FromBundleID:   "bndl_v1",
		ToBundlePlan: BundleDDLPlan{
			BundleID:           "bndl_v2",
			CompatibilityClass: "tightening_narrowing",
		},
		MigrationRules: rules,
	}
}

func assertCECode(t *testing.T, err error, wantCode string) {
	t.Helper()
	var ce *ConstraintError
	if !errors.As(err, &ce) {
		t.Fatalf("expected ConstraintError %q, got %T: %v", wantCode, err, err)
	}
	if ce.Code != wantCode {
		t.Fatalf("expected ConstraintError code %q, got %q (%s)", wantCode, ce.Code, ce.Message)
	}
}

func TestValidateUpgradeSpec_Ed25519FailClosed(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rules := []MigrationRuleSpec{
		{Target: "net.core.Port.mtu", Plane: "intended", Op: "clamp_range", Min: f64ptr(1500), Max: f64ptr(9000)},
		{Target: "net.core.Port.mtu", Plane: "intended", Op: "set_default_if_null", Value: float64(1500)},
	}
	payload, err := json.Marshal(rules)
	if err != nil {
		t.Fatal(err)
	}
	sig := ed25519.Sign(priv, payload)

	t.Run("empty TrustedPubKeys fails closed", func(t *testing.T) {
		spec := makeTestUpgradeSpec(rules)
		spec.MigrationKeyID = "k1"
		spec.MigrationPayload = payload
		spec.MigrationSignature = sig
		assertCECode(t, validateUpgradeSpec(spec), "UNSIGNED_MIGRATION_RULE")
	})

	t.Run("unknown key_id fails closed", func(t *testing.T) {
		spec := makeTestUpgradeSpec(rules)
		spec.MigrationKeyID = "unknown"
		spec.MigrationPayload = payload
		spec.MigrationSignature = sig
		spec.TrustedPubKeys = map[string]ed25519.PublicKey{"k1": pub}
		assertCECode(t, validateUpgradeSpec(spec), "MIGRATION_SIGNATURE_INVALID")
	})

	t.Run("short signature rejected", func(t *testing.T) {
		spec := makeTestUpgradeSpec(rules)
		spec.MigrationKeyID = "k1"
		spec.MigrationPayload = payload
		spec.MigrationSignature = sig[:32]
		spec.TrustedPubKeys = map[string]ed25519.PublicKey{"k1": pub}
		assertCECode(t, validateUpgradeSpec(spec), "UNSIGNED_MIGRATION_RULE")
	})

	t.Run("tampered signature rejected", func(t *testing.T) {
		badSig := append([]byte(nil), sig...)
		badSig[0] ^= 0xff
		spec := makeTestUpgradeSpec(rules)
		spec.MigrationKeyID = "k1"
		spec.MigrationPayload = payload
		spec.MigrationSignature = badSig
		spec.TrustedPubKeys = map[string]ed25519.PublicKey{"k1": pub}
		assertCECode(t, validateUpgradeSpec(spec), "MIGRATION_SIGNATURE_INVALID")
	})

	t.Run("mismatched payload rules rejected", func(t *testing.T) {
		spec := makeTestUpgradeSpec([]MigrationRuleSpec{
			{Target: "net.core.Port.mtu", Plane: "intended", Op: "clamp_range", Min: f64ptr(1500), Max: f64ptr(9500)},
		})
		spec.MigrationKeyID = "k1"
		spec.MigrationPayload = payload
		spec.MigrationSignature = sig
		spec.TrustedPubKeys = map[string]ed25519.PublicKey{"k1": pub}
		assertCECode(t, validateUpgradeSpec(spec), "MIGRATION_PAYLOAD_MISMATCH")
	})

	t.Run("signature present with empty TrustedPubKeys and reject_on_cycle fails closed", func(t *testing.T) {
		spec := makeTestUpgradeSpec([]MigrationRuleSpec{
			{Target: "dag", Plane: "intended", Op: "reject_on_cycle"},
		})
		spec.MigrationSignature = sig
		assertCECode(t, validateUpgradeSpec(spec), "UNSIGNED_MIGRATION_RULE")
	})

	t.Run("valid array payload accepted", func(t *testing.T) {
		spec := makeTestUpgradeSpec(rules)
		spec.MigrationKeyID = "k1"
		spec.MigrationPayload = payload
		spec.MigrationSignature = sig
		spec.TrustedPubKeys = map[string]ed25519.PublicKey{"k1": pub}
		if err := validateUpgradeSpec(spec); err != nil {
			t.Fatalf("expected valid signed array payload, got %v", err)
		}
	})

	t.Run("valid wrapped object payload accepted", func(t *testing.T) {
		wrapped, _ := json.Marshal(map[string]any{"api_version": "marrow.migration/v1", "rules": rules})
		wSig := ed25519.Sign(priv, wrapped)
		spec := makeTestUpgradeSpec(rules)
		spec.MigrationKeyID = "k1"
		spec.MigrationPayload = wrapped
		spec.MigrationSignature = wSig
		spec.TrustedPubKeys = map[string]ed25519.PublicKey{"k1": pub}
		if err := validateUpgradeSpec(spec); err != nil {
			t.Fatalf("expected valid signed object payload, got %v", err)
		}
	})
}

func TestValidateUpgradeSpec_CONV05ObservedRuleBan(t *testing.T) {
	for _, op := range []string{"set_default_if_null", "clamp_range", "reject_on_cycle"} {
		spec := makeTestUpgradeSpec([]MigrationRuleSpec{
			{Target: "net.core.Port.mtu", Plane: "observed", Op: op, Value: 1500, Min: f64ptr(1500), Max: f64ptr(9000)},
		})
		assertCECode(t, validateUpgradeSpec(spec), "OBSERVED_PLANE_MUTATION_FORBIDDEN")
	}
	for _, plane := range []string{"", "paired"} {
		spec := makeTestUpgradeSpec([]MigrationRuleSpec{
			{Target: "net.core.Port.mtu", Plane: plane, Op: "clamp_range", Min: f64ptr(1500), Max: f64ptr(9000)},
		})
		assertCECode(t, validateUpgradeSpec(spec), "INVALID_MIGRATION_PLANE")
	}
}

func TestEvaluateFieldConstraint_AndApplyRules(t *testing.T) {
	c := FieldConstraintSpec{
		KindID:        "pack.Port",
		Field:         "mtu",
		Required:      true,
		Min:           f64ptr(1500),
		Max:           f64ptr(9000),
		AllowedValues: nil,
	}
	if code, _, bad := evaluateFieldConstraint(c, nil); !bad || code != "MISSING_REQUIRED_FIELD" {
		t.Fatalf("expected MISSING_REQUIRED_FIELD, got bad=%v code=%q", bad, code)
	}
	if code, _, bad := evaluateFieldConstraint(c, int32(9216)); !bad || code != "RANGE_VIOLATION" {
		t.Fatalf("expected RANGE_VIOLATION for 9216, got bad=%v code=%q", bad, code)
	}
	if code, _, bad := evaluateFieldConstraint(c, "bad"); !bad || code != "RANGE_VIOLATION" {
		t.Fatalf("expected RANGE_VIOLATION for non-numeric, got bad=%v code=%q", bad, code)
	}
	if _, _, bad := evaluateFieldConstraint(c, int32(1500)); bad {
		t.Fatalf("expected 1500 to pass")
	}
	if _, _, bad := evaluateFieldConstraint(c, int64(9000)); bad {
		t.Fatalf("expected 9000 to pass")
	}

	enumC := FieldConstraintSpec{KindID: "pack.Port", Field: "mode", AllowedValues: []string{"auto", "manual"}}
	if code, _, bad := evaluateFieldConstraint(enumC, "invalid"); !bad || code != "INVALID_ENUM_VALUE" {
		t.Fatalf("expected INVALID_ENUM_VALUE, got bad=%v code=%q", bad, code)
	}
	if _, _, bad := evaluateFieldConstraint(enumC, "auto"); bad {
		t.Fatalf("expected auto to pass enum check")
	}

	rules := []MigrationRuleSpec{
		{Target: "Port.mtu", Plane: "intended", Op: "set_default_if_null", Value: float64(1500)},
		{Target: "pack.Port.mtu", Plane: "intended", Op: "clamp_range", Min: f64ptr(1500), Max: f64ptr(9000)},
		{Target: "mtu", Plane: "observed", Op: "clamp_range", Min: f64ptr(100), Max: f64ptr(200)},
	}
	rowMissing := map[string]any{"mtu": nil}
	upd := applyRulesToIntendedRow("pack.Port", []string{"mtu"}, rowMissing, rules)
	if rowMissing["mtu"] != int64(1500) || upd != 1 {
		t.Fatalf("expected default mtu=1500, row=%+v upd=%d", rowMissing, upd)
	}
	rowHigh := map[string]any{"mtu": int32(9216)}
	upd = applyRulesToIntendedRow("pack.Port", []string{"mtu"}, rowHigh, rules)
	if rowHigh["mtu"] != int32(9000) || upd != 1 {
		t.Fatalf("expected clamped mtu=9000, row=%+v upd=%d", rowHigh, upd)
	}
	rowLow := map[string]any{"mtu": int32(500)}
	upd = applyRulesToIntendedRow("pack.Port", []string{"mtu"}, rowLow, rules)
	if rowLow["mtu"] != int32(1500) || upd != 1 {
		t.Fatalf("expected clamped mtu=1500, row=%+v upd=%d", rowLow, upd)
	}
}
