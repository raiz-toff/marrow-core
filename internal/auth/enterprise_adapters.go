package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	maxJWKSBytes     = 1 << 20
	minRSAModulusBit = 2048
)

// JWK holds one JSON Web Key entry for RS256, ES256, or EdDSA verification.
type JWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv,omitempty"`
	Alg string `json:"alg,omitempty"`
	Use string `json:"use,omitempty"`
	Kid string `json:"kid,omitempty"`
	N   string `json:"n,omitempty"`
	E   string `json:"e,omitempty"`
	X   string `json:"x,omitempty"`
	Y   string `json:"y,omitempty"`
}

// JWKSet holds a list of public JSON Web Keys.
type JWKSet struct {
	Keys []JWK `json:"keys"`
}

// VerifiedIdentity holds normalized identity claims from an enterprise adapter.
type VerifiedIdentity struct {
	PrincipalID string
	ExternalSub string
	DisplayName string
	Email       string
	Groups      []string
	SANs        []string
	Issuer      string
	ExpiresAt   time.Time
}

// OIDCPKCEChallenge stores a single-use PKCE S256 login challenge.
type OIDCPKCEChallenge struct {
	State               string
	Nonce               string
	CodeVerifier        string
	CodeChallenge       string
	CodeChallengeMethod string
	RedirectURI         string
	ExpiresAt           time.Time
}

type oidcStateEntry struct {
	stateHash [32]byte
	challenge OIDCPKCEChallenge
}

// OIDCAdapter verifies OIDC PKCE state and signed ID tokens using Go stdlib.
type OIDCAdapter struct {
	Issuer     string
	Audience   string
	ClientID   string
	JWKS       *JWKSet
	HTTPClient *http.Client

	mu     sync.Mutex
	states []oidcStateEntry
}

// BeginPKCE creates a CSPRNG S256 PKCE challenge, state, and nonce.
func (a *OIDCAdapter) BeginPKCE(redirectURI string, ttl time.Duration) (OIDCPKCEChallenge, error) {
	effTTL, err := boundChallengeTTL(ttl)
	if err != nil {
		return OIDCPKCEChallenge{}, err
	}
	state, stateHash, err := randomChallengeAndHash()
	if err != nil {
		return OIDCPKCEChallenge{}, err
	}
	nonce, _, err := randomChallengeAndHash()
	if err != nil {
		return OIDCPKCEChallenge{}, err
	}
	verifier, _, err := randomChallengeAndHash()
	if err != nil {
		return OIDCPKCEChallenge{}, err
	}
	sum := sha256.Sum256([]byte(verifier))
	ch := OIDCPKCEChallenge{
		State:               state,
		Nonce:               nonce,
		CodeVerifier:        verifier,
		CodeChallenge:       base64.RawURLEncoding.EncodeToString(sum[:]),
		CodeChallengeMethod: "S256",
		RedirectURI:         strings.TrimSpace(redirectURI),
		ExpiresAt:           time.Now().UTC().Add(effTTL),
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.purgeStatesLocked(time.Now().UTC())
	a.states = append(a.states, oidcStateEntry{stateHash: stateHash, challenge: ch})
	return ch, nil
}

// VerifyState validates and consumes a single-use OIDC state parameter.
func (a *OIDCAdapter) VerifyState(state string, now time.Time) (OIDCPKCEChallenge, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if strings.TrimSpace(state) == "" {
		return OIDCPKCEChallenge{}, errors.New("OIDC state is required")
	}
	digest := sha256.Sum256([]byte(state))

	a.mu.Lock()
	defer a.mu.Unlock()
	a.purgeStatesLocked(now)

	matchIdx := -1
	for i := range a.states {
		if subtle.ConstantTimeCompare(a.states[i].stateHash[:], digest[:]) == 1 {
			matchIdx = i
		}
	}
	if matchIdx < 0 {
		return OIDCPKCEChallenge{}, errors.New("invalid or expired OIDC state")
	}
	ent := a.states[matchIdx]
	a.states = append(a.states[:matchIdx], a.states[matchIdx+1:]...)
	if now.After(ent.challenge.ExpiresAt) {
		return OIDCPKCEChallenge{}, errors.New("invalid or expired OIDC state")
	}
	return ent.challenge, nil
}

func (a *OIDCAdapter) purgeStatesLocked(now time.Time) {
	kept := a.states[:0]
	for _, ent := range a.states {
		if !now.After(ent.challenge.ExpiresAt) {
			kept = append(kept, ent)
		}
	}
	a.states = kept
}

// FetchJWKS downloads and validates a remote JWKS document into a.JWKS.
func (a *OIDCAdapter) FetchJWKS(ctx context.Context, jwksURL string) error {
	u, err := url.Parse(strings.TrimSpace(jwksURL))
	if err != nil || u.Host == "" {
		return errors.New("invalid JWKS URL")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackHost(u.Hostname())) {
		return fmt.Errorf("JWKS URL must use https (got %q)", u.Scheme)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	client := a.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("fetch JWKS: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch JWKS returned HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxJWKSBytes+1))
	if err != nil {
		return fmt.Errorf("read JWKS body: %w", err)
	}
	if len(raw) > maxJWKSBytes {
		return errors.New("JWKS response exceeds 1 MiB limit")
	}
	var set JWKSet
	if err := json.Unmarshal(raw, &set); err != nil {
		return fmt.Errorf("decode JWKS JSON: %w", err)
	}
	if len(set.Keys) == 0 {
		return errors.New("JWKS contains no keys")
	}
	for i, k := range set.Keys {
		if _, _, err := parseJWK(k); err != nil {
			return fmt.Errorf("invalid JWK at index %d: %w", i, err)
		}
	}
	a.mu.Lock()
	a.JWKS = &set
	a.mu.Unlock()
	return nil
}

// VerifyIDToken validates an OIDC ID token signature, claims, and optional nonce.
func (a *OIDCAdapter) VerifyIDToken(rawJWT, expectedNonce string, now time.Time) (VerifiedIdentity, error) {
	aud := a.Audience
	if aud == "" {
		aud = a.ClientID
	}
	a.mu.Lock()
	jwks := a.JWKS
	a.mu.Unlock()
	return verifyJWT(rawJWT, a.Issuer, aud, expectedNonce, jwks, nil, now)
}

// IAPAdapter validates signed identity-aware proxy JWT assertion headers.
type IAPAdapter struct {
	Issuer     string
	Audience   string
	JWKS       *JWKSet
	PublicKeys map[string]crypto.PublicKey
}

// VerifyHeaderToken validates a proxy-signed JWT header against issuer, audience, and keys.
func (a *IAPAdapter) VerifyHeaderToken(rawJWT string, now time.Time) (VerifiedIdentity, error) {
	return verifyJWT(rawJWT, a.Issuer, a.Audience, "", a.JWKS, a.PublicKeys, now)
}

// MTLSAdapter extracts verified peer certificate identity and SANs from TLS state.
type MTLSAdapter struct {
	AllowedDNS  []string
	AllowedURIs []string
}

// ExtractIdentity returns a VerifiedIdentity from a verified TLS peer certificate.
func (a *MTLSAdapter) ExtractIdentity(state *tls.ConnectionState) (VerifiedIdentity, error) {
	if state == nil || len(state.PeerCertificates) == 0 || len(state.VerifiedChains) == 0 {
		return VerifiedIdentity{}, errors.New("mTLS requires a verified client certificate chain")
	}
	leaf := state.PeerCertificates[0]
	now := time.Now().UTC()
	if now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) {
		return VerifiedIdentity{}, errors.New("mTLS client certificate is outside its validity window")
	}

	sans := make([]string, 0, len(leaf.DNSNames)+len(leaf.EmailAddresses)+len(leaf.URIs))
	uriStrings := make([]string, 0, len(leaf.URIs))
	for _, u := range leaf.URIs {
		if u != nil && u.String() != "" {
			uriStrings = append(uriStrings, u.String())
			sans = append(sans, u.String())
		}
	}
	sans = append(sans, leaf.EmailAddresses...)
	sans = append(sans, leaf.DNSNames...)

	if len(a.AllowedDNS) > 0 && !anyMatch(leaf.DNSNames, a.AllowedDNS) {
		return VerifiedIdentity{}, errors.New("mTLS certificate DNS SAN is not permitted")
	}
	if len(a.AllowedURIs) > 0 && !anyMatch(uriStrings, a.AllowedURIs) {
		return VerifiedIdentity{}, errors.New("mTLS certificate URI SAN is not permitted")
	}

	sub := ""
	switch {
	case len(uriStrings) > 0:
		sub = uriStrings[0]
	case len(leaf.EmailAddresses) > 0:
		sub = leaf.EmailAddresses[0]
	case len(leaf.DNSNames) > 0:
		sub = leaf.DNSNames[0]
	default:
		sub = strings.TrimSpace(leaf.Subject.CommonName)
	}
	if sub == "" {
		return VerifiedIdentity{}, errors.New("mTLS certificate contains no usable SAN or subject CN")
	}

	email := ""
	if len(leaf.EmailAddresses) > 0 {
		email = leaf.EmailAddresses[0]
	}
	return VerifiedIdentity{
		PrincipalID: "mtls:" + sub,
		ExternalSub: sub,
		DisplayName: leaf.Subject.CommonName,
		Email:       email,
		SANs:        sans,
		Issuer:      leaf.Issuer.CommonName,
		ExpiresAt:   leaf.NotAfter.UTC(),
	}, nil
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

type jwtClaims struct {
	Iss    string          `json:"iss"`
	Sub    string          `json:"sub"`
	Aud    json.RawMessage `json:"aud"`
	Exp    *int64          `json:"exp"`
	Nbf    *int64          `json:"nbf"`
	Iat    *int64          `json:"iat"`
	Nonce  string          `json:"nonce"`
	Email  string          `json:"email"`
	Name   string          `json:"name"`
	Groups []string        `json:"groups"`
}

type parsedKey struct {
	kid string
	alg string
	pub crypto.PublicKey
}

func verifyJWT(rawJWT, wantIssuer, wantAudience, wantNonce string, jwks *JWKSet, staticKeys map[string]crypto.PublicKey, now time.Time) (VerifiedIdentity, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if strings.ContainsAny(rawJWT, " \t\r\n=") {
		return VerifiedIdentity{}, errors.New("JWT contains whitespace or padding")
	}
	parts := strings.Split(rawJWT, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return VerifiedIdentity{}, errors.New("invalid JWT format")
	}
	strict := base64.RawURLEncoding.Strict()
	hdrBytes, err := strict.DecodeString(parts[0])
	if err != nil {
		return VerifiedIdentity{}, errors.New("invalid JWT header encoding")
	}
	payBytes, err := strict.DecodeString(parts[1])
	if err != nil {
		return VerifiedIdentity{}, errors.New("invalid JWT payload encoding")
	}
	sigBytes, err := strict.DecodeString(parts[2])
	if err != nil || len(sigBytes) == 0 {
		return VerifiedIdentity{}, errors.New("invalid JWT signature encoding")
	}
	if err := validateUniqueJSONObject(hdrBytes); err != nil {
		return VerifiedIdentity{}, fmt.Errorf("invalid JWT header JSON: %w", err)
	}
	if err := validateUniqueJSONObject(payBytes); err != nil {
		return VerifiedIdentity{}, fmt.Errorf("invalid JWT payload JSON: %w", err)
	}

	var hdr jwtHeader
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return VerifiedIdentity{}, fmt.Errorf("decode JWT header: %w", err)
	}
	if hdr.Alg != "RS256" && hdr.Alg != "ES256" && hdr.Alg != "EdDSA" {
		return VerifiedIdentity{}, fmt.Errorf("unsupported or forbidden JWT alg %q", hdr.Alg)
	}

	keys, err := collectCandidateKeys(hdr.Alg, hdr.Kid, jwks, staticKeys)
	if err != nil || len(keys) == 0 {
		return VerifiedIdentity{}, errors.New("no matching JWT verification key")
	}
	signingInput := []byte(parts[0] + "." + parts[1])
	verified := false
	for _, k := range keys {
		if verifyJWTSignature(hdr.Alg, k.pub, signingInput, sigBytes) == nil {
			verified = true
			break
		}
	}
	if !verified {
		return VerifiedIdentity{}, errors.New("invalid JWT signature")
	}

	var claims jwtClaims
	if err := json.Unmarshal(payBytes, &claims); err != nil {
		return VerifiedIdentity{}, fmt.Errorf("decode JWT claims: %w", err)
	}
	if claims.Exp == nil {
		return VerifiedIdentity{}, errors.New("JWT missing required exp claim")
	}
	expTime := time.Unix(*claims.Exp, 0).UTC()
	if !now.Before(expTime) {
		return VerifiedIdentity{}, errors.New("JWT is expired")
	}
	if claims.Nbf != nil && now.Add(maxClockSkew).Before(time.Unix(*claims.Nbf, 0).UTC()) {
		return VerifiedIdentity{}, errors.New("JWT is not yet valid")
	}
	if claims.Iat != nil && time.Unix(*claims.Iat, 0).UTC().After(now.Add(maxClockSkew)) {
		return VerifiedIdentity{}, errors.New("JWT iat is in the future")
	}
	if wantIssuer != "" && claims.Iss != wantIssuer {
		return VerifiedIdentity{}, fmt.Errorf("JWT issuer mismatch: got %q", claims.Iss)
	}
	if wantAudience != "" && !jwtAudienceContains(claims.Aud, wantAudience) {
		return VerifiedIdentity{}, errors.New("JWT audience mismatch")
	}
	if wantNonce != "" && subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(wantNonce)) != 1 {
		return VerifiedIdentity{}, errors.New("JWT nonce mismatch")
	}
	if strings.TrimSpace(claims.Sub) == "" {
		return VerifiedIdentity{}, errors.New("JWT missing required sub claim")
	}

	pid := claims.Sub
	if !strings.Contains(pid, "_") && !strings.Contains(pid, ":") {
		pid = "oidc:" + claims.Sub
	}
	return VerifiedIdentity{
		PrincipalID: pid,
		ExternalSub: claims.Sub,
		DisplayName: claims.Name,
		Email:       claims.Email,
		Groups:      slices.Clone(claims.Groups),
		Issuer:      claims.Iss,
		ExpiresAt:   expTime,
	}, nil
}

func collectCandidateKeys(alg, kid string, jwks *JWKSet, staticKeys map[string]crypto.PublicKey) ([]parsedKey, error) {
	out := make([]parsedKey, 0)
	if jwks != nil {
		for _, k := range jwks.Keys {
			if kid != "" && k.Kid != kid {
				continue
			}
			pub, kAlg, err := parseJWK(k)
			if err != nil {
				return nil, err
			}
			if kAlg != "" && kAlg != alg {
				continue
			}
			if keyMatchesAlg(pub, alg) {
				out = append(out, parsedKey{kid: k.Kid, alg: alg, pub: pub})
			}
		}
	}
	for kID, pub := range staticKeys {
		if kid != "" && kID != kid {
			continue
		}
		if keyMatchesAlg(pub, alg) {
			out = append(out, parsedKey{kid: kID, alg: alg, pub: pub})
		}
	}
	return out, nil
}

func keyMatchesAlg(pub crypto.PublicKey, alg string) bool {
	switch alg {
	case "RS256":
		r, ok := pub.(*rsa.PublicKey)
		return ok && r.N.BitLen() >= minRSAModulusBit
	case "ES256":
		e, ok := pub.(*ecdsa.PublicKey)
		return ok && e.Curve == elliptic.P256()
	case "EdDSA":
		ed, ok := pub.(ed25519.PublicKey)
		return ok && len(ed) == ed25519.PublicKeySize
	default:
		return false
	}
}

func verifyJWTSignature(alg string, pub crypto.PublicKey, signingInput, sig []byte) error {
	switch alg {
	case "RS256":
		r, ok := pub.(*rsa.PublicKey)
		if !ok || r.N.BitLen() < minRSAModulusBit {
			return errors.New("invalid RSA key for RS256")
		}
		digest := sha256.Sum256(signingInput)
		return rsa.VerifyPKCS1v15(r, crypto.SHA256, digest[:], sig)
	case "ES256":
		e, ok := pub.(*ecdsa.PublicKey)
		if !ok || e.Curve != elliptic.P256() || len(sig) != 64 {
			return errors.New("invalid key or signature length for ES256")
		}
		digest := sha256.Sum256(signingInput)
		r := new(big.Int).SetBytes(sig[:32])
		s := new(big.Int).SetBytes(sig[32:])
		if !ecdsa.Verify(e, digest[:], r, s) {
			return errors.New("ES256 signature verification failed")
		}
		return nil
	case "EdDSA":
		ed, ok := pub.(ed25519.PublicKey)
		if !ok || len(ed) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
			return errors.New("invalid key or signature length for EdDSA")
		}
		if !ed25519.Verify(ed, signingInput, sig) {
			return errors.New("EdDSA signature verification failed")
		}
		return nil
	default:
		return fmt.Errorf("unsupported JWT alg %q", alg)
	}
}

func parseJWK(k JWK) (crypto.PublicKey, string, error) {
	strict := base64.RawURLEncoding.Strict()
	switch k.Kty {
	case "RSA":
		if k.Alg != "" && k.Alg != "RS256" {
			return nil, "", fmt.Errorf("unsupported RSA JWK alg %q", k.Alg)
		}
		nb, err := strict.DecodeString(k.N)
		if err != nil || len(nb) == 0 {
			return nil, "", errors.New("invalid RSA JWK modulus")
		}
		eb, err := strict.DecodeString(k.E)
		if err != nil || len(eb) == 0 || len(eb) > 8 {
			return nil, "", errors.New("invalid RSA JWK exponent")
		}
		n := new(big.Int).SetBytes(nb)
		e := int(new(big.Int).SetBytes(eb).Int64())
		if n.BitLen() < minRSAModulusBit || e <= 1 || e%2 == 0 {
			return nil, "", errors.New("RSA JWK parameters out of bounds")
		}
		return &rsa.PublicKey{N: n, E: e}, "RS256", nil
	case "EC":
		if k.Crv != "P-256" || (k.Alg != "" && k.Alg != "ES256") {
			return nil, "", errors.New("only P-256 ES256 EC JWKs are supported")
		}
		xb, err := strict.DecodeString(k.X)
		if err != nil || len(xb) != 32 {
			return nil, "", errors.New("invalid EC JWK x coordinate")
		}
		yb, err := strict.DecodeString(k.Y)
		if err != nil || len(yb) != 32 {
			return nil, "", errors.New("invalid EC JWK y coordinate")
		}
		var uncompressed [65]byte
		uncompressed[0] = 0x04
		copy(uncompressed[1:33], xb)
		copy(uncompressed[33:65], yb)
		pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), uncompressed[:])
		if err != nil {
			return nil, "", errors.New("EC JWK point is not on P-256 curve")
		}
		return pub, "ES256", nil
	case "OKP":
		if k.Crv != "Ed25519" || (k.Alg != "" && k.Alg != "EdDSA") {
			return nil, "", errors.New("only Ed25519 EdDSA OKP JWKs are supported")
		}
		xb, err := strict.DecodeString(k.X)
		if err != nil || len(xb) != ed25519.PublicKeySize {
			return nil, "", errors.New("invalid OKP JWK public key length")
		}
		return ed25519.PublicKey(xb), "EdDSA", nil
	default:
		return nil, "", fmt.Errorf("unsupported JWK kty %q", k.Kty)
	}
}

func jwtAudienceContains(raw json.RawMessage, want string) bool {
	if len(raw) == 0 {
		return false
	}
	var single string
	if json.Unmarshal(raw, &single) == nil {
		return single == want
	}
	var multi []string
	if json.Unmarshal(raw, &multi) == nil {
		return slices.Contains(multi, want)
	}
	return false
}

func anyMatch(actual, allowed []string) bool {
	for _, s := range actual {
		if slices.Contains(allowed, s) {
			return true
		}
	}
	return false
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
