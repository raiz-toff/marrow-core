package mcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/cel"
	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/ownership"
	"github.com/marrow-nsot/marrow/internal/schema"
)

const (
	defaultMaxBodyBytes                                                                 int64 = 256 << 10
	mcpProtocolVersion                                                                        = "2024-11-05"
	rpcParseError, rpcInvalidRequest, rpcMethodNotFound, rpcInvalidParams, rpcToolError       = -32700, -32600, -32601, -32602, -32000
)

var readTools = []string{"schema.digest", "schema.describe", "entity.query", "graph.neighborhood", "drift.list", "branch.diff", "branch.rebase_preview"}

// Config configures the MCP JSON-RPC 2.0 Server.
type Config struct {
	Store              kernel.KernelStore
	Verifier           *auth.Verifier
	Policy             PolicyEvaluatorSeam
	SecretFields       map[string][]string
	FieldSensitivities map[string]map[string]string
	FieldRules         map[string]map[string]ownership.FieldRule
	CursorKeys         []kernel.CursorKey
	MaxBodyBytes       int64
	DefaultToken       string
	ReadActiveView     func(callerPrincipalID string) (map[string]any, bool)
	Logger             *slog.Logger
	Now                func() time.Time
}

// Server serves Marrow's fixed 13-method MCP JSON-RPC 2.0 safety surface over stdio and HTTP.
type Server struct {
	store              kernel.KernelStore
	verifier           *auth.Verifier
	policy             PolicyEvaluatorSeam
	secretFields       map[string][]string
	fieldSensitivities map[string]map[string]string
	fieldRules         map[string]map[string]ownership.FieldRule
	cursorKeys         []kernel.CursorKey
	maxBodyBytes       int64
	defaultToken       string
	readActiveView     func(string) (map[string]any, bool)
	rateLimiter        auth.MutationRateLimiter
	logger             *slog.Logger
	now                func() time.Time
	tools              map[string]toolHandler
}

type (
	toolHandler func(context.Context, auth.Capability, json.RawMessage) (map[string]any, *toolErr)
	toolErr     struct {
		Code, Message, FixHint string
		Witness                map[string]any
		Retryable              bool
	}
	budgetArgs struct {
		MaxBytes             int  `json:"max_bytes"`
		MaxFieldBytes        int  `json:"max_field_bytes"`
		IncludeUntrustedText bool `json:"include_untrusted_text"`
	}
	rpcResponse struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  any             `json:"result,omitempty"`
		Error   *rpcErrorObj    `json:"error,omitempty"`
	}
	rpcErrorObj struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    any    `json:"data,omitempty"`
	}
	toolDescriptor struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		InputSchema map[string]any `json:"inputSchema"`
	}
)

// NewServer validates configuration and initializes the 13 canonical MCP tool handlers.
func NewServer(cfg Config) (*Server, error) {
	if cfg.Store == nil || cfg.Verifier == nil {
		return nil, errors.New("mcp config requires non-nil Store and Verifier")
	}
	var cursorKeys []kernel.CursorKey
	if len(cfg.CursorKeys) > 0 {
		cursorKeys = make([]kernel.CursorKey, len(cfg.CursorKeys))
		for i, k := range cfg.CursorKeys {
			cursorKeys[i] = kernel.CursorKey{
				KID:       k.KID,
				Secret:    slices.Clone(k.Secret),
				NotBefore: k.NotBefore,
				NotAfter:  k.NotAfter,
			}
		}
	} else {
		var secret [32]byte
		if _, err := rand.Read(secret[:]); err != nil {
			return nil, fmt.Errorf("generate cursor key: %w", err)
		}
		cursorKeys = []kernel.CursorKey{{KID: "mcp-1", Secret: secret[:]}}
	}
	maxB, nowFn := cfg.MaxBodyBytes, cfg.Now
	if maxB <= 0 {
		maxB = defaultMaxBodyBytes
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	s := &Server{store: cfg.Store, verifier: cfg.Verifier, policy: cfg.Policy, secretFields: cfg.SecretFields, fieldSensitivities: cfg.FieldSensitivities, fieldRules: cfg.FieldRules, cursorKeys: cursorKeys, maxBodyBytes: maxB, defaultToken: strings.TrimSpace(cfg.DefaultToken), readActiveView: cfg.ReadActiveView, logger: wrapRedactingLogger(cfg.Logger), now: nowFn}
	s.tools = map[string]toolHandler{
		"schema.digest": s.toolSchemaDigest, "schema.describe": s.toolSchemaDescribe, "entity.query": s.toolEntityQuery, "graph.neighborhood": s.toolGraphNeighborhood, "drift.list": s.toolDriftList,
		"branch.open": s.toolBranchOpen, "branch.patch": s.toolBranchPatch, "branch.diff": s.toolBranchDiff, "branch.rebase_preview": s.toolBranchRebasePreview, "rebase_branch": s.toolRebaseBranch, "branch.abort": s.toolBranchAbort,
		"proposal.submit": s.toolProposalSubmit, "proposal.revert": s.toolProposalRevert,
	}
	return s, nil
}

// SetFieldSensitivities configures per-kind field sensitivity redaction tags on the server.
func (s *Server) SetFieldSensitivities(sens map[string]map[string]string) {
	s.fieldSensitivities = sens
}

// NewHTTPHandler constructs an MCP HTTP handler wired with shared cursor keys and optional CEL policy rules.
// When policySpecs is empty, Policy remains nil (fail-closed POLICY_DENIED).
func NewHTTPHandler(store kernel.KernelStore, verifier *auth.Verifier, secretFields map[string][]string, fieldRules map[string]map[string]ownership.FieldRule, cursorKeys []kernel.CursorKey, policySpecs []schema.CELPolicySpec, logger *slog.Logger) (http.Handler, error) {
	return NewHTTPHandlerWithActiveView(store, verifier, secretFields, fieldRules, cursorKeys, policySpecs, nil, logger)
}

// NewHTTPHandlerWithActiveView constructs an MCP HTTP handler wired with active-view co-browsing context.
func NewHTTPHandlerWithActiveView(store kernel.KernelStore, verifier *auth.Verifier, secretFields map[string][]string, fieldRules map[string]map[string]ownership.FieldRule, cursorKeys []kernel.CursorKey, policySpecs []schema.CELPolicySpec, readActiveView func(string) (map[string]any, bool), logger *slog.Logger) (http.Handler, error) {
	policy, err := buildPolicyEvaluator(store, policySpecs)
	if err != nil {
		return nil, err
	}
	return NewServer(Config{Store: store, Verifier: verifier, Policy: policy, SecretFields: secretFields, FieldRules: fieldRules, CursorKeys: cursorKeys, ReadActiveView: readActiveView, Logger: logger})
}

func buildPolicyEvaluator(store kernel.KernelStore, policySpecs []schema.CELPolicySpec) (PolicyEvaluatorSeam, error) {
	if len(policySpecs) == 0 {
		return nil, nil
	}
	eval, err := cel.NewEvaluator()
	if err != nil {
		return nil, fmt.Errorf("init cel evaluator: %w", err)
	}
	rules := make([]PolicyRule, 0, len(policySpecs))
	for _, sp := range policySpecs {
		verdict := sp.Verdict
		if verdict == "" {
			verdict = verdictAllow
		}
		expr := sp.Expression
		if sp.TargetKind != "" {
			tk, err := json.Marshal(sp.TargetKind)
			if err != nil {
				return nil, fmt.Errorf("encode target_kind for policy rule %q: %w", sp.ID, err)
			}
			if verdict == verdictAllow {
				expr = fmt.Sprintf(`(!has(self.kind_id) || self.kind_id != %s) || (%s)`, string(tk), expr)
			} else {
				expr = fmt.Sprintf(`has(self.kind_id) && self.kind_id == %s && (%s)`, string(tk), expr)
			}
		}
		rules = append(rules, PolicyRule{ID: sp.ID, TargetKind: sp.TargetKind, Expression: expr, Verdict: verdict})
	}
	return NewCELPolicyEvaluator(eval, store, rules, 0)
}

// ServeStdio reads newline-delimited JSON-RPC 2.0 requests with bounded frame draining.
func (s *Server) ServeStdio(ctx context.Context, in io.Reader, out io.Writer) error {
	br, bw := bufio.NewReaderSize(in, 4096), bufio.NewWriter(out)
	emit := func(r *rpcResponse) error {
		if r == nil {
			return nil
		}
		raw, err := json.Marshal(r)
		if err != nil {
			return err
		}
		_, err = bw.Write(append(raw, '\n'))
		return firstErr(err, bw.Flush())
	}
	for ctx.Err() == nil {
		var buf bytes.Buffer
		tooLarge, eof := false, false
		for {
			frag, rErr := br.ReadSlice('\n')
			if !tooLarge {
				if int64(buf.Len()+len(frag)) > s.maxBodyBytes {
					tooLarge = true
					buf.Reset()
				} else {
					buf.Write(frag)
				}
			}
			if errors.Is(rErr, bufio.ErrBufferFull) {
				continue
			}
			if rErr != nil && !errors.Is(rErr, io.EOF) {
				return rErr
			}
			eof = errors.Is(rErr, io.EOF)
			break
		}
		var err error
		if tooLarge {
			err = emit(makeRPCError(nil, rpcInvalidRequest, "Request frame exceeds max_body_bytes.", map[string]any{"code": "INVALID_REQUEST"}))
		} else if len(bytes.TrimSpace(buf.Bytes())) > 0 {
			resp, _ := s.handleFrame(ctx, buf.Bytes(), "")
			err = emit(resp)
		}
		if err != nil || eof {
			return err
		}
	}
	return ctx.Err()
}

// ServeHTTP handles single JSON-RPC 2.0 POST requests with strict size and content-type limits.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		writeHTTPJSON(w, 415, makeRPCError(nil, rpcInvalidRequest, "Content-Type must be application/json.", map[string]any{"code": "INVALID_REQUEST"}))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, s.maxBodyBytes))
	if err != nil {
		var maxErr *http.MaxBytesError
		status, code := 400, rpcParseError
		if errors.As(err, &maxErr) {
			status, code = 413, rpcInvalidRequest
		}
		writeHTTPJSON(w, status, makeRPCError(nil, code, "Invalid or oversized request body.", map[string]any{"code": "INVALID_REQUEST"}))
		return
	}
	bearer := ""
	if sc, tok, ok := strings.Cut(r.Header.Get("Authorization"), " "); ok && strings.EqualFold(sc, "Bearer") {
		bearer = strings.TrimSpace(tok)
	}
	resp, isNotif := s.handleFrame(r.Context(), body, bearer)
	if isNotif && resp == nil {
		w.WriteHeader(202)
		return
	}
	writeHTTPJSON(w, 200, resp)
}

func (s *Server) handleFrame(ctx context.Context, raw []byte, bearer string) (*rpcResponse, bool) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || t[0] == '[' {
		return makeRPCError(nil, rpcInvalidRequest, "Batch arrays rejected; send a single JSON-RPC object.", map[string]any{"code": "INVALID_REQUEST"}), false
	}
	var req struct {
		JSONRPC, Method string
		ID, Params      json.RawMessage
	}
	if decodeStrictJSON(t, &req) != nil {
		return makeRPCError(nil, rpcParseError, "Invalid JSON-RPC request payload.", map[string]any{"code": "INVALID_REQUEST"}), false
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		return makeRPCError(req.ID, rpcInvalidRequest, "Expected jsonrpc '2.0' and method.", map[string]any{"code": "INVALID_REQUEST"}), false
	}
	isNotif := len(bytes.TrimSpace(req.ID)) == 0
	unk := func(n string) *rpcResponse {
		return makeRPCError(req.ID, rpcMethodNotFound, fmt.Sprintf("Unknown tool %q.", n), map[string]any{"code": "UNKNOWN_TOOL", "fix_hint": "Call tools/list for the 13 canonical tools."})
	}
	switch req.Method {
	case "initialize":
		return &rpcResponse{"2.0", req.ID, map[string]any{"protocolVersion": mcpProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}, "resources": map[string]any{"listChanged": false}}, "serverInfo": map[string]any{"name": "marrow-mcp", "version": "0.1.0"}}, nil}, false
	case "notifications/initialized":
		if isNotif {
			return nil, true
		}
		return &rpcResponse{"2.0", req.ID, map[string]any{}, nil}, false
	case "ping":
		return &rpcResponse{"2.0", req.ID, map[string]any{}, nil}, false
	case "tools/list":
		return &rpcResponse{"2.0", req.ID, map[string]any{"tools": toolDefinitions()}, nil}, false
	case "resources/list":
		return s.handleResourcesList(ctx, req.ID, req.Params, bearer), false
	case "resources/read":
		return s.handleResourcesRead(ctx, req.ID, req.Params, bearer), false
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments,omitempty"`
			Meta      *struct {
				CapabilityToken string `json:"capability_token,omitempty"`
			} `json:"_meta,omitempty"`
		}
		if decodeStrictJSON(req.Params, &p) != nil || p.Name == "" {
			return makeRPCError(req.ID, rpcInvalidParams, "Invalid tools/call params.", map[string]any{"code": "INVALID_REQUEST"}), false
		}
		h, ok := s.tools[p.Name]
		if !ok {
			return unk(p.Name), false
		}
		mt := ""
		if p.Meta != nil {
			mt = p.Meta.CapabilityToken
		}
		res, te := s.invokeTool(ctx, p.Name, h, p.Arguments, mt, bearer)
		if te != nil {
			return &rpcResponse{"2.0", req.ID, wrapToolEnvelope(te.toMap(), true), nil}, false
		}
		return &rpcResponse{"2.0", req.ID, wrapToolEnvelope(res, false), nil}, false
	default:
		if h, ok := s.tools[req.Method]; ok {
			res, te := s.invokeTool(ctx, req.Method, h, req.Params, "", bearer)
			if te != nil {
				return makeRPCError(req.ID, rpcToolError, te.Message, te.toMap()), false
			}
			return &rpcResponse{"2.0", req.ID, res, nil}, false
		}
		if isNotif && strings.HasPrefix(req.Method, "notifications/") {
			return nil, true
		}
		return unk(req.Method), false
	}
}

func (s *Server) invokeTool(ctx context.Context, name string, h toolHandler, raw json.RawMessage, metaTok, bearer string) (map[string]any, *toolErr) {
	cleaned, argTok := stripTokenField(raw)
	tok := firstNonEmpty(metaTok, argTok, bearer, s.defaultToken)
	cap, err := auth.Capability{}, errors.New("missing token")
	if tok != "" {
		cap, err = s.verifier.Verify(tok, s.now())
	}
	if err != nil {
		s.logger.Warn("mcp_auth_denied", "tool", name, "code", "UNAUTHENTICATED")
		return nil, &toolErr{Code: "UNAUTHENTICATED", Message: "Valid capability token required on every call.", FixHint: "Pass a PASETO v4.public token via _meta.capability_token or Bearer header."}
	}
	if rev, rErr := s.store.IsPrincipalRevoked(ctx, cap.PrincipalID, cap.IssuedAt); rErr != nil || rev {
		code := "TOKEN_REVOKED"
		if rErr != nil {
			code = "UNAUTHENTICATED"
		}
		s.logger.Warn("mcp_auth_denied", "tool", name, "code", code)
		return nil, &toolErr{Code: code, Message: "Principal capability revoked or check failed.", FixHint: "Request a fresh capability token or retry.", Retryable: rErr != nil}
	}
	if !toolAllowed(name, cap) {
		return nil, &toolErr{Code: "FIELD_OWNER_VIOLATION", Message: "Capability does not allow this operation.", FixHint: "Request a capability permitting this tool."}
	}
	res, te := h(ctx, cap, cleaned)
	if te != nil {
		te.Message, te.FixHint = redactLogString(te.Message), redactLogString(te.FixHint)
		s.logger.Info("mcp_tool_error", "tool", name, "principal_id", cap.PrincipalID, "code", te.Code)
		return nil, te
	}
	s.logger.Info("mcp_tool_ok", "tool", name, "principal_id", cap.PrincipalID, "principal_type", cap.PrincipalType)
	return res, nil
}

func toolAllowed(name string, cap auth.Capability) bool {
	if cap.AllowsOperation(name) || cap.AllowsOperation("*") {
		return true
	}
	if slices.Contains(readTools, name) {
		return cap.AllowsOperation("read") || cap.AllowsOperation("read_snapshot")
	}
	return cap.AllowsOperation("write") || cap.AllowsOperation("propose")
}

func stripTokenField(raw json.RawMessage) (json.RawMessage, string) {
	var obj map[string]json.RawMessage
	if len(bytes.TrimSpace(raw)) == 0 || json.Unmarshal(raw, &obj) != nil || obj == nil {
		return raw, ""
	}
	tok, changed := "", false
	if tr, ok := obj["capability_token"]; ok {
		_ = json.Unmarshal(tr, &tok)
		delete(obj, "capability_token")
		changed = true
	}
	if mr, ok := obj["_meta"]; ok {
		var m struct {
			CapabilityToken string `json:"capability_token"`
		}
		if json.Unmarshal(mr, &m) == nil && tok == "" {
			tok = m.CapabilityToken
		}
		delete(obj, "_meta")
		changed = true
	}
	if !changed {
		return raw, ""
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return raw, tok
	}
	return out, tok
}
func wrapToolEnvelope(obj map[string]any, isErr bool) map[string]any {
	raw, err := json.Marshal(obj)
	if err != nil {
		raw, isErr = []byte(`{"code":"INTERNAL_ERROR","message":"encode failed"}`), true
	}
	return map[string]any{"content": []map[string]any{{"type": "text", "text": string(raw)}}, "isError": isErr, "structuredContent": obj}
}
func (e *toolErr) toMap() map[string]any {
	m := map[string]any{"code": e.Code, "message": e.Message, "fix_hint": e.FixHint, "retryable": e.Retryable}
	if len(e.Witness) > 0 {
		m["witness"] = e.Witness
	}
	return m
}
func makeRPCError(id json.RawMessage, code int, msg string, data any) *rpcResponse {
	if len(bytes.TrimSpace(id)) == 0 {
		id = json.RawMessage("null")
	}
	return &rpcResponse{"2.0", id, nil, &rpcErrorObj{code, redactLogString(msg), data}}
}
func writeHTTPJSON(w http.ResponseWriter, status int, p any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(p)
}
func decodeStrictJSON(raw json.RawMessage, dst any) error {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 {
		t = []byte(`{}`)
	}
	dec := json.NewDecoder(bytes.NewReader(t))
	dec.DisallowUnknownFields()
	var extra any
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if dec.Decode(&extra) != io.EOF {
		return errors.New("trailing JSON")
	}
	return nil
}
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}
func td(name, desc string, props map[string]any, req ...string) toolDescriptor {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(req) > 0 {
		s["required"] = req
	}
	return toolDescriptor{name, desc, s}
}
func toolDefinitions() []toolDescriptor {
	s, i, b, o := map[string]any{"type": "string"}, map[string]any{"type": "integer"}, map[string]any{"type": "boolean"}, map[string]any{"type": "object"}
	as, ao := map[string]any{"type": "array", "items": s}, map[string]any{"type": "array"}
	return []toolDescriptor{
		td("schema.digest", "Return compact active kind and constraint counts.", map[string]any{}),
		td("schema.describe", "Describe 1 to 5 active kinds with rules and constraints.", map[string]any{"kinds": as}, "kinds"),
		td("entity.query", "Read projected entities with keyset cursor pagination.", map[string]any{"branch_id": i, "snapshot_seq": i, "namespace_id": s, "kind_id": s, "include_intended": b, "include_observed": b, "equals": o, "allow_bounded_scan": b, "max_scan_rows": i, "limit": i, "offset": i, "cursor": s, "max_bytes": i, "max_field_bytes": i, "include_untrusted_text": b}, "kind_id"),
		td("graph.neighborhood", "Traverse a bounded overlay neighborhood.", map[string]any{"branch_id": i, "snapshot_seq": i, "seed_ids": as, "relation_kinds": as, "plane": s, "max_hops": i, "max_entities": i, "max_relations": i, "cursor": s, "max_bytes": i, "max_field_bytes": i, "include_untrusted_text": b}, "seed_ids"),
		td("drift.list", "List open paired-plane drift records for a branch.", map[string]any{"branch_id": i, "limit": i, "max_bytes": i, "max_field_bytes": i, "include_untrusted_text": b}),
		td("branch.open", "Open an isolated overlay branch and optional proposal.", map[string]any{"name": s, "parent_branch_id": i, "hot_pin_ttl_seconds": i, "create_proposal": b, "rationale_ref": s}, "name"),
		td("branch.patch", "Stage mutations, relations, and pool allocations on a branch.", map[string]any{"branch_id": i, "commit_plane": s, "batch_mode": s, "dry_run": b, "causal_request_id": s, "entities": ao, "relations": ao, "pool_allocations": ao}, "branch_id"),
		td("branch.diff", "Compute redacted 3-way delta and conflicts.", map[string]any{"source_branch_id": i, "target_branch_id": i, "max_bytes": i, "max_field_bytes": i, "include_untrusted_text": b}, "source_branch_id"),
		td("branch.rebase_preview", "Preview merging a branch without locks or mutations.", map[string]any{"branch_id": i, "target_branch_id": i, "max_bytes": i, "max_field_bytes": i, "include_untrusted_text": b}, "branch_id"),
		td("rebase_branch", "Rebase an overlay branch onto the target branch head.", map[string]any{"branch_id": i, "target_branch_id": i}, "branch_id"),
		td("branch.abort", "Abort an overlay branch and release pool leases.", map[string]any{"branch_id": i}, "branch_id"),
		td("proposal.submit", "Run four-stage gates and merge or escalate a proposal.", map[string]any{"branch_id": i, "target_branch_id": i, "proposal_id": s, "expected_bundle_id": s, "expected_intended_seq": i, "idempotency_key": s, "causal_request_id": s, "rationale_ref": s, "max_entities_touched": i, "max_relations_deleted": i}, "branch_id"),
		td("proposal.revert", "Stage an inverse revert branch from main provenance.", map[string]any{"provenance_id": s, "branch_name": s, "target_branch_id": i, "force_pre_image": b, "rationale_ref": s}, "provenance_id"),
	}
}
