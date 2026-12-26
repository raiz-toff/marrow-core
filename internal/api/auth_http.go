package api

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
)

const (
	defaultSessionTTL      = time.Hour
	defaultBotTokenTTL     = 15 * time.Minute
	maxBotTokenTTL         = 15 * time.Minute
	defaultChallengeWindow = 5 * time.Minute
	defaultPolicyProfile   = "standard"
)

type (
	authMethodsResponse struct {
		Mode               string   `json:"mode"`
		PolicyProfile      string   `json:"policy_profile"`
		Adapters           []string `json:"adapters"`
		SessionTTLSeconds  int64    `json:"session_ttl_seconds"`
		IdleTimeoutSeconds int64    `json:"idle_timeout_seconds"`
	}
	authLoginRequest struct {
		Adapter  string `json:"adapter"`
		Ticket   string `json:"ticket,omitempty"`
		Username string `json:"username,omitempty"`
		Password string `json:"password,omitempty"`
	}
	authLoginResponse struct {
		PrincipalID   string `json:"principal_id"`
		ActorID       string `json:"actor_id,omitempty"`
		PrincipalType string `json:"principal_type"`
		ExpiresAt     string `json:"expires_at"`
		Token         string `json:"token"`
	}
	passkeyFinishRequest struct {
		ChallengeID       string `json:"challenge_id"`
		CredentialID      string `json:"credential_id"`
		AuthenticatorData string `json:"authenticator_data"`
		ClientDataJSON    string `json:"client_data_json"`
		Signature         string `json:"signature"`
	}
	passkeyRegisterRequest struct {
		CredentialID string `json:"credential_id"`
		PublicKey    string `json:"public_key"`
		Alg          string `json:"alg"`
		Label        string `json:"label,omitempty"`
	}
	botTokenRequest struct {
		Action      string `json:"action"`
		PrincipalID string `json:"principal_id"`
		ChallengeID string `json:"challenge_id,omitempty"`
		Signature   string `json:"signature,omitempty"`
		TTLSeconds  int64  `json:"ttl_seconds,omitempty"`
	}
	approvalPolicyDTO struct {
		Require4Eyes    bool `json:"require_4eyes"`
		EnforceOnAdmins bool `json:"enforce_on_admins"`
	}
)

func isPublicAuthRoute(method, path string) bool {
	if method == http.MethodGet && path == "/v1/auth/methods" {
		return true
	}
	if method != http.MethodPost {
		return false
	}
	switch path {
	case "/v1/auth/login", "/v1/auth/passkey/begin", "/v1/auth/passkey/finish", "/v1/auth/token", "/v1/auth/logout":
		return true
	default:
		return false
	}
}

func (s *Server) activeACLPolicy() *auth.ACLPolicy {
	if s.aclStore == nil {
		return nil
	}
	return s.aclStore.Load()
}

func (s *Server) authPolicyProfile() string {
	if p := s.activeACLPolicy(); p != nil && p.PolicyProfile != "" {
		return p.PolicyProfile
	}
	return defaultPolicyProfile
}

func (s *Server) enabledAuthAdapters() []string {
	if p := s.activeACLPolicy(); p != nil {
		out := make([]string, 0, len(p.EnabledAdapters))
		for _, a := range p.EnabledAdapters {
			if a == "userpass" && p.PolicyProfile == "enterprise" {
				continue
			}
			out = append(out, a)
		}
		return out
	}
	return []string{"cli-login", "passkey", "bot-keypair"}
}

func (s *Server) adapterEnabled(name string) bool {
	if p := s.activeACLPolicy(); p != nil {
		if name == "userpass" && p.PolicyProfile == "enterprise" {
			return false
		}
		return p.AllowsAdapter(name)
	}
	return name == "cli-login" || name == "passkey" || name == "bot-keypair"
}

func (s *Server) handleAuthMethods(w http.ResponseWriter, _ *http.Request) {
	mode := "external"
	if len(s.signingKey) == ed25519.PrivateKeySize {
		mode = "local"
	}
	s.writeJSON(w, http.StatusOK, authMethodsResponse{Mode: mode, PolicyProfile: s.authPolicyProfile(), Adapters: s.enabledAuthAdapters(), SessionTTLSeconds: int64(s.sessionTTL.Seconds()), IdleTimeoutSeconds: int64(s.sessionIdleTimeout.Seconds())})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	var req authLoginRequest
	if _, ok := s.readStrictJSON(w, r, s.maxBodyBytes, &req); !ok {
		return
	}
	adapter := strings.TrimSpace(req.Adapter)
	switch adapter {
	case "cli-login":
		s.loginCLITicket(w, r, req.Ticket)
	case "userpass":
		s.loginUserPass(w, r, req.Username, req.Password)
	default:
		s.errJSON(w, http.StatusBadRequest, "INVALID_REQUEST", fmt.Sprintf("Unsupported login adapter %q.", adapter), "Use cli-login or userpass.")
	}
}

func (s *Server) loginCLITicket(w http.ResponseWriter, r *http.Request, ticket string) {
	if !s.requireLocalSigning(w, r) {
		return
	}
	if !s.adapterEnabled("cli-login") {
		s.recordSecurityAudit(r.Context(), "auth.policy_violation", "unknown", "", "deny", "AUTH_POLICY_VIOLATION", r)
		s.errJSON(w, http.StatusForbidden, "AUTH_POLICY_VIOLATION", "CLI login adapter is disabled by ACL policy.", "Enable cli-login in acl.yaml.")
		return
	}
	now := s.now().UTC()
	rawTicket := strings.TrimSpace(ticket)
	pid, ptype, err := s.cliLogin.RedeemTicket(rawTicket, now)
	if err != nil && s.store != nil {
		if creds, lErr := s.store.ListAuthCredentials(r.Context(), "", "cli-login"); lErr == nil {
			for _, c := range creds {
				if c.DisabledAt != nil || !s.cliLogin.VerifyPersistedTicketHash(rawTicket, c.PublicKeyOrHash) {
					continue
				}
				expStr, _ := c.Metadata["expires_at"].(string)
				expTime, pErr := time.Parse(time.RFC3339, expStr)
				if pErr != nil || now.After(expTime) {
					continue
				}
				if dErr := s.store.DisableAuthCredential(r.Context(), c.CredentialID); dErr != nil {
					continue
				}
				pid = c.PrincipalID
				ptype, _ = c.Metadata["principal_type"].(string)
				if ptype == "" {
					ptype = "human"
				}
				err = nil
				break
			}
		}
	}
	if err != nil {
		s.recordSecurityAudit(r.Context(), "auth.login.fail", "unknown", "", "deny", "UNAUTHENTICATED", r)
		s.errJSON(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Invalid or expired CLI login ticket.", "Run marrow auth login to obtain a fresh ticket.")
		return
	}
	s.issueSessionResponse(w, r, pid, ptype, "", s.sessionTTL, now, "auth.login.ok")
}

func (s *Server) loginUserPass(w http.ResponseWriter, r *http.Request, username, password string) {
	profile, enabled := s.authPolicyProfile(), s.adapterEnabled("userpass")
	up, err := auth.NewUserPassAdapter(profile, enabled)
	if !enabled || profile == "enterprise" || err != nil {
		s.recordSecurityAudit(r.Context(), "auth.policy_violation", cmpOr(strings.TrimSpace(username), "unknown"), "", "deny", "AUTH_POLICY_VIOLATION", r)
		s.errJSON(w, http.StatusForbidden, "AUTH_POLICY_VIOLATION", "Password authentication is forbidden by policy.", "Use passkey or cli-login instead.")
		return
	}
	if !s.requireLocalSigning(w, r) {
		return
	}
	pid := strings.TrimSpace(username)
	if pid == "" || password == "" {
		s.recordSecurityAudit(r.Context(), "auth.login.fail", cmpOr(pid, "unknown"), "", "deny", "UNAUTHENTICATED", r)
		s.errJSON(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Invalid username or password.", "Check credentials and retry.")
		return
	}
	creds, err := s.store.ListAuthCredentials(r.Context(), pid, "userpass")
	if err != nil {
		s.deny(w, http.StatusInternalServerError, "INTERNAL_ERROR", "", "Credential lookup failed.", "Retry after checking database availability.", true)
		return
	}
	verified := false
	for _, c := range creds {
		if c.DisabledAt != nil {
			continue
		}
		if up.VerifyPassword(password, c.PublicKeyOrHash) == nil {
			verified = true
			break
		}
	}
	if !verified {
		s.recordSecurityAudit(r.Context(), "auth.login.fail", pid, "", "deny", "UNAUTHENTICATED", r)
		s.errJSON(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Invalid username or password.", "Check credentials and retry.")
		return
	}
	s.issueSessionResponse(w, r, pid, "human", "", s.sessionTTL, s.now().UTC(), "auth.login.ok")
}

func (s *Server) handlePasskeyBegin(w http.ResponseWriter, r *http.Request) {
	if !s.requireLocalSigning(w, r) {
		return
	}
	if !s.adapterEnabled("passkey") {
		s.recordSecurityAudit(r.Context(), "auth.policy_violation", "unknown", "", "deny", "AUTH_POLICY_VIOLATION", r)
		s.errJSON(w, http.StatusForbidden, "AUTH_POLICY_VIOLATION", "Passkey adapter is disabled by ACL policy.", "Enable passkey in acl.yaml.")
		return
	}
	var req struct {
		PrincipalID string `json:"principal_id,omitempty"`
	}
	if !s.readOptionalStrictJSON(w, r, &req) {
		return
	}
	pid := strings.TrimSpace(req.PrincipalID)
	var allow []string
	if pid != "" {
		creds, err := s.store.ListAuthCredentials(r.Context(), pid, "passkey")
		if err != nil {
			s.deny(w, http.StatusInternalServerError, "INTERNAL_ERROR", "", "Passkey lookup failed.", "Retry after checking database availability.", true)
			return
		}
		for _, c := range creds {
			if c.DisabledAt == nil && c.CredentialID != "" {
				allow = append(allow, c.CredentialID)
			}
		}
	}
	ch, _, err := s.passkey.BeginChallenge("assert", pid, defaultChallengeWindow)
	if err != nil {
		s.deny(w, http.StatusInternalServerError, "INTERNAL_ERROR", "", "Challenge creation failed.", "Retry shortly.", true)
		return
	}
	rpID := r.Host
	if host, _, ok := strings.Cut(rpID, ":"); ok {
		rpID = host
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"challenge_id": ch, "challenge": ch, "rp_id": rpID, "allow_credentials": allow, "timeout_ms": 60000})
}

func (s *Server) handlePasskeyFinish(w http.ResponseWriter, r *http.Request) {
	if !s.requireLocalSigning(w, r) {
		return
	}
	if !s.adapterEnabled("passkey") {
		s.recordSecurityAudit(r.Context(), "auth.policy_violation", "unknown", "", "deny", "AUTH_POLICY_VIOLATION", r)
		s.errJSON(w, http.StatusForbidden, "AUTH_POLICY_VIOLATION", "Passkey adapter is disabled by ACL policy.", "Enable passkey in acl.yaml.")
		return
	}
	var req passkeyFinishRequest
	if _, ok := s.readStrictJSON(w, r, s.maxBodyBytes, &req); !ok {
		return
	}
	credID := strings.TrimSpace(req.CredentialID)
	ch := strings.TrimSpace(req.ChallengeID)
	if ch == "" || credID == "" {
		s.errJSON(w, http.StatusBadRequest, "INVALID_REQUEST", "challenge_id and credential_id are required.", "Complete passkey begin first.")
		return
	}
	authData, err1 := decodeB64URL(req.AuthenticatorData)
	clientData, err2 := decodeB64URL(req.ClientDataJSON)
	sig, err3 := decodeB64URL(req.Signature)
	if err1 != nil || err2 != nil || err3 != nil {
		s.errJSON(w, http.StatusBadRequest, "INVALID_REQUEST", "Passkey assertion fields must be base64url encoded.", "Re-encode assertion fields.")
		return
	}
	creds, err := s.store.ListAuthCredentials(r.Context(), "", "passkey")
	if err != nil {
		s.deny(w, http.StatusInternalServerError, "INTERNAL_ERROR", "", "Passkey lookup failed.", "Retry after checking database availability.", true)
		return
	}
	var match *kernel.AuthCredentialRecord
	for i := range creds {
		if creds[i].DisabledAt == nil && creds[i].CredentialID == credID {
			match = &creds[i]
			break
		}
	}
	if match == nil {
		s.recordSecurityAudit(r.Context(), "auth.passkey.fail", "unknown", "", "deny", "UNAUTHENTICATED", r)
		s.errJSON(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Unknown or disabled passkey credential.", "Register a passkey before signing in.")
		return
	}
	origin := requestOrigin(r)
	now := s.now().UTC()
	if err := s.passkey.VerifyAssertion(ch, origin, match.PublicKeyOrHash, authData, clientData, sig, now); err != nil {
		s.recordSecurityAudit(r.Context(), "auth.passkey.fail", match.PrincipalID, "", "deny", "UNAUTHENTICATED", r)
		s.errJSON(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Passkey assertion verification failed.", "Retry passkey sign-in.")
		return
	}
	s.issueSessionResponse(w, r, match.PrincipalID, "human", "", s.sessionTTL, now, "auth.passkey.ok")
}

func (s *Server) handlePasskeyRegister(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	var req passkeyRegisterRequest
	if _, ok := s.readStrictJSON(w, r, s.maxBodyBytes, &req); !ok {
		return
	}
	credID := strings.TrimSpace(req.CredentialID)
	alg := strings.TrimSpace(req.Alg)
	if credID == "" || (alg != "ES256" && alg != "EdDSA") {
		s.errJSON(w, http.StatusBadRequest, "INVALID_REQUEST", "credential_id and alg (ES256|EdDSA) are required.", "Provide a valid passkey credential.")
		return
	}
	pubBytes, err := decodeB64URL(req.PublicKey)
	if err != nil || len(pubBytes) == 0 {
		s.errJSON(w, http.StatusBadRequest, "INVALID_REQUEST", "public_key must be base64url encoded.", "Provide a DER/raw public key.")
		return
	}
	if err := s.store.UpsertAuthCredential(r.Context(), kernel.AuthCredentialRecord{CredentialID: credID, PrincipalID: cap.PrincipalID, AdapterKind: "passkey", PublicKeyOrHash: pubBytes, Metadata: map[string]any{"alg": alg, "label": strings.TrimSpace(req.Label)}}); err != nil {
		s.deny(w, http.StatusInternalServerError, "INTERNAL_ERROR", "", "Passkey registration failed.", "Retry after checking database availability.", true)
		return
	}
	s.recordSecurityAudit(r.Context(), "auth.passkey.register", cap.PrincipalID, cap.ActorID, "allow", "", r)
	s.writeJSON(w, http.StatusCreated, map[string]any{"credential_id": credID, "principal_id": cap.PrincipalID, "alg": alg})
}

func (s *Server) handleBotToken(w http.ResponseWriter, r *http.Request) {
	if !s.requireLocalSigning(w, r) {
		return
	}
	if !s.adapterEnabled("bot-keypair") {
		s.recordSecurityAudit(r.Context(), "auth.policy_violation", "unknown", "", "deny", "AUTH_POLICY_VIOLATION", r)
		s.errJSON(w, http.StatusForbidden, "AUTH_POLICY_VIOLATION", "Bot keypair adapter is disabled by ACL policy.", "Enable bot-keypair in acl.yaml.")
		return
	}
	var req botTokenRequest
	if _, ok := s.readStrictJSON(w, r, s.maxBodyBytes, &req); !ok {
		return
	}
	pid := strings.TrimSpace(req.PrincipalID)
	if pid == "" {
		s.errJSON(w, http.StatusBadRequest, "INVALID_REQUEST", "principal_id is required.", "Specify the bot principal id.")
		return
	}
	switch strings.TrimSpace(req.Action) {
	case "challenge":
		creds, err := s.store.ListAuthCredentials(r.Context(), pid, "bot-keypair")
		if err != nil {
			s.deny(w, http.StatusInternalServerError, "INTERNAL_ERROR", "", "Bot credential lookup failed.", "Retry shortly.", true)
			return
		}
		if !hasActiveCred(creds) {
			s.recordSecurityAudit(r.Context(), "auth.bot_token.fail", pid, "", "deny", "UNAUTHENTICATED", r)
			s.errJSON(w, http.StatusUnauthorized, "UNAUTHENTICATED", "No active bot keypair credential found.", "Register the bot public key with marrow auth bot add.")
			return
		}
		ch, exp, err := s.botKeypair.BeginChallenge(pid, defaultChallengeWindow)
		if err != nil {
			s.deny(w, http.StatusInternalServerError, "INTERNAL_ERROR", "", "Challenge creation failed.", "Retry shortly.", true)
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]any{"challenge_id": ch, "challenge": ch, "expires_at": exp.UTC().Format(time.RFC3339)})
	case "exchange":
		ch := strings.TrimSpace(req.ChallengeID)
		sig, err := decodeB64URL(req.Signature)
		if ch == "" || err != nil || len(sig) == 0 {
			s.errJSON(w, http.StatusBadRequest, "INVALID_REQUEST", "challenge_id and base64url signature are required.", "Sign the issued challenge with Ed25519.")
			return
		}
		creds, err := s.store.ListAuthCredentials(r.Context(), pid, "bot-keypair")
		if err != nil {
			s.deny(w, http.StatusInternalServerError, "INTERNAL_ERROR", "", "Bot credential lookup failed.", "Retry shortly.", true)
			return
		}
		ttl := defaultBotTokenTTL
		if req.TTLSeconds > 0 {
			ttl = time.Duration(req.TTLSeconds) * time.Second
		}
		if ttl > maxBotTokenTTL {
			ttl = maxBotTokenTTL
		}
		now := s.now().UTC()
		cap, err := s.buildIssuedCapability(pid, "reconciler", "", ttl, now)
		if err != nil {
			s.recordSecurityAudit(r.Context(), "auth.bot_token.fail", pid, "", "deny", "UNAUTHENTICATED", r)
			s.errJSON(w, http.StatusForbidden, "OPERATION_FORBIDDEN", "Bot principal has no matching ACL role.", "Bind the principal in acl.yaml.")
			return
		}
		var tok string
		for _, c := range creds {
			if c.DisabledAt != nil || len(c.PublicKeyOrHash) != ed25519.PublicKeySize {
				continue
			}
			exTok, exErr := s.botKeypair.Exchange(s.signingKey, s.signingKID, pid, ch, ed25519.PublicKey(c.PublicKeyOrHash), sig, cap, now)
			if exErr == nil {
				tok = exTok
				break
			}
		}
		if tok == "" {
			s.recordSecurityAudit(r.Context(), "auth.bot_token.fail", pid, "", "deny", "UNAUTHENTICATED", r)
			s.errJSON(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Bot keypair signature verification failed.", "Request a fresh challenge and sign with the registered Ed25519 key.")
			return
		}
		s.recordSecurityAudit(r.Context(), "auth.bot_token.ok", pid, "", "allow", "", r)
		s.writeJSON(w, http.StatusOK, authLoginResponse{PrincipalID: pid, PrincipalType: cap.PrincipalType, ExpiresAt: cap.ExpiresAt.UTC().Format(time.RFC3339), Token: tok})
	default:
		s.errJSON(w, http.StatusBadRequest, "INVALID_REQUEST", "action must be challenge or exchange.", "Set action to challenge or exchange.")
	}
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	pid, actorID := "unknown", ""
	if tok, _, _, ok := extractAuthToken(r); ok {
		if cap, err := s.verifier.Verify(tok, s.now()); err == nil {
			pid, actorID = cap.PrincipalID, cap.ActorID
		}
	}
	secure := isHTTPSRequest(r)
	for _, name := range []string{sessionCookieHost, sessionCookiePlain, lastActiveCookie} {
		http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: secure || name == sessionCookieHost})
	}
	s.recordSecurityAudit(r.Context(), "auth.logout", pid, actorID, "allow", "", r)
	s.writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

func (s *Server) handleAuthRevoke(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	if !s.canRevokePrincipals(cap) {
		s.recordSecurityAudit(r.Context(), "auth.revoke.denied", cap.PrincipalID, cap.ActorID, "deny", "OPERATION_FORBIDDEN", r)
		s.errJSON(w, http.StatusForbidden, "OPERATION_FORBIDDEN", "Capability cannot revoke principals.", "Use an admin or auth:revoke capability.")
		return
	}
	var req struct {
		PrincipalID string `json:"principal_id"`
		Reason      string `json:"reason,omitempty"`
	}
	if _, ok := s.readStrictJSON(w, r, s.maxBodyBytes, &req); !ok {
		return
	}
	target := strings.TrimSpace(req.PrincipalID)
	if target == "" {
		s.errJSON(w, http.StatusBadRequest, "INVALID_REQUEST", "principal_id is required.", "Provide the principal_id to revoke.")
		return
	}
	now := s.now().UTC()
	if err := s.store.RevokePrincipal(r.Context(), target, now); err != nil {
		s.deny(w, http.StatusInternalServerError, "INTERNAL_ERROR", "", "Principal revocation failed.", "Retry after checking database availability.", true)
		return
	}
	s.recordSecurityAuditDetail(r.Context(), "auth.revoke", cap.PrincipalID, cap.ActorID, "allow", "", r, map[string]any{"target": redactLogString(target), "reason": redactLogString(strings.TrimSpace(req.Reason))})
	s.writeJSON(w, http.StatusOK, map[string]any{"status": "revoked", "principal_id": target, "min_issued_at": now.Format(time.RFC3339)})
}

func (s *Server) handleEffectiveACL(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	acl := s.activeACLPolicy()
	var roles []string
	if acl != nil {
		roles, _ = acl.RolesForPrincipal(cap.PrincipalID, cap.PrincipalType, nil, nil)
	}
	apDTO := struct {
		Require4Eyes    bool                         `json:"require_4eyes"`
		EnforceOnAdmins bool                         `json:"enforce_on_admins"`
		Namespaces      map[string]approvalPolicyDTO `json:"namespaces"`
	}{Namespaces: map[string]approvalPolicyDTO{}}
	if acl != nil {
		for _, ap := range acl.ApprovalPolicies {
			if ap.Namespace == "*" {
				apDTO.Require4Eyes = ap.Require4Eyes
				apDTO.EnforceOnAdmins = ap.EnforceOnAdmins
			} else {
				apDTO.Namespaces[ap.Namespace] = approvalPolicyDTO{
					Require4Eyes:    ap.Require4Eyes,
					EnforceOnAdmins: ap.EnforceOnAdmins,
				}
			}
		}
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"principal_id": cap.PrincipalID, "actor_id": cap.ActorID, "principal_type": cap.PrincipalType,
		"policy_profile": s.authPolicyProfile(), "roles": nonNilSlice(roles),
		"allowed_namespaces": nonNilSlice(cap.AllowedNamespaces), "allowed_branches": nonNilSlice(cap.AllowedBranches),
		"allowed_planes": nonNilSlice(cap.AllowedPlanes), "allowed_operations": nonNilSlice(cap.AllowedOperations),
		"approval_policies": apDTO, "can_revoke": s.canRevokePrincipals(cap), "expires_at": cap.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

func (s *Server) canRevokePrincipals(cap auth.Capability) bool {
	if cap.AllowsOperation("auth:revoke") || cap.AllowsOperation("*") {
		return true
	}
	if acl := s.activeACLPolicy(); acl != nil {
		_, isAdmin := acl.RolesForPrincipal(cap.PrincipalID, cap.PrincipalType, nil, nil)
		return isAdmin
	}
	return false
}

func (s *Server) requireLocalSigning(w http.ResponseWriter, r *http.Request) bool {
	if len(s.signingKey) == ed25519.PrivateKeySize {
		return true
	}
	s.recordSecurityAudit(r.Context(), "auth.external_mode", "unknown", "", "deny", "AUTH_MODE_EXTERNAL", r)
	s.errJSON(w, http.StatusNotImplemented, "AUTH_MODE_EXTERNAL", "Server runs in external verifier-only mode.", "Configure --signing-key to enable local token minting.")
	return false
}

func (s *Server) buildIssuedCapability(principalID, principalType, actorID string, ttl time.Duration, now time.Time) (auth.Capability, error) {
	if ttl <= 0 {
		ttl = s.sessionTTL
	}
	if acl := s.activeACLPolicy(); acl != nil {
		cap, matched, err := acl.ResolvePrincipalCapability(principalID, principalType, nil, nil, actorID, ttl)
		if err != nil {
			return auth.Capability{}, err
		}
		if !matched {
			return auth.Capability{}, errors.New("principal has no ACL role binding")
		}
		if cap.TokenID == "" {
			cap.TokenID = randomTokenID()
		}
		cap.IssuedAt = now
		cap.ExpiresAt = now.Add(ttl)
		return cap, nil
	}
	return auth.Capability{
		CapVersion:        "1",
		TokenID:           randomTokenID(),
		PrincipalID:       principalID,
		PrincipalType:     principalType,
		ActorID:           actorID,
		IssuedAt:          now,
		ExpiresAt:         now.Add(ttl),
		AllowedNamespaces: []string{"*"},
		AllowedBranches:   []string{"*"},
		AllowedPlanes:     []string{"intended", "observed"},
		AllowedOperations: []string{"read", "write", "commit", "merge", "propose", "ui.bootstrap", "ui.context"},
		SchemaScopes:      []auth.SchemaScope{{Kind: "*"}},
		MaxEntitiesBatch:  50,
	}, nil
}

func (s *Server) issueSessionResponse(w http.ResponseWriter, r *http.Request, pid, ptype, actorID string, ttl time.Duration, now time.Time, auditEvent string) {
	cap, err := s.buildIssuedCapability(pid, ptype, actorID, ttl, now)
	if err != nil {
		s.recordSecurityAudit(r.Context(), "auth.login.fail", pid, actorID, "deny", "OPERATION_FORBIDDEN", r)
		s.errJSON(w, http.StatusForbidden, "OPERATION_FORBIDDEN", "Principal has no matching ACL role binding.", "Bind the principal in acl.yaml.")
		return
	}
	tok, err := signCapToken(s.signingKey, s.signingKID, cap)
	if err != nil {
		s.deny(w, http.StatusInternalServerError, "INTERNAL_ERROR", "", "Token signing failed.", "Retry shortly.", true)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookiePlain, Value: tok, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: isHTTPSRequest(r), Expires: cap.ExpiresAt})
	s.touchSessionIdle(w, r, tok, now, false)
	s.recordSecurityAudit(r.Context(), auditEvent, pid, actorID, "allow", "", r)
	s.writeJSON(w, http.StatusOK, authLoginResponse{PrincipalID: pid, ActorID: actorID, PrincipalType: cap.PrincipalType, ExpiresAt: cap.ExpiresAt.UTC().Format(time.RFC3339), Token: tok})
}

func (s *Server) check4EyesMerge(w http.ResponseWriter, r *http.Request, cap auth.Capability, srcBranchID int64, proposalID string, breakGlass bool, rationale string) bool {
	var prop kernel.ProposalRecord
	var found bool
	var err error
	if pid := strings.TrimSpace(proposalID); pid != "" {
		prop, found, err = s.store.GetProposal(r.Context(), pid)
	} else {
		prop, found, err = s.store.GetBranchProposal(r.Context(), srcBranchID)
	}
	if err != nil {
		s.ok(w, err, "Proposal lookup failed.")
		return false
	}
	if !found || prop.PrincipalID == "" || prop.PrincipalID != cap.PrincipalID {
		return true
	}
	ns := defaultNamespaceID
	acl := s.activeACLPolicy()
	isAdmin := false
	if acl != nil {
		_, isAdmin = acl.RolesForPrincipal(cap.PrincipalID, cap.PrincipalType, nil, nil)
	}
	nsEnforceAdmin, err := s.store.GetNamespace4Eyes(r.Context(), ns)
	if err != nil {
		s.ok(w, err, "Namespace 4-Eyes policy lookup failed.")
		return false
	}
	aclRequires := acl != nil && acl.Requires4Eyes(ns, isAdmin && !nsEnforceAdmin)
	if !aclRequires && !nsEnforceAdmin {
		return true
	}
	if breakGlass && (cap.AllowsOperation("break_glass") || cap.AllowsOperation("*") || isAdmin) {
		if strings.TrimSpace(rationale) == "" {
			s.errJSON(w, http.StatusBadRequest, "INVALID_REQUEST", "Break-glass override requires rationale.", "Provide break_glass_rationale.")
			return false
		}
		if acl != nil && !breakGlassAllowedForNS(acl, ns) {
			s.recordSecurityAudit(r.Context(), "proposal_4eyes_denied", cap.PrincipalID, cap.ActorID, "deny", "FOUR_EYES_REQUIRED", r)
			s.errJSON(w, http.StatusForbidden, "FOUR_EYES_REQUIRED", "Break-glass override is disabled for this namespace.", "Have a different operator approve this proposal.")
			return false
		}
		s.recordSecurityAuditDetail(r.Context(), "proposal_break_glass_override", cap.PrincipalID, cap.ActorID, "allow", "BREAK_GLASS", r, map[string]any{"rationale": redactLogString(strings.TrimSpace(rationale)), "proposal_id": redactLogString(prop.ProposalID), "branch_id": srcBranchID})
		return true
	}
	s.recordSecurityAudit(r.Context(), "proposal_4eyes_denied", cap.PrincipalID, cap.ActorID, "deny", "FOUR_EYES_REQUIRED", r)
	s.errJSON(w, http.StatusForbidden, "FOUR_EYES_REQUIRED", "Self-approval violates 4-Eyes separation of duties.", "Have a second operator approve and merge this proposal.")
	return false
}

func breakGlassAllowedForNS(acl *auth.ACLPolicy, ns string) bool {
	matched := false
	for _, ap := range acl.ApprovalPolicies {
		if ap.Namespace == ns {
			return ap.BreakGlassAllowed
		}
		if ap.Namespace == "*" {
			matched = ap.BreakGlassAllowed
		}
	}
	return matched
}

func loadEd25519SigningKey(path string) (string, ed25519.PrivateKey, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxKeyringBytes+1))
	if err != nil {
		return "", nil, err
	}
	if len(data) > maxKeyringBytes {
		return "", nil, errors.New("signing key file exceeds 1 MiB limit")
	}
	if blk, _ := pem.Decode(data); blk != nil {
		parsed, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
		if err != nil {
			return "", nil, fmt.Errorf("parse PKCS8 signing key: %w", err)
		}
		priv, ok := parsed.(ed25519.PrivateKey)
		if !ok {
			return "", nil, errors.New("signing key must be Ed25519")
		}
		return deriveKID(priv), priv, nil
	}
	var spec struct {
		KID        string `json:"kid"`
		PrivateKey string `json:"private_key"`
	}
	if err := json.Unmarshal(data, &spec); err != nil {
		return "", nil, errors.New("decode signing key JSON or PEM failed")
	}
	raw, err := decodeKeyBytes(spec.PrivateKey)
	if err != nil {
		return "", nil, err
	}
	var priv ed25519.PrivateKey
	switch len(raw) {
	case ed25519.SeedSize:
		priv = ed25519.NewKeyFromSeed(raw)
	case ed25519.PrivateKeySize:
		priv = ed25519.PrivateKey(raw)
	default:
		return "", nil, fmt.Errorf("invalid Ed25519 private key length %d", len(raw))
	}
	kid := strings.TrimSpace(spec.KID)
	if kid == "" {
		kid = deriveKID(priv)
	}
	return kid, priv, nil
}

func decodeKeyBytes(s string) ([]byte, error) {
	t := strings.TrimSpace(s)
	if b, err := hex.DecodeString(t); err == nil && (len(b) == ed25519.SeedSize || len(b) == ed25519.PrivateKeySize) {
		return b, nil
	}
	return decodeBase64Flexible(t)
}

func deriveKID(priv ed25519.PrivateKey) string {
	pub := priv.Public().(ed25519.PublicKey)
	sum := sha256.Sum256(pub)
	return "k-" + hex.EncodeToString(sum[:4])
}

func decodeB64URL(s string) ([]byte, error) {
	t := strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{base64.RawURLEncoding, base64.URLEncoding, base64.StdEncoding, base64.RawStdEncoding} {
		if b, err := enc.DecodeString(t); err == nil {
			return b, nil
		}
	}
	return nil, errors.New("invalid base64url value")
}

func requestOrigin(r *http.Request) string {
	if o := strings.TrimSpace(r.Header.Get("Origin")); o != "" {
		return o
	}
	scheme := "http"
	if isHTTPSRequest(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func isHTTPSRequest(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

func hasActiveCred(creds []kernel.AuthCredentialRecord) bool {
	for _, c := range creds {
		if c.DisabledAt == nil {
			return true
		}
	}
	return false
}

func nonNilSlice(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func randomTokenID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "cap_" + hex.EncodeToString(b[:])
}

func signCapToken(priv ed25519.PrivateKey, kid string, cap auth.Capability) (string, error) {
	payload, err := json.Marshal(cap)
	if err != nil {
		return "", err
	}
	footer, _ := json.Marshal(map[string]string{"kid": kid})
	return auth.SignToken(priv, footer, payload, nil)
}
