package reconciler

import (
	"context"
	"net/http"
	"time"
)

// TokenSource supplies short-lived PASETO v4.public bearer tokens for Tier 2 reconciler requests.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

// CheckpointStore persists the opaque /v1/outbox cursor after downstream processing succeeds.
type CheckpointStore interface {
	Load(ctx context.Context) (string, error)
	Save(ctx context.Context, cursor string) error
}

// ClientConfig configures a Tier 2 External Reconciler HTTP/SSE client.
type ClientConfig struct {
	BaseURL    string
	Tokens     TokenSource
	HTTPClient *http.Client
}

// IngestEntity describes one entity mutation sent to POST /v1/ingest.
type IngestEntity struct {
	Op          string         `json:"op"`
	NamespaceID string         `json:"namespace_id,omitempty"`
	KindID      string         `json:"kind_id"`
	EntityID    string         `json:"entity_id"`
	Plane       string         `json:"plane"`
	Fields      map[string]any `json:"fields,omitempty"`
}

// IngestRelation describes one typed relation edge sent to POST /v1/ingest.
type IngestRelation struct {
	Op           string         `json:"op"`
	NamespaceID  string         `json:"namespace_id,omitempty"`
	RelationID   string         `json:"relation_id"`
	RelationKind string         `json:"relation_kind"`
	SrcID        string         `json:"src_id"`
	DstID        string         `json:"dst_id"`
	Plane        string         `json:"plane,omitempty"`
	Attrs        map[string]any `json:"attrs,omitempty"`
}

// IngestRequest configures a dual-plane or Observed-plane POST /v1/ingest call.
type IngestRequest struct {
	BranchID            int64            `json:"branch_id"`
	BatchMode           string           `json:"batch_mode"` // "strict_atomic" or "per_plane_partial"
	ExpectedBundleID    string           `json:"expected_bundle_id,omitempty"`
	ExpectedIntendedSeq *int64           `json:"expected_intended_seq,omitempty"`
	IdempotencyKey      string           `json:"idempotency_key,omitempty"`
	UpdateManagedFields bool             `json:"update_managed_fields,omitempty"`
	Entities            []IngestEntity   `json:"entities"`
	Relations           []IngestRelation `json:"relations,omitempty"`
}

// RejectedField reports a non-retryable per-field ownership rejection on HTTP 207 or 403.
type RejectedField struct {
	EntityID  string `json:"entity_id"`
	KindID    string `json:"kind_id"`
	Plane     string `json:"plane"`
	Field     string `json:"field"`
	Code      string `json:"code"`
	Owner     string `json:"owner,omitempty"`
	Message   string `json:"message"`
	FixHint   string `json:"fix_hint,omitempty"`
	Retryable bool   `json:"retryable"`
}

// IngestReceipt captures the 200 OK or 207 Multi-Status result of POST /v1/ingest.
type IngestReceipt struct {
	HTTPStatus   int             `json:"http_status"`
	BranchID     int64           `json:"branch_id"`
	SnapshotSeq  int64           `json:"snapshot_seq"`
	SnapshotID   string          `json:"snapshot_id"`
	ProvenanceID string          `json:"provenance_id"`
	OutboxSeq    *int64          `json:"outbox_seq,omitempty"`
	DriftIDs     []string        `json:"drift_ids,omitempty"`
	Replayed     bool            `json:"replayed"`
	Partial      bool            `json:"partial"`
	Rejected     []RejectedField `json:"rejected,omitempty"`
}

// OutboxEvent represents one gapless transactional outbox event from main (branch_id = 0).
type OutboxEvent struct {
	OutboxSeq      int64          `json:"outbox_seq"`
	EventID        string         `json:"event_id"`
	EventType      string         `json:"event_type"`
	BranchID       int64          `json:"branch_id"`
	SnapshotSeq    int64          `json:"snapshot_seq"`
	SchemaBundleID string         `json:"schema_bundle_id"`
	Payload        map[string]any `json:"payload"`
	CreatedAt      string         `json:"created_at"`
}

// OutboxPage holds one batch of polled outbox events and the next opaque cursor.
type OutboxPage struct {
	Events     []OutboxEvent `json:"events"`
	NextCursor string        `json:"next_cursor"`
}

// CheckReport submits an external CI or reconciler check to POST /v1/proposals/{id}/checks.
type CheckReport struct {
	Name             string `json:"name"`
	Status           string `json:"status"` // "pass", "fail", "pending", or "stale"
	SnapshotID       string `json:"snapshot_id,omitempty"`
	RequiredForMerge bool   `json:"required_for_merge,omitempty"`
	Summary          string `json:"summary"`
	ArtifactURI      string `json:"artifact_uri,omitempty"`
	SignedDigest     string `json:"signed_digest,omitempty"`
}

// CheckReceipt captures the persisted external check record returned by Marrow.
type CheckReceipt struct {
	CheckID           string `json:"check_id"`
	ProposalID        string `json:"proposal_id"`
	SnapshotID        string `json:"snapshot_id"`
	ProducerPrincipal string `json:"producer_principal"`
	Name              string `json:"name"`
	Status            string `json:"status"`
	RequiredForMerge  bool   `json:"required_for_merge"`
	Summary           string `json:"summary"`
	ArtifactURI       string `json:"artifact_uri,omitempty"`
	SignedDigest      string `json:"signed_digest,omitempty"`
	ReportedAt        string `json:"reported_at"`
	Stale             bool   `json:"stale,omitempty"`
}

// EntitySnapshot represents one hydrated entity returned by GET /v1/branches/{id}/entities.
type EntitySnapshot struct {
	BranchID          int64             `json:"branch_id"`
	SnapshotID        string            `json:"snapshot_id"`
	NamespaceID       string            `json:"namespace_id,omitempty"`
	KindID            string            `json:"kind_id"`
	EntityID          string            `json:"entity_id"`
	TemplateOriginRef string            `json:"template_origin_ref,omitempty"`
	Intended          map[string]any    `json:"intended"`
	Observed          map[string]any    `json:"observed"`
	ManagedFields     map[string]string `json:"managed_fields,omitempty"`
}

// ConsumeOptions configures SSE + fallback outbox consumption and CURSOR_EXPIRED snapshot resync.
type ConsumeOptions struct {
	Checkpoints  CheckpointStore
	BatchLimit   int
	PollInterval time.Duration
	DisableSSE   bool
	OnResync     func(ctx context.Context) error
}
