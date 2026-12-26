package api

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
)

const (
	defaultIAPHeader     = "Cf-Access-Jwt-Assertion"
	maxOIDCTokenRespSize = 1 << 20
)

// EnterpriseAuthConfig holds optional OIDC, IAP, and mTLS configuration.
type EnterpriseAuthConfig struct {
	OIDCIssuer      string
	OIDCClientID    string
	OIDCAuthURL     string
	OIDCTokenURL    string
	OIDCJWKSURL     string
	OIDCRedirectURL string
	IAPHeader       string
	IAPIssuer       string
	IAPAudience     string
	IAPJWKSURL      string
	TLSCert         string
	TLSKey          string
	TLSClientCA     string
	OIDCAdapter     *auth.OIDCAdapter
	IAPAdapter      *auth.IAPAdapter
	MTLSAdapter     *auth.MTLSAdapter
}

func (s *Server) initEnterpriseAuth(cfg EnterpriseAuthConfig) {
	s.entAuth = cfg
	if strings.TrimSpace(s.entAuth.IAPHeader) == "" {
		s.entAuth.IAPHeader = defaultIAPHeader
	}
	if cfg.OIDCAdapter != nil {
		s.oidc = cfg.OIDCAdapter
		s.oidcJWKSLoaded = cfg.OIDCAdapter.JWKS != nil
	} else if cfg.OIDCIssuer != "" || cfg.OIDCAuthURL != "" || cfg.OIDCClientID != "" {
		s.oidc = &auth.OIDCAdapter{Issuer: cfg.OIDCIssuer, Audience: cfg.OIDCClientID, ClientID: cfg.OIDCClientID}
	}
	if cfg.IAPAdapter != nil {
		s.iap = cfg.IAPAdapter
		s.iapJWKS = cfg.IAPAdapter.JWKS
	} else if cfg.IAPIssuer != "" || cfg.IAPAudience != "" || cfg.IAPJWKSURL != "" {
		s.iap = &auth.IAPAdapter{Issuer: cfg.IAPIssuer, Audience: cfg.IAPAudience}
	}
	if cfg.MTLSAdapter != nil {
		s.mtls = cfg.MTLSAdapter
	} else if cfg.TLSClientCA != "" {
		s.mtls = &auth.MTLSAdapter{}
	}
}

func isPublicOIDCRoute(method, path string) bool {
	return method == http.MethodGet && (path == "/v1/auth/oidc/login" || path == "/v1/auth/oidc/callback")
}

func (s *Server) handleOIDCLogin(w http.ResponseWriter, r *http.Request) {
	if !s.adapterEnabled("oidc") {
		s.recordSecurityAudit(r.Context(), "auth.policy_violation", "unknown", "", "deny", "AUTH_POLICY_VIOLATION", r)
		s.errJSON(w, http.StatusForbidden, "AUTH_POLICY_VIOLATION", "OIDC adapter is disabled by ACL policy.", "Enable oidc in acl.yaml.")
		return
	}
	if s.oidc == nil || s.entAuth.OIDCAuthURL == "" || s.entAuth.OIDCClientID == "" || len(s.signingKey) != ed25519.PrivateKeySize {
		s.errJSON(w, http.StatusNotImplemented, "OIDC_NOT_CONFIGURED", "OIDC login is not configured.", "Configure --oidc-auth-url, --oidc-client-id, and --signing-key.")
		return
	}
	redirectURI := s.entAuth.OIDCRedirectURL
	if redirectURI == "" {
		redirectURI = requestOrigin(r) + "/v1/auth/oidc/callback"
	}
	ch, err := s.oidc.BeginPKCE(redirectURI, defaultChallengeWindow)
	if err != nil {
		s.deny(w, http.StatusInternalServerError, "INTERNAL_ERROR", "", "OIDC PKCE initialization failed.", "Retry shortly.", true)
		return
	}
	u, err := url.Parse(s.entAuth.OIDCAuthURL)
	if err != nil {
		s.errJSON(w, http.StatusInternalServerError, "OIDC_NOT_CONFIGURED", "Invalid OIDC auth URL.", "Fix --oidc-auth-url.")
		return
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", s.entAuth.OIDCClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", "openid profile email groups")
	q.Set("state", ch.State)
	q.Set("nonce", ch.Nonce)
	q.Set("code_challenge", ch.CodeChallenge)
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	fail := func(code string) {
		s.recordSecurityAudit(r.Context(), "auth.oidc.fail", "unknown", "", "deny", code, r)
		http.Redirect(w, r, "/?auth_error="+url.QueryEscape(code), http.StatusFound)
	}
	if !s.adapterEnabled("oidc") || s.oidc == nil || len(s.signingKey) != ed25519.PrivateKeySize {
		fail("OIDC_NOT_CONFIGURED")
		return
	}
	now := s.now().UTC()
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	ch, err := s.oidc.VerifyState(state, now)
	if err != nil {
		fail("OIDC_INVALID_STATE")
		return
	}
	idToken := ""
	if code := strings.TrimSpace(r.URL.Query().Get("code")); code != "" && s.entAuth.OIDCTokenURL != "" {
		idToken, err = s.exchangeOIDCCode(r.Context(), code, ch)
		if err != nil {
			fail("OIDC_EXCHANGE_FAILED")
			return
		}
	} else if s.entAuth.OIDCTokenURL == "" {
		idToken = strings.TrimSpace(r.URL.Query().Get("id_token"))
	}
	if idToken == "" {
		fail("OIDC_MISSING_TOKEN")
		return
	}
	if s.entAuth.OIDCJWKSURL != "" {
		s.jwksMu.Lock()
		if !s.oidcJWKSLoaded {
			if err := s.oidc.FetchJWKS(r.Context(), s.entAuth.OIDCJWKSURL); err != nil {
				s.jwksMu.Unlock()
				fail("OIDC_JWKS_FAILED")
				return
			}
			s.oidcJWKSLoaded = true
		}
		s.jwksMu.Unlock()
	}
	id, err := s.oidc.VerifyIDToken(idToken, ch.Nonce, now)
	if err != nil {
		fail("OIDC_TOKEN_INVALID")
		return
	}
	pid := cmpOr(strings.TrimSpace(id.PrincipalID), strings.TrimSpace(id.ExternalSub))
	if pid == "" {
		pid = strings.TrimSpace(id.Email)
	}
	acl := s.activeACLPolicy()
	if acl == nil {
		fail("ACL_NOT_CONFIGURED")
		return
	}
	cap, matched, err := acl.ResolvePrincipalCapability(pid, "human", id.Groups, id.SANs, "", s.sessionTTL)
	if err != nil || !matched {
		fail("OIDC_FORBIDDEN")
		return
	}
	if cap.TokenID == "" {
		cap.TokenID = randomTokenID()
	}
	cap.IssuedAt, cap.ExpiresAt = now, now.Add(s.sessionTTL)
	_ = s.store.UpsertAuthPrincipal(r.Context(), kernel.AuthPrincipalRecord{
		PrincipalID: pid, PrincipalType: "human", ExternalSub: id.ExternalSub, DisplayName: id.DisplayName, Email: id.Email,
	})
	tok, err := signCapToken(s.signingKey, s.signingKID, cap)
	if err != nil {
		fail("TOKEN_SIGN_FAILED")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookiePlain, Value: tok, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: isHTTPSRequest(r), Expires: cap.ExpiresAt})
	s.touchSessionIdle(w, r, tok, now, false)
	s.recordSecurityAudit(r.Context(), "auth.oidc.ok", pid, "", "allow", "", r)
	http.Redirect(w, r, "/", http.StatusFound)
}

func (s *Server) exchangeOIDCCode(ctx context.Context, code string, ch auth.OIDCPKCEChallenge) (string, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {ch.RedirectURI},
		"client_id":     {s.entAuth.OIDCClientID},
		"code_verifier": {ch.CodeVerifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.entAuth.OIDCTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := s.oidc.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token endpoint returned %d", resp.StatusCode)
	}
	var body struct {
		IDToken string `json:"id_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxOIDCTokenRespSize)).Decode(&body); err != nil {
		return "", err
	}
	if strings.TrimSpace(body.IDToken) == "" {
		return "", errors.New("missing id_token in token response")
	}
	return strings.TrimSpace(body.IDToken), nil
}

func (s *Server) tryEnterpriseRequestAuth(w http.ResponseWriter, r *http.Request, now time.Time) (auth.Capability, bool, bool) {
	acl := s.activeACLPolicy()
	if acl == nil || len(s.signingKey) != ed25519.PrivateKeySize {
		return auth.Capability{}, false, false
	}
	if s.adapterEnabled("iap") && s.iap != nil {
		if rawJWT := strings.TrimSpace(r.Header.Get(s.entAuth.IAPHeader)); rawJWT != "" {
			s.jwksMu.Lock()
			iapCopy := *s.iap
			if s.entAuth.IAPJWKSURL != "" && s.iapJWKS == nil {
				tmp := &auth.OIDCAdapter{}
				if err := tmp.FetchJWKS(r.Context(), s.entAuth.IAPJWKSURL); err == nil {
					s.iapJWKS = tmp.JWKS
				}
			}
			if s.iapJWKS != nil {
				iapCopy.JWKS = s.iapJWKS
			}
			s.jwksMu.Unlock()
			id, err := iapCopy.VerifyHeaderToken(rawJWT, now)
			if err != nil {
				s.recordSecurityAudit(r.Context(), "auth.iap.fail", "unknown", "", "deny", "UNAUTHENTICATED", r)
				s.deny(w, http.StatusUnauthorized, "UNAUTHENTICATED", "iap_auth", "IAP token verification failed.", "Authenticate through the identity proxy.", false)
				return auth.Capability{}, false, true
			}
			return s.finishEnterpriseAuth(w, r, acl, id, "human", now, "auth.iap.ok")
		}
	}
	if s.adapterEnabled("mtls") && s.mtls != nil && r.TLS != nil && len(r.TLS.VerifiedChains) > 0 {
		id, err := s.mtls.ExtractIdentity(r.TLS)
		if err != nil {
			s.recordSecurityAudit(r.Context(), "auth.mtls.fail", "unknown", "", "deny", "UNAUTHENTICATED", r)
			s.deny(w, http.StatusUnauthorized, "UNAUTHENTICATED", "mtls_auth", "mTLS client certificate verification failed.", "Present a valid client certificate.", false)
			return auth.Capability{}, false, true
		}
		return s.finishEnterpriseAuth(w, r, acl, id, "reconciler", now, "auth.mtls.ok")
	}
	return auth.Capability{}, false, false
}

func (s *Server) finishEnterpriseAuth(w http.ResponseWriter, r *http.Request, acl *auth.ACLPolicy, id auth.VerifiedIdentity, defaultType string, now time.Time, event string) (auth.Capability, bool, bool) {
	pid := cmpOr(strings.TrimSpace(id.PrincipalID), strings.TrimSpace(id.ExternalSub))
	if pid == "" {
		pid = strings.TrimSpace(id.Email)
	}
	effTTL := s.sessionTTL
	if (defaultType == "agent" || defaultType == "reconciler") && effTTL > maxBotTokenTTL {
		effTTL = maxBotTokenTTL
	}
	cap, matched, err := acl.ResolvePrincipalCapability(pid, defaultType, id.Groups, id.SANs, "", effTTL)
	if err != nil || !matched {
		s.recordSecurityAudit(r.Context(), event+".denied", cmpOr(pid, "unknown"), "", "deny", "OPERATION_FORBIDDEN", r)
		s.deny(w, http.StatusForbidden, "OPERATION_FORBIDDEN", "acl_policy", "Principal has no matching ACL role binding.", "Bind this principal, group, or SAN in acl.yaml.", false)
		return auth.Capability{}, false, true
	}
	if cap.IssuedAt.IsZero() {
		cap.IssuedAt = now
	}
	if revoked, rErr := s.store.IsPrincipalRevoked(r.Context(), cap.PrincipalID, cap.IssuedAt); rErr != nil {
		s.deny(w, http.StatusInternalServerError, "INTERNAL_ERROR", "", "Principal revocation check failed.", "Retry shortly.", true)
		return auth.Capability{}, false, true
	} else if revoked {
		s.recordSecurityAudit(r.Context(), "auth.revoked", cap.PrincipalID, cap.ActorID, "deny", "PRINCIPAL_REVOKED", r)
		s.deny(w, http.StatusUnauthorized, "PRINCIPAL_REVOKED", "revoked_principals", "Principal token was revoked.", "Contact an administrator.", false)
		return auth.Capability{}, false, true
	}
	return cap, true, false
}

func buildTLSConfig(cfg EnterpriseAuthConfig) (*tls.Config, error) {
	if strings.TrimSpace(cfg.TLSCert) == "" || strings.TrimSpace(cfg.TLSKey) == "" {
		return nil, nil
	}
	tc := &tls.Config{MinVersion: tls.VersionTLS13}
	if caPath := strings.TrimSpace(cfg.TLSClientCA); caPath != "" {
		pemBytes, err := os.ReadFile(caPath)
		if err != nil {
			return nil, fmt.Errorf("read --tls-client-ca: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, errors.New("no valid PEM certificates found in --tls-client-ca")
		}
		tc.ClientCAs = pool
		tc.ClientAuth = tls.VerifyClientCertIfGiven
	}
	return tc, nil
}
