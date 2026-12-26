package kernel

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	mrand "math/rand/v2"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	defaultNamespaceID = "00000000-0000-0000-0000-000000000000"
	defaultBundleID    = "bndl_0000000000000000"
	bootstrapProvID    = "prov_00000000-0000-7000-8000-000000000000"
	ddlEpochChannelSQL = `SELECT CASE WHEN current_schema() = 'public' THEN 'marrow_ddl_epoch' ELSE 'marrow_ddl_epoch_' || substr(md5(current_schema()), 1, 16) END`
)

//go:embed bootstrap.sql
var bootstrapSQL string

// KernelStore is the ratified storage seam isolating PostgreSQL 18 operations.
type KernelStore interface {
	Bootstrap(ctx context.Context) error
	Meta(ctx context.Context) (MetaState, error)
	CurrentDDLEpoch() int64
	BumpDDLEpoch(ctx context.Context) (int64, error)
	WithRetry0A000(ctx context.Context, fn func(context.Context, *pgx.Conn) error) error
	ApplyBundleDDL(ctx context.Context, plan BundleDDLPlan) error
	SyncBundleDDL(ctx context.Context, plan BundleDDLPlan, lockTimeout time.Duration) (DDLSyncReport, error)
	ApplyKindDDL(ctx context.Context, plan KindDDLPlan) error
	AddKindColumns(ctx context.Context, spec AddColumnsSpec) (int64, error)
	CutoverKindEpoch(ctx context.Context, plan KindDDLPlan) (int64, error)
	ActiveKindTable(ctx context.Context, kindID string) (KindTableRecord, error)
	CreateBranch(ctx context.Context, spec BranchSpec) (BranchRecord, error)
	GetBranch(ctx context.Context, branchID int64) (BranchRecord, error)
	CommitMutation(ctx context.Context, batch MutationBatch) (CommitReceipt, error)
	ReadEntity(ctx context.Context, branchID int64, snapshotSeq int64, kindID, entityID string) (EntityView, bool, error)
	ExpireHotPins(ctx context.Context, now time.Time) (int64, error)
	MergeBranch(ctx context.Context, req MergeRequest) (MergeResult, error)
	ListOpenDrift(ctx context.Context, branchID int64) ([]DriftRecord, error)
	StartSchemaUpgrade(ctx context.Context, spec UpgradeSpec) (UpgradeRecord, error)
	RunUpgradeBackfillBatch(ctx context.Context, upgradeID string, maxRows int) (UpgradeRecord, int, error)
	CutoverSchemaUpgrade(ctx context.Context, upgradeID string) (UpgradeRecord, error)
	ListUpgradeViolations(ctx context.Context, upgradeID string) ([]UpgradeViolation, error)
	AllocateFromPool(ctx context.Context, req PoolAllocRequest) (PoolLease, error)
	ReleasePoolLease(ctx context.Context, branchID int64, leaseID string) error
	QueryOverlay(ctx context.Context, q OverlayQuery) (OverlayPage, error)
	ListActiveKinds(ctx context.Context) ([]KindTableRecord, error)
	ListConstraintBindings(ctx context.Context, schemaBundleID, targetKind string) ([]ConstraintBindingRecord, error)
	ListBranches(ctx context.Context) ([]BranchRecord, error)
	RebaseBranch(ctx context.Context, branchID int64, principalID string, tokenIssuedAt time.Time) (BranchRecord, error)
	AbortBranch(ctx context.Context, branchID int64, principalID string, tokenIssuedAt time.Time) (BranchRecord, error)
	DiffBranch(ctx context.Context, sourceBranchID, targetBranchID int64, secretFields map[string][]string) (BranchDiffReport, error)
	StageRelations(ctx context.Context, branchID int64, plane string, edges []RelationEdge) (int64, error)
	QueryNeighborhood(ctx context.Context, q NeighborhoodQuery) (NeighborhoodPage, error)
	GetProvenance(ctx context.Context, provenanceID string) (ProvenanceRecord, bool, error)
	ListBranchProvenance(ctx context.Context, branchID int64, limit int) ([]ProvenanceRecord, error)
	IsPrincipalRevoked(ctx context.Context, principalID string, issuedAt time.Time) (bool, error)
	RevokePrincipal(ctx context.Context, principalID string, minIssuedAt time.Time) error
	ClearPrincipalRevocation(ctx context.Context, principalID string) error
	AppendSecurityAudit(ctx context.Context, entry SecurityAuditEntry) (SecurityAuditRecord, error)
	VerifyAuditChains(ctx context.Context, branchID *int64) (AuditVerifyReport, error)
	UpsertAuthPrincipal(ctx context.Context, rec AuthPrincipalRecord) error
	EraseAuthPrincipalPII(ctx context.Context, principalID string) error
	UpsertAuthCredential(ctx context.Context, rec AuthCredentialRecord) error
	ListAuthCredentials(ctx context.Context, principalID, adapterKind string) ([]AuthCredentialRecord, error)
	DisableAuthCredential(ctx context.Context, credentialID string) error
	GetNamespace4Eyes(ctx context.Context, namespaceID string) (bool, error)
	ListNamespaces(ctx context.Context, includeArchived bool) ([]NamespaceRecord, error)
	CreateNamespace(ctx context.Context, rec NamespaceRecord) (NamespaceRecord, error)
	UpdateNamespace(ctx context.Context, idOrName string, description *string, enforce4Eyes *bool, archived *bool) (NamespaceRecord, error)
	GetPrincipalUIPrefs(ctx context.Context, principalID string) ([]byte, error)
	PutPrincipalUIPrefs(ctx context.Context, principalID string, prefsJSON []byte) error
	LoadManagedOwners(ctx context.Context, kindID string, entityIDs []string) (map[string]string, error)
	CutoverManagedFields(ctx context.Context, req OwnershipCutoverRequest) (OwnershipCutoverResult, error)
	CreateProposal(ctx context.Context, spec ProposalRecord) (ProposalRecord, error)
	GetProposal(ctx context.Context, proposalID string) (ProposalRecord, bool, error)
	GetBranchProposal(ctx context.Context, branchID int64) (ProposalRecord, bool, error)
	TransitionProposal(ctx context.Context, proposalID, nextStatus, lastErrorCode string, policyEvalDigest []byte) (ProposalRecord, error)
	RetryRingStep(ctx context.Context, branchID int64, branchDeltaCanonical []byte, targetBundleID string, policyEvalDigest []byte, failureCode string, isRebase bool) (ProposalRecord, error)
	RecordExternalCheck(ctx context.Context, check ExternalCheckRecord) (ExternalCheckRecord, error)
	ListExternalChecks(ctx context.Context, proposalID string) ([]ExternalCheckRecord, error)
	PrepareRevert(ctx context.Context, req RevertRequest) (RevertResult, error)
	DryRunMerge(ctx context.Context, req MergeRequest) (MergeResult, error)
	PollOutbox(ctx context.Context, cursor string, limit int) ([]OutboxEvent, string, error)
	ListenOutbox(ctx context.Context, onSignal func()) error
	RunGCBatch(ctx context.Context, cfg GCConfig) (GCReport, error)
	InspectSlotBloat(ctx context.Context) ([]IndexBloatStat, error)
	RunSlotMaintenance(ctx context.Context, thresholdPct float64, dryRun bool) (MaintenanceReport, error)
	RotateRestoreEpoch(ctx context.Context) (oldEpoch, newEpoch string, err error)
	Close()
}

// MetaState stores persisted kernel_meta epoch values for restart safety.
type MetaState struct {
	DDLEpoch     int64
	RestoreEpoch string
}

// PGStore implements KernelStore on a single PostgreSQL 18 pool.
type PGStore struct {
	pool           *pgxpool.Pool
	dsn            string
	schemaName     string
	ddlEpoch       atomic.Int64
	connMu         sync.Mutex
	connEpochs     map[*pgx.Conn]int64
	dryRunSem      chan struct{}
	listenerCtx    context.Context
	listenerCancel context.CancelFunc
	listenerWG     sync.WaitGroup
}

var _ KernelStore = (*PGStore)(nil)

// OpenPGStore configures a pgxpool with PrepareConn ddl_epoch invalidation.
func OpenPGStore(ctx context.Context, dsn string) (*PGStore, error) {
	return openPGStoreWithSchema(ctx, dsn, "")
}

func openPGStoreWithSchema(ctx context.Context, dsn, schemaName string) (*PGStore, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse postgres DSN: %w", err)
	}
	if schemaName != "" {
		qSchema, err := QuoteIdentifier(schemaName)
		if err != nil {
			return nil, fmt.Errorf("validate schema name: %w", err)
		}
		if cfg.ConnConfig.RuntimeParams == nil {
			cfg.ConnConfig.RuntimeParams = make(map[string]string)
		}
		cfg.ConnConfig.RuntimeParams["search_path"] = qSchema + ",public"
	}

	s := &PGStore{dsn: dsn, schemaName: schemaName, connEpochs: make(map[*pgx.Conn]int64), dryRunSem: make(chan struct{}, 8)}
	s.ddlEpoch.Store(1)

	cfg.AfterConnect = func(_ context.Context, conn *pgx.Conn) error {
		s.setConnEpoch(conn, s.ddlEpoch.Load())
		return nil
	}
	cfg.PrepareConn = func(c context.Context, conn *pgx.Conn) (bool, error) {
		target := s.ddlEpoch.Load()
		epoch, ok := s.getConnEpoch(conn)
		if !ok || epoch < target {
			if err := conn.DeallocateAll(c); err != nil {
				s.deleteConnEpoch(conn)
				return false, nil
			}
			s.setConnEpoch(conn, target)
		}
		return true, nil
	}
	cfg.BeforeClose = func(conn *pgx.Conn) {
		s.deleteConnEpoch(conn)
	}

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("open pgx pool: %w", err)
	}
	s.pool = pool

	if schemaName != "" {
		var activeSchema string
		if err := pool.QueryRow(ctx, `SELECT current_schema()`).Scan(&activeSchema); err != nil {
			pool.Close()
			return nil, fmt.Errorf("verify current_schema: %w", err)
		}
		if activeSchema != schemaName {
			pool.Close()
			return nil, fmt.Errorf("expected current_schema %q, got %q", schemaName, activeSchema)
		}
	}

	var hasMeta bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass(pg_catalog.quote_ident(current_schema()) || '.kernel_meta') IS NOT NULL`).Scan(&hasMeta); err != nil {
		pool.Close()
		return nil, fmt.Errorf("probe kernel_meta table: %w", err)
	}
	if hasMeta {
		var existingEpoch int64
		err = pool.QueryRow(ctx, `SELECT ddl_epoch FROM kernel_meta WHERE singleton = true`).Scan(&existingEpoch)
		if err == nil {
			s.advanceEpoch(existingEpoch)
		} else if !IsSQLState(err, "42P01") && !errors.Is(err, pgx.ErrNoRows) {
			pool.Close()
			return nil, fmt.Errorf("read kernel_meta ddl_epoch: %w", err)
		}
	}
	lCtx, lCancel := context.WithCancel(context.Background())
	s.listenerCtx = lCtx
	s.listenerCancel = lCancel
	s.listenerWG.Add(1)
	go s.runDDLEpochListener()
	return s, nil
}

// Close stops the background DDL epoch listener before shutting down the connection pool.
func (s *PGStore) Close() {
	if s.listenerCancel != nil {
		s.listenerCancel()
	}
	s.listenerWG.Wait()
	if s.pool != nil {
		s.pool.Close()
	}
}

// CurrentDDLEpoch returns the process-local ddl_epoch watermark.
func (s *PGStore) CurrentDDLEpoch() int64 {
	return s.ddlEpoch.Load()
}

// Bootstrap creates core tables, outbox partitions, and seed rows idempotently.
func (s *PGStore) Bootstrap(ctx context.Context) error {
	pc, err := s.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire connection for bootstrap: %w", err)
	}
	defer pc.Release()

	conn := pc.Conn()
	// Serialize concurrent Bootstrap calls (e.g., rolling restarts) so CREATE EXTENSION IF NOT EXISTS
	// never races on pg_extension_name_index.
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext('marrow_kernel_bootstrap'))`); err != nil {
		return fmt.Errorf("acquire bootstrap advisory lock: %w", err)
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		_, _ = conn.Exec(unlockCtx, `SELECT pg_advisory_unlock(hashtext('marrow_kernel_bootstrap'))`)
		cancel()
	}()

	if _, err := conn.PgConn().Exec(ctx, bootstrapSQL).ReadAll(); err != nil {
		return fmt.Errorf("execute bootstrap DDL: %w", err)
	}

	nowUTC := time.Now().UTC()
	for offset := -1; offset <= 1; offset++ {
		day := nowUTC.AddDate(0, 0, offset)
		if err := ensureOutboxDailyPartition(ctx, conn, day); err != nil {
			return fmt.Errorf("ensure outbox partition for %s: %w", day.Format("2006-01-02"), err)
		}
	}
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS outbox_events_default PARTITION OF outbox_events DEFAULT`); err != nil {
		return fmt.Errorf("ensure default outbox partition: %w", err)
	}

	restoreEpoch, err := newUUIDv7String()
	if err != nil {
		return fmt.Errorf("generate restore_epoch: %w", err)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin bootstrap seed tx: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	if _, err := tx.Exec(ctx, `INSERT INTO kernel_meta (singleton, ddl_epoch, restore_epoch) VALUES (true, 1, $1::uuid) ON CONFLICT (singleton) DO NOTHING`, restoreEpoch); err != nil {
		return fmt.Errorf("seed kernel_meta: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO namespaces (namespace_id, name) VALUES ($1::uuid, 'default') ON CONFLICT (namespace_id) DO NOTHING`, defaultNamespaceID); err != nil {
		return fmt.Errorf("seed default namespace: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO schema_bundles (bundle_id, pack_manifest_digests, compatibility_class) VALUES ($1, '{}'::jsonb, 'additive_compatible') ON CONFLICT (bundle_id) DO NOTHING`, defaultBundleID); err != nil {
		return fmt.Errorf("seed default schema bundle: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO branches (branch_id, name, parent_branch_id, base_snapshot_seq, pinned_schema_bundle_id, status, pin_state, last_snapshot_seq, last_intended_seq, last_observed_seq) VALUES (0, 'main', NULL, 0, $1, 'open', 'released', 0, 0, 0) ON CONFLICT (branch_id) DO NOTHING`, defaultBundleID); err != nil {
		return fmt.Errorf("seed main branch: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO snapshots (branch_id, snapshot_seq, parent_snapshot_seq, schema_bundle_id, commit_plane, provenance_id) VALUES (0, 0, NULL, $1, 'schema', $2) ON CONFLICT (branch_id, snapshot_seq) DO NOTHING`, defaultBundleID, bootstrapProvID); err != nil {
		return fmt.Errorf("seed root snapshot: %w", err)
	}

	var meta MetaState
	if err := tx.QueryRow(ctx, `SELECT ddl_epoch, restore_epoch::text FROM kernel_meta WHERE singleton = true`).Scan(&meta.DDLEpoch, &meta.RestoreEpoch); err != nil {
		return fmt.Errorf("load kernel_meta: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit bootstrap seed tx: %w", err)
	}
	s.advanceEpoch(meta.DDLEpoch)
	return nil
}

// Meta returns the persisted kernel_meta epochs.
func (s *PGStore) Meta(ctx context.Context) (MetaState, error) {
	var meta MetaState
	err := s.pool.QueryRow(ctx, `SELECT ddl_epoch, restore_epoch::text FROM kernel_meta WHERE singleton = true`).Scan(&meta.DDLEpoch, &meta.RestoreEpoch)
	if err != nil {
		return MetaState{}, fmt.Errorf("read kernel_meta: %w", err)
	}
	s.advanceEpoch(meta.DDLEpoch)
	return meta, nil
}

// BumpDDLEpoch increments kernel_meta.ddl_epoch, sends pg_notify, and advances local state.
func (s *PGStore) BumpDDLEpoch(ctx context.Context) (int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin ddl_epoch bump tx: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	newEpoch, err := bumpDDLEpochTx(ctx, tx)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit ddl_epoch bump: %w", err)
	}
	s.advanceEpoch(newEpoch)
	return newEpoch, nil
}

// WithRetry0A000 executes fn on a pooled connection and retries once on SQLSTATE 0A000.
// If the failed attempt left an aborted transaction (25P02), it rolls back before DeallocateAll.
func (s *PGStore) WithRetry0A000(ctx context.Context, fn func(context.Context, *pgx.Conn) error) error {
	pc, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	raw := pc.Conn()
	defer func() {
		if !raw.IsClosed() && raw.PgConn().TxStatus() != 'I' {
			rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			_, _ = raw.PgConn().Exec(rbCtx, "ROLLBACK").ReadAll()
			cancel()
		}
		pc.Release()
	}()

	err = fn(ctx, raw)
	if err == nil || !IsSQLState(err, "0A000") {
		return err
	}

	if raw.PgConn().TxStatus() != 'I' {
		if _, rbErr := raw.PgConn().Exec(ctx, "ROLLBACK").ReadAll(); rbErr != nil {
			return fmt.Errorf("rollback after SQLSTATE 0A000: %w", rbErr)
		}
	}
	if dErr := raw.DeallocateAll(ctx); dErr != nil {
		return fmt.Errorf("deallocate after SQLSTATE 0A000: %w", dErr)
	}
	s.setConnEpoch(raw, s.ddlEpoch.Load())
	return fn(ctx, raw)
}

// IsSQLState reports whether err wraps a PostgreSQL error with the given SQLSTATE code.
func IsSQLState(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}

func (s *PGStore) retry0A000(ctx context.Context, fn func(context.Context) error) error {
	err := fn(ctx)
	if !IsSQLState(err, "0A000") {
		return err
	}
	if _, mErr := s.Meta(ctx); mErr != nil {
		s.advanceEpoch(s.ddlEpoch.Load() + 1)
	}
	return fn(ctx)
}

func (s *PGStore) runDDLEpochListener() {
	defer s.listenerWG.Done()
	poolCfg, err := pgxpool.ParseConfig(s.dsn)
	if err != nil {
		return
	}
	cfg := poolCfg.ConnConfig
	if s.schemaName != "" {
		qSchema, qErr := QuoteIdentifier(s.schemaName)
		if qErr != nil {
			return
		}
		if cfg.RuntimeParams == nil {
			cfg.RuntimeParams = make(map[string]string)
		}
		cfg.RuntimeParams["search_path"] = qSchema + ",public"
	}
	backoff := outboxListenMinBackoff
	for s.listenerCtx.Err() == nil {
		conn, err := connectAndListenDDLEpoch(s.listenerCtx, cfg)
		if err != nil {
			if s.listenerCtx.Err() != nil {
				return
			}
			t := time.NewTimer(backoff + time.Duration(mrand.Int64N(int64(backoff/4)+1)))
			select {
			case <-s.listenerCtx.Done():
				t.Stop()
				return
			case <-t.C:
			}
			backoff = min(backoff*2, outboxListenMaxBackoff)
			continue
		}
		backoff = outboxListenMinBackoff
		if err := s.probeDDLEpochConn(s.listenerCtx, conn); err != nil {
			closeConnQuiet(conn)
			if s.listenerCtx.Err() != nil {
				return
			}
			continue
		}
		for {
			n, waitErr := conn.WaitForNotification(s.listenerCtx)
			if s.listenerCtx.Err() != nil {
				closeConnQuiet(conn)
				return
			}
			if waitErr != nil {
				closeConnQuiet(conn)
				break
			}
			if n != nil {
				if ep, pErr := strconv.ParseInt(n.Payload, 10, 64); pErr == nil && ep > 0 {
					s.advanceEpoch(ep)
				}
			}
		}
	}
}

func connectAndListenDDLEpoch(ctx context.Context, cfg *pgx.ConnConfig) (*pgx.Conn, error) {
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	ch, err := ddlEpochChannel(ctx, conn)
	if err != nil {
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

func ddlEpochChannel(ctx context.Context, conn *pgx.Conn) (string, error) {
	var ch string
	if err := conn.QueryRow(ctx, ddlEpochChannelSQL).Scan(&ch); err != nil {
		return "", err
	}
	return ch, nil
}

func (s *PGStore) probeDDLEpochConn(ctx context.Context, conn *pgx.Conn) error {
	var hasMeta bool
	if err := conn.QueryRow(ctx, `SELECT to_regclass(pg_catalog.quote_ident(current_schema()) || '.kernel_meta') IS NOT NULL`).Scan(&hasMeta); err != nil || !hasMeta {
		return err
	}
	var ep int64
	err := conn.QueryRow(ctx, `SELECT ddl_epoch FROM kernel_meta WHERE singleton = true`).Scan(&ep)
	if err == nil {
		s.advanceEpoch(ep)
		return nil
	}
	if IsSQLState(err, "42P01") || errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	return err
}

func bumpDDLEpochTx(ctx context.Context, tx pgx.Tx) (int64, error) {
	var newEpoch int64
	if err := tx.QueryRow(ctx, `UPDATE kernel_meta SET ddl_epoch = ddl_epoch + 1 WHERE singleton = true RETURNING ddl_epoch`).Scan(&newEpoch); err != nil {
		return 0, fmt.Errorf("increment kernel_meta.ddl_epoch: %w", err)
	}
	if _, err := tx.Exec(ctx, `SELECT pg_notify(CASE WHEN current_schema() = 'public' THEN 'marrow_ddl_epoch' ELSE 'marrow_ddl_epoch_' || substr(md5(current_schema()), 1, 16) END, $1::text)`, strconv.FormatInt(newEpoch, 10)); err != nil {
		return 0, fmt.Errorf("notify marrow_ddl_epoch: %w", err)
	}
	return newEpoch, nil
}

func ensureOutboxDailyPartition(ctx context.Context, conn *pgx.Conn, day time.Time) error {
	start := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 1)
	qName, err := QuoteIdentifier("outbox_events_" + start.Format("20060102"))
	if err != nil {
		return err
	}
	_, err = conn.Exec(ctx, fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s PARTITION OF outbox_events FOR VALUES FROM ('%s') TO ('%s')", qName, start.Format("2006-01-02"), end.Format("2006-01-02")))
	if IsSQLState(err, "23514") {
		return nil
	}
	return err
}

func (s *PGStore) advanceEpoch(candidate int64) {
	for {
		cur := s.ddlEpoch.Load()
		if candidate <= cur {
			return
		}
		if s.ddlEpoch.CompareAndSwap(cur, candidate) {
			return
		}
	}
}

func (s *PGStore) getConnEpoch(conn *pgx.Conn) (int64, bool) {
	s.connMu.Lock()
	epoch, ok := s.connEpochs[conn]
	s.connMu.Unlock()
	return epoch, ok
}

func (s *PGStore) setConnEpoch(conn *pgx.Conn, epoch int64) {
	s.connMu.Lock()
	s.connEpochs[conn] = epoch
	s.connMu.Unlock()
}

func (s *PGStore) deleteConnEpoch(conn *pgx.Conn) {
	s.connMu.Lock()
	delete(s.connEpochs, conn)
	s.connMu.Unlock()
}

func newUUIDv7String() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	ms := uint64(time.Now().UnixMilli())
	var ts [8]byte
	binary.BigEndian.PutUint64(ts[:], ms)
	copy(b[0:6], ts[2:8])
	b[6] = (b[6] & 0x0f) | 0x70
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
