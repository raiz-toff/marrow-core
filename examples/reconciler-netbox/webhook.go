package main

import (
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/marrow-nsot/marrow/pkg/reconciler"
)

const maxWebhookBodyBytes = 1 << 20

type netBoxWebhookPayload struct {
	Event     string         `json:"event"`
	Timestamp string         `json:"timestamp"`
	Model     string         `json:"model"`
	Username  string         `json:"username"`
	RequestID string         `json:"request_id"`
	Data      map[string]any `json:"data"`
}

// WebhookHandler verifies HMAC-SHA512 NetBox webhooks and ingests mutations into Marrow.
type WebhookHandler struct {
	syncer *NetBoxShadowSyncer
	secret []byte
	logger *slog.Logger
}

// NewWebhookHandler validates secret and returns an HTTP handler for NetBox POST /webhook requests.
func NewWebhookHandler(syncer *NetBoxShadowSyncer, secret []byte, logger *slog.Logger) (*WebhookHandler, error) {
	if syncer == nil {
		return nil, errors.New("webhook handler requires NetBoxShadowSyncer")
	}
	if len(secret) == 0 {
		return nil, errors.New("webhook handler requires non-empty HMAC secret")
	}
	if logger == nil {
		logger = slog.Default()
	}
	secCopy := make([]byte, len(secret))
	copy(secCopy, secret)
	return &WebhookHandler{
		syncer: syncer,
		secret: secCopy,
		logger: logger,
	}, nil
}

// SignNetBoxWebhook computes the lowercase hex HMAC-SHA512 signature expected in X-Hook-Signature.
func SignNetBoxWebhook(secret, body []byte) string {
	mac := hmac.New(sha512.New, secret)
	_, _ = mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func (h *WebhookHandler) verifySignature(headerVal string, body []byte) bool {
	sig := strings.TrimSpace(headerVal)
	sig = strings.TrimPrefix(sig, "sha512=")
	if sig == "" {
		return false
	}
	gotMAC, err := hex.DecodeString(sig)
	if err != nil || len(gotMAC) != sha512.Size {
		return false
	}
	mac := hmac.New(sha512.New, h.secret)
	_, _ = mac.Write(body)
	return hmac.Equal(gotMAC, mac.Sum(nil))
}

// ServeHTTP validates X-Hook-Signature, derives a deterministic idempotency key, and calls IngestBatch.
func (h *WebhookHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeWebhookJSON(w, http.StatusMethodNotAllowed, map[string]any{
			"code":    "METHOD_NOT_ALLOWED",
			"message": "Webhook endpoint only accepts POST requests.",
		})
		return
	}

	limited := http.MaxBytesReader(w, r.Body, maxWebhookBodyBytes)
	defer limited.Close()
	body, err := io.ReadAll(limited)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeWebhookJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
				"code":    "PAYLOAD_TOO_LARGE",
				"message": "Webhook body exceeds 1 MiB limit.",
			})
			return
		}
		writeWebhookJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "INVALID_BODY",
			"message": "Failed to read webhook request body.",
		})
		return
	}

	if !h.verifySignature(r.Header.Get("X-Hook-Signature"), body) {
		writeWebhookJSON(w, http.StatusUnauthorized, map[string]any{
			"code":    "INVALID_WEBHOOK_SIGNATURE",
			"message": "Missing or invalid X-Hook-Signature HMAC-SHA512 digest.",
		})
		return
	}

	var payload netBoxWebhookPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		writeWebhookJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "INVALID_JSON",
			"message": "Webhook payload must be valid JSON.",
		})
		return
	}

	deliveryID := strings.TrimSpace(r.Header.Get("X-Hook-Delivery"))
	if deliveryID == "" {
		reqID := strings.TrimSpace(payload.RequestID)
		ts := strings.TrimSpace(payload.Timestamp)
		if reqID != "" && ts != "" {
			deliveryID = reqID + ":" + ts
		} else if reqID != "" {
			deliveryID = reqID
		}
	}
	if deliveryID == "" {
		writeWebhookJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "MISSING_DELIVERY_ID",
			"message": "Provide X-Hook-Delivery header or payload request_id.",
		})
		return
	}

	op, ok := webhookEventToOp(payload.Event)
	if !ok {
		writeWebhookJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "UNSUPPORTED_EVENT",
			"message": "Webhook event must be created, updated, or deleted.",
		})
		return
	}

	entities, err := MapNetBoxObject(payload.Model, op, payload.Data)
	if err != nil {
		writeWebhookJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "MAPPING_FAILED",
			"message": err.Error(),
		})
		return
	}

	receipt, err := h.syncer.IngestBatch(r.Context(), "netbox:wh:"+deliveryID, entities)
	if err != nil {
		var apiErr *reconciler.APIError
		if errors.As(err, &apiErr) {
			status := apiErr.HTTPStatus
			if status < 400 {
				status = http.StatusBadGateway
			}
			writeWebhookJSON(w, status, map[string]any{
				"code":     apiErr.Code,
				"message":  apiErr.Message,
				"rejected": apiErr.Rejected,
			})
			return
		}
		h.logger.Error("webhook ingest failed", "delivery_id", deliveryID, "err", err)
		writeWebhookJSON(w, http.StatusBadGateway, map[string]any{
			"code":    "INGEST_FAILED",
			"message": "Upstream Marrow ingest request failed.",
		})
		return
	}

	status := receipt.HTTPStatus
	if status == 0 {
		status = http.StatusOK
	}
	writeWebhookJSON(w, status, receipt)
}

func webhookEventToOp(event string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(event)) {
	case "created", "updated", "object_created", "object_updated":
		return "update", true
	case "deleted", "object_deleted":
		return "delete", true
	default:
		return "", false
	}
}

func writeWebhookJSON(w http.ResponseWriter, status int, body any) {
	raw, _ := json.Marshal(body)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}
