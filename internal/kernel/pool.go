package kernel

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"math/bits"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const maxPoolLeaseTTL = 4 * time.Hour

// PoolAllocRequest specifies a CIDR prefix or integer range allocation from a live pool.
type PoolAllocRequest struct {
	BranchID, BindingID        int64
	NamespaceID, SupernetCIDR  string
	ScopeValues                []UniqueFieldValue
	PrefixLen                  int
	RangeKind                  string
	PoolMin, PoolMax, SpanSize int64
	TTL                        time.Duration
}

// PoolLease represents an active advisory reservation bound to an overlay branch.
type PoolLease struct {
	LeaseID     string    `json:"lease_id"`
	BranchID    int64     `json:"branch_id"`
	BindingID   int64     `json:"binding_id"`
	LeasedCIDR  string    `json:"leased_cidr,omitempty"`
	LeasedRange string    `json:"leased_range,omitempty"`
	RangeLo     int64     `json:"range_lo,omitempty"`
	RangeHi     int64     `json:"range_hi,omitempty"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// AllocateFromPool reserves the lowest free CIDR prefix or integer range against live main and branch state.
func (s *PGStore) AllocateFromPool(ctx context.Context, req PoolAllocRequest) (PoolLease, error) {
	parent, cidrMode, ttl, scopeKey, err := validatePoolAllocReq(req)
	if err != nil {
		return PoolLease{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return PoolLease{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// Lock order: (1) target branch row FOR UPDATE, (2) slot advisory lock. Never lock branch 0.
	branch, err := scanBranchRecord(tx.QueryRow(ctx, `SELECT `+branchCols+` FROM branches WHERE branch_id=$1 FOR UPDATE`, req.BranchID))
	if err != nil || isTerminalBranchStatus(branch.Status) {
		return PoolLease{}, fmt.Errorf("branch %d cannot accept pool leases (status=%q): %w", req.BranchID, branch.Status, err)
	}
	nowUTC := time.Now().UTC()
	expiresAt := nowUTC.Add(ttl)
	if branch.HotPinExpiresAt != nil && branch.HotPinExpiresAt.Before(expiresAt) {
		expiresAt = branch.HotPinExpiresAt.UTC()
	}
	if !expiresAt.After(nowUTC) {
		return PoolLease{}, fmt.Errorf("branch %d hot pin already expired", branch.BranchID)
	}
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(req.BindingID))
	sum := sha256.Sum256(append(b[:], scopeKey...))
	leaseID, lErr := newUUIDv7String()
	if err = firstErr(lErr,
		execTx(ctx, tx, `SELECT pg_advisory_xact_lock($1,$2)`, int32(binary.BigEndian.Uint32(sum[0:4])), int32(binary.BigEndian.Uint32(sum[4:8]))),
		execTx(ctx, tx, `DELETE FROM pool_leases WHERE binding_id=$1 AND scope_key=$2 AND expires_at<=$3`, req.BindingID, scopeKey, nowUTC),
	); err != nil {
		return PoolLease{}, err
	}
	lease := PoolLease{LeaseID: leaseID, BranchID: req.BranchID, BindingID: req.BindingID, ExpiresAt: expiresAt}
	if cidrMode {
		chosen, ok, aErr := allocateFreeCIDRTx(ctx, tx, req, scopeKey, parent, nowUTC)
		if aErr != nil || !ok {
			return PoolLease{}, firstErr(aErr, newCE("POOL_EXHAUSTED", "pool_lease", req.BindingID, "", "", fmt.Sprintf("no free /%d prefix in %s", req.PrefixLen, parent), "Release unused leases or expand the container prefix."))
		}
		lease.LeasedCIDR = chosen.String()
		err = execTx(ctx, tx, `INSERT INTO pool_leases (lease_id,branch_id,binding_id,scope_key,leased_cidr,leased_range,expires_at) VALUES ($1::uuid,$2,$3,$4,$5::cidr,NULL,$6)`, leaseID, req.BranchID, req.BindingID, scopeKey, lease.LeasedCIDR, expiresAt)
	} else {
		lo, hi, ok, aErr := allocateFreeRangeTx(ctx, tx, req, scopeKey, nowUTC)
		if aErr != nil || !ok {
			return PoolLease{}, firstErr(aErr, newCE("POOL_EXHAUSTED", "pool_lease", req.BindingID, "", "", fmt.Sprintf("no free span of %d in [%d,%d)", req.SpanSize, req.PoolMin, req.PoolMax), "Release unused leases or widen the integer pool."))
		}
		lease.RangeLo, lease.RangeHi, lease.LeasedRange = lo, hi, fmt.Sprintf("[%d,%d)", lo, hi)
		err = execTx(ctx, tx, `INSERT INTO pool_leases (lease_id,branch_id,binding_id,scope_key,leased_cidr,leased_range,expires_at) VALUES ($1::uuid,$2,$3,$4,NULL,int8range($5::bigint,$6::bigint,'[)'),$7)`, leaseID, req.BranchID, req.BindingID, scopeKey, lo, hi, expiresAt)
	}
	if err != nil {
		return PoolLease{}, err
	}
	return lease, tx.Commit(ctx)
}

// ReleasePoolLease deletes one pool lease owned by branchID.
func (s *PGStore) ReleasePoolLease(ctx context.Context, branchID int64, leaseID string) error {
	if _, err := parseUUIDBytes(leaseID); branchID <= 0 || err != nil {
		return fmt.Errorf("invalid release args branch=%d lease=%q: %w", branchID, leaseID, err)
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM pool_leases WHERE branch_id=$1 AND lease_id=$2::uuid`, branchID, leaseID)
	return err
}

func validatePoolAllocReq(req PoolAllocRequest) (netip.Prefix, bool, time.Duration, []byte, error) {
	cidrMode, rangeMode := req.SupernetCIDR != "", req.RangeKind != ""
	if req.BranchID <= 0 || req.TTL < 0 || cidrMode == rangeMode {
		return netip.Prefix{}, false, 0, nil, fmt.Errorf("invalid pool alloc request: require branch_id>0, ttl>=0, and one of SupernetCIDR or RangeKind")
	}
	var parent netip.Prefix
	if cidrMode {
		p, err := netip.ParsePrefix(req.SupernetCIDR)
		if err != nil || req.PrefixLen < p.Masked().Bits() || req.PrefixLen > p.Addr().BitLen() {
			return netip.Prefix{}, false, 0, nil, fmt.Errorf("invalid CIDR pool %q /%d", req.SupernetCIDR, req.PrefixLen)
		}
		parent = p.Masked()
	} else if (req.RangeKind != "int4range" && req.RangeKind != "int8range") || req.PoolMin >= req.PoolMax || req.SpanSize < 1 || (req.RangeKind == "int4range" && (req.PoolMin < math.MinInt32 || req.PoolMax > math.MaxInt32)) || uint64(req.PoolMax)-uint64(req.PoolMin) < uint64(req.SpanSize) {
		return netip.Prefix{}, false, 0, nil, fmt.Errorf("invalid %s pool [%d,%d) span=%d", req.RangeKind, req.PoolMin, req.PoolMax, req.SpanSize)
	}
	ttl := req.TTL
	if ttl == 0 || ttl > maxPoolLeaseTTL {
		ttl = maxPoolLeaseTTL
	}
	sk, err := EncodeScopeKey(req.NamespaceID, req.ScopeValues)
	return parent, cidrMode, ttl, sk, err
}

func checkLeasePreemptedTx(ctx context.Context, tx pgx.Tx, source, target BranchRecord, _ []EntityMutation) (MergeResult, bool, error) {
	if source.BranchID <= 0 || target.BranchID != 0 {
		return MergeResult{}, false, nil
	}
	type lRow struct {
		id     string
		bID    int64
		sk     []byte
		cidr   *string
		lo, hi *int64
	}
	rows, err := tx.Query(ctx, `SELECT lease_id::text,binding_id,scope_key,leased_cidr::text,lower(leased_range),upper(leased_range) FROM pool_leases WHERE branch_id=$1 ORDER BY lease_id ASC`, source.BranchID)
	var cur lRow
	var leases []lRow
	if err == nil {
		_, err = pgx.ForEachRow(rows, []any{&cur.id, &cur.bID, &cur.sk, &cur.cidr, &cur.lo, &cur.hi}, func() error { leases = append(leases, cur); return nil })
	}
	if err != nil {
		return MergeResult{}, false, err
	}
	var conflicts []MergeConflict
	for _, l := range leases {
		var wEnt, wVal string
		var wSnap int64
		if l.cidr != nil {
			err = tx.QueryRow(ctx, `SELECT entity_id::text,lower(sys_range),val_cidr::text FROM constraint_cidr_slots WHERE branch_id=0 AND binding_id=$1 AND scope_key=$2 AND upper_inf(sys_range) AND lower(sys_range)>$3 AND val_cidr && $4::cidr AND NOT (prefix_role='container' AND masklen(val_cidr)<masklen($4::cidr)) ORDER BY lower(sys_range) ASC,entity_id ASC LIMIT 1`, l.bID, l.sk, source.BaseSnapshotSeq, *l.cidr).Scan(&wEnt, &wSnap, &wVal)
		} else if l.lo != nil && l.hi != nil {
			err = tx.QueryRow(ctx, `SELECT entity_id::text,lower(sys_range),val_range::text FROM constraint_int8range_slots WHERE branch_id=0 AND binding_id=$1 AND scope_key=$2 AND upper_inf(sys_range) AND lower(sys_range)>$3 AND val_range && int8range($4::bigint,$5::bigint,'[)') UNION ALL SELECT entity_id::text,lower(sys_range),val_range::text FROM constraint_int4range_slots WHERE branch_id=0 AND binding_id=$1 AND scope_key=$2 AND upper_inf(sys_range) AND lower(sys_range)>$3 AND int8range(lower(val_range)::bigint,upper(val_range)::bigint,'[)') && int8range($4::bigint,$5::bigint,'[)') ORDER BY 2 ASC,1 ASC LIMIT 1`, l.bID, l.sk, source.BaseSnapshotSeq, *l.lo, *l.hi).Scan(&wEnt, &wSnap, &wVal)
		} else {
			continue
		}
		if err == nil {
			conflicts = append(conflicts, MergeConflict{Kind: "lease_preempted", EntityID: wEnt, WitnessID: fmt.Sprintf("0@%d", wSnap), Message: fmt.Sprintf("Lease %s preempted by main entity %s (%s) at 0@%d.", l.id, wEnt, wVal, wSnap), FixHint: "Release the preempted lease, allocate a free gap from live main, and rebase."})
		} else if err != pgx.ErrNoRows {
			return MergeResult{}, false, err
		}
	}
	if len(conflicts) == 0 {
		return MergeResult{}, false, nil
	}
	res := errRes(409, "LEASE_PREEMPTED", fmt.Sprintf("Merge blocked by %d preempted pool lease(s).", len(conflicts)), "Release preempted leases, allocate fresh gaps from live main, and rebase.")
	res.Conflicts = conflicts
	return res, true, nil
}

func releaseBranchPoolLeasesTx(ctx context.Context, tx pgx.Tx, branchID int64) error {
	if branchID <= 0 {
		return nil
	}
	return execTx(ctx, tx, `DELETE FROM pool_leases WHERE branch_id=$1`, branchID)
}

func allocateFreeCIDRTx(ctx context.Context, tx pgx.Tx, req PoolAllocRequest, scopeKey []byte, parent netip.Prefix, nowUTC time.Time) (netip.Prefix, bool, error) {
	// Safeguard #2: live main (branch_id=0) unioned with calling branch's live slots and active leases.
	raws, err := queryStringsTx(ctx, tx, `SELECT val_cidr::text FROM constraint_cidr_slots WHERE binding_id=$1 AND scope_key=$2 AND (branch_id=0 OR branch_id=$3) AND upper_inf(sys_range) AND val_cidr && $4::cidr AND NOT (prefix_role='container' AND masklen(val_cidr)<$5) UNION ALL SELECT leased_cidr::text FROM pool_leases WHERE binding_id=$1 AND scope_key=$2 AND leased_cidr IS NOT NULL AND expires_at>$6 AND leased_cidr && $4::cidr`, req.BindingID, scopeKey, req.BranchID, parent.String(), req.PrefixLen, nowUTC)
	occ := make([]netip.Prefix, 0, len(raws))
	for _, raw := range raws {
		p, pErr := netip.ParsePrefix(raw)
		if err = firstErr(err, pErr); err != nil {
			return netip.Prefix{}, false, err
		}
		occ = append(occ, p.Masked())
	}
	if err != nil {
		return netip.Prefix{}, false, err
	}
	chosen, ok := findFreeCIDR(parent, req.PrefixLen, occ)
	return chosen, ok, nil
}

func allocateFreeRangeTx(ctx context.Context, tx pgx.Tx, req PoolAllocRequest, scopeKey []byte, nowUTC time.Time) (int64, int64, bool, error) {
	slotQ, loArg, hiArg := `SELECT lower(val_range),upper(val_range),lower_inc(val_range),upper_inc(val_range) FROM constraint_int8range_slots WHERE binding_id=$1 AND scope_key=$2 AND (branch_id=0 OR branch_id=$3) AND upper_inf(sys_range) AND val_range && int8range($4::bigint,$5::bigint,'[)')`, any(req.PoolMin), any(req.PoolMax)
	if req.RangeKind == "int4range" {
		slotQ, loArg, hiArg = `SELECT lower(val_range)::bigint,upper(val_range)::bigint,lower_inc(val_range),upper_inc(val_range) FROM constraint_int4range_slots WHERE binding_id=$1 AND scope_key=$2 AND (branch_id=0 OR branch_id=$3) AND upper_inf(sys_range) AND val_range && int4range($4::int4,$5::int4,'[)')`, int32(req.PoolMin), int32(req.PoolMax)
	}
	rows, err := tx.Query(ctx, slotQ+` UNION ALL SELECT lower(leased_range),upper(leased_range),lower_inc(leased_range),upper_inc(leased_range) FROM pool_leases WHERE binding_id=$1 AND scope_key=$2 AND leased_range IS NOT NULL AND expires_at>$6 AND leased_range && int8range($7::bigint,$8::bigint,'[)')`, req.BindingID, scopeKey, req.BranchID, loArg, hiArg, nowUTC, req.PoolMin, req.PoolMax)
	if err != nil {
		return 0, 0, false, err
	}
	var loPtr, hiPtr *int64
	var loInc, hiInc bool
	var occ []intInterval
	_, err = pgx.ForEachRow(rows, []any{&loPtr, &hiPtr, &loInc, &hiInc}, func() error {
		lo, hi := req.PoolMin, req.PoolMax
		if loPtr != nil {
			lo = *loPtr + map[bool]int64{true: 1}[!loInc && *loPtr < math.MaxInt64]
		}
		if hiPtr != nil {
			hi = *hiPtr + map[bool]int64{true: 1}[hiInc && *hiPtr < math.MaxInt64]
		}
		if (loPtr == nil || loInc || *loPtr < math.MaxInt64) && lo < hi {
			occ = append(occ, intInterval{lo, hi})
		}
		return nil
	})
	lo, hi, ok := findFreeRange(req.PoolMin, req.PoolMax, req.SpanSize, occ)
	return lo, hi, ok, err
}

type (
	u128         struct{ hi, lo uint64 }
	u128Interval struct{ start, end u128 }
	intInterval  struct{ lo, hi int64 }
)

func u128Less(a, b u128) bool { return a.hi < b.hi || (a.hi == b.hi && a.lo < b.lo) }
func u128Add(a, b u128) (u128, bool) {
	lo, c := bits.Add64(a.lo, b.lo, 0)
	hi, ov := bits.Add64(a.hi, b.hi, c)
	return u128{hi, lo}, ov != 0
}
func u128LowOnes(n int) u128 {
	if n <= 0 {
		return u128{}
	}
	if n < 64 {
		return u128{0, (1 << n) - 1}
	}
	if n < 128 {
		return u128{(1 << (n - 64)) - 1, ^uint64(0)}
	}
	return u128{^uint64(0), ^uint64(0)}
}
func u128FromAddr(a netip.Addr) u128 {
	b := a.As16()
	return u128{binary.BigEndian.Uint64(b[:8]), binary.BigEndian.Uint64(b[8:])}
}
func u128ToAddr(v u128, is4 bool) netip.Addr {
	var b [16]byte
	binary.BigEndian.PutUint64(b[:8], v.hi)
	binary.BigEndian.PutUint64(b[8:], v.lo)
	a := netip.AddrFrom16(b)
	return map[bool]netip.Addr{true: a.Unmap(), false: a}[is4]
}
func prefixBounds(p netip.Prefix) u128Interval {
	m := p.Masked()
	s, mask := u128FromAddr(m.Addr()), u128LowOnes(m.Addr().BitLen()-m.Bits())
	return u128Interval{s, u128{s.hi | mask.hi, s.lo | mask.lo}}
}

func findFreeCIDR(parent netip.Prefix, prefixLen int, occupied []netip.Prefix) (netip.Prefix, bool) {
	parent = parent.Masked()
	is4, bitLen := parent.Addr().Is4(), parent.Addr().BitLen()
	if prefixLen < parent.Bits() || prefixLen > bitLen {
		return netip.Prefix{}, false
	}
	pBounds, candMask, intervals := prefixBounds(parent), u128LowOnes(bitLen-prefixLen), make([]u128Interval, 0, len(occupied))
	for _, p := range occupied {
		if p.Addr().Is4() == is4 && parent.Overlaps(p) {
			intervals = append(intervals, prefixBounds(p))
		}
	}
	sort.Slice(intervals, func(i, j int) bool {
		return u128Less(intervals[i].start, intervals[j].start) || (intervals[i].start == intervals[j].start && u128Less(intervals[i].end, intervals[j].end))
	})
	cand := pBounds.start
	for _, occ := range intervals {
		if candEnd := (u128{cand.hi | candMask.hi, cand.lo | candMask.lo}); u128Less(pBounds.end, candEnd) {
			return netip.Prefix{}, false
		} else if u128Less(occ.end, cand) {
			continue
		} else if u128Less(candEnd, occ.start) {
			break
		}
		next, ov := u128Add(occ.end, u128{0, 1})
		if (next.hi&candMask.hi)|(next.lo&candMask.lo) != 0 {
			step, ov1 := u128Add(candMask, u128{0, 1})
			var ov2 bool
			next, ov2 = u128Add(u128{next.hi &^ candMask.hi, next.lo &^ candMask.lo}, step)
			ov = ov || ov1 || ov2
		}
		if ov {
			return netip.Prefix{}, false
		}
		cand = next
	}
	if u128Less(pBounds.end, u128{cand.hi | candMask.hi, cand.lo | candMask.lo}) {
		return netip.Prefix{}, false
	}
	return netip.PrefixFrom(u128ToAddr(cand, is4), prefixLen), true
}

func findFreeRange(poolMin, poolMax, spanSize int64, occupied []intInterval) (int64, int64, bool) {
	fits := func(c int64) bool { return c < poolMax && uint64(poolMax)-uint64(c) >= uint64(spanSize) }
	if poolMin >= poolMax || spanSize < 1 || !fits(poolMin) {
		return 0, 0, false
	}
	sort.Slice(occupied, func(i, j int) bool {
		return occupied[i].lo < occupied[j].lo || (occupied[i].lo == occupied[j].lo && occupied[i].hi < occupied[j].hi)
	})
	cand := poolMin
	for _, occ := range occupied {
		if occ.hi <= cand {
			continue
		}
		if occ.lo > cand && uint64(occ.lo)-uint64(cand) >= uint64(spanSize) {
			break
		}
		if occ.hi >= poolMax || !fits(occ.hi) {
			return 0, 0, false
		}
		cand = occ.hi
	}
	return cand, cand + spanSize, true
}

func parseIntRangeBounds(lit string) (int64, int64, bool) {
	s := strings.TrimSpace(lit)
	if len(s) < 5 || (s[0] != '[' && s[0] != '(') || (s[len(s)-1] != ')' && s[len(s)-1] != ']') {
		return 0, 0, false
	}
	loStr, hiStr, ok := strings.Cut(s[1:len(s)-1], ",")
	lo, loErr := strconv.ParseInt(strings.TrimSpace(loStr), 10, 64)
	hi, hiErr := strconv.ParseInt(strings.TrimSpace(hiStr), 10, 64)
	if !ok || loErr != nil || hiErr != nil {
		return 0, 0, false
	}
	lo += map[bool]int64{true: 1}[s[0] == '(' && lo < math.MaxInt64]
	hi += map[bool]int64{true: 1}[s[len(s)-1] == ']' && hi < math.MaxInt64]
	return lo, hi, lo < hi
}

func suggestFreeRangeGapsTx(ctx context.Context, tx pgx.Tx, branch BranchRecord, newSnapSeq, bindingID int64, scopeKey []byte, excludeEntityID, rangeKind, rangeLit string) []string {
	reqLo, reqHi, ok := parseIntRangeBounds(rangeLit)
	if !ok || (rangeKind != "int4range" && rangeKind != "int8range") {
		return nil
	}
	tbl, cast, poolMax := "constraint_int8range_slots", "", int64(math.MaxInt64-1)
	if rangeKind == "int4range" {
		tbl, cast, poolMax = "constraint_int4range_slots", "::bigint", math.MaxInt32
	}
	q, args := pickOverlay(branch.BranchID,
		fmt.Sprintf(`SELECT lower(val_range)%s,upper(val_range)%s,lower_inc(val_range),upper_inc(val_range) FROM %s WHERE branch_id=0 AND binding_id=$1 AND scope_key=$2 AND upper_inf(sys_range) AND entity_id<>$3::uuid UNION ALL SELECT lower(leased_range),upper(leased_range),lower_inc(leased_range),upper_inc(leased_range) FROM pool_leases WHERE binding_id=$1 AND scope_key=$2 AND leased_range IS NOT NULL AND expires_at>now()`, cast, cast, tbl), []any{bindingID, scopeKey, excludeEntityID},
		fmt.Sprintf(`SELECT lower(val_range)%s,upper(val_range)%s,lower_inc(val_range),upper_inc(val_range) FROM %s WHERE branch_id=$1 AND binding_id=$2 AND scope_key=$3 AND upper_inf(sys_range) AND entity_id<>$4::uuid UNION ALL SELECT lower(m.val_range)%s,upper(m.val_range)%s,lower_inc(m.val_range),upper_inc(m.val_range) FROM %s m WHERE m.branch_id=0 AND m.binding_id=$2 AND m.scope_key=$3 AND m.sys_range @> $5::bigint AND NOT EXISTS (SELECT 1 FROM branch_slot_overrides o WHERE o.branch_id=$1 AND o.binding_id=$2 AND o.entity_id=m.entity_id AND o.first_override_seq<=$6::bigint) UNION ALL SELECT lower(leased_range),upper(leased_range),lower_inc(leased_range),upper_inc(leased_range) FROM pool_leases WHERE binding_id=$2 AND scope_key=$3 AND leased_range IS NOT NULL AND expires_at>now()`, cast, cast, tbl, cast, cast, tbl), []any{branch.BranchID, bindingID, scopeKey, excludeEntityID, branch.BaseSnapshotSeq, newSnapSeq})
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil
	}
	var loPtr, hiPtr *int64
	var loInc, hiInc bool
	occ, poolMin := []intInterval(nil), reqLo
	if _, err = pgx.ForEachRow(rows, []any{&loPtr, &hiPtr, &loInc, &hiInc}, func() error {
		if loPtr != nil && hiPtr != nil {
			lo, hi := *loPtr+map[bool]int64{true: 1}[!loInc && *loPtr < math.MaxInt64], *hiPtr+map[bool]int64{true: 1}[hiInc && *hiPtr < math.MaxInt64]
			if lo < hi {
				occ, poolMin = append(occ, intInterval{lo, hi}), min(poolMin, lo)
			}
		}
		return nil
	}); err != nil {
		return nil
	}
	span, hints := reqHi-reqLo, make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		if lo, hi, found := findFreeRange(poolMin, poolMax, span, occ); found {
			hints, occ = append(hints, fmt.Sprintf("[%d,%d)", lo, hi)), append(occ, intInterval{lo, hi})
		} else {
			break
		}
	}
	return hints
}

func suggestFreeCIDRGapsTx(ctx context.Context, tx pgx.Tx, branch BranchRecord, newSnapSeq, bindingID int64, scopeKey []byte, excludeEntityID, mode, prefixRole, cidrStr string) []string {
	reqPfx, err := netip.ParsePrefix(strings.TrimSpace(cidrStr))
	if err != nil {
		return nil
	}
	reqPfx = reqPfx.Masked()
	prefixLen, is4 := reqPfx.Bits(), reqPfx.Addr().Is4()
	q, args := pickOverlay(branch.BranchID,
		`SELECT prefix_role,val_cidr::text FROM constraint_cidr_slots WHERE branch_id=0 AND binding_id=$1 AND scope_key=$2 AND upper_inf(sys_range) AND entity_id<>$3::uuid UNION ALL SELECT 'leaf',leased_cidr::text FROM pool_leases WHERE binding_id=$1 AND scope_key=$2 AND leased_cidr IS NOT NULL AND expires_at>now()`, []any{bindingID, scopeKey, excludeEntityID},
		`SELECT prefix_role,val_cidr::text FROM constraint_cidr_slots WHERE branch_id=$1 AND binding_id=$2 AND scope_key=$3 AND upper_inf(sys_range) AND entity_id<>$4::uuid UNION ALL SELECT m.prefix_role,m.val_cidr::text FROM constraint_cidr_slots m WHERE m.branch_id=0 AND m.binding_id=$2 AND m.scope_key=$3 AND m.sys_range @> $5::bigint AND NOT EXISTS (SELECT 1 FROM branch_slot_overrides o WHERE o.branch_id=$1 AND o.binding_id=$2 AND o.entity_id=m.entity_id AND o.first_override_seq<=$6::bigint) UNION ALL SELECT 'leaf',leased_cidr::text FROM pool_leases WHERE binding_id=$2 AND scope_key=$3 AND leased_cidr IS NOT NULL AND expires_at>now()`, []any{branch.BranchID, bindingID, scopeKey, excludeEntityID, branch.BaseSnapshotSeq, newSnapSeq})
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil
	}
	var role, raw string
	var parent netip.Prefix
	var occ []netip.Prefix
	hasParent := false
	if _, err = pgx.ForEachRow(rows, []any{&role, &raw}, func() error {
		if p, pErr := netip.ParsePrefix(raw); pErr == nil && p.Addr().Is4() == is4 {
			p = p.Masked()
			if role == "container" && p.Bits() < prefixLen && p.Contains(reqPfx.Addr()) && (!hasParent || p.Bits() > parent.Bits()) {
				parent, hasParent = p, true
			}
			if !(mode == "hierarchy_disjoint_peers" && ((role == "container" && p.Bits() < prefixLen) || (prefixRole == "container" && p.Bits() > prefixLen))) {
				occ = append(occ, p)
			}
		}
		return nil
	}); err != nil || (!hasParent && prefixLen == 0) {
		return nil
	}
	if !hasParent {
		parent = netip.PrefixFrom(reqPfx.Addr(), max(prefixLen-8, 0)).Masked()
	}
	hints := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		if chosen, found := findFreeCIDR(parent, prefixLen, occ); found {
			hints, occ = append(hints, chosen.String()), append(occ, chosen)
		} else {
			break
		}
	}
	return hints
}
