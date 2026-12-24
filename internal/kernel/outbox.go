package kernel

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	defaultOutboxPollLimit = 100
	maxOutboxPollLimit     = 500
	outboxListenMinBackoff = 100 * time.Millisecond
	outboxListenMaxBackoff = 2 * time.Second
	outboxChannelSQL       = `SELECT CASE WHEN current_schema() = 'public' THEN 'marrow_outbox' ELSE 'marrow_outbox_' || substr(md5(current_schema()), 1, 16) END`
)

// OutboxEvent represents one committed event row from outbox_events.
type OutboxEvent struct {
	PartitionDate, EventID, EventType, SchemaBundleID, PrincipalID, CausalRequestID string
	BranchID, SnapshotSeq                                                           int64
	EventIdx                                                                        int
	OutboxSeq                                                                       *int64
	ChangedPlanes, EntityRefs                                                       []string
	Payload                                                                         map[string]any
	OccurredAt                                                                      time.Time
}

type outboxCursor struct {
	RestoreEpoch  string `json:"restore_epoch"`
	PartitionDate string `json:"partition_date"`
	BranchID      int64  `json:"branch_id"`
	SnapshotSeq   int64  `json:"snapshot_seq"`
	EventIdx      int    `json:"event_idx"`
	OutboxSeq     int64  `json:"outbox_seq"`
}

func nextOutboxSeqAndNotifyTx(ctx context.Context, tx pgx.Tx, branchID int64) (*int64, error) {
	if branchID > 0 {
		return nil, nil
	}
	var seq int64
	if err := tx.QueryRow(ctx, `UPDATE kernel_meta SET last_outbox_seq = last_outbox_seq + 1 WHERE singleton = true RETURNING last_outbox_seq`).Scan(&seq); err != nil {
		return nil, fmt.Errorf("increment kernel_meta.last_outbox_seq: %w", err)
	}
	if _, err := tx.Exec(ctx, `SELECT pg_notify(CASE WHEN current_schema() = 'public' THEN 'marrow_outbox' ELSE 'marrow_outbox_' || substr(md5(current_schema()), 1, 16) END, $1::text)`, strconv.FormatInt(branchID, 10)); err != nil {
		return nil, fmt.Errorf("notify marrow_outbox: %w", err)
	}
	return &seq, nil
}

// PollOutbox returns main-branch outbox events strictly after cursor in outbox_seq order.
func (s *PGStore) PollOutbox(ctx context.Context, cursor string, limit int) ([]OutboxEvent, string, error) {
	if limit <= 0 {
		limit = defaultOutboxPollLimit
	} else if limit > maxOutboxPollLimit {
		limit = maxOutboxPollLimit
	}
	var cur outboxCursor
	var err error
	if cursor != "" {
		if cur, err = decodeOutboxCursor(cursor); err != nil {
			return nil, "", err
		}
	}
	var restoreEpoch string
	if err = s.pool.QueryRow(ctx, `SELECT restore_epoch::text FROM kernel_meta WHERE singleton = true`).Scan(&restoreEpoch); err != nil {
		return nil, "", fmt.Errorf("read kernel_meta.restore_epoch: %w", err)
	}
	earliestDate, err := s.earliestOutboxPartitionDate(ctx)
	if err != nil {
		return nil, "", err
	}
	if cursor != "" && (cur.RestoreEpoch != restoreEpoch || (earliestDate != "" && cur.PartitionDate < earliestDate)) {
		hint := fmt.Sprintf("Reset cursor to empty to resume from restore_epoch=%s.", restoreEpoch)
		if earliestDate != "" {
			hint = fmt.Sprintf("Reset cursor to empty to resume from earliest partition %s (restore_epoch=%s).", earliestDate, restoreEpoch)
		}
		return nil, "", &ConstraintError{Code: "CURSOR_EXPIRED", ConstraintKind: "outbox_cursor", Message: fmt.Sprintf("Outbox cursor expired (cursor=%s/%s, current_epoch=%s, earliest_partition=%s).", cur.RestoreEpoch, cur.PartitionDate, restoreEpoch, earliestDate), FixHint: hint}
	}
	rows, err := s.pool.Query(ctx, `SELECT `+outboxCols+` FROM outbox_events WHERE branch_id = 0 AND outbox_seq IS NOT NULL AND outbox_seq > $1 ORDER BY outbox_seq ASC LIMIT $2`, cur.OutboxSeq, limit)
	if err != nil {
		return nil, "", fmt.Errorf("poll outbox_events: %w", err)
	}
	defer rows.Close()
	events := make([]OutboxEvent, 0)
	for rows.Next() {
		var ev OutboxEvent
		var partDate time.Time
		var payloadRaw []byte
		if err = rows.Scan(&partDate, &ev.BranchID, &ev.SnapshotSeq, &ev.EventIdx, &ev.OutboxSeq, &ev.EventID, &ev.EventType, &ev.SchemaBundleID, &ev.PrincipalID, &ev.CausalRequestID, &ev.ChangedPlanes, &ev.EntityRefs, &payloadRaw, &ev.OccurredAt); err != nil {
			return nil, "", fmt.Errorf("scan outbox_events row: %w", err)
		}
		ev.PartitionDate = partDate.UTC().Format("2006-01-02")
		if len(payloadRaw) > 0 {
			var payload map[string]any
			if err = json.Unmarshal(payloadRaw, &payload); err != nil {
				return nil, "", fmt.Errorf("decode outbox payload_json: %w", err)
			}
			if payload != nil {
				ev.Payload, _ = walkValue(payload, true).(map[string]any)
			}
		}
		events = append(events, ev)
	}
	if err = rows.Err(); err != nil {
		return nil, "", err
	}
	if len(events) == 0 {
		return events, cursor, nil
	}
	last := events[len(events)-1]
	return events, encodeOutboxCursor(outboxCursor{RestoreEpoch: restoreEpoch, PartitionDate: last.PartitionDate, BranchID: last.BranchID, SnapshotSeq: last.SnapshotSeq, EventIdx: last.EventIdx, OutboxSeq: *last.OutboxSeq}), nil
}

// ListenOutbox opens a dedicated connection outside pgxpool and invokes onSignal on notifications.
func (s *PGStore) ListenOutbox(ctx context.Context, onSignal func()) error {
	if onSignal == nil {
		onSignal = func() {}
	}
	poolCfg, err := pgxpool.ParseConfig(s.dsn)
	if err != nil {
		return fmt.Errorf("parse postgres DSN for listener: %w", err)
	}
	cfg := poolCfg.ConnConfig
	if s.schemaName != "" {
		qSchema, err := QuoteIdentifier(s.schemaName)
		if err != nil {
			return fmt.Errorf("validate schema name for listener: %w", err)
		}
		if cfg.RuntimeParams == nil {
			cfg.RuntimeParams = make(map[string]string)
		}
		cfg.RuntimeParams["search_path"] = qSchema + ",public"
	}
	backoff := outboxListenMinBackoff
	for ctx.Err() == nil {
		conn, err := connectAndListenOutbox(ctx, cfg)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			t := time.NewTimer(backoff + time.Duration(rand.Int64N(int64(backoff/4)+1)))
			select {
			case <-ctx.Done():
				t.Stop()
				return nil
			case <-t.C:
			}
			backoff = min(backoff*2, outboxListenMaxBackoff)
			continue
		}
		backoff = outboxListenMinBackoff
		onSignal()
		for {
			waitErr := conn.PgConn().WaitForNotification(ctx)
			if ctx.Err() != nil {
				closeConnQuiet(conn)
				return nil
			}
			if waitErr != nil {
				closeConnQuiet(conn)
				break
			}
			onSignal()
		}
	}
	return nil
}

func connectAndListenOutbox(ctx context.Context, cfg *pgx.ConnConfig) (*pgx.Conn, error) {
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	var ch string
	if err = conn.QueryRow(ctx, outboxChannelSQL).Scan(&ch); err != nil {
		closeConnQuiet(conn)
		return nil, err
	}
	qCh, err := QuoteIdentifier(ch)
	if err != nil {
		closeConnQuiet(conn)
		return nil, err
	}
	if _, err = conn.Exec(ctx, "LISTEN "+qCh); err != nil {
		closeConnQuiet(conn)
		return nil, err
	}
	return conn, nil
}

func (s *PGStore) earliestOutboxPartitionDate(ctx context.Context) (string, error) {
	var relname string
	err := s.pool.QueryRow(ctx, `SELECT c.relname FROM pg_inherits i JOIN pg_class p ON p.oid = i.inhparent JOIN pg_class c ON c.oid = i.inhrelid JOIN pg_namespace n ON n.oid = p.relnamespace WHERE n.nspname = current_schema() AND p.relname = 'outbox_events' AND c.relname ~ '^outbox_events_[0-9]{8}$' ORDER BY c.relname ASC LIMIT 1`).Scan(&relname)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("lookup earliest outbox partition: %w", err)
	}
	d := relname[len("outbox_events_"):]
	return d[0:4] + "-" + d[4:6] + "-" + d[6:8], nil
}

func encodeOutboxCursor(c outboxCursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeOutboxCursor(raw string) (outboxCursor, error) {
	invalid := func(msg string) (outboxCursor, error) {
		return outboxCursor{}, &ConstraintError{Code: "CURSOR_INVALID", ConstraintKind: "outbox_cursor", Message: msg, FixHint: "Provide a cursor returned by PollOutbox or omit it to start from the earliest event."}
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return invalid("Outbox cursor is not valid base64url.")
	}
	var c outboxCursor
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return invalid("Outbox cursor JSON is invalid.")
	}
	if c.RestoreEpoch == "" || c.BranchID != 0 || c.OutboxSeq < 0 || c.SnapshotSeq < 0 || c.EventIdx < 0 {
		return invalid("Outbox cursor contains invalid fields.")
	}
	if _, err := time.Parse("2006-01-02", c.PartitionDate); err != nil {
		return invalid("Outbox cursor partition_date must use YYYY-MM-DD.")
	}
	return c, nil
}

func closeConnQuiet(conn *pgx.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = conn.Close(ctx)
	cancel()
}
