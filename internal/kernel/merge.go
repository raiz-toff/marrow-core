package kernel

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	idempotencyTTL          = 7 * 24 * time.Hour
	maxCachedReceiptBytes   = 15000
	maxRejectedSummaryBytes = 4096
)

// MergeConflict describes one deterministic 3-way merge conflict.
type MergeConflict struct {
	Kind, EntityID, KindID, Plane, Field, WitnessID, Message, FixHint string
	BaseValue, SourceValue, TargetValue                               any
}

// MergeRequest defines either a 3-way branch merge or a direct branch commit.
type MergeRequest struct {
	SourceBranchID, TargetBranchID               int64
	ExpectedBundleID, PrincipalID, PrincipalType string
	CausalRequestID, ProposalID, IdempotencyKey  string
	ExpectedIntendedSeq                          *int64
	TokenIssuedAt                                time.Time
	RequestDigest                                []byte
	PartialRejected                              int
	RejectedSummary                              any
	DirectEntities                               []EntityMutation
	DirectDAGEdges                               []DAGEdgeWrite
	DirectRelations                              []RelationEdge
	SecretFields                                 map[string][]string
	UpdateManagedFields                          bool
	CapabilityID                                 string
	PolicyEvalDigest                             []byte
	RationaleRef                                 string
	RevertsProvenanceID                          string
}

// MergeResult reports the outcome of MergeBranch, including replay and conflict detail.
type MergeResult struct {
	HTTPStatus                                            int
	ErrorCode, Message, FixHint, SnapshotID, ProvenanceID string
	Replayed                                              bool
	BranchID, SnapshotSeq                                 int64
	OutboxSeq                                             *int64
	DriftIDs                                              []string
	Conflicts                                             []MergeConflict
}

// MergeBranch merges SourceBranchID into TargetBranchID (or applies direct writes when SourceBranchID==0).
func (s *PGStore) MergeBranch(ctx context.Context, req MergeRequest) (MergeResult, error) {
	if req.TargetBranchID < 0 || req.SourceBranchID < 0 || (req.SourceBranchID > 0 && req.SourceBranchID == req.TargetBranchID) || len(req.IdempotencyKey) > 256 || len(req.RationaleRef) > maxRationaleRefBytes {
		return MergeResult{}, fmt.Errorf("invalid merge request source=%d target=%d key_len=%d rationale_len=%d", req.SourceBranchID, req.TargetBranchID, len(req.IdempotencyKey), len(req.RationaleRef))
	}
	nowUTC := time.Now().UTC()
	if err := s.ensureTodayOutboxPartition(ctx, nowUTC); err != nil {
		return MergeResult{}, err
	}
	var res MergeResult
	err := s.retry0A000(ctx, func(ctx context.Context) error {
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
		// Lock hierarchy: branches FOR UPDATE in strict ascending branch_id order.
		target, source, err := lockBranchesAscTx(ctx, tx, req.SourceBranchID, req.TargetBranchID)
		if err != nil {
			return err
		}
		if r, denied, err := checkRevokedPrincipalTx(ctx, tx, req.PrincipalID, req.TokenIssuedAt); err != nil || denied {
			res = r
			return err
		}
		if req.SourceBranchID == 0 && req.TargetBranchID == 0 && req.PrincipalType == "agent" {
			res = errRes(403, "DIRECT_MAIN_WRITE_FORBIDDEN", "Agent principals cannot write directly to main.", "Open an isolated Branch and submit a Mutation Proposal.")
			return nil
		}
		var reqDigest []byte
		if req.IdempotencyKey != "" {
			reqDigest = computeRequestDigest(req)
			if r, hit, err := checkIdempotencyTx(ctx, tx, req.PrincipalID, req.TargetBranchID, req.IdempotencyKey, reqDigest, nowUTC); err != nil || hit {
				res = r
				return err
			}
		}
		if isTerminalBranchStatus(target.Status) || (req.SourceBranchID > 0 && isTerminalBranchStatus(source.Status)) {
			res = errRes(409, "BRANCH_NOT_OPEN", "Branch is no longer open for merge.", "Open a new branch from current main.")
			return nil
		}
		if (req.SourceBranchID > 0 && source.PinnedSchemaBundleID != target.PinnedSchemaBundleID) || (req.ExpectedBundleID != "" && req.ExpectedBundleID != target.PinnedSchemaBundleID) {
			r := errRes(409, "SCHEMA_INCOMPATIBLE", "Source or expected schema bundle does not match target.", "Rebase onto the target schema bundle before merging.")
			if req.SourceBranchID > 0 && source.PinnedSchemaBundleID != target.PinnedSchemaBundleID {
				deltaConflicts, cErr := evalSchemaDeltaConflictsTx(ctx, tx, source, target, req.SecretFields)
				if cErr != nil {
					return cErr
				}
				r.Conflicts = deltaConflicts
			}
			res = r
			return nil
		}
		if req.ExpectedIntendedSeq != nil && *req.ExpectedIntendedSeq != target.LastIntendedSeq {
			res = errRes(409, "STALE_SNAPSHOT", fmt.Sprintf("Expected intended seq %d, target is at %d.", *req.ExpectedIntendedSeq, target.LastIntendedSeq), "Refresh intended state and retry with the current last_intended_seq.")
			return nil
		}
		if req.SourceBranchID > 0 {
			if r, blocked, cErr := checkRequiredExternalChecksTx(ctx, tx, source); cErr != nil || blocked {
				res = r
				return cErr
			}
		}
		var entities []EntityMutation
		var edges []DAGEdgeWrite
		var rels []RelationEdge
		var kindTables map[string]KindTableRecord
		var conflicts []MergeConflict
		if req.SourceBranchID == 0 {
			entities, err = normalizeDirectEntities(req.DirectEntities)
			edges = sortDAGEdges(req.DirectDAGEdges)
			if err == nil {
				rels, err = validateDirectRelations(req.DirectRelations)
			}
			if err == nil {
				rels = sortRelationEdges(rels)
				kindTables, err = loadKindTablesTx(ctx, tx, entities)
			}
		} else {
			entities, edges, rels, kindTables, conflicts, err = collectAndCheckMergeDeltaTx(ctx, tx, source, target, req.SecretFields)
			sortEntitiesAndSlots(entities)
			edges = sortDAGEdges(edges)
			rels = sortRelationEdges(rels)
		}
		if err != nil {
			return err
		}
		if len(conflicts) > 0 {
			r := errRes(409, "MERGE_CONFLICT", fmt.Sprintf("Merge produced %d conflict(s).", len(conflicts)), "Resolve conflicting fields or references and rebase the branch.")
			r.Conflicts = conflicts
			res = r
			return nil
		}
		if req.SourceBranchID > 0 && req.TargetBranchID == 0 {
			if r, preempted, pErr := checkLeasePreemptedTx(ctx, tx, source, target, entities); pErr != nil || preempted {
				res = r
				return pErr
			}
		}
		provDelta, err := captureIntendedDeltaTx(ctx, tx, target, entities, edges, rels, kindTables)
		if err != nil {
			return err
		}
		newSnapSeq := target.LastSnapshotSeq + 1
		if err = applyMergeWritesTx(ctx, tx, target, newSnapSeq, entities, edges, rels, kindTables, req.SecretFields); err != nil {
			var ce *ConstraintError
			if errors.As(err, &ce) {
				res = errRes(422, ce.Code, ce.Message, ce.FixHint)
				return nil
			}
			return err
		}
		if target.BranchID == 0 {
			if err = evalActiveUpgradesDualWriteTx(ctx, tx, target, newSnapSeq, entities, edges); err != nil {
				return err
			}
		}
		changedI, changedO := changedPlanes(entities, edges, rels)
		nextI, nextO := target.LastIntendedSeq, target.LastObservedSeq
		if changedI {
			nextI = newSnapSeq
		}
		if changedO {
			nextO = newSnapSeq
		}
		var mErr, lErr, pErr, uErr error
		if req.SourceBranchID > 0 {
			mErr = execTx(ctx, tx, `UPDATE branches SET status='merged',pin_state='released' WHERE branch_id=$1`, source.BranchID)
			lErr = releaseBranchPoolLeasesTx(ctx, tx, source.BranchID)
			pErr = execTx(ctx, tx, `UPDATE proposals SET status='merged',updated_at=$2 WHERE branch_id=$1 AND status NOT IN ('merged','aborted','expired','expired_retry_limit')`, source.BranchID, nowUTC)
		}
		if target.BranchID == 0 && req.UpdateManagedFields {
			uErr = upsertManagedFieldsTx(ctx, tx, entities, kindTables, req.PrincipalID, newSnapSeq, nowUTC)
		}
		if err = firstErr(mErr, lErr, pErr, uErr, execTx(ctx, tx, `UPDATE branches SET last_snapshot_seq=$1,last_intended_seq=$2,last_observed_seq=$3 WHERE branch_id=$4`, newSnapSeq, nextI, nextO, target.BranchID)); err != nil {
			return err
		}
		driftIDs, dErr := reconcileDriftTx(ctx, tx, target, newSnapSeq, nextI, nextO, uniqueEntityKeys(entities), kindTables, req.SecretFields, nowUTC)
		r, fErr := finalizeMergeTx(ctx, tx, req, target, newSnapSeq, changedI, changedO, entities, edges, rels, provDelta, driftIDs, nowUTC)
		var iErr error
		if dErr == nil && fErr == nil && req.IdempotencyKey != "" {
			iErr = storeIdempotencyTx(ctx, tx, req, r, reqDigest, nowUTC)
		}
		if err = firstErr(dErr, fErr, iErr); err != nil {
			return err
		}
		if err = tx.Commit(ctx); err != nil {
			return err
		}
		res = r
		return nil
	})
	if err != nil {
		return MergeResult{}, err
	}
	return res, nil
}

func applyMergeWritesTx(ctx context.Context, tx pgx.Tx, target BranchRecord, newSnapSeq int64, entities []EntityMutation, edges []DAGEdgeWrite, rels []RelationEdge, kindTables map[string]KindTableRecord, secretFields map[string][]string) error {
	carried, err := prepareEntitiesTx(ctx, tx, target, entities, kindTables, secretFields)
	if err = firstErr(acquireSlotAdvisoryLocksTx(ctx, tx, entities, edges), err); err != nil {
		return err
	}
	for _, ent := range entities {
		tbl, _ := planeTableAndCols(kindTables[ent.KindID], ent.Plane)
		if err = closeEntityPhaseATx(ctx, tx, target.BranchID, newSnapSeq, ent, tbl); err != nil {
			return err
		}
	}
	if err = closeConstraintSlotsPhaseATx(ctx, tx, target, newSnapSeq, entities, edges); err != nil {
		return err
	}
	for i, ent := range entities {
		if tbl, cols := planeTableAndCols(kindTables[ent.KindID], ent.Plane); ent.Op != "delete" {
			if err = insertEntityPhaseBTx(ctx, tx, target.BranchID, newSnapSeq, ent, tbl, cols, carried[i]); err != nil {
				return err
			}
		}
	}
	if err = insertAndProbeConstraintSlotsPhaseBCTx(ctx, tx, target, newSnapSeq, entities, edges); err != nil {
		return err
	}
	if len(rels) > 0 {
		return stageRelationsAtSeqTx(ctx, tx, target, newSnapSeq, rels)
	}
	return nil
}

func errRes(status int, code, msg, hint string) MergeResult {
	return MergeResult{HTTPStatus: status, ErrorCode: code, Message: msg, FixHint: hint}
}

func lockBranchesAscTx(ctx context.Context, tx pgx.Tx, sourceID, targetID int64) (BranchRecord, BranchRecord, error) {
	ids, locked := []int64{targetID}, make(map[int64]BranchRecord, 2)
	if sourceID > 0 {
		ids = append(ids, sourceID)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		b, err := scanBranchRecord(tx.QueryRow(ctx, `SELECT `+branchCols+` FROM branches WHERE branch_id=$1 FOR UPDATE`, id))
		if err != nil {
			return BranchRecord{}, BranchRecord{}, fmt.Errorf("lock branch %d: %w", id, err)
		}
		locked[id] = b
	}
	return locked[targetID], locked[sourceID], nil
}

func checkRevokedPrincipalTx(ctx context.Context, tx pgx.Tx, principalID string, issuedAt time.Time) (MergeResult, bool, error) {
	var minIssuedAt time.Time
	if principalID == "" {
		return MergeResult{}, false, nil
	}
	if err := tx.QueryRow(ctx, `SELECT min_issued_at FROM revoked_principals WHERE principal_id=$1`, principalID).Scan(&minIssuedAt); errors.Is(err, pgx.ErrNoRows) {
		return MergeResult{}, false, nil
	} else if err != nil {
		return MergeResult{}, false, err
	}
	if issuedAt.IsZero() || !issuedAt.After(minIssuedAt) {
		return errRes(403, "PRINCIPAL_REVOKED", fmt.Sprintf("Principal %q token was revoked.", principalID), "Authenticate again to obtain a token issued after revocation."), true, nil
	}
	return MergeResult{}, false, nil
}

func computeRequestDigest(req MergeRequest) []byte {
	if len(req.RequestDigest) == 32 {
		return append([]byte(nil), req.RequestDigest...)
	}
	raw, _ := json.Marshal([]any{req.SourceBranchID, req.TargetBranchID, req.ExpectedBundleID, req.ExpectedIntendedSeq, req.PrincipalID, req.PrincipalType, req.ProposalID, req.PartialRejected, req.DirectEntities, req.DirectDAGEdges, req.DirectRelations, req.UpdateManagedFields})
	sum := sha256.Sum256(raw)
	return sum[:]
}

func checkIdempotencyTx(ctx context.Context, tx pgx.Tx, principalID string, branchID int64, key string, digest []byte, nowUTC time.Time) (MergeResult, bool, error) {
	var storedDigest, receiptRaw []byte
	var expiresAt time.Time
	if err := tx.QueryRow(ctx, `SELECT request_digest,cached_receipt,expires_at FROM idempotency_keys WHERE principal_id=$1 AND branch_id=$2 AND idempotency_key=$3`, principalID, branchID, key).Scan(&storedDigest, &receiptRaw, &expiresAt); errors.Is(err, pgx.ErrNoRows) || (err == nil && !expiresAt.After(nowUTC)) {
		return MergeResult{}, false, nil
	} else if err != nil {
		return MergeResult{}, false, err
	}
	if len(storedDigest) != len(digest) || subtle.ConstantTimeCompare(storedDigest, digest) != 1 {
		return errRes(409, "IDEMPOTENCY_KEY_REUSED", "Idempotency key was already used with a different request digest.", "Generate a fresh idempotency key for distinct mutation payloads."), true, nil
	}
	var cached MergeResult
	err := json.Unmarshal(receiptRaw, &cached)
	cached.Replayed = true
	return cached, err == nil, err
}

func storeIdempotencyTx(ctx context.Context, tx pgx.Tx, req MergeRequest, res MergeResult, digest []byte, nowUTC time.Time) error {
	payload := map[string]any{"HTTPStatus": res.HTTPStatus, "BranchID": res.BranchID, "SnapshotSeq": res.SnapshotSeq, "SnapshotID": res.SnapshotID, "ProvenanceID": res.ProvenanceID, "OutboxSeq": res.OutboxSeq, "DriftIDs": res.DriftIDs}
	trunc := map[string]any{"truncated": true, "partial_rejected": req.PartialRejected}
	if req.RejectedSummary != nil {
		clean := walkValue(req.RejectedSummary, true)
		b, err := json.Marshal(clean)
		payload["rejected_summary"] = map[bool]any{true: clean, false: trunc}[err == nil && len(b) <= maxRejectedSummaryBytes]
	}
	raw, err := json.Marshal(payload)
	if len(raw) > maxCachedReceiptBytes {
		delete(payload, "DriftIDs")
		payload["drift_count"] = len(res.DriftIDs)
		if payload["rejected_summary"] = trunc; req.PartialRejected == 0 {
			delete(payload, "rejected_summary")
		}
		raw, err = json.Marshal(payload)
	}
	return firstErr(err, execTx(ctx, tx, `INSERT INTO idempotency_keys (principal_id,branch_id,idempotency_key,request_digest,http_status,cached_receipt,snapshot_seq,expires_at) VALUES ($1,$2,$3,$4,$5,$6::jsonb,$7,$8) ON CONFLICT (principal_id,branch_id,idempotency_key) DO UPDATE SET request_digest=EXCLUDED.request_digest,http_status=EXCLUDED.http_status,cached_receipt=EXCLUDED.cached_receipt,snapshot_seq=EXCLUDED.snapshot_seq,expires_at=EXCLUDED.expires_at WHERE idempotency_keys.expires_at<=$9`, req.PrincipalID, req.TargetBranchID, req.IdempotencyKey, digest, res.HTTPStatus, raw, res.SnapshotSeq, nowUTC.Add(idempotencyTTL), nowUTC))
}

func normalizeDirectEntities(in []EntityMutation) ([]EntityMutation, error) {
	out := make([]EntityMutation, len(in))
	for i, e := range in {
		if e.NamespaceID == "" {
			e.NamespaceID = defaultNamespaceID
		}
		if (e.Op != "create" && e.Op != "update" && e.Op != "delete") || e.KindID == "" || e.EntityID == "" || (e.Plane != "intended" && e.Plane != "observed") {
			return nil, fmt.Errorf("direct entity[%d] invalid op/kind_id/entity_id/plane", i)
		}
		out[i] = e
	}
	sortEntitiesAndSlots(out)
	return out, nil
}

func validateDirectRelations(in []RelationEdge) ([]RelationEdge, error) {
	out, seen := make([]RelationEdge, len(in)), make(map[string]bool, len(in))
	for i, e := range in {
		if e.NamespaceID == "" {
			e.NamespaceID = defaultNamespaceID
		}
		if e.Plane == "" {
			e.Plane = "intended"
		}
		if (e.Op != "create" && e.Op != "update" && e.Op != "delete") || e.RelationKind == "" || (e.Plane != "intended" && e.Plane != "observed") || seen[e.RelationID] || validateUUIDs(e.RelationID, e.SrcID, e.DstID, e.NamespaceID) != nil {
			return nil, fmt.Errorf("direct relation[%d] invalid op/plane/kind/uuid or duplicate", i)
		}
		seen[e.RelationID], out[i] = true, e
	}
	return out, nil
}

func queryStringsTx(ctx context.Context, tx pgx.Tx, q string, args ...any) (out []string, err error) {
	rows, err := tx.Query(ctx, q, args...)
	var s string
	if err == nil {
		_, err = pgx.ForEachRow(rows, []any{&s}, func() error { out = append(out, s); return nil })
	}
	return out, err
}

func collectAndCheckMergeDeltaTx(ctx context.Context, tx pgx.Tx, source, target BranchRecord, secretFields map[string][]string) ([]EntityMutation, []DAGEdgeWrite, []RelationEdge, map[string]KindTableRecord, []MergeConflict, error) {
	kindIDs, err := queryStringsTx(ctx, tx, `SELECT kind_id FROM entity_index WHERE branch_id=$1 AND lower(sys_range)>0 UNION SELECT kind_id FROM branch_tombstones WHERE branch_id=$1 ORDER BY kind_id ASC`, source.BranchID)
	nsRows, nErr := tx.Query(ctx, `SELECT DISTINCT ON (q.entity_id) q.entity_id::text, q.namespace_id::text, q.origin_ref FROM (SELECT s.entity_id, s.namespace_id, COALESCE(NULLIF(s.template_origin_ref, ''), (SELECT COALESCE(m.template_origin_ref, '') FROM entity_index m WHERE m.branch_id=0 AND m.entity_id=s.entity_id AND m.sys_range @> $2::bigint LIMIT 1), '') AS origin_ref, 1 AS prio FROM entity_index s WHERE s.branch_id=$1 AND upper_inf(s.sys_range) UNION ALL SELECT m.entity_id, m.namespace_id, COALESCE(m.template_origin_ref, '') AS origin_ref, 2 AS prio FROM entity_index m JOIN branch_tombstones t ON t.branch_id=$1 AND t.entity_id=m.entity_id WHERE m.branch_id=0 AND m.sys_range @> $2::bigint) q ORDER BY q.entity_id, q.prio ASC`, source.BranchID, source.BaseSnapshotSeq)
	nsByEntity, originByEntity, eidTmp, nsTmp, originTmp := make(map[string]string), make(map[string]string), "", "", ""
	if nErr == nil {
		_, nErr = pgx.ForEachRow(nsRows, []any{&eidTmp, &nsTmp, &originTmp}, func() error {
			nsByEntity[eidTmp], originByEntity[eidTmp] = nsTmp, originTmp
			return nil
		})
	}
	if err = firstErr(err, nErr); err != nil {
		return nil, nil, nil, nil, nil, err
	}
	synth := make([]EntityMutation, len(kindIDs))
	for i, kid := range kindIDs {
		synth[i].KindID = kid
	}
	kindTables, err := loadKindTablesTx(ctx, tx, synth)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	base, deltas, conflicts := source.BaseSnapshotSeq, []EntityMutation{}, []MergeConflict{}
	deletedIntended, deletedObserved, deletedAny, createdIDs := map[string]bool{}, map[string]bool{}, map[string]string{}, map[string]bool{}
	vc := func(kid, eid, plane, col string, bv, sv, tv any) MergeConflict {
		return MergeConflict{Kind: "value_vs_value", EntityID: eid, KindID: kid, Plane: plane, Field: col, BaseValue: maskSecretValue(kid, col, bv, secretFields), SourceValue: maskSecretValue(kid, col, sv, secretFields), TargetValue: maskSecretValue(kid, col, tv, secretFields), Message: fmt.Sprintf("Both branches modified %s.%s.", plane, col), FixHint: "Choose either the source or target value and retry the merge."}
	}
	for _, kid := range kindIDs {
		for _, plane := range []string{"intended", "observed"} {
			tbl, cols := planeTableAndCols(kindTables[kid], plane)
			qTable, qErr := QuoteIdentifier(tbl)
			if qErr != nil {
				return nil, nil, nil, nil, nil, qErr
			}
			liveIDs, lErr := queryStringsTx(ctx, tx, fmt.Sprintf(`SELECT "entity_id"::text FROM %s WHERE "branch_id"=$1 AND upper_inf("sys_range") ORDER BY "entity_id" ASC`, qTable), source.BranchID)
			tombIDs, tErr := queryStringsTx(ctx, tx, `SELECT entity_id::text FROM branch_tombstones WHERE branch_id=$1 AND kind_id=$2 AND plane=$3 ORDER BY entity_id ASC`, source.BranchID, kid, plane)
			if err = firstErr(lErr, tErr); err != nil {
				return nil, nil, nil, nil, nil, err
			}
			for _, eid := range liveIDs {
				srcRow, _, se := queryPlaneRowAtTx(ctx, tx, source.BranchID, source.LastSnapshotSeq, eid, tbl, cols)
				baseRow, _, be := queryPlaneRowAtTx(ctx, tx, target.BranchID, base, eid, tbl, cols)
				tgtRow, _, te := queryPlaneRowAtTx(ctx, tx, target.BranchID, target.LastSnapshotSeq, eid, tbl, cols)
				if err = firstErr(se, be, te); err != nil {
					return nil, nil, nil, nil, nil, err
				}
				ns := map[bool]string{true: nsByEntity[eid], false: defaultNamespaceID}[nsByEntity[eid] != ""]
				if baseRow != nil && tgtRow == nil {
					conflicts = append(conflicts, MergeConflict{Kind: "delete_vs_modify", EntityID: eid, KindID: kid, Plane: plane, Message: "Target deleted entity plane modified by source.", FixHint: "Restore or drop the entity change before merging."})
				} else if baseRow == nil && tgtRow == nil {
					deltas, createdIDs[eid] = append(deltas, EntityMutation{Op: "create", NamespaceID: ns, KindID: kid, EntityID: eid, Plane: plane, TemplateOriginRef: originByEntity[eid], Fields: srcRow}), true
				} else {
					changed := make(map[string]any)
					for _, col := range cols {
						if baseRow == nil && !valuesEqual(srcRow[col], tgtRow[col]) {
							conflicts = append(conflicts, vc(kid, eid, plane, col, nil, srcRow[col], tgtRow[col]))
						} else if baseRow != nil {
							if srcCh, tgtCh := !valuesEqual(srcRow[col], baseRow[col]), !valuesEqual(tgtRow[col], baseRow[col]); srcCh && tgtCh && !valuesEqual(srcRow[col], tgtRow[col]) {
								conflicts = append(conflicts, vc(kid, eid, plane, col, baseRow[col], srcRow[col], tgtRow[col]))
							} else if srcCh {
								changed[col] = srcRow[col]
							}
						}
					}
					if baseRow != nil && len(changed) > 0 {
						deltas = append(deltas, EntityMutation{Op: "update", NamespaceID: ns, KindID: kid, EntityID: eid, Plane: plane, TemplateOriginRef: originByEntity[eid], Fields: changed})
					}
				}
			}
			for _, eid := range tombIDs {
				baseRow, _, be := queryPlaneRowAtTx(ctx, tx, target.BranchID, base, eid, tbl, cols)
				tgtRow, _, te := queryPlaneRowAtTx(ctx, tx, target.BranchID, target.LastSnapshotSeq, eid, tbl, cols)
				if err = firstErr(be, te); err != nil {
					return nil, nil, nil, nil, nil, err
				}
				if tgtRow == nil {
					continue
				}
				modified := baseRow == nil
				for _, col := range cols {
					modified = modified || !valuesEqual(tgtRow[col], baseRow[col])
				}
				if modified {
					conflicts = append(conflicts, MergeConflict{Kind: "delete_vs_modify", EntityID: eid, KindID: kid, Plane: plane, Message: "Source deleted entity plane modified by target.", FixHint: "Rebase onto target to reconcile the modification."})
				} else {
					deletedIntended[eid] = deletedIntended[eid] || plane == "intended"
					deletedObserved[eid] = deletedObserved[eid] || plane == "observed"
					deletedAny[eid] = kid
					ns := map[bool]string{true: nsByEntity[eid], false: defaultNamespaceID}[nsByEntity[eid] != ""]
					deltas = append(deltas, EntityMutation{Op: "delete", NamespaceID: ns, KindID: kid, EntityID: eid, Plane: plane, TemplateOriginRef: originByEntity[eid]})
				}
			}
		}
	}
	edges, rels, refConflicts, err := collectEdgeDeltasAndRefsTx(ctx, tx, source, target, deletedIntended, deletedObserved, deletedAny, createdIDs)
	conflicts = append(conflicts, refConflicts...)
	sort.Slice(conflicts, func(i, j int) bool {
		a, b := conflicts[i], conflicts[j]
		return a.Kind+a.KindID+a.EntityID+a.Plane+a.Field+a.WitnessID < b.Kind+b.KindID+b.EntityID+b.Plane+b.Field+b.WitnessID
	})
	return deltas, edges, rels, kindTables, conflicts, err
}

func relationRowsEqual(a, b *RelationEdge) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.NamespaceID == b.NamespaceID && a.RelationKind == b.RelationKind && a.Plane == b.Plane && a.SrcID == b.SrcID && a.DstID == b.DstID && valuesEqual(a.Attrs, b.Attrs)
}

func maskRelationWitness(r *RelationEdge) any {
	if r == nil {
		return nil
	}
	return map[string]any{
		"relation_id":   r.RelationID,
		"relation_kind": r.RelationKind,
		"plane":         r.Plane,
		"src_id":        r.SrcID,
		"dst_id":        r.DstID,
		"attrs":         walkValue(r.Attrs, true),
	}
}

func queryRelationAtTx(ctx context.Context, tx pgx.Tx, branchID, snapSeq int64, relID string) (*RelationEdge, error) {
	var r RelationEdge
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT relation_id::text,namespace_id::text,relation_kind,plane,src_id::text,dst_id::text,attrs_json FROM relations WHERE branch_id=$1 AND relation_id=$2::uuid AND sys_range @> $3::bigint LIMIT 1`, branchID, relID, snapSeq).Scan(
		&r.RelationID, &r.NamespaceID, &r.RelationKind, &r.Plane, &r.SrcID, &r.DstID, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &r.Attrs)
	}
	return &r, nil
}

func collectEdgeDeltasAndRefsTx(ctx context.Context, tx pgx.Tx, source, target BranchRecord, deletedIntended, deletedObserved map[string]bool, deletedAny map[string]string, createdIDs map[string]bool) ([]DAGEdgeWrite, []RelationEdge, []MergeConflict, error) {
	edges, deletedEdgeIDs, conflicts, w := []DAGEdgeWrite{}, map[string]bool{}, []MergeConflict{}, DAGEdgeWrite{}
	scanEdges := func(q, op string, dest []any, args ...any) error {
		rows, err := tx.Query(ctx, q, args...)
		if err == nil {
			_, err = pgx.ForEachRow(rows, dest, func() error {
				ew := w
				ew.Op = op
				if op == "delete" {
					deletedEdgeIDs[ew.EdgeID] = true
				}
				edges = append(edges, ew)
				return nil
			})
		}
		return err
	}
	if err := firstErr(
		scanEdges(`SELECT o.binding_id,o.entity_id::text,d.src_id::text,d.dst_id::text,COALESCE(r.relation_kind,'') FROM branch_slot_overrides o JOIN constraint_dag_edges d ON d.branch_id=0 AND d.binding_id=o.binding_id AND d.edge_id=o.entity_id AND upper_inf(d.sys_range) LEFT JOIN relations r ON r.branch_id=0 AND r.relation_id=o.entity_id AND upper_inf(r.sys_range) WHERE o.branch_id=$1 AND o.last_override_kind='deleted'`, "delete", []any{&w.BindingID, &w.EdgeID, &w.SrcID, &w.DstID, &w.RelationKind}, source.BranchID),
		scanEdges(`SELECT d.binding_id,d.edge_id::text,d.src_id::text,d.dst_id::text,COALESCE(r.namespace_id::text,$2),COALESCE(r.relation_kind,'') FROM constraint_dag_edges d LEFT JOIN relations r ON r.branch_id=d.branch_id AND r.relation_id=d.edge_id AND upper_inf(r.sys_range) WHERE d.branch_id=$1 AND upper_inf(d.sys_range)`, "insert", []any{&w.BindingID, &w.EdgeID, &w.SrcID, &w.DstID, &w.NamespaceID, &w.RelationKind}, source.BranchID, defaultNamespaceID),
	); err != nil {
		return nil, nil, nil, err
	}
	// Collect all DAG edge IDs on source/target so non-DAG relations never double-process them.
	dagIDList, err := queryStringsTx(ctx, tx, `SELECT DISTINCT edge_id::text FROM constraint_dag_edges WHERE branch_id=$1 OR (branch_id=$2 AND (sys_range @> $3::bigint OR upper_inf(sys_range))) UNION SELECT DISTINCT entity_id::text FROM branch_slot_overrides WHERE branch_id=$1`, source.BranchID, target.BranchID, source.BaseSnapshotSeq)
	if err != nil {
		return nil, nil, nil, err
	}
	dagEdgeSet := make(map[string]bool, len(dagIDList))
	for _, id := range dagIDList {
		dagEdgeSet[id] = true
	}
	rels, deletedRelIDs, relErr := collectRelationDeltasTx(ctx, tx, source, target, dagEdgeSet)
	if relErr != nil {
		return nil, nil, nil, relErr
	}
	for _, r := range rels {
		if r.Op == "create" || r.Op == "update" {
			deletedMap := deletedIntended
			if r.Plane == "observed" {
				deletedMap = deletedObserved
			}
			for _, ep := range []string{r.SrcID, r.DstID} {
				if createdIDs[ep] {
					continue
				}
				var live bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM entity_index WHERE branch_id=$1 AND entity_id=$2::uuid AND upper_inf(sys_range))`, target.BranchID, ep).Scan(&live); err != nil {
					return nil, nil, nil, err
				}
				if !live || deletedMap[ep] {
					conflicts = append(conflicts, MergeConflict{Kind: "delete_vs_reference", EntityID: ep, Plane: r.Plane, WitnessID: r.RelationID, Message: "Source relation references an entity deleted on target.", FixHint: "Remove the dangling relation or restore the referenced entity."})
				}
			}
		}
	}
	for _, e := range edges {
		for _, ep := range []string{e.SrcID, e.DstID} {
			if e.Op != "insert" || createdIDs[ep] {
				continue
			}
			var live bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM entity_index WHERE branch_id=$1 AND entity_id=$2::uuid AND upper_inf(sys_range))`, target.BranchID, ep).Scan(&live); err != nil {
				return nil, nil, nil, err
			}
			if !live || deletedIntended[ep] {
				conflicts = append(conflicts, MergeConflict{Kind: "delete_vs_reference", EntityID: ep, Plane: "intended", WitnessID: e.EdgeID, Message: "Source edge references an entity deleted on target.", FixHint: "Remove the dangling edge or restore the referenced entity."})
			}
		}
	}
	// Collect any relation-level value_vs_value conflicts appended by collectRelationDeltasTx.
	delList := make([]string, 0, len(deletedIntended))
	for eid := range deletedIntended {
		delList = append(delList, eid)
	}
	for _, spec := range [][2]string{
		{`SELECT relation_id::text,src_id::text,dst_id::text FROM relations WHERE branch_id=$1 AND upper_inf(sys_range) AND (src_id=ANY($2::uuid[]) OR dst_id=ANY($2::uuid[]))`, "relation"},
		{`SELECT edge_id::text,src_id::text,dst_id::text FROM constraint_dag_edges WHERE branch_id=$1 AND upper_inf(sys_range) AND (src_id=ANY($2::uuid[]) OR dst_id=ANY($2::uuid[]))`, "edge"},
	} {
		if len(delList) == 0 {
			break
		}
		rows, err := tx.Query(ctx, spec[0], target.BranchID, delList)
		var id, srcID, dstID string
		if err == nil {
			_, err = pgx.ForEachRow(rows, []any{&id, &srcID, &dstID}, func() error {
				if !deletedEdgeIDs[id] && !deletedRelIDs[id] {
					ref := map[bool]string{true: srcID, false: dstID}[deletedIntended[srcID]]
					conflicts = append(conflicts, MergeConflict{Kind: "delete_vs_reference", EntityID: ref, KindID: deletedAny[ref], Plane: "intended", WitnessID: id, Message: fmt.Sprintf("Entity %s is still referenced by live %s %s.", ref, spec[1], id), FixHint: "Delete or retarget the referencing edge in the same merge."})
				}
				return nil
			})
		}
		if err != nil {
			return nil, nil, nil, err
		}
	}
	// Re-check relation 3-way conflicts.
	relConflicts, rcErr := checkRelationConflictsTx(ctx, tx, source, target, dagEdgeSet)
	if rcErr != nil {
		return nil, nil, nil, rcErr
	}
	conflicts = append(conflicts, relConflicts...)
	return edges, rels, conflicts, nil
}

func loadSourceLatestRelationsTx(ctx context.Context, tx pgx.Tx, sourceBranchID int64, dagEdgeSet map[string]bool) ([]struct {
	edge RelationEdge
	live bool
}, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (relation_id) relation_id::text,namespace_id::text,relation_kind,plane,src_id::text,dst_id::text,attrs_json,upper_inf(sys_range) FROM relations WHERE branch_id=$1 ORDER BY relation_id ASC, lower(sys_range) DESC`, sourceBranchID)
	if err != nil {
		return nil, err
	}
	var out []struct {
		edge RelationEdge
		live bool
	}
	var r RelationEdge
	var raw []byte
	var live bool
	_, err = pgx.ForEachRow(rows, []any{&r.RelationID, &r.NamespaceID, &r.RelationKind, &r.Plane, &r.SrcID, &r.DstID, &raw, &live}, func() error {
		if dagEdgeSet[r.RelationID] {
			return nil
		}
		edge := r
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &edge.Attrs)
		}
		if edge.Attrs == nil {
			edge.Attrs = map[string]any{}
		}
		out = append(out, struct {
			edge RelationEdge
			live bool
		}{edge: edge, live: live})
		return nil
	})
	return out, err
}

func collectRelationDeltasTx(ctx context.Context, tx pgx.Tx, source, target BranchRecord, dagEdgeSet map[string]bool) ([]RelationEdge, map[string]bool, error) {
	srcList, err := loadSourceLatestRelationsTx(ctx, tx, source.BranchID, dagEdgeSet)
	if err != nil {
		return nil, nil, err
	}
	var rels []RelationEdge
	deletedRelIDs := map[string]bool{}
	for _, item := range srcList {
		src := item.edge
		baseRow, be := queryRelationAtTx(ctx, tx, target.BranchID, source.BaseSnapshotSeq, src.RelationID)
		tgtRow, te := queryRelationAtTx(ctx, tx, target.BranchID, target.LastSnapshotSeq, src.RelationID)
		if err = firstErr(be, te); err != nil {
			return nil, nil, err
		}
		if item.live {
			if baseRow == nil && tgtRow == nil {
				src.Op = "create"
				rels = append(rels, src)
			} else if baseRow != nil && tgtRow != nil {
				srcCh := !relationRowsEqual(&src, baseRow)
				tgtCh := !relationRowsEqual(tgtRow, baseRow)
				if srcCh && (!tgtCh || relationRowsEqual(&src, tgtRow)) {
					src.Op = "update"
					rels = append(rels, src)
				}
			}
		} else {
			if baseRow != nil && tgtRow != nil && relationRowsEqual(tgtRow, baseRow) {
				src.Op = "delete"
				rels = append(rels, src)
				deletedRelIDs[src.RelationID] = true
			}
		}
	}
	return rels, deletedRelIDs, nil
}

func checkRelationConflictsTx(ctx context.Context, tx pgx.Tx, source, target BranchRecord, dagEdgeSet map[string]bool) ([]MergeConflict, error) {
	srcList, err := loadSourceLatestRelationsTx(ctx, tx, source.BranchID, dagEdgeSet)
	if err != nil {
		return nil, err
	}
	var conflicts []MergeConflict
	for _, item := range srcList {
		src := item.edge
		baseRow, be := queryRelationAtTx(ctx, tx, target.BranchID, source.BaseSnapshotSeq, src.RelationID)
		tgtRow, te := queryRelationAtTx(ctx, tx, target.BranchID, target.LastSnapshotSeq, src.RelationID)
		if err = firstErr(be, te); err != nil {
			return nil, err
		}
		mkRelConflict := func(bv, sv, tv any, msg string) MergeConflict {
			return MergeConflict{Kind: "value_vs_value", EntityID: src.RelationID, Plane: src.Plane, Field: "relation", WitnessID: src.RelationID, BaseValue: bv, SourceValue: sv, TargetValue: tv, Message: msg, FixHint: "Resolve conflicting relation changes and rebase the branch."}
		}
		if item.live {
			if baseRow == nil && tgtRow != nil && !relationRowsEqual(&src, tgtRow) {
				conflicts = append(conflicts, mkRelConflict(nil, maskRelationWitness(&src), maskRelationWitness(tgtRow), "Both branches created the same relation_id with different values."))
			} else if baseRow != nil && tgtRow == nil && !relationRowsEqual(&src, baseRow) {
				conflicts = append(conflicts, mkRelConflict(maskRelationWitness(baseRow), maskRelationWitness(&src), nil, "Target deleted relation modified by source."))
			} else if baseRow != nil && tgtRow != nil {
				srcCh := !relationRowsEqual(&src, baseRow)
				tgtCh := !relationRowsEqual(tgtRow, baseRow)
				if srcCh && tgtCh && !relationRowsEqual(&src, tgtRow) {
					conflicts = append(conflicts, mkRelConflict(maskRelationWitness(baseRow), maskRelationWitness(&src), maskRelationWitness(tgtRow), "Both branches modified the same relation differently."))
				}
			}
		} else {
			if baseRow != nil && tgtRow != nil && !relationRowsEqual(tgtRow, baseRow) {
				conflicts = append(conflicts, mkRelConflict(maskRelationWitness(baseRow), nil, maskRelationWitness(tgtRow), "Source deleted relation modified by target."))
			}
		}
	}
	return conflicts, nil
}

func upsertManagedFieldsTx(ctx context.Context, tx pgx.Tx, entities []EntityMutation, kindTables map[string]KindTableRecord, principalID string, newSnapSeq int64, nowUTC time.Time) error {
	fieldIDs := make(map[string]map[string]int16, len(kindTables))
	for kindID, rec := range kindTables {
		fieldIDs[kindID] = assignAppendOnlyFieldIDs(kindID, rec.FieldIDs, rec.SpecColumns, rec.ObsColumns)
	}
	for _, ent := range entities {
		for f := range ent.Fields {
			if ent.Op != "delete" {
				if err := execTx(ctx, tx, `INSERT INTO managed_fields (entity_id,plane,field_id,principal_id,snapshot_seq,updated_at) VALUES ($1::uuid,$2,$3,$4,$5,$6) ON CONFLICT (entity_id,plane,field_id) DO UPDATE SET principal_id=EXCLUDED.principal_id,snapshot_seq=EXCLUDED.snapshot_seq,updated_at=EXCLUDED.updated_at`, ent.EntityID, map[bool]int16{true: 2, false: 1}[ent.Plane == "observed"], fieldIDs[ent.KindID][f], principalID, newSnapSeq, nowUTC); err != nil {
					return fmt.Errorf("upsert managed_fields: %w", err)
				}
			}
		}
	}
	return nil
}

func changedPlanes(entities []EntityMutation, edges []DAGEdgeWrite, rels []RelationEdge) (i, o bool) {
	for _, ent := range entities {
		i, o = i || ent.Plane != "observed", o || ent.Plane == "observed"
	}
	for _, r := range rels {
		i, o = i || r.Plane != "observed", o || r.Plane == "observed"
	}
	return i || len(edges) > 0, o
}

func uniqueEntityKeys(entities []EntityMutation) (out []entityKey) {
	seen := map[entityKey]bool{}
	for _, ent := range entities {
		if k := (entityKey{ent.KindID, ent.EntityID}); !seen[k] {
			seen[k], out = true, append(out, k)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].kindID+out[i].entityID < out[j].kindID+out[j].entityID })
	return out
}

func finalizeMergeTx(ctx context.Context, tx pgx.Tx, req MergeRequest, target BranchRecord, newSnapSeq int64, changedI, changedO bool, entities []EntityMutation, edges []DAGEdgeWrite, rels []RelationEdge, provDelta intendedDelta, driftIDs []string, nowUTC time.Time) (MergeResult, error) {
	planes := make([]string, 0, 2)
	if changedI {
		planes = append(planes, "intended")
	}
	if changedO {
		planes = append(planes, "observed")
	}
	commitPlane := "intended"
	if len(planes) == 1 {
		commitPlane = planes[0]
	} else if len(planes) > 1 {
		commitPlane = "mixed_merge"
	}
	provUUID, pErr := newUUIDv7String()
	eventUUID, eErr := newUUIDv7String()
	provID, snapID, masked := "prov_"+provUUID, fmt.Sprintf("%d@%d", target.BranchID, newSnapSeq), make([]map[string]any, 0, len(entities))
	for _, ent := range entities {
		mf := make(map[string]any, len(ent.Fields))
		for k, v := range ent.Fields {
			mf[k] = walkValue(maskSecretValue(ent.KindID, k, v, req.SecretFields), false)
		}
		masked = append(masked, map[string]any{"op": ent.Op, "kind_id": ent.KindID, "entity_id": ent.EntityID, "plane": ent.Plane, "fields": mf})
	}
	maskedRels := make([]map[string]any, 0, len(rels))
	for _, r := range rels {
		maskedRels = append(maskedRels, map[string]any{"op": r.Op, "relation_id": r.RelationID, "relation_kind": r.RelationKind, "plane": r.Plane, "src_id": r.SrcID, "dst_id": r.DstID, "attrs": walkValue(r.Attrs, true)})
	}
	summaryJSON, mErr := json.Marshal(map[string]any{"snapshot_id": snapID, "provenance_id": provID, "commit_plane": commitPlane, "source_branch_id": req.SourceBranchID, "entity_count": len(entities), "edge_count": len(edges), "relation_count": len(rels), "partial_rejected": req.PartialRejected, "drift_ids": driftIDs, "changes": masked, "relations": maskedRels})
	digestRaw, _ := json.Marshal([]any{masked, maskedRels})
	diffSum := sha256.Sum256(digestRaw)
	var propID, capID, ratRef, revID *string
	if req.ProposalID != "" {
		propID = &req.ProposalID
	}
	if req.CapabilityID != "" {
		capID = &req.CapabilityID
	}
	if req.RationaleRef != "" {
		ratRef = &req.RationaleRef
	}
	if req.RevertsProvenanceID != "" {
		revID = &req.RevertsProvenanceID
	}
	var polDigest []byte
	if len(req.PolicyEvalDigest) > 0 {
		polDigest = req.PolicyEvalDigest
	}
	if err := firstErr(pErr, eErr, mErr,
		execTx(ctx, tx, `INSERT INTO snapshots (branch_id,snapshot_seq,parent_snapshot_seq,schema_bundle_id,commit_plane,provenance_id) VALUES ($1,$2,$3,$4,$5,$6)`, target.BranchID, newSnapSeq, target.LastSnapshotSeq, target.PinnedSchemaBundleID, commitPlane, provID),
		execTx(ctx, tx, `INSERT INTO provenance_records (provenance_id,proposal_id,branch_id,snapshot_seq,parent_snapshot_seq,principal_id,principal_type,capability_id,schema_bundle_id,causal_request_id,diff_digest,diff_summary,policy_eval_digest,rationale_ref,reverts_provenance_id,committed_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12::jsonb,$13,$14,$15,$16)`, provID, propID, target.BranchID, newSnapSeq, target.LastSnapshotSeq, req.PrincipalID, req.PrincipalType, capID, target.PinnedSchemaBundleID, req.CausalRequestID, diffSum[:], summaryJSON, polDigest, ratRef, revID, nowUTC),
		insertIntendedDeltaTx(ctx, tx, provID, provDelta),
	); err != nil {
		return MergeResult{}, err
	}
	outboxSeq, err := nextOutboxSeqAndNotifyTx(ctx, tx, target.BranchID)
	if err != nil {
		return MergeResult{}, err
	}
	evType := map[bool]string{true: "branch.merged", false: "mutation.committed"}[req.SourceBranchID > 0]
	if _, err := tx.Exec(ctx, `INSERT INTO outbox_events (`+outboxCols+`) VALUES ($1::date,$2::bigint,$3,0,$4,$5::uuid,$6,$7,$8,$9,$10,$11::uuid[],$12::jsonb,$13)`,
		nowUTC.Format("2006-01-02"), target.BranchID, newSnapSeq, outboxSeq, eventUUID, evType, target.PinnedSchemaBundleID, req.PrincipalID, req.CausalRequestID, planes, uniqueEntityAndRelRefs(entities, rels), summaryJSON, nowUTC); err != nil {
		return MergeResult{}, err
	}
	return MergeResult{HTTPStatus: map[bool]int{true: 207, false: 200}[req.PartialRejected > 0], BranchID: target.BranchID, SnapshotSeq: newSnapSeq, SnapshotID: snapID, ProvenanceID: provID, OutboxSeq: outboxSeq, DriftIDs: driftIDs}, nil
}
