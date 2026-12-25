package kernel

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	defaultOverlayLimit, maxOverlayLimit     = 50, 500
	defaultOverlayMaxScan, maxOverlayMaxScan = 500, 5000
	cursorOverlapGrace                       = 24 * time.Hour
)

// CursorKey defines one HMAC signing key with an optional validity window.
type CursorKey struct {
	KID                 string
	Secret              []byte
	NotBefore, NotAfter time.Time
}

// OverlayQuery configures a keyset-paginated overlay read across main and branch state.
type OverlayQuery struct {
	BranchID                         int64
	SnapshotSeq                      *int64
	NamespaceID, KindID              string
	IncludeIntended, IncludeObserved bool
	EqualsFilters                    map[string]any
	AllowBoundedScan                 bool
	MaxScanRows, Limit, Offset       int
	ExportMode                       bool
	Cursor, SigningKeyID             string
	CursorKeys                       []CursorKey
	Now                              time.Time
}

// OverlayPage holds one keyset-paginated slice of unified overlay entities.
type OverlayPage struct {
	SnapshotID  string       `json:"snapshot_id"`
	Items       []EntityView `json:"items"`
	NextCursor  string       `json:"next_cursor,omitempty"`
	Truncated   bool         `json:"truncated"`
	ScannedRows int          `json:"scanned_rows"`
}

type cursorPayload struct {
	KID          string `json:"kid"`
	RestoreEpoch string `json:"restore_epoch"`
	SnapshotID   string `json:"snapshot_id"`
	QueryDigest  string `json:"query_digest"`
	LastEntityID string `json:"last_entity_id"`
}

// QueryOverlay executes a bounded, keyset-paginated read with context-bound HMAC cursors.
func (s *PGStore) QueryOverlay(ctx context.Context, q OverlayQuery) (OverlayPage, error) {
	q, limit, maxScan, now, err := normalizeOverlayQuery(q)
	if err != nil {
		return OverlayPage{}, err
	}
	qDigest, err := computeQueryDigest(q)
	if err != nil {
		return OverlayPage{}, err
	}
	var cur cursorPayload
	var curSeq int64
	hasCursor := q.Cursor != ""
	if hasCursor {
		var curBranch int64
		var sErr error
		if cur, err = verifyOverlayCursor(q.Cursor, qDigest, q.CursorKeys, now); err != nil {
			return OverlayPage{}, err
		}
		curBranch, curSeq, sErr = parseSnapshotID(cur.SnapshotID)
		if cur.LastEntityID != "" && sErr == nil {
			_, sErr = parseUUIDBytes(cur.LastEntityID)
		}
		if sErr != nil || curBranch != q.BranchID {
			return OverlayPage{}, newCE("CURSOR_INVALID", "query_cursor", 0, "", "", "cursor snapshot_id or last_entity_id is invalid", "Restart pagination from an empty cursor.")
		}
		if q.SnapshotSeq != nil && *q.SnapshotSeq != curSeq {
			return OverlayPage{}, newCE("CURSOR_INVALID", "query_cursor", 0, "", "", "cursor snapshot_id does not match requested SnapshotSeq", "Restart pagination from an empty cursor.")
		}
	}
	var page OverlayPage
	err = s.retry0A000(ctx, func(rCtx context.Context) error {
		page = OverlayPage{}
		tx, err := s.pool.BeginTx(rCtx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(context.WithoutCancel(rCtx)) }()
		var restoreEpoch string
		if err = firstErr(execTx(rCtx, tx, `SELECT set_config('statement_timeout',$1,true)`, map[bool]string{true: "2s", false: "500ms"}[q.ExportMode]), tx.QueryRow(rCtx, `SELECT restore_epoch::text FROM kernel_meta WHERE singleton=true`).Scan(&restoreEpoch)); err != nil {
			return err
		}
		if cur.RestoreEpoch != restoreEpoch && hasCursor {
			return newCE("CURSOR_EXPIRED", "query_cursor", 0, "", "", "cursor restore_epoch no longer matches active database state", "Restart pagination from an empty cursor.")
		}
		branch, err := scanBranchRecord(tx.QueryRow(rCtx, `SELECT `+branchCols+` FROM branches WHERE branch_id=$1`, q.BranchID))
		var tbl KindTableRecord
		if err == nil {
			tbl, err = scanKindTableRecord(tx.QueryRow(rCtx, `SELECT `+kindRegistryCols+` FROM schema_kind_registry WHERE kind_id=$1 AND is_active=true ORDER BY storage_epoch DESC LIMIT 1`, q.KindID))
		}
		if err != nil {
			return err
		}
		snapSeq := branch.LastSnapshotSeq
		if q.SnapshotSeq != nil {
			snapSeq = *q.SnapshotSeq
		} else if hasCursor {
			snapSeq = curSeq
		}
		snapID, fetchLimit := fmt.Sprintf("%d@%d", q.BranchID, snapSeq), maxScan+1
		if len(q.EqualsFilters) == 0 && limit < maxScan {
			fetchLimit = limit + 1
		}
		candidates, err := fetchOverlayCandidatesTx(rCtx, tx, branch, snapSeq, q, cur.LastEntityID, fetchLimit)
		if err != nil {
			return err
		}
		hydrateN := len(candidates)
		if hydrateN > maxScan {
			hydrateN = maxScan
		}
		toHydrate := make([]string, hydrateN)
		for i := 0; i < hydrateN; i++ {
			toHydrate[i] = candidates[i].entityID
		}
		var intendedRows, observedRows map[string]map[string]any
		if q.IncludeIntended {
			intendedRows, err = batchReadPlaneRowsTx(rCtx, tx, branch, snapSeq, q.KindID, toHydrate, "intended", tbl.SpecTable, tbl.SpecColumns)
		}
		if err == nil && q.IncludeObserved {
			observedRows, err = batchReadPlaneRowsTx(rCtx, tx, branch, snapSeq, q.KindID, toHydrate, "observed", tbl.ObsTable, tbl.ObsColumns)
		}
		if err != nil {
			return err
		}
		lastScanned := ""
		page = OverlayPage{SnapshotID: snapID, Items: make([]EntityView, 0)}
		for _, cand := range candidates {
			if page.ScannedRows >= maxScan || len(page.Items) >= limit {
				page.Truncated = true
				break
			}
			page.ScannedRows++
			lastScanned = cand.entityID
			intended := intendedRows[cand.entityID]
			observed := observedRows[cand.entityID]
			if (intended == nil && observed == nil) || (len(q.EqualsFilters) > 0 && !matchesEqualsFilters(q.EqualsFilters, cand.templateOriginRef, intended, observed)) {
				continue
			}
			page.Items = append(page.Items, EntityView{BranchID: q.BranchID, NamespaceID: q.NamespaceID, KindID: q.KindID, EntityID: cand.entityID, TemplateOriginRef: cand.templateOriginRef, SnapshotSeq: snapSeq, Intended: intended, Observed: observed})
		}
		page.Truncated = page.Truncated || len(candidates) > page.ScannedRows
		if page.Truncated && lastScanned != "" && len(q.CursorKeys) > 0 {
			page.NextCursor, err = signOverlayCursor(cursorPayload{RestoreEpoch: restoreEpoch, SnapshotID: snapID, QueryDigest: qDigest, LastEntityID: lastScanned}, q.SigningKeyID, q.CursorKeys, now)
		}
		return err
	})
	if err != nil {
		return OverlayPage{}, err
	}
	return page, nil
}

func batchReadPlaneRowsTx(ctx context.Context, tx pgx.Tx, branch BranchRecord, snapSeq int64, kindID string, entityIDs []string, plane, tableName string, cols []string) (map[string]map[string]any, error) {
	out := make(map[string]map[string]any, len(entityIDs))
	if len(entityIDs) == 0 {
		return out, nil
	}
	seen := make(map[string]bool, len(entityIDs))
	unique := make([]string, 0, len(entityIDs))
	for _, id := range entityIDs {
		if id != "" && !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	if len(unique) == 0 {
		return out, nil
	}
	qTable, err := QuoteIdentifier(tableName)
	if err != nil {
		return nil, err
	}
	proj := make([]string, 0, len(cols)+1)
	proj = append(proj, `"entity_id"::text`)
	for _, c := range cols {
		qCol, qErr := QuoteIdentifier(c)
		if qErr != nil {
			return nil, qErr
		}
		proj = append(proj, qCol)
	}
	stmt := fmt.Sprintf(`SELECT %s FROM %s WHERE "branch_id"=$1 AND "entity_id"=ANY($2::uuid[]) AND "sys_range" @> $3::bigint`, strings.Join(proj, ","), qTable)
	queryInto := func(targetBranch, targetSeq int64, ids []string) error {
		rows, qErr := tx.Query(ctx, stmt, targetBranch, ids, targetSeq)
		if qErr != nil {
			return qErr
		}
		defer rows.Close()
		for rows.Next() {
			vals, vErr := rows.Values()
			if vErr != nil {
				return vErr
			}
			eid, ok := vals[0].(string)
			if !ok {
				return fmt.Errorf("unexpected entity_id type %T", vals[0])
			}
			rec := make(map[string]any, len(cols))
			for i, c := range cols {
				rec[c] = normalizePGPlaneVal(vals[i+1])
			}
			out[eid] = rec
		}
		return rows.Err()
	}
	if branch.BranchID == 0 {
		return out, queryInto(0, snapSeq, unique)
	}
	if err := queryInto(branch.BranchID, snapSeq, unique); err != nil {
		return nil, err
	}
	missing := make([]string, 0)
	for _, id := range unique {
		if _, found := out[id]; !found {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return out, nil
	}
	tombIDs, err := queryStringsTx(ctx, tx, `SELECT entity_id::text FROM branch_tombstones WHERE branch_id=$1 AND kind_id=$2 AND entity_id=ANY($3::uuid[]) AND plane=$4 AND deleted_at_seq<=$5`, branch.BranchID, kindID, missing, plane, snapSeq)
	if err != nil {
		return nil, err
	}
	tombSet := make(map[string]bool, len(tombIDs))
	for _, id := range tombIDs {
		tombSet[id] = true
	}
	inherit := make([]string, 0, len(missing))
	for _, id := range missing {
		if !tombSet[id] {
			inherit = append(inherit, id)
		}
	}
	if len(inherit) == 0 {
		return out, nil
	}
	return out, queryInto(0, branch.BaseSnapshotSeq, inherit)
}

func normalizeOverlayQuery(q OverlayQuery) (OverlayQuery, int, int, time.Time, error) {
	if q.Offset > 0 {
		return q, 0, 0, time.Time{}, newCE("CURSOR_INVALID", "query_cursor", 0, "", "", "OFFSET pagination is forbidden.", "Use opaque NextCursor keyset pagination instead of Offset.")
	}
	if len(q.EqualsFilters) > 0 && !q.AllowBoundedScan {
		return q, 0, 0, time.Time{}, newCE("CONSTRAINT_BUDGET_EXCEEDED", "query_scan_budget", 0, "", "", "EqualsFilters require AllowBoundedScan=true.", "Set AllowBoundedScan=true with an explicit MaxScanRows cap.")
	}
	if !q.IncludeIntended && !q.IncludeObserved {
		q.IncludeIntended = true
	}
	if q.NamespaceID == "" {
		q.NamespaceID = defaultNamespaceID
	}
	if _, err := parseUUIDBytes(q.NamespaceID); err != nil || q.BranchID < 0 || q.KindID == "" || (q.SnapshotSeq != nil && *q.SnapshotSeq < 0) {
		return q, 0, 0, time.Time{}, fmt.Errorf("invalid overlay query branch=%d kind=%q ns=%q", q.BranchID, q.KindID, q.NamespaceID)
	}
	limit, maxScan, now := clampCap(q.Limit, maxOverlayLimit), clampCap(q.MaxScanRows, maxOverlayMaxScan), q.Now.UTC()
	if q.Limit <= 0 {
		limit = defaultOverlayLimit
	}
	if q.MaxScanRows <= 0 {
		maxScan = defaultOverlayMaxScan
	}
	if q.Now.IsZero() {
		now = time.Now().UTC()
	}
	return q, limit, maxScan, now, nil
}

type overlayCand struct {
	entityID          string
	templateOriginRef string
}

func fetchOverlayCandidatesTx(ctx context.Context, tx pgx.Tx, branch BranchRecord, snapSeq int64, q OverlayQuery, lastEntityID string, fetchLimit int) ([]overlayCand, error) {
	var rows pgx.Rows
	var err error
	if branch.BranchID == 0 {
		rows, err = tx.Query(ctx, `SELECT entity_id::text, COALESCE(template_origin_ref, '') FROM entity_index WHERE branch_id=0 AND namespace_id=$1::uuid AND kind_id=$2 AND sys_range @> $3::bigint AND ($4='' OR entity_id>$4::uuid) ORDER BY entity_id ASC LIMIT $5`, q.NamespaceID, q.KindID, snapSeq, lastEntityID, fetchLimit)
	} else {
		rows, err = tx.Query(ctx, `SELECT DISTINCT ON (u.entity_id) u.entity_id::text, u.template_origin_ref FROM (SELECT d.entity_id, d.branch_id, COALESCE(d.template_origin_ref, '') AS template_origin_ref FROM entity_index d WHERE d.branch_id=$1 AND d.namespace_id=$2::uuid AND d.kind_id=$3 AND d.sys_range @> $4::bigint AND ($6='' OR d.entity_id>$6::uuid) UNION ALL SELECT m.entity_id, m.branch_id, COALESCE(m.template_origin_ref, '') AS template_origin_ref FROM entity_index m WHERE m.branch_id=0 AND m.namespace_id=$2::uuid AND m.kind_id=$3 AND m.sys_range @> $5::bigint AND ($6='' OR m.entity_id>$6::uuid) AND NOT EXISTS (SELECT 1 FROM branch_tombstones t WHERE t.branch_id=$1 AND t.kind_id=m.kind_id AND t.entity_id=m.entity_id AND t.deleted_at_seq<=$4::bigint AND (($7 AND NOT $8 AND t.plane='intended') OR (NOT $7 AND $8 AND t.plane='observed') OR ($7 AND $8 AND t.plane='intended' AND EXISTS (SELECT 1 FROM branch_tombstones t2 WHERE t2.branch_id=$1 AND t2.kind_id=m.kind_id AND t2.entity_id=m.entity_id AND t2.plane='observed' AND t2.deleted_at_seq<=$4::bigint))))) u ORDER BY u.entity_id ASC, u.branch_id DESC LIMIT $9`, branch.BranchID, q.NamespaceID, q.KindID, snapSeq, branch.BaseSnapshotSeq, lastEntityID, q.IncludeIntended, q.IncludeObserved, fetchLimit)
	}
	if err != nil {
		return nil, err
	}
	out := make([]overlayCand, 0)
	var c overlayCand
	_, err = pgx.ForEachRow(rows, []any{&c.entityID, &c.templateOriginRef}, func() error {
		out = append(out, c)
		return nil
	})
	return out, err
}

func computeQueryDigest(q OverlayQuery) (string, error) {
	type kv struct {
		K string `json:"k"`
		V any    `json:"v"`
	}
	pairs := make([]kv, 0, len(q.EqualsFilters))
	for k, v := range q.EqualsFilters {
		pairs = append(pairs, kv{k, v})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].K < pairs[j].K })
	raw, err := json.Marshal(struct {
		NS, KID    string
		BID        int64
		IncI, IncO bool
		Eq         []kv
	}{q.NamespaceID, q.KindID, q.BranchID, q.IncludeIntended, q.IncludeObserved, pairs})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), err
}

func findCursorKey(keys []CursorKey, kid string, now time.Time, forVerify bool) (CursorKey, bool) {
	for _, k := range keys {
		if len(k.Secret) == 0 || (kid != "" && k.KID != kid) || (!k.NotBefore.IsZero() && now.Before(k.NotBefore)) || (!k.NotAfter.IsZero() && now.After(k.NotAfter.Add(map[bool]time.Duration{true: cursorOverlapGrace}[forVerify]))) {
			continue
		}
		return k, true
	}
	return CursorKey{}, false
}

func cursorMAC(secret []byte, enc string) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(enc))
	return mac.Sum(nil)
}

func signOverlayCursor(p cursorPayload, signingKID string, keys []CursorKey, now time.Time) (string, error) {
	k, ok := findCursorKey(keys, signingKID, now, false)
	if !ok {
		return "", newCE("CURSOR_INVALID", "query_cursor", 0, "", "", "no active cursor signing key available", "Configure a valid CursorKey with an active validity window.")
	}
	p.KID = k.KID
	body, err := json.Marshal(p)
	enc := base64.RawURLEncoding.EncodeToString(body)
	return enc + "." + base64.RawURLEncoding.EncodeToString(cursorMAC(k.Secret, enc)), err
}

func verifyOverlayCursor(token, expectedDigest string, keys []CursorKey, now time.Time) (cursorPayload, error) {
	bad := func(msg string) (cursorPayload, error) {
		return cursorPayload{}, newCE("CURSOR_INVALID", "query_cursor", 0, "", "", msg, "Restart pagination from an empty cursor.")
	}
	enc, sigEnc, ok := strings.Cut(token, ".")
	body, bErr := base64.RawURLEncoding.DecodeString(enc)
	sig, sErr := base64.RawURLEncoding.DecodeString(sigEnc)
	var p cursorPayload
	if !ok || enc == "" || sigEnc == "" || strings.Contains(sigEnc, ".") || bErr != nil || sErr != nil || json.Unmarshal(body, &p) != nil || p.KID == "" {
		return bad("malformed cursor token")
	}
	k, found := findCursorKey(keys, p.KID, now, true)
	if !found || !hmac.Equal(sig, cursorMAC(k.Secret, enc)) || len(p.QueryDigest) != len(expectedDigest) || subtle.ConstantTimeCompare([]byte(p.QueryDigest), []byte(expectedDigest)) != 1 {
		return bad("cursor key, signature, or query digest rejected")
	}
	return p, nil
}

func parseSnapshotID(s string) (int64, int64, error) {
	bStr, sStr, ok := strings.Cut(s, "@")
	b, bErr := strconv.ParseInt(bStr, 10, 64)
	seq, sErr := strconv.ParseInt(sStr, 10, 64)
	if !ok || bErr != nil || sErr != nil || b < 0 || seq < 0 {
		return 0, 0, fmt.Errorf("invalid snapshot_id %q", s)
	}
	return b, seq, nil
}

func matchesEqualsFilters(filters map[string]any, templateOriginRef string, intended, observed map[string]any) bool {
	for k, want := range filters {
		if k == "template_origin_ref" {
			if want == nil {
				if templateOriginRef != "" {
					return false
				}
				continue
			}
			if templateOriginRef != fmt.Sprint(want) {
				return false
			}
			continue
		}
		got, ok := intended[k]
		if !ok && observed != nil {
			got, ok = observed[k]
		}
		if !ok || !valuesEqual(got, want) {
			return false
		}
	}
	return true
}
