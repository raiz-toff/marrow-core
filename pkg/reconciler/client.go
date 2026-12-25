package reconciler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	defaultHTTPTimeout    = 30 * time.Second
	maxResponseBytes      = 8 << 20
	maxCheckSummaryBytes  = 256
	entityPageLimit       = 200
	defaultIngestMode     = "per_plane_partial"
	maxFallbackErrMsgSize = 512
)

// APIError represents a structured non-2xx HTTP error returned by Marrow's /v1/* transport.
type APIError struct {
	HTTPStatus int             `json:"http_status"`
	Code       string          `json:"code"`
	Message    string          `json:"message"`
	FixHint    string          `json:"fix_hint,omitempty"`
	Retryable  bool            `json:"retryable"`
	Rejected   []RejectedField `json:"rejected,omitempty"`
}

func (e *APIError) Error() string {
	return fmt.Sprintf("marrow api %d %s: %s", e.HTTPStatus, e.Code, e.Message)
}

// Client is a zero-dependency Tier 2 External Reconciler HTTP/SSE client.
type Client struct {
	cfg          ClientConfig
	baseURL      string
	httpClient   *http.Client
	streamClient *http.Client
}

// NewClient validates cfg and returns a Tier 2 Reconciler Client.
func NewClient(cfg ClientConfig) (*Client, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" || cfg.Tokens == nil {
		return nil, errors.New("reconciler client requires BaseURL and Tokens")
	}
	parsed, err := url.Parse(base)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, errors.New("reconciler client BaseURL must be a valid http or https URL")
	}

	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: defaultHTTPTimeout}
	}
	sc := *hc
	sc.Timeout = 0

	cfg.BaseURL = base
	cfg.HTTPClient = hc
	return &Client{
		cfg:          cfg,
		baseURL:      base,
		httpClient:   hc,
		streamClient: &sc,
	}, nil
}

// Ingest submits an entity and relation batch to POST /v1/ingest, surfacing HTTP 207 partial rejections.
func (c *Client) Ingest(ctx context.Context, req IngestRequest) (IngestReceipt, error) {
	if strings.TrimSpace(req.BatchMode) == "" {
		req.BatchMode = defaultIngestMode
	}
	var headers map[string]string
	if idemKey := strings.TrimSpace(req.IdempotencyKey); idemKey != "" {
		headers = map[string]string{"Idempotency-Key": idemKey}
	}

	httpReq, err := c.newAuthedRequest(ctx, http.MethodPost, "/v1/ingest", req, headers)
	if err != nil {
		return IngestReceipt{}, err
	}
	status, raw, err := c.doReadResponse(httpReq)
	if err != nil {
		return IngestReceipt{}, err
	}

	switch status {
	case http.StatusOK, http.StatusMultiStatus:
		var rcpt IngestReceipt
		if err := json.Unmarshal(raw, &rcpt); err != nil {
			return IngestReceipt{HTTPStatus: status}, fmt.Errorf("decode ingest receipt: %w", err)
		}
		rcpt.HTTPStatus = status
		rcpt.Partial = status == http.StatusMultiStatus
		return rcpt, nil
	default:
		apiErr := decodeAPIError(status, raw)
		return IngestReceipt{HTTPStatus: status}, apiErr
	}
}

// ReportProposalCheck clamps req.Summary to <= 256 UTF-8 bytes and submits POST /v1/proposals/{id}/checks.
func (c *Client) ReportProposalCheck(ctx context.Context, proposalID string, req CheckReport) (CheckReceipt, error) {
	pid := strings.TrimSpace(proposalID)
	if pid == "" {
		return CheckReceipt{}, errors.New("proposalID is required")
	}
	req.Summary = clampUTF8Bytes(req.Summary, maxCheckSummaryBytes)

	relPath := "/v1/proposals/" + url.PathEscape(pid) + "/checks"
	httpReq, err := c.newAuthedRequest(ctx, http.MethodPost, relPath, req, nil)
	if err != nil {
		return CheckReceipt{}, err
	}
	status, raw, err := c.doReadResponse(httpReq)
	if err != nil {
		return CheckReceipt{}, err
	}
	if status != http.StatusCreated && status != http.StatusOK {
		return CheckReceipt{}, decodeAPIError(status, raw)
	}
	var rcpt CheckReceipt
	if err := json.Unmarshal(raw, &rcpt); err != nil {
		return CheckReceipt{}, fmt.Errorf("decode check receipt: %w", err)
	}
	return rcpt, nil
}

// ListProposalChecks fetches external checks recorded on proposalID via GET /v1/proposals/{id}/checks.
func (c *Client) ListProposalChecks(ctx context.Context, proposalID string) ([]CheckReceipt, error) {
	pid := strings.TrimSpace(proposalID)
	if pid == "" {
		return nil, errors.New("proposalID is required")
	}

	relPath := "/v1/proposals/" + url.PathEscape(pid) + "/checks"
	httpReq, err := c.newAuthedRequest(ctx, http.MethodGet, relPath, nil, nil)
	if err != nil {
		return nil, err
	}
	status, raw, err := c.doReadResponse(httpReq)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, decodeAPIError(status, raw)
	}

	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var items []CheckReceipt
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil, fmt.Errorf("decode proposal checks list: %w", err)
		}
		if items == nil {
			items = []CheckReceipt{}
		}
		return items, nil
	}

	var env struct {
		Items  []CheckReceipt `json:"items"`
		Checks []CheckReceipt `json:"checks"`
	}
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return nil, fmt.Errorf("decode proposal checks response: %w", err)
	}
	if env.Items != nil {
		return env.Items, nil
	}
	if env.Checks != nil {
		return env.Checks, nil
	}
	return []CheckReceipt{}, nil
}

// ListEntities paginates GET /v1/branches/{branchID}/entities?kind={kindID}&limit=200 until exhausted.
func (c *Client) ListEntities(ctx context.Context, branchID int64, kindID string, visit func(EntitySnapshot) error) error {
	if branchID < 0 {
		return errors.New("branchID must be >= 0")
	}
	kind := strings.TrimSpace(kindID)
	if kind == "" {
		return errors.New("kindID is required")
	}
	if visit == nil {
		return errors.New("visit callback is required")
	}

	basePath := "/v1/branches/" + strconv.FormatInt(branchID, 10) + "/entities"
	cursor := ""
	for {
		q := url.Values{}
		q.Set("kind", kind)
		q.Set("limit", strconv.Itoa(entityPageLimit))
		if cursor != "" {
			q.Set("cursor", cursor)
		}

		httpReq, err := c.newAuthedRequest(ctx, http.MethodGet, basePath+"?"+q.Encode(), nil, nil)
		if err != nil {
			return err
		}
		status, raw, err := c.doReadResponse(httpReq)
		if err != nil {
			return err
		}
		if status != http.StatusOK {
			return decodeAPIError(status, raw)
		}

		var page struct {
			SnapshotID string           `json:"snapshot_id"`
			Items      []EntitySnapshot `json:"items"`
			NextCursor string           `json:"next_cursor"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return fmt.Errorf("decode entities page: %w", err)
		}
		for _, item := range page.Items {
			if item.SnapshotID == "" && page.SnapshotID != "" {
				item.SnapshotID = page.SnapshotID
			}
			if err := visit(item); err != nil {
				return err
			}
		}

		next := strings.TrimSpace(page.NextCursor)
		if next == "" {
			return nil
		}
		if next == cursor {
			return errors.New("entity pagination returned stagnant next_cursor")
		}
		cursor = next
	}
}

func (c *Client) newAuthedRequest(ctx context.Context, method, relPath string, body any, headers map[string]string) (*http.Request, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tok, err := c.cfg.Tokens.Token(ctx)
	if err != nil {
		return nil, fmt.Errorf("obtain bearer token: %w", err)
	}
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return nil, errors.New("token source returned empty bearer token")
	}

	var bodyReader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode request body: %w", err)
		}
		bodyReader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+relPath, bodyReader)
	if err != nil {
		return nil, fmt.Errorf("construct http request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return req, nil
}

func (c *Client) doReadResponse(req *http.Request) (int, []byte, error) {
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		c.invalidateTokenCache()
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("read response body: %w", err)
	}
	if len(raw) > maxResponseBytes {
		return resp.StatusCode, nil, fmt.Errorf("response body exceeds %d bytes", maxResponseBytes)
	}
	return resp.StatusCode, raw, nil
}

func (c *Client) invalidateTokenCache() {
	if fs, ok := c.cfg.Tokens.(*FileTokenSource); ok {
		fs.invalidate()
	}
}

func decodeAPIError(status int, raw []byte) *APIError {
	var apiErr APIError
	if len(bytes.TrimSpace(raw)) > 0 {
		_ = json.Unmarshal(raw, &apiErr)
	}
	apiErr.HTTPStatus = status
	if apiErr.Code == "" {
		if status == http.StatusUnauthorized {
			apiErr.Code = "UNAUTHENTICATED"
		} else {
			apiErr.Code = "HTTP_" + strconv.Itoa(status)
		}
	}
	if apiErr.Message == "" {
		msg := strings.TrimSpace(string(raw))
		if msg == "" {
			msg = http.StatusText(status)
		}
		apiErr.Message = clampUTF8Bytes(msg, maxFallbackErrMsgSize)
	}
	if status == http.StatusTooManyRequests || status >= http.StatusInternalServerError {
		if len(bytes.TrimSpace(raw)) == 0 {
			apiErr.Retryable = true
		}
	}
	return &apiErr
}

func clampUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := 0
	for cut < len(s) {
		_, width := utf8.DecodeRuneInString(s[cut:])
		if cut+width > maxBytes {
			break
		}
		cut += width
	}
	return s[:cut]
}
