package kernel

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// MarrowLocalOwnerSentinel marks fields whose authority has been cut over from an external reconciler to Marrow operators.
const MarrowLocalOwnerSentinel = "@marrow"

const maxCutoverOutboxSampleIDs = 64

// OwnershipCutoverRequest defines an atomic brownfield managed_fields authority handoff on main.
type OwnershipCutoverRequest struct {
	NamespaceID     string
	KindID          string
	EntityIDs       []string
	EqualsFilters   map[string]any
	Fields          []string
	Plane           string // defaults to "intended"
	FromPrincipalID string // required, e.g. "rcn_netbox"
	ToPrincipalID   string // defaults to "@marrow" when Mode == "" or "transfer"
	Mode            string // "transfer" (default) or "release"
	PrincipalID     string // acting human/system operator
	PrincipalType   string
	CapabilityID    string
	TokenIssuedAt   time.Time
	CausalRequestID string
	IdempotencyKey  string
	RationaleRef    string
}

// OwnershipCutoverResult reports the committed main snapshot and lock counts modified by CutoverManagedFields.
type OwnershipCutoverResult struct {
	HTTPStatus       int
	ErrorCode        string
	Message          string
	FixHint          string
	Replayed         bool
	Mode             string
	KindID           string
	FromPrincipalID  string
	ToPrincipalID    string
	AffectedEntities int
	AffectedFields   int
	SnapshotSeq      int64
	SnapshotID       string
	ProvenanceID     string
	OutboxSeq        *int64
}

type normCutoverReq struct {
	nsID          string
	kindID        string
	entityIDs     []string
	equalsFilters map[string]any
	fields        []string
	plane         string
	planeMask     int16
	fromPrincipal string
	toPrincipal   string
	mode          string
	principalID   string
	principalType string
	capabilityID  string
	tokenIssuedAt time.Time
	causalReqID   string
	idemKey       string
	rationaleRef  string
}

type lockedManagedFieldRow struct {
	entityID  string
	plane     int16
	fieldID   int16
	snapSeq   int64
	updatedAt time.Time
}

func cutoverErrRes(status int, code, msg, hint string) OwnershipCutoverResult {
	return OwnershipCutoverResult{HTTPStatus: status, ErrorCode: code, Message: msg, FixHint: hint}
}

func normalizeCutoverRequest(req OwnershipCutoverRequest) (normCutoverReq, OwnershipCutoverResult, bool) {
	pType := strings.TrimSpace(req.PrincipalType)
	if pType == "agent" || pType == "reconciler" {
		return normCutoverReq{}, cutoverErrRes(403, "DIRECT_MAIN_WRITE_FORBIDDEN", "Agent and reconciler principals cannot modify main ownership directly.", "Execute ownership cutover as an authorized human or system operator."), false
	}
	pID := strings.TrimSpace(req.PrincipalID)
	if pID == "" {
		pID = "system"
	}
	if pType == "" {
		pType = "system"
	}
	if pType != "human" && pType != "system" {
		return normCutoverReq{}, cutoverErrRes(400, "INVALID_REQUEST", fmt.Sprintf("Unsupported principal_type %q.", pType), "Specify principal_type 'human' or 'system'."), false
	}
	if len(req.IdempotencyKey) > 256 || len(req.RationaleRef) > maxRationaleRefBytes {
		return normCutoverReq{}, cutoverErrRes(400, "INVALID_REQUEST", "idempotency_key or rationale_ref exceeds byte limits.", "Keep idempotency_key <= 256 bytes and rationale_ref <= 512 bytes."), false
	}
	nsID := strings.ToLower(strings.TrimSpace(req.NamespaceID))
	if nsID == "" {
		nsID = defaultNamespaceID
	}
	if _, err := parseUUIDBytes(nsID); err != nil {
		return normCutoverReq{}, cutoverErrRes(400, "INVALID_REQUEST", fmt.Sprintf("Invalid namespace_id %q.", req.NamespaceID), "Provide a canonical UUID for namespace_id."), false
	}
	kindID := strings.TrimSpace(req.KindID)
	fromPrincipal := strings.TrimSpace(req.FromPrincipalID)
	if kindID == "" || fromPrincipal == "" {
		return normCutoverReq{}, cutoverErrRes(400, "INVALID_REQUEST", "kind_id and from_principal_id are required.", "Provide non-empty kind_id and from_principal_id."), false
	}
	plane := strings.TrimSpace(req.Plane)
	if plane == "" {
		plane = "intended"
	}
	if plane != "intended" && plane != "observed" {
		return normCutoverReq{}, cutoverErrRes(400, "INVALID_REQUEST", fmt.Sprintf("Invalid plane %q.", plane), "Use plane 'intended' or 'observed'."), false
	}
	planeMask := int16(1)
	if plane == "observed" {
		planeMask = 2
	}
	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = "transfer"
	}
	if mode != "transfer" && mode != "release" {
		return normCutoverReq{}, cutoverErrRes(400, "INVALID_REQUEST", fmt.Sprintf("Invalid cutover mode %q.", mode), "Use mode 'transfer' or 'release'."), false
	}
	toPrincipal := strings.TrimSpace(req.ToPrincipalID)
	if mode == "transfer" {
		if toPrincipal == "" {
			toPrincipal = MarrowLocalOwnerSentinel
		}
		if toPrincipal == fromPrincipal {
			return normCutoverReq{}, cutoverErrRes(400, "INVALID_REQUEST", "to_principal_id must differ from from_principal_id.", "Specify a distinct target owner or use mode 'release'."), false
		}
	} else {
		toPrincipal = ""
	}
	seenIDs := make(map[string]bool, len(req.EntityIDs))
	entityIDs := make([]string, 0, len(req.EntityIDs))
	for _, raw := range req.EntityIDs {
		eid := strings.ToLower(strings.TrimSpace(raw))
		if _, err := parseUUIDBytes(eid); err != nil {
			return normCutoverReq{}, cutoverErrRes(400, "INVALID_REQUEST", fmt.Sprintf("Invalid entity_id %q.", raw), "Provide canonical UUIDs in entity_ids."), false
		}
		if !seenIDs[eid] {
			seenIDs[eid] = true
			entityIDs = append(entityIDs, eid)
		}
	}
	sort.Strings(entityIDs)

	seenFields := make(map[string]bool, len(req.Fields))
	fields := make([]string, 0, len(req.Fields))
	for _, raw := range req.Fields {
		f := strings.TrimSpace(raw)
		if f == "" {
			return normCutoverReq{}, cutoverErrRes(400, "INVALID_REQUEST", "Field names in fields must not be empty.", "Remove blank entries from fields."), false
		}
		if !seenFields[f] {
			seenFields[f] = true
			fields = append(fields, f)
		}
	}
	sort.Strings(fields)

	var eqFilters map[string]any
	if len(req.EqualsFilters) > 0 {
		eqFilters = make(map[string]any, len(req.EqualsFilters))
		for k, v := range req.EqualsFilters {
			ck := strings.TrimSpace(k)
			if ck == "" {
				return normCutoverReq{}, cutoverErrRes(400, "INVALID_REQUEST", "Filter key in equals_filters must not be empty.", "Provide non-empty field names in equals_filters."), false
			}
			eqFilters[ck] = v
		}
	}

	return normCutoverReq{
		nsID:          nsID,
		kindID:        kindID,
		entityIDs:     entityIDs,
		equalsFilters: eqFilters,
		fields:        fields,
		plane:         plane,
		planeMask:     planeMask,
		fromPrincipal: fromPrincipal,
		toPrincipal:   toPrincipal,
		mode:          mode,
		principalID:   pID,
		principalType: pType,
		capabilityID:  strings.TrimSpace(req.CapabilityID),
		tokenIssuedAt: req.TokenIssuedAt,
		causalReqID:   strings.TrimSpace(req.CausalRequestID),
		idemKey:       strings.TrimSpace(req.IdempotencyKey),
		rationaleRef:  strings.TrimSpace(req.RationaleRef),
	}, OwnershipCutoverResult{}, true
}

func computeCutoverDigest(n normCutoverReq) []byte {
	type kv struct {
		K string `json:"k"`
		V any    `json:"v"`
	}
	eq := make([]kv, 0, len(n.equalsFilters))
	for k, v := range n.equalsFilters {
		eq = append(eq, kv{K: k, V: walkValue(v, false)})
	}
	sort.Slice(eq, func(i, j int) bool { return eq[i].K < eq[j].K })
	raw, _ := json.Marshal([]any{
		n.nsID,
		n.kindID,
		n.entityIDs,
		eq,
		n.fields,
		n.plane,
		n.fromPrincipal,
		n.toPrincipal,
		n.mode,
	})
	sum := sha256.Sum256(raw)
	return sum[:]
}

// CutoverManagedFields transfers or releases managed_fields authority on main atomically.
func (s *PGStore) CutoverManagedFields(ctx context.Context, req OwnershipCutoverRequest) (OwnershipCutoverResult, error) {
	n, invalidRes, ok := normalizeCutoverRequest(req)
	if !ok {
		return invalidRes, nil
	}
	nowUTC := time.Now().UTC()
	if err := s.ensureTodayOutboxPartition(ctx, nowUTC); err != nil {
		return OwnershipCutoverResult{}, err
	}
	var reqDigest []byte
	if n.idemKey != "" {
		reqDigest = computeCutoverDigest(n)
	}
	var res OwnershipCutoverResult
	err := s.retry0A000(ctx, func(ctx context.Context) error {
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

		mainBranch, _, err := lockBranchesAscTx(ctx, tx, 0, 0)
		if err != nil {
			return err
		}
		if r, denied, err := checkRevokedPrincipalTx(ctx, tx, n.principalID, n.tokenIssuedAt); err != nil || denied {
			res = cutoverErrRes(r.HTTPStatus, r.ErrorCode, r.Message, r.FixHint)
			return err
		}
		if n.idemKey != "" {
			if cached, hit, err := checkCutoverIdempotencyTx(ctx, tx, n.principalID, n.idemKey, reqDigest, nowUTC); err != nil || hit {
				res = cached
				return err
			}
		}

		tbl, err := scanKindTableRecord(tx.QueryRow(ctx, `SELECT `+kindRegistryCols+` FROM schema_kind_registry WHERE kind_id=$1 AND is_active=true ORDER BY storage_epoch DESC LIMIT 1`, n.kindID))
		if errors.Is(err, pgx.ErrNoRows) {
			res = cutoverErrRes(404, "NOT_FOUND", fmt.Sprintf("Active schema kind %q was not found.", n.kindID), "Verify kind_id against active registered schema kinds.")
			return nil
		}
		if err != nil {
			return err
		}

		targetFieldIDs, fieldRes, fieldsOK := resolveCutoverFieldIDs(tbl, n.fields)
		if !fieldsOK {
			res = fieldRes
			return nil
		}

		matchedIDs, err := resolveCutoverEntityIDsTx(ctx, tx, mainBranch, tbl, n)
		if err != nil {
			return err
		}

		newSnapSeq := mainBranch.LastSnapshotSeq + 1
		affectedIDs, affectedFields, err := applyManagedFieldsCutoverTx(ctx, tx, n, matchedIDs, targetFieldIDs, newSnapSeq, nowUTC)
		if err != nil {
			return err
		}

		if affectedFields == 0 {
			out := OwnershipCutoverResult{
				HTTPStatus:      200,
				Mode:            n.mode,
				KindID:          n.kindID,
				FromPrincipalID: n.fromPrincipal,
				ToPrincipalID:   n.toPrincipal,
				SnapshotSeq:     mainBranch.LastSnapshotSeq,
				SnapshotID:      fmt.Sprintf("0@%d", mainBranch.LastSnapshotSeq),
			}
			if n.idemKey != "" {
				if err := storeCutoverIdempotencyTx(ctx, tx, n.principalID, n.idemKey, reqDigest, out, nowUTC); err != nil {
					return err
				}
			}
			if err := tx.Commit(ctx); err != nil {
				return err
			}
			res = out
			return nil
		}

		out, err := finalizeCutoverAuditTx(ctx, tx, mainBranch, n, newSnapSeq, affectedIDs, affectedFields, nowUTC)
		if err != nil {
			return err
		}
		if n.idemKey != "" {
			if err := storeCutoverIdempotencyTx(ctx, tx, n.principalID, n.idemKey, reqDigest, out, nowUTC); err != nil {
				return err
			}
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		res = out
		return nil
	})
	if err != nil {
		return OwnershipCutoverResult{}, err
	}
	return res, nil
}

func checkCutoverIdempotencyTx(ctx context.Context, tx pgx.Tx, principalID, key string, digest []byte, nowUTC time.Time) (OwnershipCutoverResult, bool, error) {
	var storedDigest, receiptRaw []byte
	var expiresAt time.Time
	err := tx.QueryRow(ctx, `SELECT request_digest,cached_receipt,expires_at FROM idempotency_keys WHERE principal_id=$1 AND branch_id=0 AND idempotency_key=$2`, principalID, key).Scan(&storedDigest, &receiptRaw, &expiresAt)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !expiresAt.After(nowUTC)) {
		return OwnershipCutoverResult{}, false, nil
	}
	if err != nil {
		return OwnershipCutoverResult{}, false, err
	}
	if len(storedDigest) != len(digest) || subtle.ConstantTimeCompare(storedDigest, digest) != 1 {
		return cutoverErrRes(409, "IDEMPOTENCY_KEY_REUSED", "Idempotency key was already used with a different request digest.", "Generate a fresh idempotency key for distinct cutover payloads."), true, nil
	}
	var cached OwnershipCutoverResult
	if err := json.Unmarshal(receiptRaw, &cached); err != nil {
		return OwnershipCutoverResult{}, false, err
	}
	cached.Replayed = true
	return cached, true, nil
}

func storeCutoverIdempotencyTx(ctx context.Context, tx pgx.Tx, principalID, key string, digest []byte, res OwnershipCutoverResult, nowUTC time.Time) error {
	raw, err := json.Marshal(res)
	if err != nil {
		return err
	}
	return execTx(ctx, tx, `INSERT INTO idempotency_keys (principal_id,branch_id,idempotency_key,request_digest,http_status,cached_receipt,snapshot_seq,expires_at) VALUES ($1,0,$2,$3,$4,$5::jsonb,$6,$7) ON CONFLICT (principal_id,branch_id,idempotency_key) DO UPDATE SET request_digest=EXCLUDED.request_digest,http_status=EXCLUDED.http_status,cached_receipt=EXCLUDED.cached_receipt,snapshot_seq=EXCLUDED.snapshot_seq,expires_at=EXCLUDED.expires_at WHERE idempotency_keys.expires_at<=$8`,
		principalID, key, digest, res.HTTPStatus, raw, res.SnapshotSeq, nowUTC.Add(idempotencyTTL), nowUTC)
}

func resolveCutoverFieldIDs(tbl KindTableRecord, fields []string) ([]int16, OwnershipCutoverResult, bool) {
	fids := assignAppendOnlyFieldIDs(tbl.KindID, tbl.FieldIDs, tbl.SpecColumns, tbl.ObsColumns)
	if len(fields) > 0 {
		out := make([]int16, 0, len(fields))
		for _, f := range fields {
			fid, ok := fids[f]
			if !ok {
				return nil, cutoverErrRes(400, "INVALID_REQUEST", fmt.Sprintf("Field %q does not exist on schema kind %q.", f, tbl.KindID), "Specify field names declared on the active schema kind."), false
			}
			out = append(out, fid)
		}
		slices.Sort(out)
		return out, OwnershipCutoverResult{}, true
	}
	out := make([]int16, 0, len(fids))
	for _, fid := range fids {
		out = append(out, fid)
	}
	slices.Sort(out)
	return out, OwnershipCutoverResult{}, true
}

func resolveCutoverEntityIDsTx(ctx context.Context, tx pgx.Tx, mainBranch BranchRecord, tbl KindTableRecord, n normCutoverReq) ([]string, error) {
	var rows pgx.Rows
	var err error
	if len(n.entityIDs) > 0 {
		rows, err = tx.Query(ctx, `SELECT entity_id::text, COALESCE(template_origin_ref, '') FROM entity_index WHERE branch_id=0 AND namespace_id=$1::uuid AND kind_id=$2 AND upper_inf(sys_range) AND entity_id=ANY($3::uuid[]) ORDER BY entity_id ASC`, n.nsID, n.kindID, n.entityIDs)
	} else {
		rows, err = tx.Query(ctx, `SELECT entity_id::text, COALESCE(template_origin_ref, '') FROM entity_index WHERE branch_id=0 AND namespace_id=$1::uuid AND kind_id=$2 AND upper_inf(sys_range) ORDER BY entity_id ASC`, n.nsID, n.kindID)
	}
	if err != nil {
		return nil, err
	}
	var cands []overlayCand
	var c overlayCand
	if _, err := pgx.ForEachRow(rows, []any{&c.entityID, &c.templateOriginRef}, func() error {
		cands = append(cands, c)
		return nil
	}); err != nil || len(cands) == 0 {
		return nil, err
	}

	candIDs := make([]string, len(cands))
	for i := range cands {
		candIDs[i] = cands[i].entityID
	}
	if len(n.equalsFilters) == 0 {
		return candIDs, nil
	}

	intendedRows, err := batchReadPlaneRowsTx(ctx, tx, mainBranch, mainBranch.LastSnapshotSeq, n.kindID, candIDs, "intended", tbl.SpecTable, tbl.SpecColumns)
	if err != nil {
		return nil, err
	}
	observedRows, err := batchReadPlaneRowsTx(ctx, tx, mainBranch, mainBranch.LastSnapshotSeq, n.kindID, candIDs, "observed", tbl.ObsTable, tbl.ObsColumns)
	if err != nil {
		return nil, err
	}

	matched := make([]string, 0, len(cands))
	for _, cand := range cands {
		primary, secondary := intendedRows[cand.entityID], observedRows[cand.entityID]
		if n.plane == "observed" {
			primary, secondary = observedRows[cand.entityID], intendedRows[cand.entityID]
		}
		if (primary != nil || secondary != nil) && matchesEqualsFilters(n.equalsFilters, cand.templateOriginRef, primary, secondary) {
			matched = append(matched, cand.entityID)
		}
	}
	return matched, nil
}

func applyManagedFieldsCutoverTx(ctx context.Context, tx pgx.Tx, n normCutoverReq, matchedIDs []string, fieldIDs []int16, newSnapSeq int64, nowUTC time.Time) ([]string, int, error) {
	if len(matchedIDs) == 0 || len(fieldIDs) == 0 {
		return nil, 0, nil
	}
	rows, err := tx.Query(ctx, `SELECT entity_id::text, plane, field_id, snapshot_seq, updated_at FROM managed_fields WHERE entity_id=ANY($1::uuid[]) AND (plane & $2)<>0 AND field_id=ANY($3::smallint[]) AND principal_id=$4 ORDER BY entity_id ASC, field_id ASC, plane ASC FOR UPDATE`,
		matchedIDs, n.planeMask, fieldIDs, n.fromPrincipal)
	if err != nil {
		return nil, 0, err
	}
	type efKey struct {
		eid string
		fid int16
	}
	seenEnt := make(map[string]bool)
	seenPair := make(map[efKey]bool)
	var affectedIDs []string
	var splitRows []lockedManagedFieldRow
	hasExactRows := false
	var cur lockedManagedFieldRow
	if _, err := pgx.ForEachRow(rows, []any{&cur.entityID, &cur.plane, &cur.fieldID, &cur.snapSeq, &cur.updatedAt}, func() error {
		if !seenEnt[cur.entityID] {
			seenEnt[cur.entityID] = true
			affectedIDs = append(affectedIDs, cur.entityID)
		}
		seenPair[efKey{cur.entityID, cur.fieldID}] = true
		if cur.plane != n.planeMask {
			splitRows = append(splitRows, cur)
		} else {
			hasExactRows = true
		}
		return nil
	}); err != nil {
		return nil, 0, err
	}
	if len(seenPair) == 0 {
		return nil, 0, nil
	}

	if hasExactRows {
		if n.mode == "transfer" {
			if err := execTx(ctx, tx, `UPDATE managed_fields SET principal_id=$1, snapshot_seq=$2, updated_at=$3 WHERE entity_id=ANY($4::uuid[]) AND plane=$5 AND field_id=ANY($6::smallint[]) AND principal_id=$7`,
				n.toPrincipal, newSnapSeq, nowUTC, matchedIDs, n.planeMask, fieldIDs, n.fromPrincipal); err != nil {
				return nil, 0, err
			}
		} else {
			if err := execTx(ctx, tx, `DELETE FROM managed_fields WHERE entity_id=ANY($1::uuid[]) AND plane=$2 AND field_id=ANY($3::smallint[]) AND principal_id=$4`,
				matchedIDs, n.planeMask, fieldIDs, n.fromPrincipal); err != nil {
				return nil, 0, err
			}
		}
	}

	for _, sr := range splitRows {
		if err := execTx(ctx, tx, `DELETE FROM managed_fields WHERE entity_id=$1::uuid AND plane=$2 AND field_id=$3 AND principal_id=$4`,
			sr.entityID, sr.plane, sr.fieldID, n.fromPrincipal); err != nil {
			return nil, 0, err
		}
		if rem := sr.plane &^ n.planeMask; rem != 0 {
			if err := execTx(ctx, tx, `INSERT INTO managed_fields (entity_id,plane,field_id,principal_id,snapshot_seq,updated_at) VALUES ($1::uuid,$2,$3,$4,$5,$6) ON CONFLICT (entity_id,plane,field_id) DO NOTHING`,
				sr.entityID, rem, sr.fieldID, n.fromPrincipal, sr.snapSeq, sr.updatedAt); err != nil {
				return nil, 0, err
			}
		}
		if n.mode == "transfer" {
			if err := execTx(ctx, tx, `INSERT INTO managed_fields (entity_id,plane,field_id,principal_id,snapshot_seq,updated_at) VALUES ($1::uuid,$2,$3,$4,$5,$6) ON CONFLICT (entity_id,plane,field_id) DO UPDATE SET principal_id=EXCLUDED.principal_id,snapshot_seq=EXCLUDED.snapshot_seq,updated_at=EXCLUDED.updated_at`,
				sr.entityID, n.planeMask, sr.fieldID, n.toPrincipal, newSnapSeq, nowUTC); err != nil {
				return nil, 0, err
			}
		}
	}

	return affectedIDs, len(seenPair), nil
}

func finalizeCutoverAuditTx(ctx context.Context, tx pgx.Tx, mainBranch BranchRecord, n normCutoverReq, newSnapSeq int64, affectedIDs []string, affectedFields int, nowUTC time.Time) (OwnershipCutoverResult, error) {
	nextI, nextO := mainBranch.LastIntendedSeq, mainBranch.LastObservedSeq
	if n.plane == "intended" {
		nextI = newSnapSeq
	} else {
		nextO = newSnapSeq
	}
	provUUID, pErr := newUUIDv7String()
	eventUUID, eErr := newUUIDv7String()
	provID := "prov_" + provUUID
	snapID := fmt.Sprintf("0@%d", newSnapSeq)

	sampleIDs := affectedIDs
	if len(sampleIDs) > maxCutoverOutboxSampleIDs {
		sampleIDs = sampleIDs[:maxCutoverOutboxSampleIDs]
	}

	summaryMap := map[string]any{
		"op":                "ownership.cutover",
		"snapshot_id":       snapID,
		"provenance_id":     provID,
		"commit_plane":      n.plane,
		"plane":             n.plane,
		"kind_id":           n.kindID,
		"mode":              n.mode,
		"from_principal":    n.fromPrincipal,
		"to_principal":      n.toPrincipal,
		"affected_entities": len(affectedIDs),
		"affected_fields":   affectedFields,
	}
	if len(n.fields) > 0 {
		summaryMap["fields"] = n.fields
	}
	summaryJSON, sErr := json.Marshal(summaryMap)
	diffSum := sha256.Sum256(summaryJSON)

	payloadJSON, oJSONErr := json.Marshal(map[string]any{
		"op":                "ownership.cutover",
		"snapshot_id":       snapID,
		"provenance_id":     provID,
		"plane":             n.plane,
		"kind_id":           n.kindID,
		"mode":              n.mode,
		"from_principal":    n.fromPrincipal,
		"to_principal":      n.toPrincipal,
		"affected_entities": len(affectedIDs),
		"affected_fields":   affectedFields,
		"entity_ids":        sampleIDs,
	})

	var capID, ratRef *string
	if n.capabilityID != "" {
		capID = &n.capabilityID
	}
	if n.rationaleRef != "" {
		ratRef = &n.rationaleRef
	}

	if err := firstErr(pErr, eErr, sErr, oJSONErr,
		execTx(ctx, tx, `UPDATE branches SET last_snapshot_seq=$1,last_intended_seq=$2,last_observed_seq=$3 WHERE branch_id=0`, newSnapSeq, nextI, nextO),
		execTx(ctx, tx, `INSERT INTO snapshots (branch_id,snapshot_seq,parent_snapshot_seq,schema_bundle_id,commit_plane,provenance_id,committed_at) VALUES (0,$1,$2,$3,$4,$5,$6)`,
			newSnapSeq, mainBranch.LastSnapshotSeq, mainBranch.PinnedSchemaBundleID, n.plane, provID, nowUTC),
		execTx(ctx, tx, `INSERT INTO provenance_records (provenance_id,branch_id,snapshot_seq,parent_snapshot_seq,principal_id,principal_type,capability_id,schema_bundle_id,causal_request_id,diff_digest,diff_summary,rationale_ref,committed_at) VALUES ($1,0,$2,$3,$4,$5,$6,$7,$8,$9,$10::jsonb,$11,$12)`,
			provID, newSnapSeq, mainBranch.LastSnapshotSeq, n.principalID, n.principalType, capID, mainBranch.PinnedSchemaBundleID, n.causalReqID, diffSum[:], summaryJSON, ratRef, nowUTC),
	); err != nil {
		return OwnershipCutoverResult{}, err
	}

	outboxSeq, err := nextOutboxSeqAndNotifyTx(ctx, tx, 0)
	if err != nil {
		return OwnershipCutoverResult{}, err
	}
	if err := execTx(ctx, tx, `INSERT INTO outbox_events (`+outboxCols+`) VALUES ($1::date,0,$2,0,$3,$4::uuid,'ownership.cutover',$5,$6,$7,$8,$9::uuid[],$10::jsonb,$11)`,
		nowUTC.Format("2006-01-02"), newSnapSeq, outboxSeq, eventUUID, mainBranch.PinnedSchemaBundleID, n.principalID, n.causalReqID, []string{n.plane}, sampleIDs, payloadJSON, nowUTC); err != nil {
		return OwnershipCutoverResult{}, err
	}

	return OwnershipCutoverResult{
		HTTPStatus:       200,
		Mode:             n.mode,
		KindID:           n.kindID,
		FromPrincipalID:  n.fromPrincipal,
		ToPrincipalID:    n.toPrincipal,
		AffectedEntities: len(affectedIDs),
		AffectedFields:   affectedFields,
		SnapshotSeq:      newSnapSeq,
		SnapshotID:       snapID,
		ProvenanceID:     provID,
		OutboxSeq:        outboxSeq,
	}, nil
}
