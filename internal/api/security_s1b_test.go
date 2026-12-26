package api

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
)

func TestRedact_SensitivityPolicy(t *testing.T) {
	secrets := map[string][]string{"sec.core.Contact": {"api_ref"}}
	sens := map[string]map[string]string{
		"sec.core.Contact": {
			"secret_code": "confidential",
			"pin_num":     "confidential",
			"api_ref":     "confidential",
			"email":       "pii",
			"phones":      "pii",
			"meta":        "pii",
			"missing":     "pii",
			"team_note":   "internal",
		},
	}
	ev := kernel.EntityView{
		BranchID:    0,
		SnapshotSeq: 1,
		KindID:      "sec.core.Contact",
		EntityID:    "00000000-0000-7000-8000-000000000010",
		Intended: map[string]any{
			"display_name": "Alice",
			"team_note":    "oncall-a",
			"secret_code":  "CONF-1234",
			"pin_num":      int64(9988),
			"api_ref":      "vault://team/sec/token",
			"email":        "alice@example.com",
			"phones":       []string{"+1-555-0100"},
			"meta":         map[string]any{"home": "123 Main"},
			"missing":      nil,
		},
	}

	unauthHuman := auth.Capability{PrincipalID: "usr_1", PrincipalType: "human", AllowedOperations: []string{"read"}}
	dto := redactEntityView(ev, unauthHuman, secrets, sens)
	if dto.UntrustedRedacted {
		t.Fatal("intended sensitivity redaction must not set untrusted_redacted")
	}
	if dto.Intended["display_name"] != "Alice" || dto.Intended["team_note"] != "oncall-a" {
		t.Fatalf("non-restricted fields altered: %+v", dto.Intended)
	}
	if dto.Intended["secret_code"] != redactedConfidential || dto.Intended["pin_num"] != redactedConfidential || dto.Intended["api_ref"] != redactedConfidential {
		t.Fatalf("confidential fields leaked to unauthorized human: %+v", dto.Intended)
	}
	if dto.Intended["email"] != redactedPII || dto.Intended["phones"] != redactedPII || dto.Intended["meta"] != redactedPII {
		t.Fatalf("pii fields leaked to unauthorized human: %+v", dto.Intended)
	}
	if dto.Intended["missing"] != nil {
		t.Fatalf("nil pii field should stay nil, got %v", dto.Intended["missing"])
	}

	unauthAgent := auth.Capability{PrincipalID: "agt_1", PrincipalType: "agent", AllowedOperations: []string{"read"}}
	aDTO := redactEntityView(ev, unauthAgent, secrets, sens)
	if aDTO.Intended["secret_code"] != redactedConfidential || aDTO.Intended["email"] != redactedPII {
		t.Fatalf("sensitive fields leaked to unauthorized agent: %+v", aDTO.Intended)
	}

	confOnly := auth.Capability{PrincipalID: "usr_conf", PrincipalType: "human", AllowedOperations: []string{"read", "read:confidential"}}
	cDTO := redactEntityView(ev, confOnly, secrets, sens)
	if cDTO.Intended["secret_code"] != "CONF-1234" || cDTO.Intended["pin_num"] != int64(9988) {
		t.Fatalf("read:confidential caller did not see confidential fields: %+v", cDTO.Intended)
	}
	if cDTO.Intended["email"] != redactedPII {
		t.Fatalf("read:confidential caller leaked pii: %+v", cDTO.Intended)
	}
	if got, _ := cDTO.Intended["api_ref"].(string); !strings.HasPrefix(got, "vault://\u2026/token#") {
		t.Fatalf("secret_ref must remain masked even with read:confidential, got %q", got)
	}

	piiOnly := auth.Capability{PrincipalID: "usr_pii", PrincipalType: "human", AllowedOperations: []string{"read", "read:pii"}}
	pDTO := redactEntityView(ev, piiOnly, secrets, sens)
	if pDTO.Intended["email"] != "alice@example.com" || pDTO.Intended["secret_code"] != redactedConfidential {
		t.Fatalf("read:pii caller scoping wrong: %+v", pDTO.Intended)
	}

	conflict := kernel.MergeConflict{
		Kind:        "value_vs_value",
		KindID:      "sec.core.Contact",
		Plane:       "intended",
		Field:       "email",
		BaseValue:   "old@example.com",
		SourceValue: "src@example.com",
		TargetValue: "tgt@example.com",
	}
	cfDTO := redactConflict(conflict, unauthAgent, secrets, sens)
	if cfDTO.BaseValue != redactedPII || cfDTO.SourceValue != redactedPII || cfDTO.TargetValue != redactedPII {
		t.Fatalf("conflict leaked pii values: %+v", cfDTO)
	}
}

func TestServerAuth_CookieAndIdleTimeout(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := auth.NewVerifier([]auth.KeyEntry{{KID: "k1", PublicKey: pub}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	stub := &apiStubStore{}
	srv, err := NewServer(Config{
		Store:              stub,
		Verifier:           verifier,
		SessionIdleTimeout: 10 * time.Minute,
		Now:                func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(auth.Capability{
		CapVersion:        "1",
		TokenID:           "cap_cookie",
		PrincipalID:       "usr_cookie",
		PrincipalType:     "human",
		IssuedAt:          now.Add(-time.Second),
		ExpiresAt:         now.Add(30 * time.Minute),
		AllowedNamespaces: []string{defaultNamespaceID},
		AllowedBranches:   []string{"*"},
		AllowedPlanes:     []string{"intended"},
		AllowedOperations: []string{"read", "ui.bootstrap"},
		SchemaScopes:      []auth.SchemaScope{{Kind: "*"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	tok, err := auth.SignToken(priv, []byte(`{"kid":"k1"}`), payload, nil)
	if err != nil {
		t.Fatal(err)
	}

	doReq := func(r *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, r)
		return rec
	}

	// Bearer token works without setting idle cookie.
	rBearer := httptest.NewRequest(http.MethodGet, "/v1/ui/bootstrap", nil)
	rBearer.Header.Set("Authorization", "Bearer "+tok)
	if rec := doReq(rBearer); rec.Code != 200 {
		t.Fatalf("bearer auth status=%d body=%s", rec.Code, rec.Body.String())
	} else if len(rec.Result().Cookies()) != 0 {
		t.Fatalf("bearer auth should not set session cookies: %+v", rec.Result().Cookies())
	}

	// Malformed Authorization header must not fall back to valid session cookie.
	rBadHdr := httptest.NewRequest(http.MethodGet, "/v1/ui/bootstrap", nil)
	rBadHdr.Header.Set("Authorization", "Basic abc")
	rBadHdr.AddCookie(&http.Cookie{Name: sessionCookieHost, Value: tok})
	if rec := doReq(rBadHdr); rec.Code != 401 {
		t.Fatalf("malformed auth header with cookie status=%d want=401", rec.Code)
	}

	// __Host-marrow_session authenticates and sets Secure HttpOnly SameSite=Strict last-active cookie.
	rHost := httptest.NewRequest(http.MethodGet, "/v1/ui/bootstrap", nil)
	rHost.AddCookie(&http.Cookie{Name: sessionCookieHost, Value: tok})
	recHost := doReq(rHost)
	if recHost.Code != 200 {
		t.Fatalf("host cookie auth status=%d body=%s", recHost.Code, recHost.Body.String())
	}
	var lastCookie *http.Cookie
	for _, c := range recHost.Result().Cookies() {
		if c.Name == lastActiveCookie {
			lastCookie = c
		}
	}
	if lastCookie == nil || !lastCookie.HttpOnly || !lastCookie.Secure || lastCookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("unexpected last-active cookie: %+v", lastCookie)
	}

	// Within idle timeout succeeds and refreshes cookie.
	now = now.Add(5 * time.Minute)
	rActive := httptest.NewRequest(http.MethodGet, "/v1/ui/bootstrap", nil)
	rActive.AddCookie(&http.Cookie{Name: sessionCookiePlain, Value: tok})
	rActive.AddCookie(lastCookie)
	if rec := doReq(rActive); rec.Code != 200 {
		t.Fatalf("active cookie request status=%d body=%s", rec.Code, rec.Body.String())
	}

	// After idle timeout, both stale cookie and stripped cookie are denied with 401 SESSION_EXPIRED.
	now = now.Add(11 * time.Minute)
	for _, withLast := range []bool{true, false} {
		rExp := httptest.NewRequest(http.MethodGet, "/v1/ui/bootstrap", nil)
		rExp.AddCookie(&http.Cookie{Name: sessionCookieHost, Value: tok})
		if withLast {
			rExp.AddCookie(lastCookie)
		}
		rec := doReq(rExp)
		if rec.Code != 401 {
			t.Fatalf("expired cookie (withLast=%v) status=%d want=401", withLast, rec.Code)
		}
		var body errorResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Code != "SESSION_EXPIRED" {
			t.Fatalf("expired cookie (withLast=%v) body=%s", withLast, rec.Body.String())
		}
	}

	// Negative --session-idle-timeout rejected by RunServeCLI.
	var outBuf, errBuf bytes.Buffer
	if code := RunServeCLI([]string{"--dsn", "postgres://127.0.0.1:1/db", "--paseto-key", "k.json", "--session-idle-timeout", "-1m"}, &outBuf, &errBuf); code != 2 {
		t.Fatalf("negative --session-idle-timeout exit=%d want=2", code)
	}
	// Expired cookie denials must emit security audit records.
	stub.auditMu.Lock()
	auditCount := len(stub.auditEntries)
	stub.auditMu.Unlock()
	if auditCount < 2 {
		t.Fatalf("expected >= 2 security audit entries for expired cookie denials, got %d", auditCount)
	}
}

func TestOverlay_LoadsFieldSensitivities(t *testing.T) {
	ws := t.TempDir()
	packDir := filepath.Join(ws, "packs", "sec-core")
	if err := os.MkdirAll(packDir, 0o700); err != nil {
		t.Fatal(err)
	}
	packYAML := `
api_version: marrow.pack/v1
id: sec.core
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Contact
    fields:
      email: { type: string, plane: intended, sensitivity: pii }
      code: { type: string, plane: intended, sensitivity: confidential }
      label: { type: string, plane: intended }
`
	if err := os.WriteFile(filepath.Join(packDir, "pack.yaml"), []byte(packYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	ov, err := LoadOverlay(ws, filepath.Join(ws, "no-sys"), nil)
	if err != nil {
		t.Fatalf("LoadOverlay: %v", err)
	}
	got := ov.FieldSensitivities["sec.core.Contact"]
	if got["email"] != "pii" || got["code"] != "confidential" || got["label"] != "" {
		t.Fatalf("unexpected overlay FieldSensitivities: %+v", ov.FieldSensitivities)
	}
}
