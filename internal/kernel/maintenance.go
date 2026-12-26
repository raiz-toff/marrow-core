package kernel

import (
	"context"
	"fmt"
)

const defaultBloatThresholdPct = 40.0

// IndexBloatStat reports tuple and size metrics for one Constraint slot index.
type IndexBloatStat struct {
	TableName         string
	IndexName         string
	LiveTuples        int64
	DeadTuples        int64
	IndexBytes        int64
	EstimatedBloatPct float64
}

// MaintenanceReport summarizes slot index bloat inspection and concurrent reindexing.
type MaintenanceReport struct {
	ThresholdPct float64
	DryRun       bool
	Stats        []IndexBloatStat
	Reindexed    []string
}

// InspectSlotBloat queries pg_stat_user_tables for Constraint slot index bloat estimates.
func (s *PGStore) InspectSlotBloat(ctx context.Context) ([]IndexBloatStat, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT
			st.relname,
			ic.relname,
			COALESCE(st.n_live_tup, 0),
			COALESCE(st.n_dead_tup, 0),
			COALESCE(pg_relation_size(ic.oid), 0)
		FROM pg_stat_user_tables st
		JOIN pg_class tc ON tc.oid = st.relid
		JOIN pg_namespace ns ON ns.oid = tc.relnamespace
		JOIN pg_index ix ON ix.indrelid = tc.oid
		JOIN pg_class ic ON ic.oid = ix.indexrelid
		WHERE ns.nspname = current_schema()
		  AND st.relname = ANY($1)
		ORDER BY st.relname ASC, ic.relname ASC`, gcSlotTables)
	if err != nil {
		return nil, fmt.Errorf("inspect slot bloat: %w", err)
	}
	defer rows.Close()

	stats := make([]IndexBloatStat, 0)
	for rows.Next() {
		var st IndexBloatStat
		if err := rows.Scan(&st.TableName, &st.IndexName, &st.LiveTuples, &st.DeadTuples, &st.IndexBytes); err != nil {
			return nil, fmt.Errorf("scan slot bloat stat: %w", err)
		}
		if total := st.LiveTuples + st.DeadTuples; total > 0 {
			st.EstimatedBloatPct = float64(st.DeadTuples) * 100.0 / float64(total)
		}
		stats = append(stats, st)
	}
	return stats, rows.Err()
}

// RunSlotMaintenance reindexes Constraint slot indexes at or above thresholdPct concurrently.
func (s *PGStore) RunSlotMaintenance(ctx context.Context, thresholdPct float64, dryRun bool) (MaintenanceReport, error) {
	if thresholdPct <= 0 {
		thresholdPct = defaultBloatThresholdPct
	}
	stats, err := s.InspectSlotBloat(ctx)
	if err != nil {
		return MaintenanceReport{}, err
	}
	report := MaintenanceReport{
		ThresholdPct: thresholdPct,
		DryRun:       dryRun,
		Stats:        stats,
		Reindexed:    make([]string, 0),
	}
	if dryRun {
		return report, nil
	}

	candidates := make([]string, 0)
	for _, st := range stats {
		if st.EstimatedBloatPct >= thresholdPct {
			candidates = append(candidates, st.IndexName)
		}
	}
	if len(candidates) == 0 {
		return report, nil
	}

	pc, err := s.pool.Acquire(ctx)
	if err != nil {
		return report, fmt.Errorf("acquire connection for reindex: %w", err)
	}
	defer pc.Release()
	conn := pc.Conn()

	var schemaName string
	if err := conn.QueryRow(ctx, `SELECT current_schema()`).Scan(&schemaName); err != nil {
		return report, fmt.Errorf("read current_schema for reindex: %w", err)
	}
	qSchema, err := QuoteIdentifier(schemaName)
	if err != nil {
		return report, err
	}
	// REINDEX INDEX CONCURRENTLY must execute outside a transaction block.
	for _, idx := range candidates {
		qIdx, err := QuoteIdentifier(idx)
		if err != nil {
			return report, err
		}
		if _, err := conn.Exec(ctx, "REINDEX INDEX CONCURRENTLY "+qSchema+"."+qIdx); err != nil {
			return report, fmt.Errorf("reindex index %s.%s: %w", schemaName, idx, err)
		}
		report.Reindexed = append(report.Reindexed, idx)
	}
	return report, nil
}

// RotateRestoreEpoch replaces kernel_meta.restore_epoch and appends an audit record.
func (s *PGStore) RotateRestoreEpoch(ctx context.Context) (oldEpoch, newEpoch string, err error) {
	newEpoch, err = newUUIDv7String()
	if err != nil {
		return "", "", fmt.Errorf("generate new restore_epoch: %w", err)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", "", fmt.Errorf("begin rotate restore_epoch tx: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	if err := tx.QueryRow(ctx, `SELECT restore_epoch::text FROM kernel_meta WHERE singleton = true FOR UPDATE`).Scan(&oldEpoch); err != nil {
		return "", "", fmt.Errorf("read kernel_meta.restore_epoch: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE kernel_meta SET restore_epoch = $1::uuid WHERE singleton = true`, newEpoch); err != nil {
		return "", "", fmt.Errorf("update kernel_meta.restore_epoch: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", "", fmt.Errorf("commit rotate restore_epoch tx: %w", err)
	}

	// Independent short audit tx under pg_advisory_xact_lock(0, 1).
	if _, err := s.AppendSecurityAudit(ctx, SecurityAuditEntry{
		EventKind:   "db.restore_epoch_rotated",
		PrincipalID: "system",
		Outcome:     "allow",
		Detail: map[string]any{
			"old_restore_epoch": oldEpoch,
			"new_restore_epoch": newEpoch,
		},
	}); err != nil {
		return oldEpoch, newEpoch, fmt.Errorf("audit restore_epoch rotation: %w", err)
	}
	return oldEpoch, newEpoch, nil
}
