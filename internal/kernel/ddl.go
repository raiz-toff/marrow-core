package kernel

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	pgNameDataLen      = 63
	maxLockRetries     = 3
	shortHashLen       = 10
	fallbackHashPrefix = "m_"
	kindRegistryCols   = `kind_id, pack_id, kind_name, schema_bundle_id, storage_epoch, spec_table, obs_table, spec_columns, obs_columns, field_rules_json, field_ids_json`
)

var allowedColumnSQLTypes = map[string]bool{
	"text":             true,
	"integer":          true,
	"bigint":           true,
	"double precision": true,
	"boolean":          true,
	"timestamptz":      true,
	"uuid":             true,
	"cidr":             true,
	"int4range":        true,
	"int8range":        true,
	"tstzrange":        true,
	"text[]":           true,
	"jsonb":            true,
}

var reservedEntityColumns = map[string]bool{
	"branch_id":           true,
	"entity_id":           true,
	"sys_range":           true,
	"template_origin_ref": true,
}

// ColumnDef describes one typed physical column on a Schema Kind plane table.
type ColumnDef struct {
	Name    string
	SQLType string
}

// ConstraintBindingSpec holds one compiled Constraint Primitive binding record.
type ConstraintBindingSpec struct {
	PackID           string
	TargetKind       string
	ConstraintID     string
	Primitive        string
	Plane            string
	ScopeFields      []string
	TargetFields     []string
	ConfigJSON       []byte
	DefinitionDigest string
}

// KindDDLPlan describes the physical dual-plane tables for one (kind_id, storage_epoch).
type KindDDLPlan struct {
	PackID           string
	KindName         string
	KindID           string
	SchemaBundleID   string
	StorageEpoch     int64
	SpecTable        string
	ObsTable         string
	SpecColumns      []ColumnDef
	ObsColumns       []ColumnDef
	Bindings         []ConstraintBindingSpec
	FieldConstraints []FieldConstraintSpec
}

// BundleDDLPlan groups compiled Schema Kind tables and bindings for one Schema Bundle.
type BundleDDLPlan struct {
	BundleID           string
	CompatibilityClass string
	PackDigests        map[string]string
	Kinds              []KindDDLPlan
	RelationBindings   []ConstraintBindingSpec
}

// DDLSyncReport summarizes additive Schema Bundle DDL changes applied by SyncBundleDDL.
type DDLSyncReport struct {
	BundleID         string
	CreatedKinds     []string
	DeactivatedKinds []string
	AddedColumns     map[string][]string
	DDLEpoch         int64
}

// AddColumnsSpec describes a Tier 2 additive ALTER TABLE ADD COLUMN update.
type AddColumnsSpec struct {
	KindID         string
	SchemaBundleID string
	StorageEpoch   int64
	SpecColumns    []ColumnDef
	ObsColumns     []ColumnDef
}

// KindTableRecord stores active registry metadata for a Schema Kind epoch.
type KindTableRecord struct {
	KindID           string
	PackID           string
	KindName         string
	SchemaBundleID   string
	StorageEpoch     int64
	SpecTable        string
	ObsTable         string
	SpecColumns      []string
	ObsColumns       []string
	FieldConstraints []FieldConstraintSpec
	FieldIDs         map[string]int16
}

// BuildIdentifier builds a deterministic PostgreSQL identifier within 63 bytes.
// It always appends a 10-hex SHA-256 suffix of canonicalKey so pack and kind names cannot collide.
func BuildIdentifier(prefix, canonicalKey, readableBody, suffix string) string {
	cleanPrefix := normalizeIdentPart(prefix, false)
	cleanBody := normalizeIdentPart(readableBody, true)
	cleanSuffix := normalizeIdentPart(suffix, false)

	sum := sha256.Sum256([]byte(prefix + "\x00" + canonicalKey + "\x00" + suffix))
	fullHex := hex.EncodeToString(sum[:])
	h10 := fullHex[:shortHashLen]

	hashSeg := "_" + h10
	if cleanBody == "" {
		hashSeg = h10
	}
	budget := pgNameDataLen - len(cleanPrefix) - len(cleanSuffix) - len(hashSeg)
	if budget < 0 {
		return fallbackHashPrefix + fullHex[:pgNameDataLen-len(fallbackHashPrefix)]
	}
	trimmed := cleanBody
	if len(trimmed) > budget {
		trimmed = strings.TrimRight(trimmed[:budget], "_")
		if trimmed == "" {
			hashSeg = h10
		}
	}
	return cleanPrefix + trimmed + hashSeg + cleanSuffix
}

// QuoteIdentifier validates PostgreSQL 63-byte limits and sanitizes via pgx.Identifier.
func QuoteIdentifier(ident string) (string, error) {
	if ident == "" || len(ident) > pgNameDataLen {
		return "", fmt.Errorf("identifier %q length %d outside 1..%d bytes", ident, len(ident), pgNameDataLen)
	}
	if strings.ContainsRune(ident, 0) {
		return "", fmt.Errorf("identifier %q contains NUL byte", ident)
	}
	return pgx.Identifier{ident}.Sanitize(), nil
}

// ApplyBundleDDL registers a Schema Bundle, its Schema Kind tables, and bindings idempotently.
func (s *PGStore) ApplyBundleDDL(ctx context.Context, plan BundleDDLPlan) error {
	tx, err := s.beginBundleDDLTx(ctx, plan, 5000, false)
	if err == nil {
		defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
		for _, kind := range plan.Kinds {
			if kind.SchemaBundleID == "" {
				kind.SchemaBundleID = plan.BundleID
			}
			err = firstErr(err, applyKindDDLTx(ctx, tx, kind, false))
		}
		for _, binding := range plan.RelationBindings {
			err = firstErr(err, upsertConstraintBindingTx(ctx, tx, plan.BundleID, binding))
		}
		var newEpoch int64
		if err == nil {
			newEpoch, err = bumpDDLEpochTx(ctx, tx)
		}
		if err = firstErr(err, tx.Commit(ctx)); err == nil {
			s.advanceEpoch(newEpoch)
			return nil
		}
	}
	if IsSQLState(err, "55P03") {
		return newCE("DDL_LOCK_TIMEOUT", "ddl_lock_timeout", 0, "", "", "Database lock acquisition timed out during Schema Bundle DDL.", "Wait for active transactions to finish and retry.")
	}
	return err
}

// SyncBundleDDL applies additive workspace Schema Bundle DDL atomically within lockTimeout.
func (s *PGStore) SyncBundleDDL(ctx context.Context, plan BundleDDLPlan, lockTimeout time.Duration) (DDLSyncReport, error) {
	if plan.BundleID == "" && len(plan.Kinds) == 0 && len(plan.RelationBindings) == 0 {
		return DDLSyncReport{DDLEpoch: s.CurrentDDLEpoch()}, nil
	}
	if lockTimeout <= 0 {
		lockTimeout = 5 * time.Second
	}
	tx, err := s.beginBundleDDLTx(ctx, plan, max(int64(1), lockTimeout.Milliseconds()), true)
	if err != nil {
		return DDLSyncReport{}, wrapDDLLockTimeout(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	changed, report := false, DDLSyncReport{BundleID: plan.BundleID, AddedColumns: map[string][]string{}}
	activeKindIDs := make([]string, 0, len(plan.Kinds))
	for _, kindPlan := range plan.Kinds {
		if kindPlan.SchemaBundleID == "" {
			kindPlan.SchemaBundleID = plan.BundleID
		}
		if err = validateKindDDLPlan(kindPlan); err != nil {
			return DDLSyncReport{}, err
		}
		activeKindIDs = append(activeKindIDs, kindPlan.KindID)
		curRec, wasActive, qErr := scanKindTableRecordWithActive(tx.QueryRow(ctx, `SELECT `+kindRegistryCols+`, is_active FROM schema_kind_registry WHERE kind_id = $1 ORDER BY is_active DESC, storage_epoch DESC LIMIT 1 FOR UPDATE`, kindPlan.KindID))
		if errors.Is(qErr, pgx.ErrNoRows) {
			if err = applyKindDDLTx(ctx, tx, kindPlan, true); err != nil {
				return DDLSyncReport{}, wrapDDLLockTimeout(err)
			}
			report.CreatedKinds, changed = append(report.CreatedKinds, kindPlan.KindID), true
			continue
		}
		var addedCols []string
		var kindChanged bool
		if err = qErr; err == nil {
			addedCols, kindChanged, err = syncExistingKindTx(ctx, tx, plan.BundleID, kindPlan, curRec, wasActive, plan.RelationBindings)
		}
		if err != nil {
			return DDLSyncReport{}, wrapDDLLockTimeout(err)
		}
		if len(addedCols) > 0 {
			report.AddedColumns[kindPlan.KindID] = addedCols
		}
		changed = changed || kindChanged
	}
	if len(plan.Kinds) > 0 {
		rows, dErr := tx.Query(ctx, `UPDATE schema_kind_registry SET is_active = false WHERE is_active = true AND NOT (kind_id = ANY($1::text[])) RETURNING kind_id`, activeKindIDs)
		var retiredID string
		var deactivated []string
		if dErr == nil {
			_, dErr = pgx.ForEachRow(rows, []any{&retiredID}, func() error {
				deactivated = append(deactivated, retiredID)
				return nil
			})
		}
		if dErr != nil {
			return DDLSyncReport{}, wrapDDLLockTimeout(dErr)
		}
		if len(deactivated) > 0 {
			report.DeactivatedKinds = slices.Compact(slices.Sorted(slices.Values(deactivated)))
			changed = true
		}
	}
	relChanged, rErr := syncRelationBindingsTx(ctx, tx, plan.BundleID, plan.RelationBindings)
	tag, pErr := tx.Exec(ctx, `UPDATE branches SET pinned_schema_bundle_id = $1 WHERE branch_id = 0 AND pinned_schema_bundle_id <> $1`, plan.BundleID)
	if err = firstErr(rErr, pErr); err != nil {
		return DDLSyncReport{}, wrapDDLLockTimeout(err)
	}
	report.DDLEpoch = s.CurrentDDLEpoch()
	if changed = changed || relChanged || tag.RowsAffected() > 0; changed {
		newEpoch, bErr := bumpDDLEpochTx(ctx, tx)
		if err = firstErr(bErr, tx.Commit(ctx)); err != nil {
			return DDLSyncReport{}, wrapDDLLockTimeout(err)
		}
		s.advanceEpoch(newEpoch)
		report.DDLEpoch = newEpoch
		return report, nil
	}
	return report, wrapDDLLockTimeout(tx.Commit(ctx))
}

func (s *PGStore) beginBundleDDLTx(ctx context.Context, plan BundleDDLPlan, lockMs int64, updateBundle bool) (pgx.Tx, error) {
	if plan.BundleID == "" {
		return nil, fmt.Errorf("bundle_id must not be empty")
	}
	compat := map[bool]string{true: plan.CompatibilityClass, false: "additive_compatible"}[plan.CompatibilityClass != ""]
	digests := map[bool]map[string]string{true: plan.PackDigests, false: {}}[plan.PackDigests != nil]
	digestsJSON, mErr := json.Marshal(digests)
	tx, err := s.pool.Begin(ctx)
	if err = firstErr(mErr, err); err != nil {
		if tx != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
		}
		return nil, err
	}
	var lockedBranch int64
	clause := map[bool]string{true: `DO UPDATE SET pack_manifest_digests = EXCLUDED.pack_manifest_digests, compatibility_class = EXCLUDED.compatibility_class`, false: `DO NOTHING`}[updateBundle]
	if err = firstErr(
		execTx(ctx, tx, "SET LOCAL lock_timeout = '"+strconv.FormatInt(lockMs, 10)+"ms'"),
		tx.QueryRow(ctx, `SELECT branch_id FROM branches WHERE branch_id = 0 FOR UPDATE`).Scan(&lockedBranch),
		execTx(ctx, tx, `INSERT INTO schema_bundles (bundle_id, pack_manifest_digests, compatibility_class) VALUES ($1, $2::jsonb, $3) ON CONFLICT (bundle_id) `+clause, plan.BundleID, digestsJSON, compat),
	); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return nil, err
	}
	return tx, nil
}

// ApplyKindDDL creates a Schema Kind table pair and registers its metadata idempotently.
func (s *PGStore) ApplyKindDDL(ctx context.Context, plan KindDDLPlan) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin kind DDL tx: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	if err := applyKindDDLTx(ctx, tx, plan, false); err != nil {
		return err
	}
	newEpoch, err := bumpDDLEpochTx(ctx, tx)
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	s.advanceEpoch(newEpoch)
	return nil
}

// AddKindColumns adds nullable or additive columns with lock_timeout='2s' and 55P03 retries.
func (s *PGStore) AddKindColumns(ctx context.Context, spec AddColumnsSpec) (int64, error) {
	if spec.KindID == "" || spec.StorageEpoch < 1 {
		return 0, fmt.Errorf("invalid AddColumnsSpec for kind_id=%q epoch=%d", spec.KindID, spec.StorageEpoch)
	}
	if len(spec.SpecColumns) == 0 && len(spec.ObsColumns) == 0 {
		return s.CurrentDDLEpoch(), nil
	}
	if err := validateColumns(spec.SpecColumns); err != nil {
		return 0, fmt.Errorf("spec columns: %w", err)
	}
	if err := validateColumns(spec.ObsColumns); err != nil {
		return 0, fmt.Errorf("obs columns: %w", err)
	}

	var lastErr error
	for attempt := 0; attempt <= maxLockRetries; attempt++ {
		newEpoch, err := s.tryAddKindColumns(ctx, spec)
		if err == nil {
			s.advanceEpoch(newEpoch)
			return newEpoch, nil
		}
		lastErr = err
		if !IsSQLState(err, "55P03") && !IsSQLState(err, "40P01") {
			return 0, err
		}
		if attempt == maxLockRetries {
			break
		}
		if sleepErr := sleepJitter(ctx); sleepErr != nil {
			return 0, sleepErr
		}
	}
	return 0, fmt.Errorf("AddKindColumns failed after %d attempts: %w", maxLockRetries+1, lastErr)
}

func (s *PGStore) tryAddKindColumns(ctx context.Context, spec AddColumnsSpec) (int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin AddKindColumns tx: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '2s'`); err != nil {
		return 0, fmt.Errorf("set lock_timeout: %w", err)
	}

	var lockedBranch int64
	if err := tx.QueryRow(ctx, `SELECT branch_id FROM branches WHERE branch_id = 0 FOR UPDATE`).Scan(&lockedBranch); err != nil {
		return 0, fmt.Errorf("lock main branch for AddKindColumns: %w", err)
	}

	var specTable, obsTable, curBundle string
	var curSpecCols, curObsCols []string
	var fieldIDsRaw []byte
	if err := tx.QueryRow(ctx, `
		SELECT spec_table, obs_table, spec_columns, obs_columns, schema_bundle_id, field_ids_json
		FROM schema_kind_registry
		WHERE kind_id = $1 AND storage_epoch = $2
		FOR UPDATE`, spec.KindID, spec.StorageEpoch).Scan(&specTable, &obsTable, &curSpecCols, &curObsCols, &curBundle, &fieldIDsRaw); err != nil {
		return 0, fmt.Errorf("load kind registry row: %w", err)
	}

	existingIDs, err := decodeFieldIDs(fieldIDsRaw)
	if err != nil {
		return 0, fmt.Errorf("decode field_ids_json for %q: %w", spec.KindID, err)
	}
	baseIDs := assignAppendOnlyFieldIDs(spec.KindID, existingIDs, curSpecCols, curObsCols)

	if err := addColumnsToTableTx(ctx, tx, specTable, spec.SpecColumns); err != nil {
		return 0, err
	}
	if err := addColumnsToTableTx(ctx, tx, obsTable, spec.ObsColumns); err != nil {
		return 0, err
	}

	nextSpecCols := mergeColumnNames(curSpecCols, spec.SpecColumns)
	nextObsCols := mergeColumnNames(curObsCols, spec.ObsColumns)
	nextIDs := assignAppendOnlyFieldIDs(spec.KindID, baseIDs, nextSpecCols, nextObsCols)
	nextIDsJSON, err := json.Marshal(nextIDs)
	if err != nil {
		return 0, fmt.Errorf("marshal field_ids_json: %w", err)
	}
	nextBundle := spec.SchemaBundleID
	if nextBundle == "" {
		nextBundle = curBundle
	}

	if _, err := tx.Exec(ctx, `
		UPDATE schema_kind_registry
		SET spec_columns = $1, obs_columns = $2, schema_bundle_id = $3, field_ids_json = $4::jsonb
		WHERE kind_id = $5 AND storage_epoch = $6`,
		nextSpecCols, nextObsCols, nextBundle, nextIDsJSON, spec.KindID, spec.StorageEpoch); err != nil {
		return 0, fmt.Errorf("update schema_kind_registry: %w", err)
	}

	newEpoch, err := bumpDDLEpochTx(ctx, tx)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit AddKindColumns tx: %w", err)
	}
	return newEpoch, nil
}

// CutoverKindEpoch creates the next storage_epoch tables and switches active registry state atomically.
func (s *PGStore) CutoverKindEpoch(ctx context.Context, plan KindDDLPlan) (int64, error) {
	if err := validateKindDDLPlan(plan); err != nil {
		return 0, err
	}
	if err := s.ensureKindTables(ctx, plan); err != nil {
		return 0, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin CutoverKindEpoch tx: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	var lockedBranch int64
	if err := tx.QueryRow(ctx, `SELECT branch_id FROM branches WHERE branch_id = 0 FOR UPDATE`).Scan(&lockedBranch); err != nil {
		return 0, fmt.Errorf("lock main branch for cutover: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE schema_kind_registry SET is_active = false WHERE kind_id = $1 AND storage_epoch <> $2`, plan.KindID, plan.StorageEpoch); err != nil {
		return 0, fmt.Errorf("deactivate prior storage_epoch: %w", err)
	}
	if err := upsertKindRegistryTx(ctx, tx, plan, true); err != nil {
		return 0, err
	}
	for _, binding := range plan.Bindings {
		if err := upsertConstraintBindingTx(ctx, tx, plan.SchemaBundleID, binding); err != nil {
			return 0, err
		}
	}
	newEpoch, err := bumpDDLEpochTx(ctx, tx)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit CutoverKindEpoch tx: %w", err)
	}
	s.advanceEpoch(newEpoch)
	return newEpoch, nil
}

// ActiveKindTable returns the currently active physical table pair for kindID.
func (s *PGStore) ActiveKindTable(ctx context.Context, kindID string) (KindTableRecord, error) {
	rec, err := scanKindTableRecord(s.pool.QueryRow(ctx, `
		SELECT `+kindRegistryCols+`
		FROM schema_kind_registry
		WHERE kind_id = $1 AND is_active = true
		ORDER BY storage_epoch DESC
		LIMIT 1`, kindID))
	if err != nil {
		return KindTableRecord{}, fmt.Errorf("load active table for %q: %w", kindID, err)
	}
	return rec, nil
}

func scanKindTableRecord(row pgx.Row) (KindTableRecord, error) {
	var rec KindTableRecord
	var rulesRaw, idsRaw []byte
	if err := row.Scan(
		&rec.KindID, &rec.PackID, &rec.KindName, &rec.SchemaBundleID, &rec.StorageEpoch,
		&rec.SpecTable, &rec.ObsTable, &rec.SpecColumns, &rec.ObsColumns,
		&rulesRaw, &idsRaw,
	); err != nil {
		return KindTableRecord{}, err
	}
	if len(rulesRaw) > 0 {
		if err := json.Unmarshal(rulesRaw, &rec.FieldConstraints); err != nil {
			return KindTableRecord{}, fmt.Errorf("decode field_rules_json for %q: %w", rec.KindID, err)
		}
	}
	ids, err := decodeFieldIDs(idsRaw)
	if err != nil {
		return KindTableRecord{}, fmt.Errorf("decode field_ids_json for %q: %w", rec.KindID, err)
	}
	rec.FieldIDs = ids
	return rec, nil
}

func scanKindTableRecordWithActive(row pgx.Row) (KindTableRecord, bool, error) {
	var rec KindTableRecord
	var rulesRaw, idsRaw []byte
	var isActive bool
	if err := row.Scan(
		&rec.KindID, &rec.PackID, &rec.KindName, &rec.SchemaBundleID, &rec.StorageEpoch,
		&rec.SpecTable, &rec.ObsTable, &rec.SpecColumns, &rec.ObsColumns,
		&rulesRaw, &idsRaw, &isActive,
	); err != nil {
		return KindTableRecord{}, false, err
	}
	if len(rulesRaw) > 0 {
		if err := json.Unmarshal(rulesRaw, &rec.FieldConstraints); err != nil {
			return KindTableRecord{}, false, fmt.Errorf("decode field_rules_json for %q: %w", rec.KindID, err)
		}
	}
	ids, err := decodeFieldIDs(idsRaw)
	if err != nil {
		return KindTableRecord{}, false, fmt.Errorf("decode field_ids_json for %q: %w", rec.KindID, err)
	}
	rec.FieldIDs = ids
	return rec, isActive, nil
}

func decodeFieldIDs(raw []byte) (map[string]int16, error) {
	if len(raw) == 0 {
		return make(map[string]int16), nil
	}
	var ids map[string]int16
	if err := json.Unmarshal(raw, &ids); err != nil {
		return nil, err
	}
	if ids == nil {
		return make(map[string]int16), nil
	}
	return ids, nil
}

func assignAppendOnlyFieldIDs(kindID string, existing map[string]int16, specCols, obsCols []string) map[string]int16 {
	out := make(map[string]int16, len(existing)+len(specCols)+len(obsCols))
	used := make(map[int16]bool, len(existing)+len(specCols)+len(obsCols))
	for col, fid := range existing {
		out[col] = fid
		used[fid] = true
	}
	seenNew := make(map[string]bool)
	var added []string
	for _, list := range [][]string{specCols, obsCols} {
		for _, col := range list {
			if _, ok := out[col]; ok || seenNew[col] {
				continue
			}
			seenNew[col] = true
			added = append(added, col)
		}
	}
	sort.Strings(added)
	for _, col := range added {
		sum := sha256.Sum256([]byte(kindID + "\x00" + col))
		fid := int16(binary.BigEndian.Uint16(sum[:2]) & 0x7fff)
		for used[fid] {
			fid = (fid + 1) & 0x7fff
		}
		used[fid] = true
		out[col] = fid
	}
	return out
}

func loadExistingFieldIDsTx(ctx context.Context, tx pgx.Tx, kindID string, epoch int64) (map[string]int16, error) {
	var raw []byte
	err := tx.QueryRow(ctx, `
		SELECT field_ids_json
		FROM schema_kind_registry
		WHERE kind_id = $1
		ORDER BY (storage_epoch = $2) DESC, storage_epoch DESC
		LIMIT 1`, kindID, epoch).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return make(map[string]int16), nil
	}
	if err != nil {
		return nil, err
	}
	return decodeFieldIDs(raw)
}

func (s *PGStore) ensureKindTables(ctx context.Context, plan KindDDLPlan) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin ensureKindTables tx: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	if err := createPlaneTableAndIndexesTx(ctx, tx, plan.SpecTable, plan.KindID, plan.StorageEpoch, "spec", plan.SpecColumns); err != nil {
		return err
	}
	if err := createPlaneTableAndIndexesTx(ctx, tx, plan.ObsTable, plan.KindID, plan.StorageEpoch, "obs", plan.ObsColumns); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func applyKindDDLTx(ctx context.Context, tx pgx.Tx, plan KindDDLPlan, forceActive bool) error {
	if err := validateKindDDLPlan(plan); err != nil {
		return err
	}
	if err := createPlaneTableAndIndexesTx(ctx, tx, plan.SpecTable, plan.KindID, plan.StorageEpoch, "spec", plan.SpecColumns); err != nil {
		return err
	}
	if err := createPlaneTableAndIndexesTx(ctx, tx, plan.ObsTable, plan.KindID, plan.StorageEpoch, "obs", plan.ObsColumns); err != nil {
		return err
	}
	if err := upsertKindRegistryTx(ctx, tx, plan, forceActive); err != nil {
		return err
	}
	for _, binding := range plan.Bindings {
		if err := upsertConstraintBindingTx(ctx, tx, plan.SchemaBundleID, withDefaultBindingOwner(binding, plan.PackID, plan.KindID)); err != nil {
			return err
		}
	}
	return nil
}

func upsertKindRegistryTx(ctx context.Context, tx pgx.Tx, plan KindDDLPlan, forceActive bool) error {
	specNames := columnNames(plan.SpecColumns)
	obsNames := columnNames(plan.ObsColumns)
	rules := plan.FieldConstraints
	if rules == nil {
		rules = []FieldConstraintSpec{}
	}
	rulesJSON, err := json.Marshal(rules)
	if err != nil {
		return fmt.Errorf("marshal field_rules_json: %w", err)
	}
	existingIDs, err := loadExistingFieldIDsTx(ctx, tx, plan.KindID, plan.StorageEpoch)
	if err != nil {
		return fmt.Errorf("load existing field_ids_json: %w", err)
	}
	fieldIDs := assignAppendOnlyFieldIDs(plan.KindID, existingIDs, specNames, obsNames)
	idsJSON, err := json.Marshal(fieldIDs)
	if err != nil {
		return fmt.Errorf("marshal field_ids_json: %w", err)
	}
	if forceActive {
		_, err := tx.Exec(ctx, `
			INSERT INTO schema_kind_registry (
				kind_id, pack_id, kind_name, storage_epoch,
				spec_table, obs_table, spec_columns, obs_columns, schema_bundle_id,
				field_rules_json, field_ids_json, is_active
			) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::jsonb, $11::jsonb, true)
			ON CONFLICT (kind_id, storage_epoch) DO UPDATE SET
				spec_columns = EXCLUDED.spec_columns,
				obs_columns = EXCLUDED.obs_columns,
				schema_bundle_id = EXCLUDED.schema_bundle_id,
				field_rules_json = EXCLUDED.field_rules_json,
				field_ids_json = EXCLUDED.field_ids_json,
				is_active = true`,
			plan.KindID, plan.PackID, plan.KindName, plan.StorageEpoch,
			plan.SpecTable, plan.ObsTable, specNames, obsNames, plan.SchemaBundleID,
			rulesJSON, idsJSON)
		if err != nil {
			return fmt.Errorf("upsert active schema_kind_registry: %w", err)
		}
		return nil
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO schema_kind_registry (
			kind_id, pack_id, kind_name, storage_epoch,
			spec_table, obs_table, spec_columns, obs_columns, schema_bundle_id,
			field_rules_json, field_ids_json, is_active
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::jsonb, $11::jsonb, true)
		ON CONFLICT (kind_id, storage_epoch) DO NOTHING`,
		plan.KindID, plan.PackID, plan.KindName, plan.StorageEpoch,
		plan.SpecTable, plan.ObsTable, specNames, obsNames, plan.SchemaBundleID,
		rulesJSON, idsJSON)
	if err != nil {
		return fmt.Errorf("insert schema_kind_registry: %w", err)
	}
	return nil
}

func withDefaultBindingOwner(b ConstraintBindingSpec, packID, kindID string) ConstraintBindingSpec {
	b.PackID = map[bool]string{true: b.PackID, false: packID}[b.PackID != ""]
	b.TargetKind = map[bool]string{true: b.TargetKind, false: kindID}[b.TargetKind != ""]
	return b
}

func upsertConstraintBindingTx(ctx context.Context, tx pgx.Tx, bundleID string, b ConstraintBindingSpec) error {
	_, err := upsertConstraintBindingRowTx(ctx, tx, bundleID, b)
	return err
}

func upsertConstraintBindingRowTx(ctx context.Context, tx pgx.Tx, bundleID string, b ConstraintBindingSpec) (bool, error) {
	cfg := map[bool][]byte{true: b.ConfigJSON, false: []byte("{}")}[len(b.ConfigJSON) > 0]
	plane := map[bool]string{true: b.Plane, false: "intended"}[b.Plane != ""]
	tag, err := tx.Exec(ctx, `INSERT INTO constraint_bindings (pack_id, target_kind, constraint_id, primitive, plane, scope_fields, target_fields, config_json, definition_digest, schema_bundle_id) VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9, $10) ON CONFLICT (pack_id, target_kind, constraint_id, definition_digest) DO UPDATE SET schema_bundle_id = EXCLUDED.schema_bundle_id WHERE constraint_bindings.schema_bundle_id <> EXCLUDED.schema_bundle_id`,
		b.PackID, b.TargetKind, b.ConstraintID, b.Primitive, plane, append([]string{}, b.ScopeFields...), append([]string{}, b.TargetFields...), cfg, b.DefinitionDigest, bundleID)
	if err != nil {
		return false, fmt.Errorf("upsert constraint_bindings (%s): %w", b.ConstraintID, err)
	}
	return tag.RowsAffected() > 0, nil
}

func syncExistingKindTx(ctx context.Context, tx pgx.Tx, bundleID string, kindPlan KindDDLPlan, curRec KindTableRecord, wasActive bool, relBindings []ConstraintBindingSpec) ([]string, bool, error) {
	addSpec, curSpec, nextSpec, sErr := verifyPlaneDeltaTx(ctx, tx, kindPlan.KindID, "intended", curRec.SpecTable, curRec.SpecColumns, kindPlan.SpecColumns)
	if sErr != nil {
		return nil, false, sErr
	}
	addObs, curObs, nextObs, oErr := verifyPlaneDeltaTx(ctx, tx, kindPlan.KindID, "observed", curRec.ObsTable, curRec.ObsColumns, kindPlan.ObsColumns)
	if oErr != nil {
		return nil, false, oErr
	}
	if err := checkFieldConstraintDelta(kindPlan.KindID, curSpec, curObs, nextSpec, nextObs, curRec.FieldConstraints, kindPlan.FieldConstraints); err != nil {
		return nil, false, err
	}
	if err := checkAndSyncKindBindingsTx(ctx, tx, bundleID, kindPlan, curRec.SchemaBundleID, relBindings); err != nil || (len(addSpec) == 0 && len(addObs) == 0 && curRec.SchemaBundleID == bundleID && wasActive) {
		return nil, false, err
	}
	nextSpecCols, nextObsCols := mergeColumnNames(curRec.SpecColumns, addSpec), mergeColumnNames(curRec.ObsColumns, addObs)
	baseIDs := assignAppendOnlyFieldIDs(kindPlan.KindID, curRec.FieldIDs, curRec.SpecColumns, curRec.ObsColumns)
	nextIDs := assignAppendOnlyFieldIDs(kindPlan.KindID, baseIDs, nextSpecCols, nextObsCols)
	rulesJSON, rErr := json.Marshal(append([]FieldConstraintSpec{}, kindPlan.FieldConstraints...))
	nextIDsJSON, iErr := json.Marshal(nextIDs)
	if err := firstErr(rErr, iErr,
		addColumnsToTableTx(ctx, tx, curRec.SpecTable, addSpec),
		addColumnsToTableTx(ctx, tx, curRec.ObsTable, addObs),
		execTx(ctx, tx, `UPDATE schema_kind_registry SET spec_columns = $1, obs_columns = $2, schema_bundle_id = $3, field_rules_json = $4::jsonb, field_ids_json = $5::jsonb, is_active = true WHERE kind_id = $6 AND storage_epoch = $7`,
			nextSpecCols, nextObsCols, bundleID, rulesJSON, nextIDsJSON, kindPlan.KindID, curRec.StorageEpoch),
	); err != nil {
		return nil, false, err
	}
	addedSet := make(map[string]bool, len(addSpec)+len(addObs))
	for _, c := range append(append([]ColumnDef(nil), addSpec...), addObs...) {
		addedSet[c.Name] = true
	}
	return slices.Sorted(maps.Keys(addedSet)), true, nil
}

func verifyPlaneDeltaTx(ctx context.Context, tx pgx.Tx, kindID, plane, tableName string, curCols []string, nextDefs []ColumnDef) ([]ColumnDef, map[string]bool, map[string]bool, error) {
	rows, err := tx.Query(ctx, `SELECT a.attname, pg_catalog.format_type(a.atttypid, a.atttypmod) FROM pg_catalog.pg_attribute a WHERE a.attrelid = to_regclass(pg_catalog.quote_ident(current_schema()) || '.' || pg_catalog.quote_ident($1)) AND a.attnum > 0 AND NOT a.attisdropped`, tableName)
	phys, name, typ := make(map[string]string), "", ""
	if err == nil {
		_, err = pgx.ForEachRow(rows, []any{&name, &typ}, func() error {
			if typ == "timestamp with time zone" {
				typ = "timestamptz"
			} else if typ == "character varying" || strings.HasPrefix(typ, "character varying(") {
				typ = "text"
			}
			phys[name] = typ
			return nil
		})
	}
	if err != nil {
		return nil, nil, nil, err
	}
	nextMap, nextSet, curSet := make(map[string]string, len(nextDefs)), make(map[string]bool, len(nextDefs)), make(map[string]bool, len(curCols))
	for _, c := range nextDefs {
		nextMap[c.Name], nextSet[c.Name] = c.SQLType, true
	}
	for _, col := range curCols {
		curSet[col] = true
		if !nextSet[col] || phys[col] != nextMap[col] {
			return nil, nil, nil, migrationRequiredErr(fmt.Sprintf("cannot drop or retype %s column %s.%s during additive sync", plane, kindID, col))
		}
	}
	var added []ColumnDef
	for _, c := range nextDefs {
		if !curSet[c.Name] {
			added = append(added, c)
		}
	}
	return added, curSet, nextSet, nil
}

func checkFieldConstraintDelta(kindID string, curSpec, curObs, nextSpec, nextObs map[string]bool, curRules, nextRules []FieldConstraintSpec) error {
	existingCols, curMap, nextMap := make(map[string]bool, len(curSpec)+len(curObs)), make(map[string]FieldConstraintSpec, len(curRules)), make(map[string]FieldConstraintSpec, len(nextRules))
	maps.Copy(existingCols, curSpec)
	maps.Copy(existingCols, curObs)
	for _, r := range curRules {
		curMap[r.Field], existingCols[r.Field] = r, true
	}
	for _, r := range nextRules {
		if _, dup := nextMap[r.Field]; dup || (!nextSpec[r.Field] && !nextObs[r.Field]) {
			return fmt.Errorf("invalid or duplicate FieldConstraintSpec for %s.%s", kindID, r.Field)
		}
		nextMap[r.Field] = r
	}
	for col := range existingCols {
		a, hadOld := curMap[col]
		b, hasNew := nextMap[col]
		same := hadOld == hasNew && (!hadOld || (a.Plane == b.Plane && a.ObservedConstraint == b.ObservedConstraint && a.Required == b.Required && a.IsSecretRef == b.IsSecretRef && a.TargetKind == b.TargetKind && (a.Min == nil) == (b.Min == nil) && (a.Min == nil || *a.Min == *b.Min) && (a.Max == nil) == (b.Max == nil) && (a.Max == nil || *a.Max == *b.Max) && slices.Equal(slices.Sorted(slices.Values(a.AllowedValues)), slices.Sorted(slices.Values(b.AllowedValues)))))
		if !same {
			return migrationRequiredErr(fmt.Sprintf("cannot modify field constraints on existing column %s.%s", kindID, col))
		}
	}
	for col, r := range nextMap {
		if !existingCols[col] && r.Required {
			return migrationRequiredErr(fmt.Sprintf("cannot add required column %s.%s during additive sync", kindID, col))
		}
	}
	return nil
}

func checkAndSyncKindBindingsTx(ctx context.Context, tx pgx.Tx, bundleID string, kindPlan KindDDLPlan, curBundleID string, relBindings []ConstraintBindingSpec) error {
	rows, err := tx.Query(ctx, `SELECT definition_digest FROM constraint_bindings WHERE target_kind = $1 AND schema_bundle_id = $2`, kindPlan.KindID, curBundleID)
	curDigests, nextDigests, d := make(map[string]bool), make(map[string]bool, len(kindPlan.Bindings)), ""
	if err == nil {
		_, err = pgx.ForEachRow(rows, []any{&d}, func() error { curDigests[d] = true; return nil })
	}
	if err != nil {
		return err
	}
	for _, b := range kindPlan.Bindings {
		if b.DefinitionDigest == "" {
			return fmt.Errorf("constraint binding %q missing definition_digest", b.ConstraintID)
		}
		nextDigests[b.DefinitionDigest] = true
	}
	for _, rb := range relBindings {
		if rb.TargetKind == kindPlan.KindID && rb.DefinitionDigest != "" {
			nextDigests[rb.DefinitionDigest] = true
		}
	}
	if !maps.Equal(curDigests, nextDigests) {
		return migrationRequiredErr(fmt.Sprintf("cannot modify constraint bindings on existing kind %s", kindPlan.KindID))
	}
	for _, b := range kindPlan.Bindings {
		if err := upsertConstraintBindingTx(ctx, tx, bundleID, withDefaultBindingOwner(b, kindPlan.PackID, kindPlan.KindID)); err != nil {
			return err
		}
	}
	return nil
}

func syncRelationBindingsTx(ctx context.Context, tx pgx.Tx, bundleID string, bindings []ConstraintBindingSpec) (bool, error) {
	byTarget, changed := make(map[string]map[string]string), false
	for _, b := range bindings {
		if b.TargetKind == "" || b.DefinitionDigest == "" {
			return false, fmt.Errorf("relation binding %q requires target_kind and definition_digest", b.ConstraintID)
		}
		if _, loaded := byTarget[b.TargetKind]; !loaded {
			rows, err := tx.Query(ctx, `SELECT constraint_id, definition_digest FROM constraint_bindings WHERE target_kind = $1 ORDER BY binding_id ASC`, b.TargetKind)
			m, cid, digest := make(map[string]string), "", ""
			if err == nil {
				_, err = pgx.ForEachRow(rows, []any{&cid, &digest}, func() error { m[cid] = digest; return nil })
			}
			if err != nil {
				return false, err
			}
			byTarget[b.TargetKind] = m
		}
		if prev, ok := byTarget[b.TargetKind][b.ConstraintID]; ok && prev != b.DefinitionDigest {
			return false, migrationRequiredErr(fmt.Sprintf("cannot modify relation constraint %s.%s during additive sync", b.TargetKind, b.ConstraintID))
		}
		affected, err := upsertConstraintBindingRowTx(ctx, tx, bundleID, b)
		if err != nil {
			return false, err
		}
		changed = changed || affected
	}
	return changed, nil
}

func migrationRequiredErr(msg string) error {
	return newCE("SCHEMA_MIGRATION_REQUIRED", "schema_ddl_sync", 0, "", "", msg, "Apply a signed Migration Bundle via schema upgrade instead of additive sync.")
}

func wrapDDLLockTimeout(err error) error {
	if IsSQLState(err, "55P03") {
		return newCE("DDL_LOCK_TIMEOUT", "ddl_lock_timeout", 0, "", "", "Database lock acquisition timed out during workspace DDL sync.", "Wait for active transactions to finish or increase --lock-timeout.")
	}
	return err
}

func createPlaneTableAndIndexesTx(ctx context.Context, tx pgx.Tx, tableName, kindID string, epoch int64, plane string, cols []ColumnDef) error {
	qTable, err := QuoteIdentifier(tableName)
	if err != nil {
		return fmt.Errorf("invalid table identifier: %w", err)
	}
	var b strings.Builder
	b.WriteString("CREATE TABLE IF NOT EXISTS ")
	b.WriteString(qTable)
	b.WriteString(" (\n")
	b.WriteString(`  "branch_id" bigint NOT NULL,` + "\n")
	b.WriteString(`  "entity_id" uuid NOT NULL,` + "\n")
	b.WriteString(`  "sys_range" int8range NOT NULL CHECK (NOT isempty("sys_range") AND upper_inc("sys_range") = false)`)
	for _, col := range cols {
		qCol, err := QuoteIdentifier(col.Name)
		if err != nil {
			return fmt.Errorf("invalid column identifier: %w", err)
		}
		b.WriteString(",\n  ")
		b.WriteString(qCol)
		b.WriteByte(' ')
		b.WriteString(col.SQLType)
	}
	b.WriteString("\n) WITH (fillfactor = 80)")
	if _, err := tx.Exec(ctx, b.String()); err != nil {
		return fmt.Errorf("create table %s: %w", tableName, err)
	}

	canon := fmt.Sprintf("%s\x00e%d\x00%s", kindID, epoch, plane)
	liveIdx := BuildIdentifier("idx_", canon, tableName, "_live")
	histIdx := BuildIdentifier("idx_", canon, tableName, "_hist")
	qLive, err := QuoteIdentifier(liveIdx)
	if err != nil {
		return err
	}
	qHist, err := QuoteIdentifier(histIdx)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf(`CREATE UNIQUE INDEX IF NOT EXISTS %s ON %s ("branch_id", "entity_id") WHERE upper_inf("sys_range")`, qLive, qTable)); err != nil {
		return fmt.Errorf("create live index %s: %w", liveIdx, err)
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf(`CREATE INDEX IF NOT EXISTS %s ON %s ("branch_id", "entity_id")`, qHist, qTable)); err != nil {
		return fmt.Errorf("create lookup index %s: %w", histIdx, err)
	}
	return nil
}

func addColumnsToTableTx(ctx context.Context, tx pgx.Tx, tableName string, cols []ColumnDef) error {
	if len(cols) == 0 {
		return nil
	}
	qTable, err := QuoteIdentifier(tableName)
	if err != nil {
		return err
	}
	for _, col := range cols {
		qCol, err := QuoteIdentifier(col.Name)
		if err != nil {
			return err
		}
		stmt := fmt.Sprintf("ALTER TABLE %s ADD COLUMN IF NOT EXISTS %s %s", qTable, qCol, col.SQLType)
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("add column %s.%s: %w", tableName, col.Name, err)
		}
	}
	return nil
}

func validateKindDDLPlan(plan KindDDLPlan) error {
	if plan.KindID == "" || plan.PackID == "" || plan.KindName == "" || plan.StorageEpoch < 1 {
		return fmt.Errorf("invalid KindDDLPlan metadata for %q", plan.KindID)
	}
	if plan.SpecTable == "" || plan.ObsTable == "" || plan.SpecTable == plan.ObsTable {
		return fmt.Errorf("invalid plane tables spec=%q obs=%q", plan.SpecTable, plan.ObsTable)
	}
	if err := validateColumns(plan.SpecColumns); err != nil {
		return fmt.Errorf("spec columns for %s: %w", plan.KindID, err)
	}
	if err := validateColumns(plan.ObsColumns); err != nil {
		return fmt.Errorf("obs columns for %s: %w", plan.KindID, err)
	}
	return nil
}

func validateColumns(cols []ColumnDef) error {
	seen := make(map[string]bool, len(cols))
	for _, c := range cols {
		if _, err := QuoteIdentifier(c.Name); err != nil {
			return err
		}
		if reservedEntityColumns[c.Name] {
			return fmt.Errorf("column %q is reserved", c.Name)
		}
		if seen[c.Name] {
			return fmt.Errorf("duplicate column %q", c.Name)
		}
		if !allowedColumnSQLTypes[c.SQLType] {
			return fmt.Errorf("SQL type %q is not allowed", c.SQLType)
		}
		seen[c.Name] = true
	}
	return nil
}

func columnNames(cols []ColumnDef) []string {
	out := make([]string, len(cols))
	for i, c := range cols {
		out[i] = c.Name
	}
	return out
}

func mergeColumnNames(existing []string, added []ColumnDef) []string {
	seen := make(map[string]bool, len(existing)+len(added))
	out := make([]string, 0, len(existing)+len(added))
	for _, name := range existing {
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	for _, c := range added {
		if !seen[c.Name] {
			seen[c.Name] = true
			out = append(out, c.Name)
		}
	}
	return out
}

func normalizeIdentPart(s string, trimEdges bool) string {
	var b strings.Builder
	prevUnderscore := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch >= 'A' && ch <= 'Z' {
			ch += 'a' - 'A'
		}
		isWord := (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')
		if isWord {
			b.WriteByte(ch)
			prevUnderscore = false
			continue
		}
		if !prevUnderscore {
			b.WriteByte('_')
			prevUnderscore = true
		}
	}
	out := b.String()
	if trimEdges {
		out = strings.Trim(out, "_")
	}
	return out
}

func sleepJitter(ctx context.Context) error {
	n, err := rand.Int(rand.Reader, big.NewInt(61))
	ms := int64(20)
	if err == nil {
		ms += n.Int64()
	}
	timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
