package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/ownership"
)

// Config configures the HTTP transport Server.
type Config struct {
	Store           kernel.KernelStore
	Verifier        *auth.Verifier
	SecretFields    map[string][]string
	FieldRules      map[string]map[string]ownership.FieldRule
	AllowedOrigins  []string
	CursorKeys      []kernel.CursorKey
	Overlay         *Overlay
	Broadcaster     *OutboxBroadcaster
	OutboxHeartbeat time.Duration
	MaxBodyBytes    int64
	IngestMaxBytes  int64
	Logger          *slog.Logger
	Now             func() time.Time
}

// Server serves Marrow Core branch-scoped HTTP API endpoints.
type Server struct {
	store                        kernel.KernelStore
	verifier                     *auth.Verifier
	secretFields                 map[string][]string
	fieldRules                   map[string]map[string]ownership.FieldRule
	allowedOrigins               map[string]struct{}
	cursorKeys                   []kernel.CursorKey
	overlay                      *Overlay
	activeViews                  *activeViewRegistry
	broadcaster                  *OutboxBroadcaster
	outboxHeartbeat              time.Duration
	maxBodyBytes, ingestMaxBytes int64
	logger                       *slog.Logger
	now                          func() time.Time
	mux                          *http.ServeMux
}

type (
	ctxKeyCap    struct{}
	ctxKeyReq    struct{}
	statusWriter struct {
		http.ResponseWriter
		status int
	}
	errorResponse struct {
		Code           string         `json:"code"`
		ConstraintKind string         `json:"constraint_kind,omitempty"`
		EntityID       string         `json:"entity_id,omitempty"`
		Message        string         `json:"message"`
		Witness        map[string]any `json:"witness,omitempty"`
		FixHint        string         `json:"fix_hint"`
		Retryable      bool           `json:"retryable"`
	}
)

func (w *statusWriter) WriteHeader(code int)        { w.status = code; w.ResponseWriter.WriteHeader(code) }
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// NewServer validates configuration and registers all v1 HTTP routes.
func NewServer(cfg Config) (*Server, error) {
	if cfg.Store == nil || cfg.Verifier == nil {
		return nil, errors.New("api config requires non-nil Store and Verifier")
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = 1 << 20
	}
	if cfg.IngestMaxBytes <= 0 {
		cfg.IngestMaxBytes = 4 << 20
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	origins := make(map[string]struct{}, len(cfg.AllowedOrigins))
	for _, o := range cfg.AllowedOrigins {
		if n := normalizeOrigin(o); n != "" {
			origins[n] = struct{}{}
		}
	}
	cursorKeys := slices.Clone(cfg.CursorKeys)
	if len(cursorKeys) == 0 {
		var err error
		if cursorKeys, err = mintEphemeralCursorKeys(); err != nil {
			return nil, errors.New("mint ephemeral cursor key: " + err.Error())
		}
	}
	broadcaster := cfg.Broadcaster
	if broadcaster == nil {
		broadcaster = NewOutboxBroadcaster()
	}
	outboxHB := cfg.OutboxHeartbeat
	if outboxHB <= 0 {
		outboxHB = defaultOutboxHeartbeat
	}
	s := &Server{store: cfg.Store, verifier: cfg.Verifier, secretFields: cfg.SecretFields, fieldRules: cfg.FieldRules, allowedOrigins: origins, cursorKeys: cursorKeys, overlay: cfg.Overlay, activeViews: newActiveViewRegistry(cfg.Now), broadcaster: broadcaster, outboxHeartbeat: outboxHB, maxBodyBytes: cfg.MaxBodyBytes, ingestMaxBytes: cfg.IngestMaxBytes, logger: cfg.Logger, now: cfg.Now, mux: http.NewServeMux()}
	for p, fn := range map[string]http.HandlerFunc{
		"GET /v1/kinds": s.handleListKinds,
		"GET /v1/ui/bootstrap": func(w http.ResponseWriter, r *http.Request) {
			if !s.mustAllowOp(w, capFromCtx(r.Context()), "read", "ui.bootstrap") {
				return
			}
			s.handleUIBootstrap(w, r)
		},
		"GET /v1/ui/context": s.handleGetActiveView, "PUT /v1/ui/context": s.handlePutActiveView,
		"GET /v1/outbox":   s.handleOutbox,
		"GET /v1/branches": s.handleListBranches, "POST /v1/branches": s.handleCreateBranch,
		"GET /v1/branches/{id}": s.handleGetBranch, "POST /v1/branches/{id}/abort": s.handleAbortBranch,
		"POST /v1/branches/{id}/mutations": s.handleBranchMutations, "POST /v1/branches/{id}/blueprints": s.handleBranchBlueprintExpand, "GET /v1/branches/{id}/diff": s.handleBranchDiff,
		"GET /v1/branches/{id}/entities": s.handleListEntities, "GET /v1/branches/{id}/entities/{kind}/{entity_id}": s.handleGetEntity,
		"GET /v1/branches/{id}/neighborhood": s.handleNeighborhood, "GET /v1/branches/{id}/drift": s.handleListDrift,
		"POST /v1/branches/{id}/drift/adopt": s.handleAdoptDrift, "POST /v1/branches/{id}/merge": s.handleMergeBranch,
		"POST /v1/branches/{id}/validate-merge": s.handleValidateMerge, "POST /v1/branches/{id}/rebase": s.handleRebaseBranch,
		"GET /v1/branches/{id}/proposal": s.handleGetBranchProposal, "POST /v1/branches/{id}/proposal": s.handleCreateBranchProposal,
		"GET /v1/proposals/{id}": s.handleGetProposal, "GET /v1/proposals/{id}/checks": s.handleListProposalChecks,
		"POST /v1/proposals/{id}/checks": s.handleRecordProposalCheck, "GET /v1/branches/{id}/provenance": s.handleListBranchProvenance,
		"POST /v1/provenance/{id}/revert": s.handleRevertProvenance,
		"POST /v1/pools/allocate":         s.handleAllocatePool, "DELETE /v1/branches/{id}/leases/{lease_id}": s.handleReleaseLease,
		"GET /v1/provenance/{id}": s.handleGetProvenance, "POST /v1/ingest": s.handleIngest,
		"POST /v1/ownership/cutover": s.handleOwnershipCutover,
	} {
		s.mux.HandleFunc(p, fn)
	}
	return s, nil
}

func mintEphemeralCursorKeys() ([]kernel.CursorKey, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	return []kernel.CursorKey{{KID: "ephemeral-0", Secret: secret}}, nil
}

func (s *Server) mustAllowOp(w http.ResponseWriter, cap auth.Capability, ops ...string) bool {
	for _, op := range ops {
		if cap.AllowsOperation(op) {
			return true
		}
	}
	s.errJSON(w, 403, "OPERATION_FORBIDDEN", "Capability denies this operation.", fmt.Sprintf("Request a capability allowing %s.", strings.Join(ops, " or ")))
	return false
}

func (s *Server) mustAllowBranch(w http.ResponseWriter, ctx context.Context, cap auth.Capability, branchID int64) (kernel.BranchRecord, bool) {
	if branchID == 0 {
		if !cap.AllowsBranch("main", 0) {
			s.errJSON(w, 403, "BRANCH_FORBIDDEN", "Capability denies access to this branch.", "Request a capability covering the branch.")
			return kernel.BranchRecord{}, false
		}
		return kernel.BranchRecord{BranchID: 0, Name: "main"}, true
	}
	b, err := s.store.GetBranch(ctx, branchID)
	if !s.ok(w, err, "Branch lookup failed.") {
		return kernel.BranchRecord{}, false
	}
	if !cap.AllowsBranch(b.Name, branchID) {
		s.errJSON(w, 403, "BRANCH_FORBIDDEN", "Capability denies access to this branch.", "Request a capability covering the branch.")
		return kernel.BranchRecord{}, false
	}
	return b, true
}

func (s *Server) mustAllowNamespace(w http.ResponseWriter, cap auth.Capability, nsID string) (string, bool) {
	ns := cmpOr(strings.TrimSpace(nsID), defaultNamespaceID)
	if !cap.AllowsNamespace(ns) {
		s.errJSON(w, 403, "NAMESPACE_FORBIDDEN", "Capability denies access to this namespace.", "Request a capability covering this namespace.")
		return "", false
	}
	return ns, true
}

func (s *Server) mustAllowPlane(w http.ResponseWriter, cap auth.Capability, plane string) bool {
	if !cap.AllowsPlane(plane) {
		s.errJSON(w, 403, "PLANE_FORBIDDEN", fmt.Sprintf("Capability denies access to plane %q.", plane), fmt.Sprintf("Add %s to allowed_planes.", plane))
		return false
	}
	return true
}

func filterMapByScope(cap auth.Capability, kindID string, fields map[string]any) map[string]any {
	return ownership.FilterReadMap(cap, kindID, fields)
}

func filterEntityDTO(ev kernel.EntityView, cap auth.Capability, secrets map[string][]string) entityDTO {
	filtered := ev
	if cap.AllowsPlane("intended") {
		filtered.Intended = filterMapByScope(cap, ev.KindID, ev.Intended)
	} else {
		filtered.Intended = nil
	}
	if cap.AllowsPlane("observed") {
		filtered.Observed = filterMapByScope(cap, ev.KindID, ev.Observed)
	} else {
		filtered.Observed = nil
	}
	return redactEntityView(filtered, cap, secrets)
}

func fieldAllowedByReadScope(cap auth.Capability, kindID, field string) bool {
	if len(cap.SchemaScopes) == 0 {
		return true
	}
	return len(ownership.FilterReadMap(cap, kindID, map[string]any{field: nil})) > 0
}

// ServeHTTP enforces origin checks, PASETO auth, live revocation, and audit logging.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start, reqID, rw := s.now(), requestID(r.Header.Get("X-Request-Id")), &statusWriter{ResponseWriter: w, status: 200}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	var cap auth.Capability
	defer func() {
		s.logger.Info("http_request", "method", r.Method, "path", redactLogString(r.URL.Path), "status", rw.status, "principal_id", redactLogString(cap.PrincipalID), "principal_type", cap.PrincipalType, "request_id", reqID, "elapsed_ms", s.now().Sub(start).Milliseconds())
	}()
	if (r.Method == "POST" || r.Method == "PUT" || r.Method == "PATCH" || r.Method == "DELETE") && !s.allowOrigin(r) {
		s.deny(rw, 403, "ORIGIN_FORBIDDEN", "origin_guard", "Cross-origin mutation request is forbidden.", "Send mutations from an allowed Origin.", false)
		return
	}
	scheme, tok, ok := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
	var err error
	if tok = strings.TrimSpace(tok); !ok || !strings.EqualFold(scheme, "Bearer") || tok == "" || strings.ContainsAny(tok, " \t\r\n") {
		s.deny(rw, 401, "UNAUTHENTICATED", "paseto_auth", "Request lacks a valid Bearer token.", "Supply Authorization: Bearer v4.public.<token>.", false)
		return
	}
	if cap, err = s.verifier.Verify(tok, s.now()); err != nil {
		s.deny(rw, 401, "UNAUTHENTICATED", "paseto_auth", "Bearer token verification failed.", "Authenticate with a valid PASETO v4.public token.", false)
		return
	}
	if revoked, err := s.store.IsPrincipalRevoked(r.Context(), cap.PrincipalID, cap.IssuedAt); err != nil {
		s.deny(rw, 500, "INTERNAL_ERROR", "", "Principal revocation check failed.", "Retry after checking database availability.", true)
		return
	} else if revoked {
		s.deny(rw, 401, "PRINCIPAL_REVOKED", "revoked_principals", "Principal token was revoked.", "Obtain a token issued after revocation.", false)
		return
	}
	s.mux.ServeHTTP(rw, r.WithContext(context.WithValue(context.WithValue(r.Context(), ctxKeyCap{}, cap), ctxKeyReq{}, reqID)))
}

func (s *Server) allowOrigin(r *http.Request) bool {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		return false
	}
	raw := strings.TrimSpace(r.Header.Get("Origin"))
	_, ok := s.allowedOrigins[normalizeOrigin(raw)]
	u, err := url.Parse(raw)
	return raw == "" || ok || (err == nil && r.Host != "" && strings.EqualFold(u.Host, r.Host))
}
func normalizeOrigin(raw string) string {
	if u, err := url.Parse(strings.TrimSpace(raw)); err == nil && u.Scheme != "" && u.Host != "" {
		return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
	}
	return ""
}
func requestID(raw string) string {
	if s := strings.TrimSpace(raw); s != "" && len(s) <= 128 && !strings.ContainsAny(s, "\r\n\t ") {
		return redactLogString(s)
	}
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "req_" + hex.EncodeToString(b[:])
}
func capFromCtx(ctx context.Context) auth.Capability {
	c, _ := ctx.Value(ctxKeyCap{}).(auth.Capability)
	return c
}
func reqIDFromCtx(ctx context.Context) string { id, _ := ctx.Value(ctxKeyReq{}).(string); return id }
func (s *Server) writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		s.logger.Error("write_json_failed", "err", redactLogString(err.Error()))
	}
}
func (s *Server) writeErr(w http.ResponseWriter, status int, e errorResponse) {
	e.Message, e.FixHint = redactLogString(e.Message), redactLogString(e.FixHint)
	if e.Witness != nil {
		e.Witness, _ = redactMap(e.Witness, "", false, s.secretFields)
	}
	s.writeJSON(w, status, e)
}
func (s *Server) deny(w http.ResponseWriter, status int, code, kind, msg, hint string, retry bool) {
	s.writeErr(w, status, errorResponse{Code: code, ConstraintKind: kind, Message: msg, FixHint: hint, Retryable: retry})
}
func (s *Server) errJSON(w http.ResponseWriter, status int, code, msg, hint string) {
	s.deny(w, status, code, "", msg, hint, false)
}
func (s *Server) readStrictJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) ([]byte, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBytes))
	var maxErr *http.MaxBytesError
	if err != nil {
		s.errJSON(w, map[bool]int{true: 413, false: 400}[errors.As(err, &maxErr)], map[bool]string{true: "PAYLOAD_TOO_LARGE", false: "INVALID_REQUEST"}[errors.As(err, &maxErr)], "Request body rejected.", "Send a valid UTF-8 JSON object within the size limit.")
		return nil, false
	}
	if dec := json.NewDecoder(bytes.NewReader(raw)); func() bool { dec.DisallowUnknownFields(); return true }() && (dec.Decode(dst) != nil || dec.Decode(&struct{}{}) != io.EOF) {
		s.errJSON(w, 400, "INVALID_REQUEST", "Request JSON failed strict decoding.", "Send one valid JSON object with no unknown fields.")
		return nil, false
	}
	return raw, true
}
