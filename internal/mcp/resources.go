package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
)

const (
	resourceURIActiveView   = "workbench://context/active-view"
	resourceURISchemaDigest = "marrow://schema/digest"
)

type (
	resourceDescriptor struct {
		URI         string `json:"uri"`
		Name        string `json:"name"`
		Description string `json:"description"`
		MIMEType    string `json:"mimeType"`
	}
	resourceContent struct {
		URI      string `json:"uri"`
		MIMEType string `json:"mimeType"`
		Text     string `json:"text"`
	}
)

func resourceDefinitions() []resourceDescriptor {
	return []resourceDescriptor{
		{
			URI:         resourceURIActiveView,
			Name:        "Active Workbench View Context",
			MIMEType:    "application/json",
			Description: "Read-only active Branch, Snapshot, Entity selection, and redacted filter context of the operator workbench.",
		},
		{
			URI:         resourceURISchemaDigest,
			Name:        "Active Schema Catalog Digest",
			MIMEType:    "application/json",
			Description: "Compact active Schema Kind and Constraint Primitive counts.",
		},
	}
}

func (s *Server) authenticateResource(ctx context.Context, method string, raw json.RawMessage, bearer string) (auth.Capability, json.RawMessage, *toolErr) {
	cleaned, argTok := stripTokenField(raw)
	tok := firstNonEmpty(argTok, bearer, s.defaultToken)
	cap, err := auth.Capability{}, errors.New("missing token")
	if tok != "" {
		cap, err = s.verifier.Verify(tok, s.now())
	}
	if err != nil {
		s.logger.Warn("mcp_auth_denied", "method", method, "code", "UNAUTHENTICATED")
		return auth.Capability{}, nil, &toolErr{Code: "UNAUTHENTICATED", Message: "Valid capability token required on every call.", FixHint: "Pass a PASETO v4.public token via _meta.capability_token or Bearer header."}
	}
	if rev, rErr := s.store.IsPrincipalRevoked(ctx, cap.PrincipalID, cap.IssuedAt); rErr != nil || rev {
		code := "TOKEN_REVOKED"
		if rErr != nil {
			code = "UNAUTHENTICATED"
		}
		s.logger.Warn("mcp_auth_denied", "method", method, "code", code)
		return auth.Capability{}, nil, &toolErr{Code: code, Message: "Principal capability revoked or check failed.", FixHint: "Request a fresh capability token or retry.", Retryable: rErr != nil}
	}
	if !resourceAllowed(method, cap) {
		return auth.Capability{}, nil, &toolErr{Code: "FIELD_OWNER_VIOLATION", Message: "Capability does not allow reading MCP resources.", FixHint: "Request a capability granting read or read_snapshot."}
	}
	return cap, cleaned, nil
}

func resourceAllowed(method string, cap auth.Capability) bool {
	return cap.AllowsOperation("read") || cap.AllowsOperation("read_snapshot") || cap.AllowsOperation("*") || cap.AllowsOperation(method)
}

func (s *Server) handleResourcesList(ctx context.Context, id, rawParams json.RawMessage, bearer string) *rpcResponse {
	cap, cleaned, te := s.authenticateResource(ctx, "resources/list", rawParams, bearer)
	if te != nil {
		return makeRPCError(id, rpcToolError, te.Message, te.toMap())
	}
	var p struct {
		Cursor string `json:"cursor,omitempty"`
	}
	if decodeStrictJSON(cleaned, &p) != nil {
		return makeRPCError(id, rpcInvalidParams, "Invalid resources/list params.", map[string]any{"code": "INVALID_REQUEST"})
	}
	s.logger.Info("mcp_resource_ok", "method", "resources/list", "principal_id", cap.PrincipalID)
	return &rpcResponse{"2.0", id, map[string]any{"resources": resourceDefinitions()}, nil}
}

func (s *Server) handleResourcesRead(ctx context.Context, id, rawParams json.RawMessage, bearer string) *rpcResponse {
	cap, cleaned, te := s.authenticateResource(ctx, "resources/read", rawParams, bearer)
	if te != nil {
		return makeRPCError(id, rpcToolError, te.Message, te.toMap())
	}
	var p struct {
		URI string `json:"uri"`
	}
	if decodeStrictJSON(cleaned, &p) != nil || strings.TrimSpace(p.URI) == "" {
		return makeRPCError(id, rpcInvalidParams, "Invalid resources/read params.", map[string]any{"code": "INVALID_REQUEST"})
	}
	var text string
	switch p.URI {
	case resourceURIActiveView:
		text, te = s.readActiveViewResource(ctx, cap)
	case resourceURISchemaDigest:
		res, dErr := s.toolSchemaDigest(ctx, cap, json.RawMessage("{}"))
		if dErr != nil {
			te = dErr
		} else {
			raw, mErr := json.Marshal(res)
			if mErr != nil {
				te = &toolErr{Code: "INTERNAL_ERROR", Message: "Failed to encode schema digest.", FixHint: "Retry the request."}
			} else {
				text = string(raw)
			}
		}
	default:
		return makeRPCError(id, rpcInvalidParams, fmt.Sprintf("Unknown resource %q.", p.URI), map[string]any{"code": "UNKNOWN_RESOURCE", "fix_hint": "Call resources/list for the 2 canonical read-only resources."})
	}
	if te != nil {
		te.Message, te.FixHint = redactLogString(te.Message), redactLogString(te.FixHint)
		s.logger.Info("mcp_resource_error", "uri", p.URI, "principal_id", cap.PrincipalID, "code", te.Code)
		return makeRPCError(id, rpcToolError, te.Message, te.toMap())
	}
	s.logger.Info("mcp_resource_ok", "method", "resources/read", "uri", p.URI, "principal_id", cap.PrincipalID)
	return &rpcResponse{"2.0", id, map[string]any{"contents": []resourceContent{{URI: p.URI, MIMEType: "application/json", Text: text}}}, nil}
}

func (s *Server) readActiveViewResource(ctx context.Context, cap auth.Capability) (string, *toolErr) {
	if s.readActiveView == nil {
		return `{"active":false}`, nil
	}
	view, ok := s.readActiveView(cap.PrincipalID)
	if !ok || view == nil {
		return `{"active":false}`, nil
	}
	if active, isBool := view["active"].(bool); isBool && !active {
		return `{"active":false}`, nil
	}
	if rawBID, hasBID := view["branch_id"]; hasBID && rawBID != nil {
		bid, okB := parseActiveViewBranchID(rawBID)
		if !okB || bid < 0 {
			return "", invalidReqErr("Active view contains invalid branch_id.")
		}
		if te := s.checkReadBranch(ctx, cap, bid); te != nil {
			return "", te
		}
	} else if bn, okN := view["branch_name"].(string); okN && strings.TrimSpace(bn) != "" {
		bid := int64(-1)
		if bn == "main" {
			bid = 0
		}
		if !cap.AllowsBranch(bn, bid) {
			return "", &toolErr{Code: "FIELD_OWNER_VIOLATION", Message: "Capability does not allow accessing this branch.", FixHint: "Request a capability scoped to this branch."}
		}
	} else if te := s.checkReadBranch(ctx, cap, 0); te != nil {
		return "", te
	}
	kindID, _ := view["kind_id"].(string)
	if kindID == "" {
		kindID, _ = view["selected_kind_id"].(string)
	}
	stripUntrusted := shouldStripUntrusted(cap, true)
	out := make(map[string]any, len(view)+4)
	var truncF []string
	hasUntrusted, anyRedacted := false, false
	for k, v := range view {
		switch k {
		case "filter_expr":
			if str, isStr := v.(string); isStr {
				if str == "" {
					out[k] = ""
				} else {
					rv, red := redactUntrustedText(str, "filter_expr", cap, true, maxFieldBytesCap, &truncF, false)
					out[k], hasUntrusted, anyRedacted = rv, true, anyRedacted || red
				}
			} else if v != nil {
				rv, red := sanitizeActiveViewValue(v, kindID, k, stripUntrusted, s.secretFields, &truncF)
				out[k], hasUntrusted, anyRedacted = rv, true, anyRedacted || red
			} else {
				out[k] = nil
			}
		case "plugin_model_context":
			if v == nil {
				out[k] = nil
			} else {
				rv, red := sanitizeActiveViewValue(v, kindID, k, stripUntrusted, s.secretFields, &truncF)
				out[k], hasUntrusted, anyRedacted = rv, true, anyRedacted || red
			}
		default:
			rv, _ := sanitizeActiveViewValue(v, kindID, k, false, s.secretFields, &truncF)
			out[k] = rv
		}
	}
	if _, hasActive := out["active"]; !hasActive {
		out["active"] = true
	}
	if hasUntrusted {
		markUntrusted(out, anyRedacted)
	}
	if len(truncF) > 0 {
		out["truncated_fields"] = truncF
	}
	out = enforceByteBudget(out, maxFrameBytesCap, "")
	raw, err := json.Marshal(out)
	if err != nil {
		return "", &toolErr{Code: "INTERNAL_ERROR", Message: "Failed to encode active view context.", FixHint: "Retry the request."}
	}
	return string(raw), nil
}

func sanitizeActiveViewValue(val any, kindID, field string, strip bool, secrets map[string][]string, trunc *[]string) (any, bool) {
	switch v := val.(type) {
	case string:
		if v != "" && (field == "secret_ref" || (kindID != "" && slices.Contains(secrets[kindID], field))) {
			if isAlreadyMasked(v) {
				return v, false
			}
			return kernel.RedactSecretRef(v), false
		}
		v = redactLogString(v)
		if strip {
			if v == "" {
				return "", false
			}
			return redactedUntrustedObserved, true
		}
		tv, cut := truncateUTF8(v, maxFieldBytesCap)
		if cut && trunc != nil {
			*trunc = appendUnique(*trunc, field)
		}
		return tv, false
	case map[string]any:
		if v == nil {
			return nil, false
		}
		out, red := make(map[string]any, len(v)), false
		for k, sub := range v {
			rv, r := sanitizeActiveViewValue(sub, kindID, k, strip, secrets, trunc)
			out[k], red = rv, red || r
		}
		return out, red
	case map[string]string:
		if v == nil {
			return nil, false
		}
		out, red := make(map[string]any, len(v)), false
		for k, sub := range v {
			rv, r := sanitizeActiveViewValue(sub, kindID, k, strip, secrets, trunc)
			out[k], red = rv, red || r
		}
		return out, red
	case []string:
		out, red := make([]string, len(v)), false
		for i, sub := range v {
			rv, r := sanitizeActiveViewValue(sub, kindID, field, strip, secrets, trunc)
			out[i], red = rv.(string), red || r
		}
		return out, red
	case []any:
		out, red := make([]any, len(v)), false
		for i, sub := range v {
			rv, r := sanitizeActiveViewValue(sub, kindID, field, strip, secrets, trunc)
			out[i], red = rv, red || r
		}
		return out, red
	default:
		return redactValue(val, kindID, field, strip, secrets, maxFieldBytesCap, trunc)
	}
}

func parseActiveViewBranchID(raw any) (int64, bool) {
	switch v := raw.(type) {
	case int64:
		return v, true
	case int:
		return int64(v), true
	case int32:
		return int64(v), true
	case float64:
		n := int64(v)
		return n, float64(n) == v
	case json.Number:
		n, err := v.Int64()
		return n, err == nil
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		return n, err == nil
	default:
		return 0, false
	}
}
