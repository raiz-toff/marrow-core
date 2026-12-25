package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
)

const (
	outboxSubscriberBuffer = 256
	defaultOutboxHeartbeat = 15 * time.Second
	outboxSSEWriteTimeout  = 45 * time.Second
)

type (
	outboxSubscriber struct {
		ch      chan kernel.OutboxEvent
		dropped atomic.Bool
	}

	outboxEventDTO struct {
		PartitionDate     string         `json:"partition_date,omitempty"`
		BranchID          int64          `json:"branch_id"`
		SnapshotSeq       int64          `json:"snapshot_seq"`
		SnapshotID        string         `json:"snapshot_id"`
		EventIdx          int            `json:"event_idx"`
		OutboxSeq         *int64         `json:"outbox_seq,omitempty"`
		EventID           string         `json:"event_id"`
		EventType         string         `json:"event_type"`
		SchemaBundleID    string         `json:"schema_bundle_id,omitempty"`
		PrincipalID       string         `json:"principal_id,omitempty"`
		CausalRequestID   string         `json:"causal_request_id,omitempty"`
		ChangedPlanes     []string       `json:"changed_planes,omitempty"`
		EntityRefs        []string       `json:"entity_refs,omitempty"`
		Payload           map[string]any `json:"payload"`
		OccurredAt        string         `json:"occurred_at,omitempty"`
		UntrustedRedacted bool           `json:"untrusted_redacted,omitempty"`
	}
)

// OutboxBroadcaster fans out committed main outbox events to live SSE subscribers.
type OutboxBroadcaster struct {
	mu   sync.RWMutex
	subs map[*outboxSubscriber]struct{}
}

var _ OutboxSinkAdapter = (*OutboxBroadcaster)(nil)

// NewOutboxBroadcaster creates an in-memory OutboxBroadcaster ready for subscriptions.
func NewOutboxBroadcaster() *OutboxBroadcaster {
	return &OutboxBroadcaster{
		subs: make(map[*outboxSubscriber]struct{}),
	}
}

// Deliver fans out ev without blocking; slow subscribers are flagged dropped.
func (b *OutboxBroadcaster) Deliver(_ context.Context, ev kernel.OutboxEvent) error {
	if b == nil {
		return nil
	}
	cloned := cloneOutboxEvent(ev)
	b.mu.RLock()
	defer b.mu.RUnlock()
	for sub := range b.subs {
		select {
		case sub.ch <- cloned:
		default:
			sub.dropped.Store(true)
		}
	}
	return nil
}

func (b *OutboxBroadcaster) subscribe() (*outboxSubscriber, func()) {
	sub := &outboxSubscriber{
		ch: make(chan kernel.OutboxEvent, outboxSubscriberBuffer),
	}
	b.mu.Lock()
	b.subs[sub] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.subs, sub)
			b.mu.Unlock()
		})
	}
	return sub, unsub
}

func (b *OutboxBroadcaster) subscriberCount() int {
	if b == nil {
		return 0
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.subs)
}

func cloneOutboxEvent(ev kernel.OutboxEvent) kernel.OutboxEvent {
	out := ev
	if ev.OutboxSeq != nil {
		seq := *ev.OutboxSeq
		out.OutboxSeq = &seq
	}
	out.ChangedPlanes = slices.Clone(ev.ChangedPlanes)
	out.EntityRefs = slices.Clone(ev.EntityRefs)
	out.Payload = cloneAnyMap(ev.Payload)
	return out
}

func (s *Server) handleOutbox(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	if !s.mustAllowOp(w, cap, "read", "read_outbox", "outbox.poll", "outbox.stream") {
		return
	}
	if _, ok := s.mustAllowBranch(w, r.Context(), cap, 0); !ok {
		return
	}

	limit, okL := parseInt64Q(r, "limit", 100)
	if !okL || limit < 1 || limit > 500 {
		s.badReq(w, "Invalid limit (must be between 1 and 500).", "Supply ?limit=1..500.")
		return
	}

	cursor, minSeq := s.resolveOutboxCursor(r)
	streamMode := strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream") || r.URL.Query().Get("stream") == "true"

	if !streamMode {
		events, nextCursor, err := s.store.PollOutbox(r.Context(), cursor, int(limit))
		if !s.ok(w, err, "Poll outbox failed.") {
			return
		}
		dtos := make([]outboxEventDTO, 0, len(events))
		for _, ev := range events {
			if minSeq > 0 && ev.OutboxSeq != nil && *ev.OutboxSeq <= minSeq {
				continue
			}
			dtos = append(dtos, s.formatOutboxEventDTO(ev, cap))
		}
		s.writeJSON(w, 200, map[string]any{
			"events":      dtos,
			"next_cursor": nextCursor,
		})
		return
	}

	sub, unsub := s.broadcaster.subscribe()
	defer unsub()

	catchUp, _, err := s.store.PollOutbox(r.Context(), cursor, int(limit))
	if !s.ok(w, err, "Poll outbox failed.") {
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	rc := http.NewResponseController(w)
	writeFrame := func(frame string) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(outboxSSEWriteTimeout))
		if _, wErr := io.WriteString(w, frame); wErr != nil {
			return false
		}
		_ = rc.Flush()
		return true
	}
	writeEvent := func(ev kernel.OutboxEvent) bool {
		dto := s.formatOutboxEventDTO(ev, cap)
		raw, mErr := json.Marshal(dto)
		if mErr != nil {
			return false
		}
		id := sanitizeSSEField(ev.EventID)
		if ev.OutboxSeq != nil {
			id = strconv.FormatInt(*ev.OutboxSeq, 10)
		}
		if id == "" {
			id = "0"
		}
		return writeFrame(fmt.Sprintf("id: %s\nevent: outbox\ndata: %s\n\n", id, raw))
	}

	if !writeFrame(": connected\n\n") {
		return
	}

	lastSeq := minSeq
	seenIDs := make(map[string]struct{}, len(catchUp))
	for _, ev := range catchUp {
		if ev.OutboxSeq != nil {
			if *ev.OutboxSeq <= lastSeq {
				continue
			}
			lastSeq = *ev.OutboxSeq
		}
		if ev.EventID != "" {
			seenIDs[ev.EventID] = struct{}{}
		}
		if !writeEvent(ev) {
			return
		}
	}

	hb := s.outboxHeartbeat
	if hb <= 0 {
		hb = defaultOutboxHeartbeat
	}
	ticker := time.NewTicker(hb)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-sub.ch:
			if !ok {
				return
			}
			if ev.OutboxSeq != nil {
				if lastSeq > 0 && *ev.OutboxSeq <= lastSeq {
					continue
				}
				lastSeq = *ev.OutboxSeq
			} else if ev.EventID != "" {
				if _, dup := seenIDs[ev.EventID]; dup {
					continue
				}
				seenIDs[ev.EventID] = struct{}{}
			}
			if !writeEvent(ev) {
				return
			}
		case <-ticker.C:
			if !writeFrame(": keepalive\n\n") {
				return
			}
		}
	}
}

func (s *Server) resolveOutboxCursor(r *http.Request) (string, int64) {
	if qCur := strings.TrimSpace(r.URL.Query().Get("cursor")); qCur != "" {
		return qCur, 0
	}
	lastID := strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	if lastID == "" {
		return "", 0
	}
	seq, err := strconv.ParseInt(lastID, 10, 64)
	if err != nil || seq < 0 {
		return lastID, 0
	}
	if meta, mErr := s.store.Meta(r.Context()); mErr == nil && strings.TrimSpace(meta.RestoreEpoch) != "" {
		raw, _ := json.Marshal(map[string]any{
			"restore_epoch":  meta.RestoreEpoch,
			"partition_date": s.now().UTC().Format("2006-01-02"),
			"branch_id":      0,
			"snapshot_seq":   0,
			"event_idx":      0,
			"outbox_seq":     seq,
		})
		return base64.RawURLEncoding.EncodeToString(raw), seq
	}
	return "", seq
}

func (s *Server) formatOutboxEventDTO(ev kernel.OutboxEvent, cap auth.Capability) outboxEventDTO {
	kindID := outboxEventKindID(ev)
	effSecrets := mergedSecretsForKind(kindID, s.secretFields)
	strip := isAgentRestricted(cap)

	var payload map[string]any
	var red bool
	if ev.Payload != nil {
		payload, red = redactContextMap(ev.Payload, kindID, strip, effSecrets)
	} else {
		payload = map[string]any{}
	}

	var occurredAt string
	if !ev.OccurredAt.IsZero() {
		occurredAt = ev.OccurredAt.UTC().Format(time.RFC3339Nano)
	}
	var seqCopy *int64
	if ev.OutboxSeq != nil {
		v := *ev.OutboxSeq
		seqCopy = &v
	}

	planes := make([]string, len(ev.ChangedPlanes))
	for i, p := range ev.ChangedPlanes {
		planes[i] = redactLogString(p)
	}
	refs := make([]string, len(ev.EntityRefs))
	for i, ref := range ev.EntityRefs {
		refs[i] = redactLogString(ref)
	}

	return outboxEventDTO{
		PartitionDate:     redactLogString(ev.PartitionDate),
		BranchID:          ev.BranchID,
		SnapshotSeq:       ev.SnapshotSeq,
		SnapshotID:        fmt.Sprintf("%d@%d", ev.BranchID, ev.SnapshotSeq),
		EventIdx:          ev.EventIdx,
		OutboxSeq:         seqCopy,
		EventID:           redactLogString(ev.EventID),
		EventType:         redactLogString(ev.EventType),
		SchemaBundleID:    redactLogString(ev.SchemaBundleID),
		PrincipalID:       redactLogString(ev.PrincipalID),
		CausalRequestID:   redactLogString(ev.CausalRequestID),
		ChangedPlanes:     planes,
		EntityRefs:        refs,
		Payload:           payload,
		OccurredAt:        occurredAt,
		UntrustedRedacted: red,
	}
}

func outboxEventKindID(ev kernel.OutboxEvent) string {
	if ev.Payload != nil {
		if k, _ := ev.Payload["kind_id"].(string); strings.TrimSpace(k) != "" {
			return strings.TrimSpace(k)
		}
	}
	for _, ref := range ev.EntityRefs {
		if k, _, ok := strings.Cut(ref, ":"); ok && strings.TrimSpace(k) != "" {
			return strings.TrimSpace(k)
		}
	}
	return ""
}

func sanitizeSSEField(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
}
