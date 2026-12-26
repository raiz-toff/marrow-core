package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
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

type authTestStore struct {
	*apiStubStore
	creds   []kernel.AuthCredentialRecord
	revoked map[string]time.Time
	ns4Eyes map[string]bool
}

func (s *authTestStore) UpsertAuthCredential(_ context.Context, rec kernel.AuthCredentialRecord) error {
	for i := range s.creds {
		if s.creds[i].CredentialID == rec.CredentialID {
			s.creds[i] = rec
			return nil
		}
	}
	s.creds = append(s.creds, rec)
	return nil
}

func (s *authTestStore) ListAuthCredentials(_ context.Context, principalID, adapterKind string) ([]kernel.AuthCredentialRecord, error) {
	var out []kernel.AuthCredentialRecord
	for _, c := range s.creds {
		if (principalID == "" || c.PrincipalID == principalID) && (adapterKind == "" || c.AdapterKind == adapterKind) {
			out = append(out, c)
		}
	}
	return out, nil
}

func (s *authTestStore) RevokePrincipal(_ context.Context, principalID string, minIssuedAt time.Time) error {
	if s.revoked == nil {
		s.revoked = map[string]time.Time{}
	}
	s.revoked[principalID] = minIssuedAt
	return nil
}

func (s *authTestStore) IsPrincipalRevoked(_ context.Context, principalID string, issuedAt time.Time) (bool, error) {
	if minTime, ok := s.revoked[principalID]; ok && !issuedAt.After(minTime) {
		return true, nil
	}
	return false, nil
}

func (s *authTestStore) GetNamespace4Eyes(_ context.Context, ns string) (bool, error) {
	return s.ns4Eyes[ns], nil
}

func (s *authTestStore) hasAudit(event string) bool {
	s.auditMu.Lock()
	defer s.auditMu.Unlock()
	for _, e := range s.auditEntries {
		if e.EventKind == event {
			return true
		}
	}
	return false
}

const standardACLYAML = `
api_version: marrow.acl/v1
policy_profile: standard
enabled_adapters:
  - cli-login
  - passkey
  - bot-keypair
  - userpass
roles:
  admin:
    is_admin: true
    allowed_namespaces: ["*"]
    allowed_branches: ["*"]
    allowed_planes: ["intended", "observed"]
    allowed_operations: ["*"]
  operator:
    allowed_namespaces: ["*"]
    allowed_branches: ["*"]
    allowed_planes: ["intended", "observed"]
    allowed_operations: ["read", "write", "commit", "merge", "propose", "ui.bootstrap", "ui.context"]
  reconciler:
    allowed_namespaces: ["*"]
    allowed_branches: ["*"]
    allowed_planes: ["intended", "observed"]
    allowed_operations: ["read", "write", "commit"]
bindings:
  - principal_id: usr_admin
    roles: [admin]
  - principal_id: usr_alice
    roles: [operator]
  - principal_id: usr_bob
    roles: [operator]
  - principal_id: rcn_netbox
    roles: [reconciler]
approval_policies:
  - namespace: "*"
    require_4eyes: true
    enforce_on_admins: false
    break_glass_allowed: true
    max_break_glass_ttl_seconds: 900
`

func newAuthTestServer(t *testing.T, aclYAML string, withSigningKey bool) (*Server, *authTestStore, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := auth.NewVerifier([]auth.KeyEntry{{KID: "k1", PublicKey: pub}})
	if err != nil {
		t.Fatal(err)
	}
	var aclStore auth.ACLStore
	if aclYAML != "" {
		if err := aclStore.ReloadBytes([]byte(aclYAML)); err != nil {
			t.Fatalf("ReloadBytes: %v", err)
		}
	}
	store := &authTestStore{
		apiStubStore: &apiStubStore{
			branches: map[int64]kernel.BranchRecord{
				0: {BranchID: 0, Name: "main", Status: "open", LastSnapshotSeq: 1},
				7: {BranchID: 7, Name: "b/feat", Status: "open", LastSnapshotSeq: 2},
			},
			proposals: map[string]kernel.ProposalRecord{
				"prop_7": {ProposalID: "prop_7", BranchID: 7, PrincipalID: "usr_alice", PrincipalType: "human", Status: "open"},
			},
		},
		revoked: map[string]time.Time{},
		ns4Eyes: map[string]bool{},
	}
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	cfg := Config{
		Store:              store,
		Verifier:           verifier,
		ACLStore:           &aclStore,
		CLILogin:           &auth.CLILoginAdapter{},
		SessionIdleTimeout: 30 * time.Minute,
		SessionTTL:         time.Hour,
		Now:                func() time.Time { return now },
	}
	if withSigningKey {
		cfg.SigningKey = priv
		cfg.SigningKID = "k1"
	}
	srv, err := NewServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return srv, store, priv
}

func doJSONReq(srv *Server, method, path, tok string, body any) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func TestAuthHTTP_MethodsLoginBotRevokeAndEffectiveACL(t *testing.T) {
	// External verifier-only mode reports mode="external" and returns 501 on login.
	extSrv, _, _ := newAuthTestServer(t, "", false)
	rec := doJSONReq(extSrv, http.MethodGet, "/v1/auth/methods", "", nil)
	if rec.Code != 200 {
		t.Fatalf("external methods status=%d body=%s", rec.Code, rec.Body.String())
	}
	var m authMethodsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil || m.Mode != "external" {
		t.Fatalf("unexpected external methods: %s", rec.Body.String())
	}
	if r := doJSONReq(extSrv, http.MethodPost, "/v1/auth/login", "", map[string]string{"adapter": "cli-login", "ticket": "x"}); r.Code != 501 {
		t.Fatalf("external login status=%d want=501", r.Code)
	}

	// Local mode with standard ACL (userpass opt-in enabled).
	srv, store, _ := newAuthTestServer(t, standardACLYAML, true)
	rec = doJSONReq(srv, http.MethodGet, "/v1/auth/methods", "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"mode":"local"`) || !strings.Contains(rec.Body.String(), `"userpass"`) {
		t.Fatalf("local methods unexpected: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// CLI one-time ticket login sets HttpOnly SameSite=Strict cookie; replay fails.
	ticket, _, err := srv.cliLogin.IssueTicket("usr_admin", "human", 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	loginRec := doJSONReq(srv, http.MethodPost, "/v1/auth/login", "", map[string]string{"adapter": "cli-login", "ticket": ticket})
	if loginRec.Code != 200 {
		t.Fatalf("cli login status=%d body=%s", loginRec.Code, loginRec.Body.String())
	}
	var sess authLoginResponse
	if err := json.Unmarshal(loginRec.Body.Bytes(), &sess); err != nil || sess.Token == "" || sess.PrincipalID != "usr_admin" {
		t.Fatalf("unexpected login response: %s", loginRec.Body.String())
	}
	var gotSessCookie bool
	for _, c := range loginRec.Result().Cookies() {
		if c.Name == sessionCookiePlain && c.HttpOnly && c.SameSite == http.SameSiteStrictMode {
			gotSessCookie = true
		}
	}
	if !gotSessCookie {
		t.Fatalf("missing HttpOnly SameSite=Strict marrow_session cookie: %+v", loginRec.Result().Cookies())
	}
	if replay := doJSONReq(srv, http.MethodPost, "/v1/auth/login", "", map[string]string{"adapter": "cli-login", "ticket": ticket}); replay.Code != 401 {
		t.Fatalf("replayed ticket status=%d want=401", replay.Code)
	}

	// UserPass opt-in works with PBKDF2 hash.
	up, err := auth.NewUserPassAdapter("standard", true)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := up.HashPassword("correct-horse-battery-staple")
	if err != nil {
		t.Fatal(err)
	}
	_ = store.UpsertAuthCredential(context.Background(), kernel.AuthCredentialRecord{
		CredentialID: "up:usr_alice", PrincipalID: "usr_alice", AdapterKind: "userpass", PublicKeyOrHash: hash,
	})
	upOK := doJSONReq(srv, http.MethodPost, "/v1/auth/login", "", map[string]string{"adapter": "userpass", "username": "usr_alice", "password": "correct-horse-battery-staple"})
	if upOK.Code != 200 {
		t.Fatalf("userpass login status=%d body=%s", upOK.Code, upOK.Body.String())
	}
	var aliceSess authLoginResponse
	_ = json.Unmarshal(upOK.Body.Bytes(), &aliceSess)
	if upBad := doJSONReq(srv, http.MethodPost, "/v1/auth/login", "", map[string]string{"adapter": "userpass", "username": "usr_alice", "password": "wrong"}); upBad.Code != 401 {
		t.Fatalf("bad userpass status=%d want=401", upBad.Code)
	}

	// Disabled userpass returns 403 AUTH_POLICY_VIOLATION.
	noUPYAML := strings.Replace(standardACLYAML, "  - userpass\n", "", 1)
	noUPSrv, _, _ := newAuthTestServer(t, noUPYAML, true)
	if r := doJSONReq(noUPSrv, http.MethodPost, "/v1/auth/login", "", map[string]string{"adapter": "userpass", "username": "usr_alice", "password": "pw"}); r.Code != 403 || !strings.Contains(r.Body.String(), "AUTH_POLICY_VIOLATION") {
		t.Fatalf("disabled userpass status=%d body=%s", r.Code, r.Body.String())
	}

	// Bot Ed25519 keypair challenge + exchange capped <= 15m.
	botPub, botPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.UpsertAuthCredential(context.Background(), kernel.AuthCredentialRecord{
		CredentialID: "bot:rcn_netbox", PrincipalID: "rcn_netbox", AdapterKind: "bot-keypair", PublicKeyOrHash: botPub,
	})
	chRec := doJSONReq(srv, http.MethodPost, "/v1/auth/token", "", map[string]any{"action": "challenge", "principal_id": "rcn_netbox"})
	if chRec.Code != 200 {
		t.Fatalf("bot challenge status=%d body=%s", chRec.Code, chRec.Body.String())
	}
	var chResp map[string]string
	_ = json.Unmarshal(chRec.Body.Bytes(), &chResp)
	sig := ed25519.Sign(botPriv, []byte(chResp["challenge"]))
	exRec := doJSONReq(srv, http.MethodPost, "/v1/auth/token", "", map[string]any{
		"action": "exchange", "principal_id": "rcn_netbox", "challenge_id": chResp["challenge_id"],
		"signature": base64.RawURLEncoding.EncodeToString(sig), "ttl_seconds": 3600,
	})
	if exRec.Code != 200 {
		t.Fatalf("bot exchange status=%d body=%s", exRec.Code, exRec.Body.String())
	}
	var botSess authLoginResponse
	_ = json.Unmarshal(exRec.Body.Bytes(), &botSess)
	botCap, err := srv.verifier.Verify(botSess.Token, srv.now())
	if err != nil || botCap.ExpiresAt.Sub(botCap.IssuedAt) > 15*time.Minute {
		t.Fatalf("bot token TTL not capped <= 15m: err=%v ttl=%v", err, botCap.ExpiresAt.Sub(botCap.IssuedAt))
	}

	// Effective ACL reflects roles, approval policies, and can_revoke.
	effAdmin := doJSONReq(srv, http.MethodGet, "/v1/auth/effective-acl", sess.Token, nil)
	if effAdmin.Code != 200 || !strings.Contains(effAdmin.Body.String(), `"can_revoke":true`) || !strings.Contains(effAdmin.Body.String(), `"require_4eyes":true`) {
		t.Fatalf("admin effective-acl unexpected: status=%d body=%s", effAdmin.Code, effAdmin.Body.String())
	}
	effAlice := doJSONReq(srv, http.MethodGet, "/v1/auth/effective-acl", aliceSess.Token, nil)
	if effAlice.Code != 200 || !strings.Contains(effAlice.Body.String(), `"can_revoke":false`) {
		t.Fatalf("operator effective-acl unexpected: status=%d body=%s", effAlice.Code, effAlice.Body.String())
	}

	// Non-admin revoke forbidden; admin revoke succeeds and writes audit log.
	if r := doJSONReq(srv, http.MethodPost, "/v1/auth/revoke", aliceSess.Token, map[string]string{"principal_id": "usr_bob"}); r.Code != 403 {
		t.Fatalf("operator revoke status=%d want=403", r.Code)
	}
	if r := doJSONReq(srv, http.MethodPost, "/v1/auth/revoke", sess.Token, map[string]string{"principal_id": "usr_bob"}); r.Code != 200 {
		t.Fatalf("admin revoke status=%d body=%s", r.Code, r.Body.String())
	}
	if !store.hasAudit("auth.revoke") || !store.hasAudit("auth.login.ok") || !store.hasAudit("auth.bot_token.ok") {
		t.Fatalf("expected auth audit events recorded, got %+v", store.auditEntries)
	}

	// Logout clears cookies.
	outRec := doJSONReq(srv, http.MethodPost, "/v1/auth/logout", sess.Token, nil)
	if outRec.Code != 200 || !store.hasAudit("auth.logout") {
		t.Fatalf("logout failed: status=%d body=%s", outRec.Code, outRec.Body.String())
	}
}

func TestAuthHTTP_4EyesEnforcementAndBreakGlass(t *testing.T) {
	srv, store, priv := newAuthTestServer(t, standardACLYAML, true)
	mint := func(pid string) string {
		cap, err := srv.buildIssuedCapability(pid, "human", "", time.Hour, srv.now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		payload, _ := json.Marshal(cap)
		tok, err := auth.SignToken(priv, []byte(`{"kid":"k1"}`), payload, nil)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	aliceTok := mint("usr_alice")
	bobTok := mint("usr_bob")
	adminTok := mint("usr_admin")

	// Alice cannot self-approve her own proposal under require_4eyes: true.
	if r := doJSONReq(srv, http.MethodPost, "/v1/branches/7/merge", aliceTok, map[string]any{"target_branch_id": 0, "proposal_id": "prop_7"}); r.Code != 403 || !strings.Contains(r.Body.String(), "FOUR_EYES_REQUIRED") {
		t.Fatalf("alice self-merge status=%d body=%s", r.Code, r.Body.String())
	}
	// Bob (second operator) succeeds.
	if r := doJSONReq(srv, http.MethodPost, "/v1/branches/7/merge", bobTok, map[string]any{"target_branch_id": 0, "proposal_id": "prop_7"}); r.Code != 200 {
		t.Fatalf("bob peer-merge status=%d body=%s", r.Code, r.Body.String())
	}

	// Admin self-proposal: bypassed by default, blocked when namespace enforces 4-Eyes on admins, allowed with audited break-glass.
	store.proposals["prop_admin"] = kernel.ProposalRecord{ProposalID: "prop_admin", BranchID: 7, PrincipalID: "usr_admin", PrincipalType: "human", Status: "open"}
	if r := doJSONReq(srv, http.MethodPost, "/v1/branches/7/merge", adminTok, map[string]any{"target_branch_id": 0, "proposal_id": "prop_admin"}); r.Code != 200 {
		t.Fatalf("admin default 4-eyes bypass status=%d body=%s", r.Code, r.Body.String())
	}
	store.ns4Eyes[defaultNamespaceID] = true
	if r := doJSONReq(srv, http.MethodPost, "/v1/branches/7/merge", adminTok, map[string]any{"target_branch_id": 0, "proposal_id": "prop_admin"}); r.Code != 403 || !strings.Contains(r.Body.String(), "FOUR_EYES_REQUIRED") {
		t.Fatalf("admin with enforce_on_admins status=%d body=%s", r.Code, r.Body.String())
	}
	if r := doJSONReq(srv, http.MethodPost, "/v1/branches/7/merge", adminTok, map[string]any{"target_branch_id": 0, "proposal_id": "prop_admin", "break_glass": true, "break_glass_rationale": "INC-42 outage"}); r.Code != 200 {
		t.Fatalf("admin break-glass status=%d body=%s", r.Code, r.Body.String())
	}
	if !store.hasAudit("proposal_break_glass_override") || !store.hasAudit("proposal_4eyes_denied") {
		t.Fatalf("missing 4-eyes audit records: %+v", store.auditEntries)
	}
}

func TestRunAuthCLI_AndEnterpriseReject(t *testing.T) {
	dir := t.TempDir()
	aclPath := filepath.Join(dir, "acl.yaml")
	if err := os.WriteFile(aclPath, []byte(standardACLYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	if code := RunAuthCLI([]string{"lint", "--acl", aclPath, "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("auth lint valid exit=%d out=%s err=%s", code, out.String(), errBuf.String())
	}

	// Enterprise + userpass rejected by both auth lint (exit 1) and serve (exit 2).
	badACL := strings.Replace(standardACLYAML, "policy_profile: standard", "policy_profile: enterprise", 1)
	badPath := filepath.Join(dir, "bad_acl.yaml")
	if err := os.WriteFile(badPath, []byte(badACL), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	if code := RunAuthCLI([]string{"lint", "--acl", badPath, "--json"}, &out, &errBuf); code != 1 || !strings.Contains(out.String(), "AUTH_POLICY_VIOLATION") {
		t.Fatalf("auth lint enterprise+userpass exit=%d out=%s", code, out.String())
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	skPath := filepath.Join(dir, "signing.json")
	skData, _ := json.Marshal(map[string]string{"kid": "k1", "private_key": hex.EncodeToString(priv.Seed())})
	if err := os.WriteFile(skPath, skData, 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	if code := RunServeCLI([]string{"--dsn", "postgres://127.0.0.1:1/db", "--signing-key", skPath, "--acl", badPath}, &out, &errBuf); code != 2 || !strings.Contains(errBuf.String(), "AUTH_POLICY_VIOLATION") {
		t.Fatalf("serve enterprise+userpass exit=%d stderr=%s", code, errBuf.String())
	}

	// Grant role updates file cleanly.
	out.Reset()
	errBuf.Reset()
	if code := RunAuthCLI([]string{"grant", "--acl", aclPath, "--principal", "usr_new", "--role", "operator"}, &out, &errBuf); code != 0 {
		t.Fatalf("auth grant exit=%d stderr=%s", code, errBuf.String())
	}
	updated, err := os.ReadFile(aclPath)
	if err != nil || !strings.Contains(string(updated), "usr_new") {
		t.Fatalf("auth grant did not persist usr_new: %v", err)
	}

	// Offline auth login with --signing-key mints a token.
	out.Reset()
	errBuf.Reset()
	if code := RunAuthCLI([]string{"login", "--principal", "usr_new", "--acl", aclPath, "--signing-key", skPath}, &out, &errBuf); code != 0 || !strings.HasPrefix(strings.TrimSpace(out.String()), "v4.public.") {
		t.Fatalf("auth login offline exit=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	// mint-break-glass rejects TTL > 15m.
	out.Reset()
	errBuf.Reset()
	if code := RunAuthCLI([]string{"mint-break-glass", "--dsn", "postgres://127.0.0.1:1/db", "--signing-key", skPath, "--principal", "usr_admin", "--rationale", "test", "--ttl", "20m"}, &out, &errBuf); code != 2 {
		t.Fatalf("mint-break-glass >15m exit=%d want=2", code)
	}
}
