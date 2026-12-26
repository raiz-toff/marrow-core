package auth

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func signTestJWT(t *testing.T, alg, kid string, claims map[string]any, priv any) string {
	t.Helper()
	hdrRaw, _ := json.Marshal(map[string]string{"alg": alg, "kid": kid, "typ": "JWT"})
	payRaw, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(hdrRaw) + "." + base64.RawURLEncoding.EncodeToString(payRaw)
	var sig []byte
	switch alg {
	case "none":
		sig = []byte("ignored")
	case "RS256":
		d := sha256.Sum256([]byte(input))
		var err error
		sig, err = rsa.SignPKCS1v15(rand.Reader, priv.(*rsa.PrivateKey), crypto.SHA256, d[:])
		if err != nil {
			t.Fatalf("sign RS256: %v", err)
		}
	case "ES256":
		d := sha256.Sum256([]byte(input))
		r, s, err := ecdsa.Sign(rand.Reader, priv.(*ecdsa.PrivateKey), d[:])
		if err != nil {
			t.Fatalf("sign ES256: %v", err)
		}
		sig = make([]byte, 64)
		r.FillBytes(sig[:32])
		s.FillBytes(sig[32:])
	case "EdDSA":
		sig = ed25519.Sign(priv.(ed25519.PrivateKey), []byte(input))
	default:
		t.Fatalf("unknown alg %s", alg)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestOIDCAdapterPKCEAndJWKSAlgs(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("gen RSA: %v", err)
	}
	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen EC: %v", err)
	}
	edPub, edPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("gen Ed25519: %v", err)
	}

	jwks := JWKSet{Keys: []JWK{
		{Kty: "RSA", Alg: "RS256", Kid: "rsa-1", N: base64.RawURLEncoding.EncodeToString(rsaPriv.N.Bytes()), E: base64.RawURLEncoding.EncodeToString(big.NewInt(int64(rsaPriv.E)).Bytes())},
		{Kty: "EC", Crv: "P-256", Alg: "ES256", Kid: "ec-1", X: base64.RawURLEncoding.EncodeToString(ecPriv.X.FillBytes(make([]byte, 32))), Y: base64.RawURLEncoding.EncodeToString(ecPriv.Y.FillBytes(make([]byte, 32)))},
		{Kty: "OKP", Crv: "Ed25519", Alg: "EdDSA", Kid: "ed-1", X: base64.RawURLEncoding.EncodeToString(edPub)},
	}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(jwks)
	}))
	defer srv.Close()

	oidc := &OIDCAdapter{Issuer: "https://idp.example.com", Audience: "marrow-web"}
	if err := oidc.FetchJWKS(t.Context(), srv.URL); err != nil {
		t.Fatalf("FetchJWKS: %v", err)
	}

	// PKCE S256 and single-use state verification.
	pkce, err := oidc.BeginPKCE("https://marrow.local/cb", 2*time.Minute)
	if err != nil {
		t.Fatalf("BeginPKCE: %v", err)
	}
	wantSum := sha256.Sum256([]byte(pkce.CodeVerifier))
	if pkce.CodeChallengeMethod != "S256" || pkce.CodeChallenge != base64.RawURLEncoding.EncodeToString(wantSum[:]) {
		t.Fatalf("invalid PKCE S256 challenge: %+v", pkce)
	}
	if _, err := oidc.VerifyState(pkce.State, time.Now().UTC()); err != nil {
		t.Fatalf("VerifyState: %v", err)
	}
	if _, err := oidc.VerifyState(pkce.State, time.Now().UTC()); err == nil {
		t.Fatal("expected state replay rejected")
	}

	baseClaims := map[string]any{
		"iss": "https://idp.example.com", "sub": "alice-123", "aud": []string{"marrow-web"},
		"exp": now.Add(10 * time.Minute).Unix(), "nbf": now.Add(-time.Minute).Unix(),
		"nonce": pkce.Nonce, "email": "alice@example.com", "groups": []string{"net-ops"},
	}

	for _, tc := range []struct {
		alg, kid string
		priv     any
	}{
		{"RS256", "rsa-1", rsaPriv},
		{"ES256", "ec-1", ecPriv},
		{"EdDSA", "ed-1", edPriv},
	} {
		tok := signTestJWT(t, tc.alg, tc.kid, baseClaims, tc.priv)
		id, err := oidc.VerifyIDToken(tok, pkce.Nonce, now)
		if err != nil {
			t.Fatalf("%s VerifyIDToken: %v", tc.alg, err)
		}
		if id.ExternalSub != "alice-123" || id.Email != "alice@example.com" || len(id.Groups) != 1 {
			t.Fatalf("%s unexpected identity: %+v", tc.alg, id)
		}
	}

	// Reject alg:none, tampered, key-type confusion, expired, future nbf, wrong iss/aud/nonce.
	badTokens := []struct {
		name string
		tok  string
	}{
		{"alg_none", signTestJWT(t, "none", "rsa-1", baseClaims, nil)},
		{"key_confusion", signTestJWT(t, "EdDSA", "rsa-1", baseClaims, edPriv)},
		{"tampered", signTestJWT(t, "EdDSA", "ed-1", baseClaims, edPriv) + "x"},
		{"expired", signTestJWT(t, "EdDSA", "ed-1", map[string]any{"iss": "https://idp.example.com", "sub": "a", "aud": "marrow-web", "exp": now.Add(-time.Second).Unix()}, edPriv)},
		{"future_nbf", signTestJWT(t, "EdDSA", "ed-1", map[string]any{"iss": "https://idp.example.com", "sub": "a", "aud": "marrow-web", "exp": now.Add(time.Hour).Unix(), "nbf": now.Add(time.Minute).Unix()}, edPriv)},
		{"wrong_iss", signTestJWT(t, "EdDSA", "ed-1", map[string]any{"iss": "https://evil.example.com", "sub": "a", "aud": "marrow-web", "exp": now.Add(time.Hour).Unix()}, edPriv)},
		{"wrong_aud", signTestJWT(t, "EdDSA", "ed-1", map[string]any{"iss": "https://idp.example.com", "sub": "a", "aud": "other", "exp": now.Add(time.Hour).Unix()}, edPriv)},
	}
	for _, tc := range badTokens {
		if _, err := oidc.VerifyIDToken(tc.tok, "", now); err == nil {
			t.Fatalf("expected rejection for %s", tc.name)
		}
	}
	// Wrong nonce rejected.
	validEd := signTestJWT(t, "EdDSA", "ed-1", baseClaims, edPriv)
	if _, err := oidc.VerifyIDToken(validEd, "wrong-nonce", now); err == nil {
		t.Fatal("expected nonce mismatch rejected")
	}
	// Reject non-HTTPS non-loopback JWKS URL.
	if err := oidc.FetchJWKS(t.Context(), "http://idp.example.com/jwks"); err == nil {
		t.Fatal("expected plain HTTP remote JWKS URL rejected")
	}
}

func TestIAPAdapter(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen EC: %v", err)
	}
	iap := &IAPAdapter{
		Issuer:     "https://cloud.google.com/iap",
		Audience:   "/projects/123/apps/marrow",
		PublicKeys: map[string]crypto.PublicKey{"iap-1": &ecPriv.PublicKey},
	}
	tok := signTestJWT(t, "ES256", "iap-1", map[string]any{
		"iss": iap.Issuer, "aud": iap.Audience, "sub": "accounts.google.com:42",
		"email": "ops@example.com", "exp": now.Add(5 * time.Minute).Unix(),
	}, ecPriv)
	id, err := iap.VerifyHeaderToken(tok, now)
	if err != nil || id.Email != "ops@example.com" || id.ExternalSub != "accounts.google.com:42" {
		t.Fatalf("VerifyHeaderToken: id=%+v err=%v", id, err)
	}
	bad := signTestJWT(t, "ES256", "iap-1", map[string]any{
		"iss": iap.Issuer, "aud": "/wrong", "sub": "u", "exp": now.Add(5 * time.Minute).Unix(),
	}, ecPriv)
	if _, err := iap.VerifyHeaderToken(bad, now); err == nil {
		t.Fatal("expected wrong IAP audience rejected")
	}
}

func TestMTLSAdapter(t *testing.T) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen EC: %v", err)
	}
	spiffeURI, _ := url.Parse("spiffe://marrow.local/ns/prod/rcn/netbox")
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "netbox.prod"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		DNSNames:     []string{"netbox.prod.internal"},
		URIs:         []*url.URL{spiffeURI},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse cert: %v", err)
	}

	mtls := &MTLSAdapter{AllowedURIs: []string{"spiffe://marrow.local/ns/prod/rcn/netbox"}}
	// Nil or unverified state rejected.
	if _, err := mtls.ExtractIdentity(nil); err == nil {
		t.Fatal("expected nil TLS state rejected")
	}
	if _, err := mtls.ExtractIdentity(&tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}}); err == nil {
		t.Fatal("expected unverified peer certificate rejected")
	}
	id, err := mtls.ExtractIdentity(&tls.ConnectionState{
		PeerCertificates: []*x509.Certificate{cert},
		VerifiedChains:   [][]*x509.Certificate{{cert}},
	})
	if err != nil {
		t.Fatalf("ExtractIdentity: %v", err)
	}
	if id.ExternalSub != spiffeURI.String() || len(id.SANs) != 2 {
		t.Fatalf("unexpected mTLS identity: %+v", id)
	}
}
