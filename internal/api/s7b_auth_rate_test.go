package api

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
)

type s7AuthStore struct {
	*authTestStore
	principals []kernel.AuthPrincipalRecord
}

func (s *s7AuthStore) DisableAuthCredential(_ context.Context, credID string) error {
	now := time.Now().UTC()
	for i := range s.creds {
		if s.creds[i].CredentialID == credID {
			s.creds[i].DisabledAt = &now
			return nil
		}
	}
	return nil
}

func (s *s7AuthStore) UpsertAuthPrincipal(_ context.Context, rec kernel.AuthPrincipalRecord) error {
	s.principals = append(s.principals, rec)
	return nil
}

const s7ACLYAML = `
api_version: marrow.acl/v1
policy_profile: enterprise
enabled_adapters:
  - cli-login
  - oidc
  - iap
  - mtls
roles:
  admin:
    is_admin: true
    allowed_namespaces: ["*"]
    allowed_branches: ["*"]
    allowed_planes: ["intended", "observed"]
    allowed_operations: ["*"]
  bot:
    allowed_namespaces: ["*"]
    allowed_branches: ["*"]
    allowed_planes: ["intended", "observed"]
    allowed_operations: ["read", "write", "commit", "ui.bootstrap"]
    mutation_budget:
      max_mutations_per_minute: 2
bindings:
  - oidc_group: platform-admins
    roles: [admin]
  - mtls_san: "spiffe://marrow.local/reconciler/nb"
    roles: [bot]
  - principal_id: usr_cli
    roles: [admin]
  - principal_id: usr_rate
    roles: [bot]
`

func signEdDSAJWT(t *testing.T, priv ed25519.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	hdrRaw, _ := json.Marshal(map[string]string{"alg": "EdDSA", "typ": "JWT", "kid": kid})
	payRaw, _ := json.Marshal(claims)
	msg := base64.RawURLEncoding.EncodeToString(hdrRaw) + "." + base64.RawURLEncoding.EncodeToString(payRaw)
	sig := ed25519.Sign(priv, []byte(msg))
	return msg + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestS7B_PersistedCLILoginSingleUse(t *testing.T) {
	baseSrv, baseStore, priv := newAuthTestServer(t, s7ACLYAML, true)
	store := &s7AuthStore{authTestStore: baseStore}
	srv, err := NewServer(Config{
		Store: store, Verifier: baseSrv.verifier, ACLStore: baseSrv.aclStore,
		SigningKey: priv, SigningKID: "k1", CLILogin: &auth.CLILoginAdapter{}, Now: baseSrv.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	rawTok, hash, err := srv.cliLogin.IssuePersistedTicket()
	if err != nil {
		t.Fatal(err)
	}
	_ = store.UpsertAuthCredential(context.Background(), kernel.AuthCredentialRecord{
		CredentialID: "cli_test1", PrincipalID: "usr_cli", AdapterKind: "cli-login", PublicKeyOrHash: hash,
		Metadata: map[string]any{"expires_at": baseSrv.now().Add(5 * time.Minute).Format(time.RFC3339), "principal_type": "human"},
	})
	rec := doJSONReq(srv, http.MethodPost, "/v1/auth/login", "", map[string]string{"adapter": "cli-login", "ticket": rawTok})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"usr_cli"`) {
		t.Fatalf("persisted cli-login status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Second redemption must fail (single-use DisabledAt set).
	if replay := doJSONReq(srv, http.MethodPost, "/v1/auth/login", "", map[string]string{"adapter": "cli-login", "ticket": rawTok}); replay.Code != 401 {
		t.Fatalf("replayed persisted ticket status=%d want=401", replay.Code)
	}
}

func TestS7B_OIDCPKCE_IAP_MTLS_AndRateLimit(t *testing.T) {
	idpPub, idpPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	jwks := &auth.JWKSet{Keys: []auth.JWK{{Kty: "OKP", Crv: "Ed25519", Alg: "EdDSA", Kid: "idp-1", X: base64.RawURLEncoding.EncodeToString(idpPub)}}}

	baseSrv, baseStore, priv := newAuthTestServer(t, s7ACLYAML, true)
	store := &s7AuthStore{authTestStore: baseStore}
	now := baseSrv.now().UTC()
	var capturedNonce string

	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		idTok := signEdDSAJWT(t, idpPriv, "idp-1", map[string]any{
			"iss": "https://idp.example.com", "aud": "marrow-web", "sub": "alice-sub",
			"email": "alice@example.com", "name": "Alice", "groups": []string{"platform-admins"},
			"nonce": capturedNonce, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
		})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"id_token": idTok})
	}))
	defer idp.Close()

	srv, err := NewServer(Config{
		Store: store, Verifier: baseSrv.verifier, ACLStore: baseSrv.aclStore,
		SigningKey: priv, SigningKID: "k1", Now: func() time.Time { return now },
		EnterpriseAuth: EnterpriseAuthConfig{
			OIDCIssuer: "https://idp.example.com", OIDCClientID: "marrow-web",
			OIDCAuthURL: "https://idp.example.com/authorize", OIDCTokenURL: idp.URL,
			OIDCRedirectURL: "http://example.com/v1/auth/oidc/callback",
			OIDCAdapter:     &auth.OIDCAdapter{Issuer: "https://idp.example.com", Audience: "marrow-web", ClientID: "marrow-web", JWKS: jwks},
			IAPHeader:       "Cf-Access-Jwt-Assertion",
			IAPAdapter:      &auth.IAPAdapter{Issuer: "https://iap.example.com", Audience: "marrow-iap", JWKS: jwks},
			MTLSAdapter:     &auth.MTLSAdapter{},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. OIDC PKCE login redirect -> callback token exchange -> session cookie + audit.
	loginRec := httptest.NewRecorder()
	srv.ServeHTTP(loginRec, httptest.NewRequest(http.MethodGet, "/v1/auth/oidc/login", nil))
	if loginRec.Code != http.StatusFound {
		t.Fatalf("oidc login status=%d body=%s", loginRec.Code, loginRec.Body.String())
	}
	loc, _ := url.Parse(loginRec.Header().Get("Location"))
	if loc.Query().Get("code_challenge_method") != "S256" || loc.Query().Get("state") == "" {
		t.Fatalf("oidc redirect missing PKCE S256 or state: %s", loc.String())
	}
	capturedNonce = loc.Query().Get("nonce")
	cbRec := httptest.NewRecorder()
	srv.ServeHTTP(cbRec, httptest.NewRequest(http.MethodGet, "/v1/auth/oidc/callback?code=abc&state="+url.QueryEscape(loc.Query().Get("state")), nil))
	if cbRec.Code != http.StatusFound || cbRec.Header().Get("Location") != "/" {
		t.Fatalf("oidc callback status=%d location=%q", cbRec.Code, cbRec.Header().Get("Location"))
	}
	if !store.hasAudit("auth.oidc.ok") || len(store.principals) == 0 {
		t.Fatalf("oidc callback did not record audit or principal")
	}

	// 2. IAP header authentication.
	iapJWT := signEdDSAJWT(t, idpPriv, "idp-1", map[string]any{
		"iss": "https://iap.example.com", "aud": "marrow-iap", "sub": "iap-alice",
		"groups": []string{"platform-admins"}, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	})
	iapReq := httptest.NewRequest(http.MethodGet, "/v1/ui/bootstrap", nil)
	iapReq.Header.Set("Cf-Access-Jwt-Assertion", iapJWT)
	iapRec := httptest.NewRecorder()
	srv.ServeHTTP(iapRec, iapReq)
	if iapRec.Code != 200 {
		t.Fatalf("iap auth status=%d body=%s", iapRec.Code, iapRec.Body.String())
	}

	// 3. mTLS peer cert SAN authentication.
	_, caPriv, _ := ed25519.GenerateKey(rand.Reader)
	sanURI, _ := url.Parse("spiffe://marrow.local/reconciler/nb")
	certNow := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "rcn_nb"},
		NotBefore: certNow.Add(-time.Minute), NotAfter: certNow.Add(time.Hour),
		URIs: []*url.URL{sanURI}, KeyUsage: x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, caPriv.Public(), caPriv)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	mtlsReq := httptest.NewRequest(http.MethodGet, "/v1/ui/bootstrap", nil)
	mtlsReq.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}, VerifiedChains: [][]*x509.Certificate{{cert}}}
	mtlsRec := httptest.NewRecorder()
	srv.ServeHTTP(mtlsRec, mtlsReq)
	if mtlsRec.Code != 200 {
		t.Fatalf("mtls auth status=%d body=%s", mtlsRec.Code, mtlsRec.Body.String())
	}

	// 4. Rate limiter enforces 429 RATE_LIMIT_EXCEEDED with Retry-After header.
	rateCap, matched, err := srv.activeACLPolicy().ResolvePrincipalCapability("usr_rate", "human", nil, nil, "", time.Hour)
	if err != nil || !matched || rateCap.MaxMutationsPerMinute != 2 {
		t.Fatalf("unexpected rateCap: matched=%v max=%d err=%v", matched, rateCap.MaxMutationsPerMinute, err)
	}
	rateCap.TokenID, rateCap.IssuedAt, rateCap.ExpiresAt = "cap_rate", now.Add(-time.Second), now.Add(30*time.Minute)
	rateTok, _ := signCapToken(priv, "k1", rateCap)
	body := map[string]any{"entities": []map[string]any{{"op": "create", "kind_id": "k", "entity_id": "00000000-0000-7000-8000-000000000001", "plane": "intended", "fields": map[string]any{"a": 1}}}}
	_ = doJSONReq(srv, http.MethodPost, "/v1/branches/7/mutations", rateTok, body)
	_ = doJSONReq(srv, http.MethodPost, "/v1/branches/7/mutations", rateTok, body)
	r429 := doJSONReq(srv, http.MethodPost, "/v1/branches/7/mutations", rateTok, body)
	if r429.Code != http.StatusTooManyRequests || r429.Header().Get("Retry-After") == "" || !strings.Contains(r429.Body.String(), "RATE_LIMIT_EXCEEDED") {
		t.Fatalf("expected 429 RATE_LIMIT_EXCEEDED, got status=%d retry=%q body=%s", r429.Code, r429.Header().Get("Retry-After"), r429.Body.String())
	}
}

func TestS7B_ConcurrentJWKSFetch_NoRace(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	jwksDoc, _ := json.Marshal(auth.JWKSet{Keys: []auth.JWK{{Kty: "OKP", Crv: "Ed25519", Alg: "EdDSA", Kid: "k-race", X: base64.RawURLEncoding.EncodeToString(pub)}}})
	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwksDoc)
	}))
	defer jwksSrv.Close()

	baseSrv, baseStore, signPriv := newAuthTestServer(t, s7ACLYAML, true)
	store := &s7AuthStore{authTestStore: baseStore}
	now := baseSrv.now().UTC()
	srv, err := NewServer(Config{
		Store: store, Verifier: baseSrv.verifier, ACLStore: baseSrv.aclStore,
		SigningKey: signPriv, SigningKID: "k1", Now: func() time.Time { return now },
		EnterpriseAuth: EnterpriseAuthConfig{
			IAPHeader:   "Cf-Access-Jwt-Assertion",
			IAPIssuer:   "https://iap.example.com",
			IAPAudience: "marrow-iap",
			IAPJWKSURL:  jwksSrv.URL,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	tok := signEdDSAJWT(t, priv, "k-race", map[string]any{
		"iss": "https://iap.example.com", "aud": "marrow-iap", "sub": "iap-race",
		"groups": []string{"platform-admins"}, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	})

	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/v1/ui/bootstrap", nil)
			req.Header.Set("Cf-Access-Jwt-Assertion", tok)
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Errorf("concurrent iap cold-start status=%d body=%s", rec.Code, rec.Body.String())
			}
		}()
	}
	wg.Wait()
}
