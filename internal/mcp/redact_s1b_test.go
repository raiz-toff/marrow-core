package mcp

import (
	"strings"
	"testing"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
)

func TestRedact_SensitivityPolicy(t *testing.T) {
	secrets := map[string][]string{"sec.core.Contact": {"token_ref"}}
	sens := map[string]map[string]string{
		"sec.core.Contact": {
			"secret_code": "confidential",
			"pin_num":     "confidential",
			"token_ref":   "confidential",
			"email":       "pii",
			"phones":      "pii",
		},
	}
	ev := kernel.EntityView{
		BranchID:    0,
		SnapshotSeq: 2,
		KindID:      "sec.core.Contact",
		EntityID:    "00000000-0000-7000-8000-000000000020",
		Intended: map[string]any{
			"name":        "Bob",
			"secret_code": "CONF-9999",
			"pin_num":     int64(4242),
			"token_ref":   "vault://prod/sec/key",
			"email":       "bob@example.com",
			"phones":      []string{"+1-555-0199"},
		},
		Observed: map[string]any{
			"email": "bob-obs@example.com",
		},
	}

	unauth := auth.Capability{PrincipalID: "agt_1", PrincipalType: "agent", AllowedOperations: []string{"read", "read:untrusted_text"}}
	var trunc []string
	out := redactEntityView(ev, unauth, true, secrets, 1024, &trunc, sens)
	intended := out["intended"].(map[string]any)
	observed := out["observed"].(map[string]any)
	if intended["name"] != "Bob" {
		t.Fatalf("public field altered: %+v", intended)
	}
	if intended["secret_code"] != redactedConfidential || intended["pin_num"] != redactedConfidential || intended["token_ref"] != redactedConfidential {
		t.Fatalf("confidential leaked to unauthorized agent: %+v", intended)
	}
	if intended["email"] != redactedPII || intended["phones"] != redactedPII || observed["email"] != redactedPII {
		t.Fatalf("pii leaked to unauthorized agent: intended=%+v observed=%+v", intended, observed)
	}

	authBoth := auth.Capability{PrincipalID: "agt_2", PrincipalType: "agent", AllowedOperations: []string{"read", "read:untrusted_text", "read:confidential", "read:pii"}}
	outAuth := redactEntityView(ev, authBoth, true, secrets, 1024, &trunc, sens)
	iAuth := outAuth["intended"].(map[string]any)
	oAuth := outAuth["observed"].(map[string]any)
	if iAuth["secret_code"] != "CONF-9999" || iAuth["email"] != "bob@example.com" || oAuth["email"] != "bob-obs@example.com" {
		t.Fatalf("authorized agent denied sensitive fields: intended=%+v observed=%+v", iAuth, oAuth)
	}
	if got, _ := iAuth["token_ref"].(string); !strings.HasPrefix(got, "vault://\u2026/key#") {
		t.Fatalf("secret_ref must stay masked even when authorized for confidential, got %q", got)
	}

	cf := kernel.MergeConflict{
		Kind:        "value_vs_value",
		KindID:      "sec.core.Contact",
		Plane:       "intended",
		Field:       "secret_code",
		BaseValue:   "OLD",
		SourceValue: "SRC",
		TargetValue: "TGT",
	}
	cfOut := redactConflict(cf, unauth, true, secrets, 1024, &trunc, sens)
	if cfOut["base_value"] != redactedConfidential || cfOut["source_value"] != redactedConfidential || cfOut["target_value"] != redactedConfidential {
		t.Fatalf("conflict leaked confidential values: %+v", cfOut)
	}
}
