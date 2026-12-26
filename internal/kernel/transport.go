package kernel

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	defaultNBHops, maxNBHopsCeiling    = 2, 4
	defaultNBEntities, maxNBEntities   = 50, 200
	defaultNBRelations, maxNBRelations = 100, 500
)

// BranchDiffReport describes the computed delta and conflicts between source and target branches.
type BranchDiffReport struct {
	SourceBranchID, TargetBranchID                        int64
	BaseSnapshotSeq, SourceSnapshotSeq, TargetSnapshotSeq int64
	Mutations                                             []EntityMutation
	DAGEdges                                              []DAGEdgeWrite
	Conflicts                                             []MergeConflict
}

// NeighborhoodQuery configures a bounded overlay-aware graph traversal from seed entity IDs.
type NeighborhoodQuery struct {
	BranchID, SnapshotSeq              int64
	SeedIDs, RelationKinds             []string
	Plane, Cursor                      string
	MaxHops, MaxEntities, MaxRelations int
}

// NeighborhoodPage holds hydrated entities, relations, and truncation/cursor metadata.
type NeighborhoodPage struct {
	BranchID, SnapshotSeq  int64
	Entities               []EntityView
	Relations              []RelationEdge
	Truncated, Paginatable bool
	FrontierTruncatedIDs   []string
	NextCursor             string
}

// RelationEdge represents a typed directed relation between two entities on one plane.
type RelationEdge struct {
	Op, RelationID, NamespaceID, RelationKind, Plane, SrcID, DstID string
	Attrs                                                          map[string]any
}

// ProvenanceRecord holds one committed snapshot audit record from provenance_records.
type ProvenanceRecord struct {
	ProvenanceID, ProposalID, PrincipalID, ActorID, PrincipalType, CapabilityID string
	SchemaBundleID, CausalRequestID, RationaleRef, RevertsProvenanceID          string
	BranchID, SnapshotSeq                                                       int64
	ParentSnapshotSeq                                                           *int64
	DiffDigest, PolicyEvalDigest, PrevProvenanceHash, EntryHash                 []byte
	DiffSummary                                                                 map[string]any
	CommittedAt                                                                 time.Time
}

// ConstraintBindingRecord represents one row from constraint_bindings.
type ConstraintBindingRecord struct {
	BindingID                                                                            int64
	PackID, TargetKind, ConstraintID, Primitive, Plane, DefinitionDigest, SchemaBundleID string
	ScopeFields, TargetFields                                                            []string
	Config                                                                               map[string]any
}

const provenanceCols = `provenance_id,proposal_id,branch_id,snapshot_seq,parent_snapshot_seq,principal_id,actor_id,principal_type,capability_id,schema_bundle_id,causal_request_id,diff_digest,diff_summary,policy_eval_digest,rationale_ref,reverts_provenance_id,prev_provenance_hash,entry_hash,committed_at`

// ListActiveKinds returns all active rows from schema_kind_registry ordered by kind_id ASC.
func (s *PGStore) ListActiveKinds(ctx context.Context) ([]KindTableRecord, error) {
	var out []KindTableRecord
	return out, s.retry0A000(ctx, func(rCtx context.Context) error {
		rows, err := s.pool.Query(rCtx, `SELECT `+kindRegistryCols+` FROM schema_kind_registry WHERE is_active=true ORDER BY kind_id ASC,storage_epoch DESC`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for out = make([]KindTableRecord, 0); rows.Next(); {
			rec, sErr := scanKindTableRecord(rows)
			if sErr != nil {
				return sErr
			}
			out = append(out, rec)
		}
		return rows.Err()
	})
}

// ListBranches returns all branches ordered by branch_id ASC.
func (s *PGStore) ListBranches(ctx context.Context) ([]BranchRecord, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+branchCols+` FROM branches ORDER BY branch_id ASC`)
	out, r := make([]BranchRecord, 0), BranchRecord{}
	if err == nil {
		_, err = pgx.ForEachRow(rows, []any{&r.BranchID, &r.Name, &r.ParentBranchID, &r.BaseSnapshotSeq, &r.PinnedSchemaBundleID, &r.Status, &r.PinState, &r.LastSnapshotSeq, &r.LastIntendedSeq, &r.LastObservedSeq, &r.HotPinExpiresAt}, func() error { out = append(out, r); return nil })
	}
	return out, err
}

// ListConstraintBindings returns constraint_bindings rows optionally filtered by bundle and target kind.
func (s *PGStore) ListConstraintBindings(ctx context.Context, schemaBundleID, targetKind string) ([]ConstraintBindingRecord, error) {
	var out []ConstraintBindingRecord
	return out, s.retry0A000(ctx, func(rCtx context.Context) error {
		rows, qErr := s.pool.Query(rCtx, `SELECT cb.binding_id,cb.pack_id,cb.target_kind,cb.constraint_id,cb.primitive,cb.plane,cb.scope_fields,cb.target_fields,cb.config_json,cb.definition_digest,cb.schema_bundle_id,COALESCE((SELECT pg_catalog.format_type(a.atttypid,a.atttypmod) FROM schema_kind_registry kr JOIN pg_catalog.pg_attribute a ON a.attrelid=to_regclass(pg_catalog.quote_ident(current_schema())||'.'||pg_catalog.quote_ident(kr.spec_table)) AND a.attname=cb.target_fields[1] AND NOT a.attisdropped WHERE kr.kind_id=cb.target_kind AND kr.is_active=true ORDER BY kr.storage_epoch DESC LIMIT 1),'') FROM constraint_bindings cb WHERE ($1='' OR cb.schema_bundle_id=$1) AND ($2='' OR cb.target_kind=$2) ORDER BY cb.binding_id ASC`, schemaBundleID, targetKind)
		if qErr != nil {
			return qErr
		}
		out = make([]ConstraintBindingRecord, 0)
		var r ConstraintBindingRecord
		var cfgRaw []byte
		var colType string
		_, qErr = pgx.ForEachRow(rows, []any{&r.BindingID, &r.PackID, &r.TargetKind, &r.ConstraintID, &r.Primitive, &r.Plane, &r.ScopeFields, &r.TargetFields, &cfgRaw, &r.DefinitionDigest, &r.SchemaBundleID, &colType}, func() error {
			rec := r
			rec.ScopeFields, rec.TargetFields = append([]string(nil), r.ScopeFields...), append([]string(nil), r.TargetFields...)
			if len(cfgRaw) > 0 {
				if uErr := json.Unmarshal(cfgRaw, &rec.Config); uErr != nil {
					return uErr
				}
			}
			if rec.Primitive == "range_non_overlap" && (colType == "int4range" || colType == "int8range" || colType == "tstzrange") {
				if rec.Config == nil {
					rec.Config = map[string]any{}
				}
				if _, ok := rec.Config["range_kind"]; !ok {
					rec.Config["range_kind"] = colType
				}
			}
			out = append(out, rec)
			return nil
		})
		return qErr
	})
}

// RebaseBranch advances an overlay branch onto current main when the 3-way merge delta has no conflicts.
func (s *PGStore) RebaseBranch(ctx context.Context, branchID int64, principalID string, tokenIssuedAt time.Time) (BranchRecord, error) {
	if branchID <= 0 {
		return BranchRecord{}, newCE("INVALID_REQUEST", "branch", 0, "", "", "branch_id must be > 0 to rebase", "Only overlay branches can be rebased onto main.")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return BranchRecord{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	mainBranch, branch, err := lockBranchesAscTx(ctx, tx, branchID, 0)
	if err != nil {
		return BranchRecord{}, err
	}
	if res, denied, rErr := checkRevokedPrincipalTx(ctx, tx, principalID, tokenIssuedAt); rErr != nil || denied {
		return BranchRecord{}, firstErr(rErr, newCE(res.ErrorCode, "auth", 0, "", "", res.Message, res.FixHint))
	}
	if isTerminalBranchStatus(branch.Status) {
		return BranchRecord{}, newCE("BRANCH_NOT_OPEN", "branch", 0, "", "", fmt.Sprintf("Branch %d status %q cannot be rebased.", branchID, branch.Status), "Open a new branch from current main.")
	}
	if _, _, _, _, conflicts, err := collectAndCheckMergeDeltaTx(ctx, tx, branch, mainBranch, nil); err != nil || len(conflicts) > 0 {
		return BranchRecord{}, firstErr(err, newCE("MERGE_CONFLICT", "rebase", 0, "", "", fmt.Sprintf("Rebase of branch %d produced %d conflict(s).", branchID, len(conflicts)), "Resolve conflicting fields or references before rebasing."))
	}
	changed := branch.BaseSnapshotSeq != mainBranch.LastSnapshotSeq || branch.PinnedSchemaBundleID != mainBranch.PinnedSchemaBundleID
	nextStatus := map[bool]string{true: "open", false: branch.Status}[branch.Status == "conflict_requires_rebase"]
	updated, err := scanBranchRecord(tx.QueryRow(ctx, `UPDATE branches SET base_snapshot_seq=$2,pinned_schema_bundle_id=$3,status=$4,pin_state='pinned',hot_pin_expires_at=$5 WHERE branch_id=$1 RETURNING `+branchCols, branchID, mainBranch.LastSnapshotSeq, mainBranch.PinnedSchemaBundleID, nextStatus, time.Now().UTC().Add(defaultHotPinTTL)))
	if err == nil && changed {
		err = execTx(ctx, tx, `UPDATE external_checks ec SET status='stale' FROM proposals p WHERE ec.proposal_id=p.proposal_id AND p.branch_id=$1 AND ec.status<>'stale'`, branchID)
	}
	return updated, firstErr(err, tx.Commit(ctx))
}
func (s *PGStore) AbortBranch(ctx context.Context, branchID int64, principalID string, tokenIssuedAt time.Time) (BranchRecord, error) {
	if branchID <= 0 {
		return BranchRecord{}, newCE("INVALID_REQUEST", "branch", 0, "", "", "branch_id must be > 0 to abort", "Only overlay branches can be aborted.")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return BranchRecord{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	b, err := scanBranchRecord(tx.QueryRow(ctx, `SELECT `+branchCols+` FROM branches WHERE branch_id=$1 FOR UPDATE`, branchID))
	if err != nil {
		return BranchRecord{}, err
	}
	if res, denied, rErr := checkRevokedPrincipalTx(ctx, tx, principalID, tokenIssuedAt); rErr != nil || denied {
		return BranchRecord{}, firstErr(rErr, newCE(res.ErrorCode, "auth", 0, "", "", res.Message, res.FixHint))
	}
	if b.Status != "open" && b.Status != "pending_human_approval" && b.Status != "conflict_requires_rebase" {
		return BranchRecord{}, newCE("BRANCH_NOT_OPEN", "branch", 0, "", "", fmt.Sprintf("Branch %d status %q cannot be aborted.", branchID, b.Status), "Only open, pending, or conflict branches can be aborted.")
	}
	b.Status, b.PinState, b.HotPinExpiresAt = "aborted", "released", nil
	return b, firstErr(execTx(ctx, tx, `UPDATE branches SET status='aborted',pin_state='released',hot_pin_expires_at=NULL WHERE branch_id=$1`, branchID), releaseBranchPoolLeasesTx(ctx, tx, branchID), tx.Commit(ctx))
}

// DiffBranch computes the redacted 3-way delta and conflicts between source and target branches.
func (s *PGStore) DiffBranch(ctx context.Context, sourceBranchID, targetBranchID int64, secretFields map[string][]string) (BranchDiffReport, error) {
	if sourceBranchID <= 0 || targetBranchID < 0 || sourceBranchID == targetBranchID {
		return BranchDiffReport{}, newCE("INVALID_REQUEST", "branch_diff", 0, "", "", fmt.Sprintf("invalid diff branches source=%d target=%d", sourceBranchID, targetBranchID), "Provide a positive source_branch_id distinct from target_branch_id.")
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return BranchDiffReport{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	source, se := scanBranchRecord(tx.QueryRow(ctx, `SELECT `+branchCols+` FROM branches WHERE branch_id=$1`, sourceBranchID))
	target, te := scanBranchRecord(tx.QueryRow(ctx, `SELECT `+branchCols+` FROM branches WHERE branch_id=$1`, targetBranchID))
	deltas, edges, _, _, conflicts, ce := collectAndCheckMergeDeltaTx(ctx, tx, source, target, secretFields)
	if err = firstErr(se, te, ce); err != nil {
		return BranchDiffReport{}, err
	}
	for i := range deltas {
		for k, v := range deltas[i].Fields {
			deltas[i].Fields[k] = maskSecretValue(deltas[i].KindID, k, v, secretFields)
		}
	}
	return BranchDiffReport{SourceBranchID: source.BranchID, TargetBranchID: target.BranchID, BaseSnapshotSeq: source.BaseSnapshotSeq, SourceSnapshotSeq: source.LastSnapshotSeq, TargetSnapshotSeq: target.LastSnapshotSeq, Mutations: deltas, DAGEdges: edges, Conflicts: conflicts}, nil
}

func stageRelationsAtSeqTx(ctx context.Context, tx pgx.Tx, b BranchRecord, newSnapSeq int64, norm []RelationEdge) error {
	for _, e := range norm {
		tag, cErr := tx.Exec(ctx, `UPDATE relations SET sys_range=int8range(lower(sys_range),$1,'[)') WHERE branch_id=$2 AND relation_id=$3::uuid AND upper_inf(sys_range) AND lower(sys_range)<$1`, newSnapSeq, b.BranchID, e.RelationID)
		if cErr != nil {
			return cErr
		}
		if e.Op == "delete" && b.BranchID > 0 && tag.RowsAffected() == 0 {
			// Copy main row with [0, newSnapSeq) so historical reads < newSnapSeq see it and >= newSnapSeq hide it.
			if err := execTx(ctx, tx, `INSERT INTO relations (branch_id,namespace_id,relation_id,relation_kind,plane,src_id,dst_id,attrs_json,sys_range) SELECT $1,namespace_id,relation_id,relation_kind,plane,src_id,dst_id,attrs_json,int8range(0,$4,'[)') FROM relations WHERE branch_id=0 AND relation_id=$2::uuid AND sys_range @> $3::bigint AND NOT EXISTS (SELECT 1 FROM relations WHERE branch_id=$1 AND relation_id=$2::uuid) LIMIT 1`, b.BranchID, e.RelationID, b.BaseSnapshotSeq, newSnapSeq); err != nil {
				return err
			}
		} else if e.Op != "delete" {
			attrs := map[bool]map[string]any{true: e.Attrs, false: {}}[e.Attrs != nil]
			rawAttrs, mErr := json.Marshal(attrs)
			if err := firstErr(mErr, execTx(ctx, tx, `INSERT INTO relations (branch_id,namespace_id,relation_id,relation_kind,plane,src_id,dst_id,attrs_json,sys_range) VALUES ($1,$2::uuid,$3::uuid,$4,$5,$6::uuid,$7::uuid,$8::jsonb,int8range($9,NULL,'[)'))`, b.BranchID, e.NamespaceID, e.RelationID, e.RelationKind, e.Plane, e.SrcID, e.DstID, rawAttrs, newSnapSeq)); err != nil {
				return err
			}
		}
	}
	return nil
}

// StageRelations applies relation create/update/delete edges atomically on branchID at a new snapshot seq.
func (s *PGStore) StageRelations(ctx context.Context, branchID int64, plane string, edges []RelationEdge) (int64, error) {
	norm, err := validateRelationEdges(branchID, plane, edges)
	if err != nil {
		return 0, err
	}
	norm = sortRelationEdges(norm)
	nowUTC := time.Now().UTC()
	if err = s.ensureTodayOutboxPartition(ctx, nowUTC); err != nil {
		return 0, err
	}
	var newSnapSeq int64
	err = s.retry0A000(ctx, func(ctx context.Context) error {
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
		b, err := scanBranchRecord(tx.QueryRow(ctx, `SELECT `+branchCols+` FROM branches WHERE branch_id=$1 FOR UPDATE`, branchID))
		if err != nil || isTerminalBranchStatus(b.Status) {
			return firstErr(err, newCE("BRANCH_NOT_OPEN", "branch", 0, "", "", fmt.Sprintf("Branch %d status %q rejects relation writes.", branchID, b.Status), "Open a new branch before staging relations."))
		}
		if len(norm) == 0 {
			newSnapSeq = b.LastSnapshotSeq
			return nil
		}
		newSnapSeq = b.LastSnapshotSeq + 1
		if err = stageRelationsAtSeqTx(ctx, tx, b, newSnapSeq, norm); err != nil {
			return err
		}
		nextI, nextO := map[bool]int64{true: newSnapSeq, false: b.LastIntendedSeq}[plane == "intended"], map[bool]int64{true: newSnapSeq, false: b.LastObservedSeq}[plane == "observed"]
		provUUID, pErr := newUUIDv7String()
		evUUID, eErr := newUUIDv7String()
		provID, snapID := "prov_"+provUUID, fmt.Sprintf("%d@%d", branchID, newSnapSeq)
		maskedRels := make([]map[string]any, len(norm))
		for i, r := range norm {
			maskedRels[i] = map[string]any{"op": r.Op, "relation_id": r.RelationID, "relation_kind": r.RelationKind, "plane": r.Plane, "src_id": r.SrcID, "dst_id": r.DstID, "attrs": walkValue(r.Attrs, true)}
		}
		summaryJSON, mErr := json.Marshal(map[string]any{"snapshot_id": snapID, "provenance_id": provID, "commit_plane": plane, "relation_count": len(norm)})
		digestRaw, _ := json.Marshal(maskedRels)
		diffSum := sha256.Sum256(digestRaw)
		outboxSeq, oErr := nextOutboxSeqAndNotifyTx(ctx, tx, branchID)
		parentSnap := b.LastSnapshotSeq
		if err = firstErr(pErr, eErr, mErr, oErr,
			execTx(ctx, tx, `UPDATE branches SET last_snapshot_seq=$1,last_intended_seq=$2,last_observed_seq=$3 WHERE branch_id=$4`, newSnapSeq, nextI, nextO, branchID),
			execTx(ctx, tx, `INSERT INTO snapshots (branch_id,snapshot_seq,parent_snapshot_seq,schema_bundle_id,commit_plane,provenance_id) VALUES ($1,$2,$3,$4,$5,$6)`, branchID, newSnapSeq, parentSnap, b.PinnedSchemaBundleID, plane, provID),
			insertProvenanceChainedTx(ctx, tx, provenanceInsert{
				provenanceID:      provID,
				branchID:          branchID,
				snapshotSeq:       newSnapSeq,
				parentSnapshotSeq: &parentSnap,
				principalID:       "system",
				principalType:     "system",
				schemaBundleID:    b.PinnedSchemaBundleID,
				causalRequestID:   "stage_relations",
				diffDigest:        diffSum[:],
				diffSummary:       summaryJSON,
				committedAt:       nowUTC,
			}),
			execTx(ctx, tx, `INSERT INTO outbox_events (`+outboxCols+`) VALUES ($1::date,$2::bigint,$3,0,$4,$5::uuid,'mutation.committed',$6,'system','stage_relations',$7,$8::uuid[],$9::jsonb,$10)`, nowUTC.Format("2006-01-02"), branchID, newSnapSeq, outboxSeq, evUUID, b.PinnedSchemaBundleID, []string{plane}, uniqueEntityAndRelRefs(nil, norm), summaryJSON, nowUTC),
		); err != nil {
			return err
		}
		if branchID > 0 {
			if err = execTx(ctx, tx, `UPDATE external_checks SET status='stale' WHERE proposal_id IN (SELECT proposal_id FROM proposals WHERE branch_id=$1) AND snapshot_id<>$2 AND status<>'stale'`, branchID, snapID); err != nil {
				return err
			}
		}
		return tx.Commit(ctx)
	})
	if err != nil {
		return 0, err
	}
	return newSnapSeq, nil
}

func validateRelationEdges(branchID int64, plane string, edges []RelationEdge) ([]RelationEdge, error) {
	if branchID < 0 || (plane != "intended" && plane != "observed") {
		return nil, newCE("INVALID_REQUEST", "relation", 0, "", "", fmt.Sprintf("invalid branch_id=%d or plane=%q", branchID, plane), "Use branch_id >= 0 and plane 'intended' or 'observed'.")
	}
	norm, seen := make([]RelationEdge, len(edges)), make(map[string]bool, len(edges))
	for i, e := range edges {
		if e.NamespaceID == "" {
			e.NamespaceID = defaultNamespaceID
		}
		if e.Plane == "" {
			e.Plane = plane
		}
		if (e.Op != "create" && e.Op != "update" && e.Op != "delete") || e.RelationKind == "" || e.Plane != plane || seen[e.RelationID] || validateUUIDs(e.RelationID, e.SrcID, e.DstID, e.NamespaceID) != nil {
			return nil, newCE("INVALID_REQUEST", "relation", 0, "", "", fmt.Sprintf("relation edge[%d] invalid op/plane/kind/uuid or duplicate", i), "Provide unique valid UUIDs, relation_kind, matching plane, and op create/update/delete.")
		}
		seen[e.RelationID], norm[i] = true, e
	}
	return norm, nil
}

// QueryNeighborhood executes a bounded overlay-aware graph traversal from SeedIDs.
func (s *PGStore) QueryNeighborhood(ctx context.Context, q NeighborhoodQuery) (NeighborhoodPage, error) {
	q, err := normalizeNeighborhoodQuery(q)
	if err != nil {
		return NeighborhoodPage{}, err
	}
	page := NeighborhoodPage{BranchID: q.BranchID, SnapshotSeq: q.SnapshotSeq, Entities: []EntityView{}, Relations: []RelationEdge{}, FrontierTruncatedIDs: []string{}, Paginatable: q.MaxHops == 1}
	if len(q.SeedIDs) == 0 {
		return page, nil
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return NeighborhoodPage{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	branch, err := scanBranchRecord(tx.QueryRow(ctx, `SELECT `+branchCols+` FROM branches WHERE branch_id=$1`, q.BranchID))
	if err != nil {
		return NeighborhoodPage{}, err
	}
	visited, truncSet, seenRel, frontier := map[string]bool{}, map[string]bool{}, map[string]bool{}, make([]string, 0, len(q.SeedIDs))
	visit := func(id string, next map[string]bool) bool {
		if visited[id] || len(visited) >= q.MaxEntities {
			if !visited[id] {
				page.Truncated, truncSet[id] = true, true
			}
			return false
		}
		visited[id] = true
		if next != nil {
			next[id] = true
		}
		return true
	}
	for _, sid := range q.SeedIDs {
		if visit(sid, nil) {
			frontier = append(frontier, sid)
		}
	}
	for hop := 1; hop <= q.MaxHops && len(frontier) > 0; hop++ {
		rels, rErr := fetchOverlayRelationsTx(ctx, tx, branch, q.SnapshotSeq, frontier, q.Plane, q.RelationKinds, q.Cursor, map[bool]int{true: q.MaxRelations + 1}[q.MaxHops == 1])
		if rErr != nil {
			return NeighborhoodPage{}, rErr
		}
		if q.MaxHops == 1 && len(rels) > q.MaxRelations {
			page.Truncated, rels, page.NextCursor = true, rels[:q.MaxRelations], rels[q.MaxRelations-1].RelationID
		}
		nextSet := map[string]bool{}
		for _, r := range rels {
			if seenRel[r.RelationID] {
				continue
			}
			if len(page.Relations) >= q.MaxRelations {
				page.Truncated = true
				for _, ep := range [2]string{r.SrcID, r.DstID} {
					if !visited[ep] {
						truncSet[ep] = true
					}
				}
				break
			}
			seenRel[r.RelationID], page.Relations = true, append(page.Relations, r)
			visit(r.SrcID, nextSet)
			visit(r.DstID, nextSet)
		}
		frontier = sortedKeys(nextSet)
		if len(page.Relations) >= q.MaxRelations && len(frontier) > 0 && hop < q.MaxHops {
			page.Truncated = true
			for _, id := range frontier {
				truncSet[id] = true
			}
			break
		}
	}
	page.FrontierTruncatedIDs = sortedKeys(truncSet)
	page.Entities, err = hydrateEntitiesTx(ctx, tx, branch, q.SnapshotSeq, visited)
	return page, err
}

func normalizeNeighborhoodQuery(q NeighborhoodQuery) (NeighborhoodQuery, error) {
	if q.BranchID < 0 || q.SnapshotSeq < 0 || (q.Plane != "" && q.Plane != "intended" && q.Plane != "observed") || q.MaxHops < 0 || q.MaxEntities < 0 || q.MaxRelations < 0 || q.MaxHops > maxNBHopsCeiling || q.MaxEntities > maxNBEntities || q.MaxRelations > maxNBRelations {
		return q, newCE("INVALID_REQUEST", "neighborhood", 0, "", "", fmt.Sprintf("invalid query or limits out of range (0..%d hops, 0..%d entities, 0..%d relations)", maxNBHopsCeiling, maxNBEntities, maxNBRelations), "Check branch_id, snapshot_seq, plane, and non-negative limits.")
	}
	for _, p := range [][2]any{{&q.MaxHops, defaultNBHops}, {&q.MaxEntities, defaultNBEntities}, {&q.MaxRelations, defaultNBRelations}} {
		if ptr := p[0].(*int); *ptr == 0 {
			*ptr = p[1].(int)
		}
	}
	if _, err := parseUUIDBytes(q.Cursor); q.Cursor != "" && (q.MaxHops != 1 || err != nil) {
		return q, newCE("CURSOR_INVALID", "neighborhood", 0, "", "", "cursor requires max_hops=1 and a valid UUID", "Set max_hops=1 or restart with an empty cursor.")
	}
	if err := validateUUIDs(q.SeedIDs...); err != nil {
		return q, newCE("INVALID_REQUEST", "neighborhood", 0, "", "", err.Error(), "Provide canonical UUIDs in seed_ids.")
	}
	q.SeedIDs = append([]string(nil), q.SeedIDs...)
	sort.Strings(q.SeedIDs)
	return q, nil
}

func fetchOverlayRelationsTx(ctx context.Context, tx pgx.Tx, branch BranchRecord, snapSeq int64, nodeIDs []string, plane string, kinds []string, cursor string, limit int) ([]RelationEdge, error) {
	if kinds == nil {
		kinds = []string{}
	}
	sql := `SELECT relation_id::text,namespace_id::text,relation_kind,plane,src_id::text,dst_id::text,attrs_json FROM relations WHERE branch_id=0 AND sys_range @> $1::bigint AND (src_id=ANY($2::uuid[]) OR dst_id=ANY($2::uuid[])) AND ($3='' OR plane=$3) AND (cardinality($4::text[])=0 OR relation_kind=ANY($4::text[])) AND ($5='' OR relation_id>$5::uuid) ORDER BY relation_id ASC`
	args := []any{snapSeq, nodeIDs, plane, kinds, cursor}
	if branch.BranchID > 0 {
		sql = `SELECT u.relation_id::text,u.namespace_id::text,u.relation_kind,u.plane,u.src_id::text,u.dst_id::text,u.attrs_json FROM (SELECT relation_id,namespace_id,relation_kind,plane,src_id,dst_id,attrs_json FROM relations WHERE branch_id=$1 AND sys_range @> $2::bigint AND (src_id=ANY($4::uuid[]) OR dst_id=ANY($4::uuid[])) AND ($5='' OR plane=$5) AND (cardinality($6::text[])=0 OR relation_kind=ANY($6::text[])) UNION ALL SELECT m.relation_id,m.namespace_id,m.relation_kind,m.plane,m.src_id,m.dst_id,m.attrs_json FROM relations m WHERE m.branch_id=0 AND m.sys_range @> $3::bigint AND (m.src_id=ANY($4::uuid[]) OR m.dst_id=ANY($4::uuid[])) AND ($5='' OR m.plane=$5) AND (cardinality($6::text[])=0 OR m.relation_kind=ANY($6::text[])) AND NOT EXISTS (SELECT 1 FROM relations rb WHERE rb.branch_id=$1 AND rb.relation_id=m.relation_id AND (rb.sys_range @> $2::bigint OR upper(rb.sys_range)<=$2::bigint))) u WHERE ($7='' OR u.relation_id>$7::uuid) ORDER BY u.relation_id ASC`
		args = []any{branch.BranchID, snapSeq, branch.BaseSnapshotSeq, nodeIDs, plane, kinds, cursor}
	}
	if limit > 0 {
		sql += fmt.Sprintf(" LIMIT %d", limit)
	}
	rows, err := tx.Query(ctx, sql, args...)
	out, e, raw := make([]RelationEdge, 0), RelationEdge{}, []byte(nil)
	if err == nil {
		_, err = pgx.ForEachRow(rows, []any{&e.RelationID, &e.NamespaceID, &e.RelationKind, &e.Plane, &e.SrcID, &e.DstID, &raw}, func() error {
			edge := e
			if len(raw) > 0 {
				_ = json.Unmarshal(raw, &edge.Attrs)
			}
			out = append(out, edge)
			return nil
		})
	}
	return out, err
}

func hydrateEntitiesTx(ctx context.Context, tx pgx.Tx, branch BranchRecord, snapSeq int64, visited map[string]bool) ([]EntityView, error) {
	ids, baseSeq := sortedKeys(visited), map[bool]int64{true: branch.BaseSnapshotSeq, false: snapSeq}[branch.BranchID > 0]
	type meta struct{ nsID, kindID, originRef string }
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (entity_id) entity_id::text,namespace_id::text,kind_id,COALESCE(template_origin_ref,'') FROM entity_index WHERE entity_id=ANY($2::uuid[]) AND ((branch_id=$1 AND sys_range @> $3::bigint) OR (branch_id=0 AND sys_range @> $4::bigint)) ORDER BY entity_id,branch_id DESC`, branch.BranchID, ids, snapSeq, baseSeq)
	metas, groups, synth, eid, ns, kid, originRef := make(map[string]meta, len(ids)), map[string][]string{}, []EntityMutation(nil), "", "", "", ""
	if err == nil {
		_, err = pgx.ForEachRow(rows, []any{&eid, &ns, &kid, &originRef}, func() error {
			metas[eid], groups[kid], synth = meta{ns, kid, originRef}, append(groups[kid], eid), append(synth, EntityMutation{KindID: kid})
			return nil
		})
	}
	tables, tErr := loadKindTablesTx(ctx, tx, synth)
	if err = firstErr(err, tErr); err != nil {
		return nil, err
	}
	intByK, obsByK := map[string]map[string]map[string]any{}, map[string]map[string]map[string]any{}
	for k, gIDs := range groups {
		ir, ie := batchReadPlaneRowsTx(ctx, tx, branch, snapSeq, k, gIDs, "intended", tables[k].SpecTable, tables[k].SpecColumns)
		or, oe := batchReadPlaneRowsTx(ctx, tx, branch, snapSeq, k, gIDs, "observed", tables[k].ObsTable, tables[k].ObsColumns)
		if err = firstErr(ie, oe); err != nil {
			return nil, err
		}
		intByK[k], obsByK[k] = ir, or
	}
	out := make([]EntityView, 0, len(metas))
	for _, id := range ids {
		if m, ok := metas[id]; ok && (intByK[m.kindID][id] != nil || obsByK[m.kindID][id] != nil) {
			out = append(out, EntityView{BranchID: branch.BranchID, NamespaceID: m.nsID, KindID: m.kindID, EntityID: id, TemplateOriginRef: m.originRef, SnapshotSeq: snapSeq, Intended: intByK[m.kindID][id], Observed: obsByK[m.kindID][id]})
		}
	}
	return out, nil
}

func scanProvenanceRow(row pgx.Row) (ProvenanceRecord, error) {
	var r ProvenanceRecord
	var propID, actorID, capID, ratRef, revID *string
	var summaryRaw []byte
	err := row.Scan(&r.ProvenanceID, &propID, &r.BranchID, &r.SnapshotSeq, &r.ParentSnapshotSeq, &r.PrincipalID, &actorID, &r.PrincipalType, &capID, &r.SchemaBundleID, &r.CausalRequestID, &r.DiffDigest, &summaryRaw, &r.PolicyEvalDigest, &ratRef, &revID, &r.PrevProvenanceHash, &r.EntryHash, &r.CommittedAt)
	if err != nil {
		return ProvenanceRecord{}, err
	}
	for _, p := range [][2]any{{propID, &r.ProposalID}, {actorID, &r.ActorID}, {capID, &r.CapabilityID}, {ratRef, &r.RationaleRef}, {revID, &r.RevertsProvenanceID}} {
		if sp := p[0].(*string); sp != nil {
			*p[1].(*string) = *sp
		}
	}
	if len(summaryRaw) > 0 {
		_ = json.Unmarshal(summaryRaw, &r.DiffSummary)
	}
	return r, nil
}

// GetProvenance fetches one provenance_records row by provenance_id.
func (s *PGStore) GetProvenance(ctx context.Context, provenanceID string) (ProvenanceRecord, bool, error) {
	r, err := scanProvenanceRow(s.pool.QueryRow(ctx, `SELECT `+provenanceCols+` FROM provenance_records WHERE provenance_id=$1`, provenanceID))
	if err != nil {
		return ProvenanceRecord{}, false, map[bool]error{true: nil, false: err}[errors.Is(err, pgx.ErrNoRows)]
	}
	return r, true, nil
}

// ListBranchProvenance lists committed provenance records for branchID ordered by snapshot_seq DESC.
func (s *PGStore) ListBranchProvenance(ctx context.Context, branchID int64, limit int) ([]ProvenanceRecord, error) {
	if branchID < 0 {
		return nil, newCE("INVALID_REQUEST", "provenance", 0, "", "", "branch_id must be >= 0", "Provide a non-negative branch_id.")
	}
	if limit <= 0 {
		limit = 25
	}
	var out []ProvenanceRecord
	return out, s.retry0A000(ctx, func(rCtx context.Context) error {
		rows, qErr := s.pool.Query(rCtx, `SELECT `+provenanceCols+` FROM provenance_records WHERE branch_id=$1 ORDER BY snapshot_seq DESC,committed_at DESC LIMIT $2`, branchID, min(limit, 50))
		if qErr != nil {
			return qErr
		}
		defer rows.Close()
		for out = make([]ProvenanceRecord, 0); rows.Next(); {
			rec, sErr := scanProvenanceRow(rows)
			if sErr != nil {
				return sErr
			}
			out = append(out, rec)
		}
		return rows.Err()
	})
}

// IsPrincipalRevoked reports whether principalID has a revocation covering issuedAt.
func (s *PGStore) IsPrincipalRevoked(ctx context.Context, principalID string, issuedAt time.Time) (bool, error) {
	var minIssuedAt time.Time
	err := s.pool.QueryRow(ctx, `SELECT min_issued_at FROM revoked_principals WHERE principal_id=$1`, principalID).Scan(&minIssuedAt)
	if principalID == "" || errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil && (issuedAt.IsZero() || !issuedAt.After(minIssuedAt)), err
}

// LoadManagedOwners returns map["entityID:plane:field"] -> principalID for the given entities.
func (s *PGStore) LoadManagedOwners(ctx context.Context, kindID string, entityIDs []string) (map[string]string, error) {
	out := map[string]string{}
	if len(entityIDs) == 0 {
		return out, nil
	}
	if err := validateUUIDs(entityIDs...); err != nil {
		return nil, newCE("INVALID_REQUEST", "managed_fields", 0, "", "", err.Error(), "Provide canonical UUIDs in entity_ids.")
	}
	tbl, err := s.ActiveKindTable(ctx, kindID)
	if err != nil {
		return nil, err
	}
	fids := tbl.FieldIDs
	if len(fids) == 0 {
		fids = assignAppendOnlyFieldIDs(tbl.KindID, nil, tbl.SpecColumns, tbl.ObsColumns)
	}
	byID := make(map[int16]string, len(fids))
	for name, fid := range fids {
		byID[fid] = name
	}
	rows, err := s.pool.Query(ctx, `SELECT entity_id::text,plane,field_id,principal_id FROM managed_fields WHERE entity_id=ANY($1::uuid[])`, entityIDs)
	var eid, owner string
	var plane, fid int16
	if err == nil {
		_, err = pgx.ForEachRow(rows, []any{&eid, &plane, &fid, &owner}, func() error {
			if name, ok := byID[fid]; ok {
				if plane&1 != 0 {
					out[eid+":intended:"+name] = owner
				}
				if plane&2 != 0 {
					out[eid+":observed:"+name] = owner
				}
			}
			return nil
		})
	}
	return out, err
}
func validateUUIDs(ids ...string) error {
	for _, id := range ids {
		if _, err := parseUUIDBytes(id); err != nil {
			return fmt.Errorf("invalid UUID %q: %w", id, err)
		}
	}
	return nil
}
func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
