package reconciler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestFileTokenSourceLiveRotation(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	tokPath := filepath.Join(dir, "workload.paseto")
	if err := os.WriteFile(tokPath, []byte("v4.public.tok1\n"), 0o600); err != nil {
		t.Fatalf("write initial token: %v", err)
	}

	var activeToken atomic.Value
	activeToken.Store("v4.public.tok1")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth := r.Header.Get("Authorization")
		wantAuth := "Bearer " + activeToken.Load().(string)
		if gotAuth != wantAuth {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":      "UNAUTHENTICATED",
				"message":   "Bearer token expired or rotated.",
				"fix_hint":  "Refresh workload PASETO token.",
				"retryable": false,
			})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"events":      []any{},
			"next_cursor": "cur-ok",
		})
	}))
	defer srv.Close()

	src := NewFileTokenSource(tokPath)
	client, err := NewClient(ClientConfig{
		BaseURL:    srv.URL + "/",
		Tokens:     src,
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	ctx := context.Background()

	// 1. Initial token succeeds.
	page, err := client.PollOutbox(ctx, "", 10)
	if err != nil {
		t.Fatalf("PollOutbox with tok1 failed: %v", err)
	}
	if page.NextCursor != "cur-ok" {
		t.Fatalf("unexpected NextCursor %q", page.NextCursor)
	}

	// 2. Server rotates expected token to tok2 before file rotates -> 401.
	activeToken.Store("v4.public.tok2")
	_, err = client.PollOutbox(ctx, "", 10)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.HTTPStatus != http.StatusUnauthorized {
		t.Fatalf("expected 401 APIError before file rotation, got %v", err)
	}

	// 3. Rotate workload token file atomically (same byte length as tok1!) -> immediate pickup.
	rotTmp := tokPath + ".rot"
	if err := os.WriteFile(rotTmp, []byte("v4.public.tok2\n"), 0o600); err != nil {
		t.Fatalf("write rotated token: %v", err)
	}
	if err := os.Rename(rotTmp, tokPath); err != nil {
		t.Fatalf("rename rotated token: %v", err)
	}

	page, err = client.PollOutbox(ctx, "", 10)
	if err != nil {
		t.Fatalf("PollOutbox after file rotation failed: %v", err)
	}
	if page.NextCursor != "cur-ok" {
		t.Fatalf("unexpected NextCursor after rotation: %q", page.NextCursor)
	}

	// 4. Verify > 64 KiB rejection and 5s window re-read.
	nowVal := time.Now()
	src.mu.Lock()
	src.now = func() time.Time { return nowVal }
	src.checkedAt = nowVal
	src.mu.Unlock()

	// Advance virtual clock >= 5s and overwrite in place.
	if err := os.WriteFile(tokPath, []byte("v4.public.tok3\n"), 0o600); err != nil {
		t.Fatalf("overwrite tok3: %v", err)
	}
	src.mu.Lock()
	nowVal = nowVal.Add(6 * time.Second)
	src.mu.Unlock()

	gotTok, err := src.Token(ctx)
	if err != nil || gotTok != "v4.public.tok3" {
		t.Fatalf("expected 5s re-read to pick up tok3, got %q (err=%v)", gotTok, err)
	}

	oversized := filepath.Join(dir, "huge.paseto")
	if err := os.WriteFile(oversized, []byte(strings.Repeat("a", maxTokenFileBytes+1)), 0o600); err != nil {
		t.Fatalf("write oversized token: %v", err)
	}
	if _, err := NewFileTokenSource(oversized).Token(ctx); err == nil {
		t.Fatalf("expected error for >64 KiB token file")
	}
}

func TestFileCheckpointStoreAtomicPersistence(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	cpPath := filepath.Join(t.TempDir(), "state", "outbox.cursor")
	store := NewFileCheckpointStore(cpPath)

	// Missing file returns ("", nil).
	initial, err := store.Load(ctx)
	if err != nil {
		t.Fatalf("Load missing file: %v", err)
	}
	if initial != "" {
		t.Fatalf("expected empty cursor on missing file, got %q", initial)
	}

	if err := store.Save(ctx, "cursor-v1"); err != nil {
		t.Fatalf("Save cursor-v1: %v", err)
	}
	info, err := os.Stat(cpPath)
	if err != nil {
		t.Fatalf("stat persisted checkpoint: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected checkpoint mode 0600, got %04o", perm)
	}
	if _, err := os.Stat(cpPath + ".tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected temp file to be renamed away, stat err=%v", err)
	}

	// Reload from a fresh FileCheckpointStore instance.
	reloaded, err := NewFileCheckpointStore(cpPath).Load(ctx)
	if err != nil {
		t.Fatalf("reload cursor: %v", err)
	}
	if reloaded != "cursor-v1" {
		t.Fatalf("expected reloaded cursor-v1, got %q", reloaded)
	}

	// Overwrite and reset to empty cursor.
	if err := store.Save(ctx, "cursor-v2"); err != nil {
		t.Fatalf("Save cursor-v2: %v", err)
	}
	if got, err := store.Load(ctx); err != nil || got != "cursor-v2" {
		t.Fatalf("expected cursor-v2, got %q (err=%v)", got, err)
	}
	if err := store.Save(ctx, ""); err != nil {
		t.Fatalf("Save empty cursor: %v", err)
	}
	if got, err := store.Load(ctx); err != nil || got != "" {
		t.Fatalf("expected reset empty cursor, got %q (err=%v)", got, err)
	}
}

func TestIngestStatusesAndPartialRejections(t *testing.T) {
	t.Parallel()

	var mode atomic.Value
	mode.Store("200")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/ingest" {
			http.NotFound(w, r)
			return
		}
		var body IngestRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode IngestRequest: %v", err)
		}
		if body.BatchMode == "" {
			t.Errorf("expected client to default BatchMode")
		}
		w.Header().Set("Content-Type", "application/json")

		switch mode.Load().(string) {
		case "200":
			if got := r.Header.Get("Idempotency-Key"); got != "idem-200" {
				t.Errorf("expected Idempotency-Key idem-200, got %q", got)
			}
			seq := int64(11)
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"branch_id":     0,
				"snapshot_seq":  5,
				"snapshot_id":   "0@5",
				"provenance_id": "prov_ok",
				"outbox_seq":    seq,
				"drift_ids":     []string{"drf_1"},
				"replayed":      false,
			})
		case "207":
			w.WriteHeader(http.StatusMultiStatus)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"branch_id":     0,
				"snapshot_seq":  6,
				"snapshot_id":   "0@6",
				"provenance_id": "prov_partial",
				"rejected": []RejectedField{
					{
						EntityID:  "dev-leaf-01",
						KindID:    "infra.Device",
						Plane:     "intended",
						Field:     "role",
						Code:      "FIELD_OWNER_VIOLATION",
						Owner:     "@marrow",
						Message:   "Field role is owned by @marrow after cutover.",
						FixHint:   "Omit intended.role from external ingest payloads.",
						Retryable: false,
					},
				},
			})
		case "403":
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":      "FIELD_OWNER_VIOLATION",
				"message":   "All ingest mutations rejected by ownership policy.",
				"fix_hint":  "Request an ownership handoff.",
				"retryable": false,
				"rejected": []RejectedField{
					{
						EntityID:  "dev-leaf-01",
						KindID:    "infra.Device",
						Plane:     "intended",
						Field:     "hostname",
						Code:      "FIELD_OWNER_VIOLATION",
						Owner:     "@marrow",
						Message:   "Field hostname is owned by @marrow.",
						Retryable: false,
					},
				},
			})
		case "409":
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":      "IDEMPOTENCY_KEY_REUSED",
				"message":   "Idempotency key reused with different request digest.",
				"fix_hint":  "Mint a fresh Idempotency-Key per distinct batch.",
				"retryable": false,
			})
		}
	}))
	defer srv.Close()

	client, err := NewClient(ClientConfig{
		BaseURL: srv.URL,
		Tokens:  NewStaticTokenSource("v4.public.static"),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	ctx := context.Background()

	// 1. 200 OK
	rcpt, err := client.Ingest(ctx, IngestRequest{
		BranchID:       0,
		IdempotencyKey: "idem-200",
		Entities: []IngestEntity{
			{Op: "update", KindID: "infra.Device", EntityID: "dev-leaf-01", Plane: "observed", Fields: map[string]any{"oper_up": true}},
		},
	})
	if err != nil {
		t.Fatalf("Ingest 200: %v", err)
	}
	if rcpt.HTTPStatus != http.StatusOK || rcpt.Partial || rcpt.SnapshotID != "0@5" || rcpt.OutboxSeq == nil || *rcpt.OutboxSeq != 11 {
		t.Fatalf("unexpected 200 receipt: %+v", rcpt)
	}

	// 2. 207 Multi-Status (no error returned; Partial == true and Rejected populated)
	mode.Store("207")
	rcpt207, err := client.Ingest(ctx, IngestRequest{
		BranchID: 0,
		Entities: []IngestEntity{
			{Op: "update", KindID: "infra.Device", EntityID: "dev-leaf-01", Plane: "intended", Fields: map[string]any{"role": "spine"}},
			{Op: "update", KindID: "infra.Device", EntityID: "dev-leaf-01", Plane: "observed", Fields: map[string]any{"oper_up": true}},
		},
	})
	if err != nil {
		t.Fatalf("Ingest 207 should return nil error for caller inspection, got: %v", err)
	}
	if rcpt207.HTTPStatus != http.StatusMultiStatus || !rcpt207.Partial || len(rcpt207.Rejected) != 1 {
		t.Fatalf("expected HTTP 207 Partial receipt with 1 RejectedField, got: %+v", rcpt207)
	}
	rej := rcpt207.Rejected[0]
	if rej.Owner != "@marrow" || rej.Retryable || rej.Field != "role" {
		t.Fatalf("unexpected 207 RejectedField: %+v", rej)
	}

	// 3. 403 FIELD_OWNER_VIOLATION
	mode.Store("403")
	rcpt403, err := client.Ingest(ctx, IngestRequest{
		BranchID:  0,
		BatchMode: "strict_atomic",
		Entities: []IngestEntity{
			{Op: "update", KindID: "infra.Device", EntityID: "dev-leaf-01", Plane: "intended", Fields: map[string]any{"hostname": "x"}},
		},
	})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.HTTPStatus != http.StatusForbidden || apiErr.Code != "FIELD_OWNER_VIOLATION" || len(apiErr.Rejected) != 1 {
		t.Fatalf("expected 403 FIELD_OWNER_VIOLATION APIError with Rejected, got err=%v rcpt=%+v", err, rcpt403)
	}
	if rcpt403.HTTPStatus != http.StatusForbidden {
		t.Fatalf("expected rcpt403.HTTPStatus=403, got %d", rcpt403.HTTPStatus)
	}

	// 4. 409 IDEMPOTENCY_KEY_REUSED
	mode.Store("409")
	rcpt409, err := client.Ingest(ctx, IngestRequest{
		BranchID:       0,
		IdempotencyKey: "idem-dup",
		Entities:       []IngestEntity{{Op: "delete", KindID: "infra.Device", EntityID: "dev-leaf-01", Plane: "observed"}},
	})
	if !errors.As(err, &apiErr) || apiErr.HTTPStatus != http.StatusConflict || apiErr.Code != "IDEMPOTENCY_KEY_REUSED" {
		t.Fatalf("expected 409 IDEMPOTENCY_KEY_REUSED APIError, got err=%v rcpt=%+v", err, rcpt409)
	}
}

func TestProposalChecksUTF8ClampingAndList(t *testing.T) {
	t.Parallel()

	var (
		mu     sync.Mutex
		stored []CheckReceipt
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/proposals/prop_42/checks":
			var req CheckReport
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode CheckReport: %v", err)
			}
			if len(req.Summary) > 256 {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": "INVALID_REQUEST", "message": "summary > 256 bytes"})
				return
			}
			if !utf8.ValidString(req.Summary) {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": "INVALID_REQUEST", "message": "invalid utf-8 summary"})
				return
			}
			rcpt := CheckReceipt{
				CheckID:           "chk_1",
				ProposalID:        "prop_42",
				SnapshotID:        req.SnapshotID,
				ProducerPrincipal: "spiffe://marrow.example/ns/reconciler/sa/netbox",
				Name:              req.Name,
				Status:            req.Status,
				RequiredForMerge:  req.RequiredForMerge,
				Summary:           req.Summary,
				ReportedAt:        "2026-12-25T19:00:00Z",
			}
			mu.Lock()
			stored = append(stored, rcpt)
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(rcpt)

		case r.Method == http.MethodGet && r.URL.Path == "/v1/proposals/prop_42/checks":
			mu.Lock()
			items := append([]CheckReceipt(nil), stored...)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"proposal_id":         "prop_42",
				"current_snapshot_id": "7@3",
				"items":               items,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := NewClient(ClientConfig{
		BaseURL: srv.URL,
		Tokens:  NewStaticTokenSource("v4.public.check-token"),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	// Construct 254 ASCII bytes + a 4-byte emoji (258 bytes total) so byte 256 lands mid-rune.
	longSummary := strings.Repeat("x", 254) + "🛰" + "tail"
	rcpt, err := client.ReportProposalCheck(context.Background(), "prop_42", CheckReport{
		Name:             "netbox/dry-run",
		Status:           "pass",
		SnapshotID:       "7@3",
		RequiredForMerge: true,
		Summary:          longSummary,
	})
	if err != nil {
		t.Fatalf("ReportProposalCheck: %v", err)
	}
	if len(rcpt.Summary) != 254 || !utf8.ValidString(rcpt.Summary) {
		t.Fatalf("expected UTF-8 rune-safe clamping to 254 bytes, got len=%d valid=%v", len(rcpt.Summary), utf8.ValidString(rcpt.Summary))
	}

	checks, err := client.ListProposalChecks(context.Background(), "prop_42")
	if err != nil {
		t.Fatalf("ListProposalChecks: %v", err)
	}
	if len(checks) != 1 || checks[0].CheckID != "chk_1" || checks[0].Name != "netbox/dry-run" {
		t.Fatalf("unexpected ListProposalChecks result: %+v", checks)
	}
}

func makeTestMarrowCursor(epoch string, seq int64) string {
	raw, _ := json.Marshal(map[string]any{
		"restore_epoch":  epoch,
		"partition_date": "2026-12-25",
		"branch_id":      0,
		"snapshot_seq":   seq,
		"event_idx":      0,
		"outbox_seq":     seq,
	})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func TestConsumeOutboxSSEFallbackAtLeastOnceAndResync(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// Part 1: Verify at-least-once post-handler checkpointing (handler error does NOT advance cursor).
	t.Run("AtLeastOncePostHandlerCheckpoint", func(t *testing.T) {
		t.Parallel()

		cur1 := makeTestMarrowCursor("epoch-a", 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("cursor") == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"events": []map[string]any{
						{"outbox_seq": 1, "event_id": "ev_1", "event_type": "entity.committed", "branch_id": 0, "snapshot_seq": 1, "payload": map[string]any{"k": "v1"}},
					},
					"next_cursor": cur1,
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"events": []any{}, "next_cursor": cur1})
		}))
		defer srv.Close()

		cp := NewMemoryCheckpointStore("")
		client, err := NewClient(ClientConfig{BaseURL: srv.URL, Tokens: NewStaticTokenSource("v4.public.tok")})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		boom := errors.New("downstream netbox timeout")
		err = client.ConsumeOutbox(ctx, ConsumeOptions{
			Checkpoints:  cp,
			PollInterval: 15 * time.Millisecond,
			DisableSSE:   true,
		}, func(context.Context, OutboxEvent) error {
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("expected handler error %v, got %v", boom, err)
		}
		saved, _ := cp.Load(ctx)
		if saved != "" {
			t.Fatalf("checkpoint MUST NOT advance when handler fails; got %q", saved)
		}

		// Retry with succeeding handler: event 1 is redelivered and checkpoint advances to cur1.
		runCtx, cancel := context.WithCancel(ctx)
		var delivered int
		err = client.ConsumeOutbox(runCtx, ConsumeOptions{
			Checkpoints:  cp,
			PollInterval: 15 * time.Millisecond,
			DisableSSE:   true,
		}, func(_ context.Context, ev OutboxEvent) error {
			delivered++
			if ev.OutboxSeq != 1 {
				t.Errorf("expected redelivered OutboxSeq=1, got %d", ev.OutboxSeq)
			}
			// Cancel on next loop after checkpoint saves; let handler succeed first!
			go func() {
				time.Sleep(10 * time.Millisecond)
				cancel()
			}()
			return nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled after successful delivery, got %v", err)
		}
		if delivered != 1 {
			t.Fatalf("expected 1 redelivered event, got %d", delivered)
		}
		if saved, _ = cp.Load(ctx); saved != cur1 {
			t.Fatalf("expected checkpoint %q after handler success, got %q", cur1, saved)
		}
	})

	// Part 2: SSE live stream -> SSE drop -> jittered PollOutbox fallback -> 400 CURSOR_EXPIRED -> OnResync (ListEntities pagination) + cursor reset.
	t.Run("SSEStreamFallbackAndCursorExpiredResync", func(t *testing.T) {
		t.Parallel()

		cur1 := makeTestMarrowCursor("epoch-1", 1)
		cur2 := makeTestMarrowCursor("epoch-1", 2)
		cur3 := makeTestMarrowCursor("epoch-1", 3)
		freshCur10 := makeTestMarrowCursor("epoch-2", 10)

		var (
			sseAttempts  atomic.Int32
			pollAfterSSE atomic.Bool
			epochRotated atomic.Bool
		)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/branches/0/entities":
				if r.URL.Query().Get("kind") != "infra.Device" || r.URL.Query().Get("limit") != "200" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Query().Get("cursor") == "" {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"snapshot_id": "0@10",
						"items": []EntitySnapshot{
							{BranchID: 0, KindID: "infra.Device", EntityID: "dev-1", Intended: map[string]any{"hostname": "leaf-1"}},
							{BranchID: 0, KindID: "infra.Device", EntityID: "dev-2", Intended: map[string]any{"hostname": "leaf-2"}},
						},
						"next_cursor": "ent-page-2",
					})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"snapshot_id": "0@10",
					"items": []EntitySnapshot{
						{BranchID: 0, KindID: "infra.Device", EntityID: "dev-3", Intended: map[string]any{"hostname": "spine-1"}},
					},
					"next_cursor": "",
				})
				return

			case "/v1/outbox":
				isStream := r.URL.Query().Get("stream") == "true" || strings.Contains(r.Header.Get("Accept"), "text/event-stream")
				qCur := r.URL.Query().Get("cursor")

				if !isStream {
					w.Header().Set("Content-Type", "application/json")
					// Initial catch-up poll delivers event 1.
					if qCur == "" && !epochRotated.Load() {
						_ = json.NewEncoder(w).Encode(map[string]any{
							"events": []map[string]any{
								{
									"outbox_seq":     1,
									"event_id":       "ev_1",
									"event_type":     "entity.committed",
									"branch_id":      0,
									"snapshot_seq":   1,
									"occurred_at":    "2026-12-25T19:01:00Z",
									"partition_date": "2026-12-25",
									"payload":        map[string]any{"step": "catchup"},
								},
							},
							"next_cursor": cur1,
						})
						return
					}

					// After SSE drops at seq=2, fallback PollOutbox delivers event 3, then marks epochRotated.
					if !epochRotated.Load() && pollAfterSSE.Load() {
						epochRotated.Store(true)
						_ = json.NewEncoder(w).Encode(map[string]any{
							"events": []map[string]any{
								{
									"outbox_seq":     3,
									"event_id":       "ev_3",
									"event_type":     "entity.committed",
									"branch_id":      0,
									"snapshot_seq":   3,
									"occurred_at":    "2026-12-25T19:03:00Z",
									"partition_date": "2026-12-25",
									"payload":        map[string]any{"step": "fallback-poll"},
								},
							},
							"next_cursor": cur3,
						})
						return
					}

					// Once epochRotated is true, any non-empty old epoch-1 cursor returns 400 CURSOR_EXPIRED!
					if epochRotated.Load() && qCur != "" && qCur != freshCur10 {
						w.WriteHeader(http.StatusBadRequest)
						_ = json.NewEncoder(w).Encode(map[string]any{
							"code":      "CURSOR_EXPIRED",
							"message":   "Outbox cursor restore_epoch expired.",
							"fix_hint":  "Run snapshot resync and reset cursor to empty.",
							"retryable": false,
						})
						return
					}

					// After OnResync resets cursor to "", poll from "" delivers post-restore event 10.
					if epochRotated.Load() && qCur == "" {
						_ = json.NewEncoder(w).Encode(map[string]any{
							"events": []map[string]any{
								{
									"outbox_seq":     10,
									"event_id":       "ev_10",
									"event_type":     "entity.committed",
									"branch_id":      0,
									"snapshot_seq":   10,
									"occurred_at":    "2026-12-25T19:10:00Z",
									"partition_date": "2026-12-25",
									"payload":        map[string]any{"step": "post-resync"},
								},
							},
							"next_cursor": freshCur10,
						})
						return
					}

					_ = json.NewEncoder(w).Encode(map[string]any{"events": []any{}, "next_cursor": qCur})
					return
				}

				// SSE mode:
				attempt := sseAttempts.Add(1)
				if attempt == 1 {
					if r.Header.Get("Last-Event-ID") != "1" {
						t.Errorf("expected SSE Last-Event-ID=1, got %q", r.Header.Get("Last-Event-ID"))
					}
					w.Header().Set("Content-Type", "text/event-stream")
					w.WriteHeader(http.StatusOK)
					flusher, _ := w.(http.Flusher)
					_, _ = fmt.Fprint(w, ": connected\n\n")
					if flusher != nil {
						flusher.Flush()
					}
					ev2JSON := `{"partition_date":"2026-12-25","branch_id":0,"snapshot_seq":2,"event_idx":0,"outbox_seq":2,"event_id":"ev_2","event_type":"entity.committed","payload":{"step":"sse"},"occurred_at":"2026-12-25T19:02:00Z"}`
					_, _ = fmt.Fprintf(w, "id: 2\nevent: outbox\ndata: %s\n\n: keepalive\n\n", ev2JSON)
					if flusher != nil {
						flusher.Flush()
					}
					pollAfterSSE.Store(true)
					// Close SSE stream to force fallback to jittered PollOutbox!
					return
				}

				if attempt == 2 {
					// Second SSE connect after event 3 sees expired cursor -> return 400 CURSOR_EXPIRED directly or drop to PollOutbox!
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"code":      "CURSOR_EXPIRED",
						"message":   "Outbox cursor restore_epoch expired on SSE open.",
						"fix_hint":  "Resync snapshot and reset cursor.",
						"retryable": false,
					})
					return
				}

				// Keep open until context cancellation.
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = fmt.Fprint(w, ": connected\n\n")
				if flusher, ok := w.(http.Flusher); ok {
					flusher.Flush()
				}
				<-r.Context().Done()
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		cpFile := filepath.Join(t.TempDir(), "reconciler.cursor")
		cp := NewFileCheckpointStore(cpFile)
		client, err := NewClient(ClientConfig{
			BaseURL:    srv.URL,
			Tokens:     NewStaticTokenSource("v4.public.stream-tok"),
			HTTPClient: srv.Client(),
		})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()

		var (
			mu             sync.Mutex
			receivedSeqs   []int64
			resyncEntities []string
			resyncCount    int
		)

		err = client.ConsumeOutbox(runCtx, ConsumeOptions{
			Checkpoints:  cp,
			BatchLimit:   50,
			PollInterval: 15 * time.Millisecond,
			OnResync: func(rCtx context.Context) error {
				var ids []string
				if err := client.ListEntities(rCtx, 0, "infra.Device", func(ent EntitySnapshot) error {
					if ent.SnapshotID != "0@10" {
						return fmt.Errorf("expected SnapshotID 0@10, got %q", ent.SnapshotID)
					}
					ids = append(ids, ent.EntityID)
					return nil
				}); err != nil {
					return err
				}
				mu.Lock()
				resyncCount++
				resyncEntities = ids
				mu.Unlock()
				return nil
			},
		}, func(_ context.Context, ev OutboxEvent) error {
			if ev.CreatedAt == "" {
				return errors.New("expected CreatedAt mapped from occurred_at")
			}
			mu.Lock()
			receivedSeqs = append(receivedSeqs, ev.OutboxSeq)
			done := len(receivedSeqs) == 4
			mu.Unlock()
			if done {
				// Allow ConsumeOutbox to checkpoint freshCur10 before canceling.
				go func() {
					time.Sleep(15 * time.Millisecond)
					cancel()
				}()
			}
			return nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected clean context.Canceled exit, got %v", err)
		}

		mu.Lock()
		gotSeqs := append([]int64(nil), receivedSeqs...)
		gotResyncCount := resyncCount
		gotEntities := append([]string(nil), resyncEntities...)
		mu.Unlock()

		wantSeqs := []int64{1, 2, 3, 10}
		if len(gotSeqs) != len(wantSeqs) {
			t.Fatalf("expected event seqs %v, got %v", wantSeqs, gotSeqs)
		}
		for i := range wantSeqs {
			if gotSeqs[i] != wantSeqs[i] {
				t.Fatalf("event[%d] = %d, want %d (all=%v)", i, gotSeqs[i], wantSeqs[i], gotSeqs)
			}
		}
		if gotResyncCount != 1 {
			t.Fatalf("expected OnResync called once, got %d", gotResyncCount)
		}
		if strings.Join(gotEntities, ",") != "dev-1,dev-2,dev-3" {
			t.Fatalf("expected paginated resync entities dev-1,dev-2,dev-3, got %v", gotEntities)
		}

		finalCur, err := cp.Load(ctx)
		if err != nil {
			t.Fatalf("load final checkpoint: %v", err)
		}
		if finalCur == "" || finalCur == cur2 {
			t.Fatalf("expected final checkpoint to be post-resync %q, got %q", freshCur10, finalCur)
		}
	})

	// Part 3: SSE 401 triggers token cache invalidation, jittered PollOutbox fallback, and live rotated token pickup.
	t.Run("SSE401TokenRotationRecovery", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		tokPath := filepath.Join(dir, "workload.paseto")
		if err := os.WriteFile(tokPath, []byte("v4.public.sse-tok1\n"), 0o600); err != nil {
			t.Fatalf("write sse-tok1: %v", err)
		}

		var expectedTok atomic.Value
		expectedTok.Store("v4.public.sse-tok1")
		var rotatedOn401 atomic.Bool

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+expectedTok.Load().(string) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": "UNAUTHENTICATED", "message": "rotated"})
				if rotatedOn401.CompareAndSwap(false, true) {
					_ = os.WriteFile(tokPath, []byte("v4.public.sse-tok2-rotated\n"), 0o600)
				}
				return
			}

			isStream := r.URL.Query().Get("stream") == "true"
			if !isStream {
				w.Header().Set("Content-Type", "application/json")
				// Rotate server expectation right before SSE connects so SSE hits 401!
				if !rotatedOn401.Load() {
					expectedTok.Store("v4.public.sse-tok2-rotated")
					_ = json.NewEncoder(w).Encode(map[string]any{"events": []any{}, "next_cursor": ""})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"events": []map[string]any{
						{"outbox_seq": 7, "event_id": "ev_7", "event_type": "entity.committed", "branch_id": 0, "snapshot_seq": 7, "payload": map[string]any{}},
					},
					"next_cursor": makeTestMarrowCursor("ep", 7),
				})
				return
			}

			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprint(w, ": connected\n\n")
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			<-r.Context().Done()
		}))
		defer srv.Close()

		client, err := NewClient(ClientConfig{
			BaseURL: srv.URL,
			Tokens:  NewFileTokenSource(tokPath),
		})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()

		var gotSeq int64
		err = client.ConsumeOutbox(runCtx, ConsumeOptions{
			PollInterval: 15 * time.Millisecond,
		}, func(_ context.Context, ev OutboxEvent) error {
			gotSeq = ev.OutboxSeq
			cancel()
			return nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled after rotated token recovery, got %v", err)
		}
		if gotSeq != 7 {
			t.Fatalf("expected event seq 7 after SSE 401 rotation recovery, got %d", gotSeq)
		}
	})
}

func TestStaticTokenSourceValidationAndConcurrency(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	empty := NewStaticTokenSource("   ")
	if _, err := empty.Token(ctx); err == nil {
		t.Fatalf("expected error on empty static token")
	}

	src := NewStaticTokenSource("v4.public.init")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			src.SetToken(fmt.Sprintf("v4.public.tok-%d", idx))
			tok, err := src.Token(ctx)
			if err != nil || !strings.HasPrefix(tok, "v4.public.tok-") {
				t.Errorf("unexpected StaticTokenSource result tok=%q err=%v", tok, err)
			}
		}(i)
	}
	wg.Wait()
}
