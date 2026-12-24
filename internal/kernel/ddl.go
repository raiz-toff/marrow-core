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
	"math/big"
	"sort"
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
	"branch_id": true,
	"entity_id": true,
	"sys_range": true,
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
	if plan.BundleID == "" {
		return fmt.Errorf("bundle_id must not be empty")
	}
	compat := plan.CompatibilityClass
	if compat == "" {
		compat = "additive_compatible"
	}
	digests := plan.PackDigests
	if digests == nil {
		digests = map[string]string{}
	}
	digestsJSON, err := json.Marshal(digests)
	if err != nil {
		return fmt.Errorf("marshal pack_manifest_digests: %w", err)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin bundle DDL tx: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	if _, err := tx.Exec(ctx, `
		INSERT INTO schema_bundles (bundle_id, pack_manifest_digests, compatibility_class)
		VALUES ($1, $2::jsonb, $3)
		ON CONFLICT (bundle_id) DO NOTHING`, plan.BundleID, digestsJSON, compat); err != nil {
		return fmt.Errorf("upsert schema_bundles: %w", err)
	}

	for _, kind := range plan.Kinds {
		if kind.SchemaBundleID == "" {
			kind.SchemaBundleID = plan.BundleID
		}
		if err := applyKindDDLTx(ctx, tx, kind, false); err != nil {
			return err
		}
	}
	for _, binding := range plan.RelationBindings {
		if err := upsertConstraintBindingTx(ctx, tx, plan.BundleID, binding); err != nil {
			return err
		}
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
		if err := upsertConstraintBindingTx(ctx, tx, plan.SchemaBundleID, binding); err != nil {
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

func upsertConstraintBindingTx(ctx context.Context, tx pgx.Tx, bundleID string, b ConstraintBindingSpec) error {
	cfg := b.ConfigJSON
	if len(cfg) == 0 {
		cfg = []byte("{}")
	}
	scope := b.ScopeFields
	if scope == nil {
		scope = []string{}
	}
	target := b.TargetFields
	if target == nil {
		target = []string{}
	}
	plane := b.Plane
	if plane == "" {
		plane = "intended"
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO constraint_bindings (
			pack_id, target_kind, constraint_id, primitive, plane,
			scope_fields, target_fields, config_json, definition_digest, schema_bundle_id
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9, $10)
		ON CONFLICT (pack_id, target_kind, constraint_id, definition_digest) DO NOTHING`,
		b.PackID, b.TargetKind, b.ConstraintID, b.Primitive, plane,
		scope, target, cfg, b.DefinitionDigest, bundleID)
	if err != nil {
		return fmt.Errorf("upsert constraint_bindings (%s): %w", b.ConstraintID, err)
	}
	return nil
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
