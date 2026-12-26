package kernel

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	defaultGCRetentionDays    = 14
	defaultDriftRetentionDays = 90
	defaultGCMaxRows          = 5000
	hardCapGCMaxRows          = 5000
)

var gcSlotTables = []string{
	"constraint_unique_slots",
	"constraint_int4range_slots",
	"constraint_int8range_slots",
	"constraint_tstzrange_slots",
	"constraint_cidr_slots",
	"constraint_dag_edges",
}

// GCConfig configures one bounded maintenance batch for outbox, pins, drift, and closed slot rows.
type GCConfig struct {
	Now                time.Time
	RetentionDays      int
	DriftRetentionDays int
	MaxRowsPerBatch    int
}

// GCReport summarizes the side effects of a single RunGCBatch invocation.
type GCReport struct {
	ExpiredPins         int64
	GCWatermark         int64
	PurgedIdempotency   int64
	PurgedSlotRows      int64
	PurgedResolvedDrift int64
	DetachedPartitions  []string
	CreatedPartitions   []string
}

// RunGCBatch expires hot pins, purges bounded expired rows, and rotates daily outbox partitions.
func (s *PGStore) RunGCBatch(ctx context.Context, cfg GCConfig) (GCReport, error) {
	now := cfg.Now.UTC()
	if cfg.Now.IsZero() {
		now = time.Now().UTC()
	}
	retentionDays := cfg.RetentionDays
	if retentionDays <= 0 {
		retentionDays = defaultGCRetentionDays
	}
	driftRetentionDays := cfg.DriftRetentionDays
	if driftRetentionDays <= 0 {
		driftRetentionDays = defaultDriftRetentionDays
	}
	maxRows := cfg.MaxRowsPerBatch
	if maxRows <= 0 || maxRows > hardCapGCMaxRows {
		maxRows = defaultGCMaxRows
	}

	var report GCReport
	expired, err := s.ExpireHotPins(ctx, now)
	if err != nil {
		return report, fmt.Errorf("expire hot pins: %w", err)
	}
	report.ExpiredPins = expired

	if err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(
			(SELECT MIN(base_snapshot_seq) FROM branches WHERE branch_id > 0 AND pin_state = 'pinned'),
			(SELECT last_snapshot_seq FROM branches WHERE branch_id = 0)
		)`).Scan(&report.GCWatermark); err != nil {
		return report, fmt.Errorf("compute gc_watermark: %w", err)
	}

	if err := s.purgeExpiredRowsTx(ctx, now, maxRows, driftRetentionDays, &report); err != nil {
		return report, err
	}
	if err := s.rotateOutboxPartitions(ctx, now, retentionDays, &report); err != nil {
		return report, err
	}
	return report, nil
}

func (s *PGStore) purgeExpiredRowsTx(ctx context.Context, now time.Time, maxRows, driftRetentionDays int, report *GCReport) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin gc purge tx: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '500ms'`); err != nil {
		return fmt.Errorf("set gc lock_timeout: %w", err)
	}
	tag, err := tx.Exec(ctx, `
		DELETE FROM idempotency_keys
		WHERE ctid IN (
			SELECT ctid FROM idempotency_keys
			WHERE expires_at < $1
			LIMIT $2
		)`, now, maxRows)
	if err != nil {
		return fmt.Errorf("purge idempotency_keys: %w", err)
	}
	report.PurgedIdempotency = tag.RowsAffected()

	remaining := int64(maxRows) - report.PurgedIdempotency
	for _, tbl := range gcSlotTables {
		if remaining <= 0 {
			break
		}
		qTbl, err := QuoteIdentifier(tbl)
		if err != nil {
			return err
		}
		sqlText := fmt.Sprintf(`
			DELETE FROM %s
			WHERE ctid IN (
				SELECT ctid FROM %s
				WHERE branch_id = 0 AND NOT upper_inf(sys_range) AND upper(sys_range) <= $1
				LIMIT $2
			)`, qTbl, qTbl)
		tag, err := tx.Exec(ctx, sqlText, report.GCWatermark, remaining)
		if err != nil {
			return fmt.Errorf("purge closed rows from %s: %w", tbl, err)
		}
		deleted := tag.RowsAffected()
		report.PurgedSlotRows += deleted
		remaining -= deleted
	}
	if remaining > 0 {
		driftCutoff := now.AddDate(0, 0, -driftRetentionDays)
		tag, err := tx.Exec(ctx, `
			DELETE FROM drift_records
			WHERE ctid IN (
				SELECT ctid FROM drift_records
				WHERE status = 'resolved' AND last_observed_at < $1
				LIMIT $2
			)`, driftCutoff, remaining)
		if err != nil {
			return fmt.Errorf("purge resolved drift_records: %w", err)
		}
		report.PurgedResolvedDrift = tag.RowsAffected()
	}
	return tx.Commit(ctx)
}

func (s *PGStore) rotateOutboxPartitions(ctx context.Context, now time.Time, retentionDays int, report *GCReport) error {
	pc, err := s.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire connection for outbox partition rotation: %w", err)
	}
	defer pc.Release()
	conn := pc.Conn()

	for _, day := range []time.Time{now, now.AddDate(0, 0, 1)} {
		name := "outbox_events_" + day.UTC().Format("20060102")
		var exists bool
		if err := conn.QueryRow(ctx, `SELECT to_regclass(pg_catalog.quote_ident(current_schema()) || '.' || $1) IS NOT NULL`, name).Scan(&exists); err != nil {
			return fmt.Errorf("probe outbox partition %s: %w", name, err)
		}
		if err := ensureOutboxDailyPartition(ctx, conn, day); err != nil && !IsSQLState(err, "42P07") && !IsSQLState(err, "23505") {
			return fmt.Errorf("ensure outbox partition %s: %w", name, err)
		}
		if !exists {
			report.CreatedPartitions = append(report.CreatedPartitions, name)
		}
	}

	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -retentionDays).Format("20060102")
	rows, err := conn.Query(ctx, `
		SELECT c.relname
		FROM pg_inherits i
		JOIN pg_class p ON p.oid = i.inhparent
		JOIN pg_class c ON c.oid = i.inhrelid
		JOIN pg_namespace n ON n.oid = p.relnamespace
		WHERE n.nspname = current_schema()
		  AND p.relname = 'outbox_events'
		  AND c.relname ~ '^outbox_events_[0-9]{8}$'
		ORDER BY c.relname ASC`)
	if err != nil {
		return fmt.Errorf("list outbox child partitions: %w", err)
	}
	var toDetach []string
	var relname string
	if _, err := pgx.ForEachRow(rows, []any{&relname}, func() error {
		if relname[len("outbox_events_"):] < cutoff {
			toDetach = append(toDetach, relname)
		}
		return nil
	}); err != nil {
		return err
	}

	for _, name := range toDetach {
		qName, err := QuoteIdentifier(name)
		if err != nil {
			return err
		}
		if _, err := conn.Exec(ctx, "ALTER TABLE outbox_events DETACH PARTITION "+qName); err != nil {
			return fmt.Errorf("detach outbox partition %s: %w", name, err)
		}
		report.DetachedPartitions = append(report.DetachedPartitions, name)
	}
	return nil
}
