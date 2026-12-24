package kernel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// DriftRecord captures one paired-plane divergence tracked on a branch.
type DriftRecord struct {
	DriftID, EntityID, KindID, FieldName, IntendedSnapshotID, ObservedSnapshotID, Status, Severity string
	BranchID, DetectedSnapSeq                                                                      int64
	IntendedValue, ObservedValue                                                                   any
	ResolvedSnapSeq                                                                                *int64
	FirstDivergedAt, LastObservedAt                                                                time.Time
}

var secretRefPrefixes = []string{"vault://", "env://", "sops://", "k8s-secret://"}

// RedactSecretRef masks secret reference URIs while preserving a 6-hex content tag.
func RedactSecretRef(uri string) string {
	if uri == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(uri))
	tag, idx := hex.EncodeToString(sum[:])[:6], strings.Index(uri, "://")
	if idx <= 0 {
		return "<redacted>#" + tag
	}
	parts, leaf := strings.Split(uri[idx+3:], "/"), ""
	for i := len(parts) - 1; i >= 0 && leaf == ""; i-- {
		leaf = strings.TrimSpace(parts[i])
	}
	return uri[:idx] + "://\u2026" + map[bool]string{true: "/" + leaf}[leaf != ""] + "#" + tag
}

// ListOpenDrift returns all currently open DriftRecord rows for branchID.
func (s *PGStore) ListOpenDrift(ctx context.Context, branchID int64) ([]DriftRecord, error) {
	rows, err := s.pool.Query(ctx, `SELECT drift_id,branch_id,entity_id::text,kind_id,field_name,intended_value,observed_value,intended_snapshot_id,observed_snapshot_id,status,severity,detected_snap_seq,resolved_snap_seq,first_diverged_at,last_observed_at FROM drift_records WHERE branch_id=$1 AND status='open' ORDER BY first_diverged_at ASC,drift_id ASC`, branchID)
	if err != nil {
		return nil, fmt.Errorf("list open drift for branch %d: %w", branchID, err)
	}
	var out []DriftRecord
	var r DriftRecord
	var intRaw, obsRaw []byte
	var intSnap, obsSnap *string
	_, err = pgx.ForEachRow(rows, []any{&r.DriftID, &r.BranchID, &r.EntityID, &r.KindID, &r.FieldName, &intRaw, &obsRaw, &intSnap, &obsSnap, &r.Status, &r.Severity, &r.DetectedSnapSeq, &r.ResolvedSnapSeq, &r.FirstDivergedAt, &r.LastObservedAt}, func() error {
		rec := r
		if len(intRaw) > 0 {
			_ = json.Unmarshal(intRaw, &rec.IntendedValue)
		}
		if len(obsRaw) > 0 {
			_ = json.Unmarshal(obsRaw, &rec.ObservedValue)
		}
		if intSnap != nil {
			rec.IntendedSnapshotID = *intSnap
		}
		if obsSnap != nil {
			rec.ObservedSnapshotID = *obsSnap
		}
		out = append(out, rec)
		return nil
	})
	return out, err
}

func isSecretRefURI(s string) bool {
	return slices.ContainsFunc(secretRefPrefixes, func(p string) bool { return strings.HasPrefix(strings.ToLower(s), p) })
}

func maskSecretValue(kindID, field string, val any, secretFields map[string][]string) any {
	if s, ok := val.(string); ok {
		if s != "" && (slices.Contains(secretFields[kindID], field) || isSecretRefURI(s)) {
			return RedactSecretRef(s)
		}
		return s
	}
	return walkValue(val, true)
}

func walkValue(val any, redact bool) any {
	switch v := val.(type) {
	case string:
		if redact && isSecretRefURI(v) {
			return RedactSecretRef(v)
		}
	case [16]byte:
		if !redact {
			return fmt.Sprintf("%x-%x-%x-%x-%x", v[0:4], v[4:6], v[6:8], v[8:10], v[10:16])
		}
	case time.Time:
		if !redact {
			return v.UTC().Format(time.RFC3339Nano)
		}
	case []any:
		for i := range v {
			v[i] = walkValue(v[i], redact)
		}
	case []string:
		for i, item := range v {
			if redact && isSecretRefURI(item) {
				v[i] = RedactSecretRef(item)
			}
		}
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			out[k] = walkValue(item, redact)
		}
		return out
	}
	return val
}

func valuesEqual(a, b any) bool {
	ab, ae := json.Marshal(walkValue(a, false))
	bb, be := json.Marshal(walkValue(b, false))
	return (ae == nil && be == nil && bytes.Equal(ab, bb)) || ((ae != nil || be != nil) && fmt.Sprint(a) == fmt.Sprint(b))
}

type entityKey struct{ kindID, entityID string }

func pairedColumns(rec KindTableRecord) (out []string) {
	for _, c := range rec.SpecColumns {
		if slices.Contains(rec.ObsColumns, c) {
			out = append(out, c)
		}
	}
	sort.Strings(out)
	return out
}

func reconcileDriftTx(ctx context.Context, tx pgx.Tx, target BranchRecord, newSnapSeq, intendedSeq, observedSeq int64, touched []entityKey, kindTables map[string]KindTableRecord, secretFields map[string][]string, nowUTC time.Time) ([]string, error) {
	var driftIDs []string
	intSnapID, obsSnapID := fmt.Sprintf("%d@%d", target.BranchID, intendedSeq), fmt.Sprintf("%d@%d", target.BranchID, observedSeq)
	for _, ek := range touched {
		rec := kindTables[ek.kindID]
		cols := pairedColumns(rec)
		if len(cols) == 0 {
			continue
		}
		intRow, err := readPlaneRowTx(ctx, tx, target, newSnapSeq, ek.kindID, ek.entityID, "intended", rec.SpecTable, rec.SpecColumns)
		obsRow, oErr := readPlaneRowTx(ctx, tx, target, newSnapSeq, ek.kindID, ek.entityID, "observed", rec.ObsTable, rec.ObsColumns)
		rows, lErr := tx.Query(ctx, `SELECT field_name,drift_id FROM drift_records WHERE branch_id=$1 AND entity_id=$2::uuid AND status='open'`, target.BranchID, ek.entityID)
		openByField, f, id := make(map[string]string), "", ""
		if lErr == nil {
			_, lErr = pgx.ForEachRow(rows, []any{&f, &id}, func() error { openByField[f] = id; return nil })
		}
		if err = firstErr(err, oErr, lErr); err != nil {
			return nil, err
		}
		for _, col := range cols {
			existingID, hasOpen := openByField[col]
			if intRow != nil && obsRow != nil && !valuesEqual(intRow[col], obsRow[col]) {
				intJSON, ie := json.Marshal(walkValue(maskSecretValue(ek.kindID, col, intRow[col], secretFields), false))
				obsJSON, oe := json.Marshal(walkValue(maskSecretValue(ek.kindID, col, obsRow[col], secretFields), false))
				if hasOpen {
					err = firstErr(ie, oe, execTx(ctx, tx, `UPDATE drift_records SET intended_value=$1::jsonb,observed_value=$2::jsonb,intended_snapshot_id=$3,observed_snapshot_id=$4,last_observed_at=$5 WHERE drift_id=$6`, intJSON, obsJSON, intSnapID, obsSnapID, nowUTC, existingID))
					driftIDs = append(driftIDs, existingID)
				} else {
					u, uErr := newUUIDv7String()
					err = firstErr(ie, oe, uErr, execTx(ctx, tx, `INSERT INTO drift_records (drift_id,branch_id,entity_id,kind_id,field_name,intended_value,observed_value,intended_snapshot_id,observed_snapshot_id,status,severity,detected_snap_seq,resolved_snap_seq,first_diverged_at,last_observed_at,sys_range) VALUES ($1,$2,$3::uuid,$4,$5,$6::jsonb,$7::jsonb,$8,$9,'open','warning',$10,NULL,$11,$11,int8range($10,NULL,'[)'))`, "drf_"+u, target.BranchID, ek.entityID, ek.kindID, col, intJSON, obsJSON, intSnapID, obsSnapID, newSnapSeq, nowUTC))
					driftIDs = append(driftIDs, "drf_"+u)
				}
			} else if hasOpen {
				err = execTx(ctx, tx, `UPDATE drift_records SET status='resolved',resolved_snap_seq=$1,last_observed_at=$2,sys_range=int8range(lower(sys_range),GREATEST($1,lower(sys_range)+1),'[)') WHERE drift_id=$3`, newSnapSeq, nowUTC, existingID)
			}
			if err != nil {
				return nil, fmt.Errorf("reconcile drift %s.%s: %w", ek.entityID, col, err)
			}
		}
	}
	return driftIDs, nil
}

func firstErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}
