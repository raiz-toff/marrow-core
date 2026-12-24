package kernel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func mustPrefix(t *testing.T, s string) netip.Prefix {
	t.Helper()
	p, err := netip.ParsePrefix(s)
	if err != nil {
		t.Fatalf("ParsePrefix(%q): %v", s, err)
	}
	return p.Masked()
}

func TestFindFreeCIDR_IPv4AndIPv6(t *testing.T) {
	// IPv4: disjoint holes inside a /28 (container excluded by caller).
	parent4 := mustPrefix(t, "10.0.0.0/28")
	occ4 := []netip.Prefix{
		mustPrefix(t, "10.0.0.0/30"),
		mustPrefix(t, "10.0.0.8/30"),
	}
	got, ok := findFreeCIDR(parent4, 30, occ4)
	if !ok || got.String() != "10.0.0.4/30" {
		t.Fatalf("got (%v, %v), want (10.0.0.4/30, true)", got, ok)
	}
	// Unaligned leaf forces alignment jump to next /30 boundary.
	got, ok = findFreeCIDR(parent4, 30, []netip.Prefix{mustPrefix(t, "10.0.0.1/32")})
	if !ok || got.String() != "10.0.0.4/30" {
		t.Fatalf("unaligned leaf jump: got (%v, %v), want (10.0.0.4/30, true)", got, ok)
	}
	// Exhausted /30 inside /29.
	if _, ok := findFreeCIDR(mustPrefix(t, "10.0.0.0/29"), 30, []netip.Prefix{
		mustPrefix(t, "10.0.0.0/30"),
		mustPrefix(t, "10.0.0.4/30"),
	}); ok {
		t.Fatal("expected exhausted IPv4 pool")
	}
	// Upper boundary IPv4 /32 overflow guard.
	if _, ok := findFreeCIDR(mustPrefix(t, "255.255.255.255/32"), 32, []netip.Prefix{
		mustPrefix(t, "255.255.255.255/32"),
	}); ok {
		t.Fatal("expected exhausted 255.255.255.255/32")
	}
	// IPv6: /48 container with disjoint /64 holes, O(K log K) direct jump.
	parent6 := mustPrefix(t, "2001:db8::/48")
	occ6 := []netip.Prefix{
		mustPrefix(t, "2001:db8:0:0::/64"),
		mustPrefix(t, "2001:db8:0:2::/64"),
	}
	got6, ok := findFreeCIDR(parent6, 64, occ6)
	if !ok || got6.String() != "2001:db8:0:1::/64" {
		t.Fatalf("ipv6 gap: got (%v, %v), want (2001:db8:0:1::/64, true)", got6, ok)
	}
	// IPv6 /128 max address overflow guard.
	if _, ok := findFreeCIDR(mustPrefix(t, "ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff/128"), 128, []netip.Prefix{
		mustPrefix(t, "ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff/128"),
	}); ok {
		t.Fatal("expected exhausted max IPv6 /128")
	}
	// IPv6 unaligned /128 inside /124 jumps past occupied /126 blocks.
	got6, ok = findFreeCIDR(mustPrefix(t, "2001:db8::/124"), 126, []netip.Prefix{
		mustPrefix(t, "2001:db8::1/128"),
		mustPrefix(t, "2001:db8::4/126"),
		mustPrefix(t, "2001:db8::8/126"),
	})
	if !ok || got6.String() != "2001:db8::c/126" {
		t.Fatalf("ipv6 unaligned jump: got (%v, %v), want (2001:db8::c/126, true)", got6, ok)
	}
	// Two /31s filling 10.0.0.0/30 jump to 10.0.0.4/30 cleanly.
	got, ok = findFreeCIDR(parent4, 30, []netip.Prefix{
		mustPrefix(t, "10.0.0.0/31"),
		mustPrefix(t, "10.0.0.2/31"),
	})
	if !ok || got.String() != "10.0.0.4/30" {
		t.Fatalf("split /31s: got (%v, %v), want (10.0.0.4/30, true)", got, ok)
	}
}

func TestFindFreeRange_Int4AndInt8(t *testing.T) {
	// Finds lowest disjoint hole of SpanSize=2.
	lo, hi, ok := findFreeRange(100, 110, 2, []intInterval{{100, 102}, {103, 105}})
	if !ok || lo != 105 || hi != 107 {
		t.Fatalf("got (%d,%d,%v), want (105,107,true)", lo, hi, ok)
	}
	// Rejects insufficient gap between occupied spans and picks later hole.
	lo, hi, ok = findFreeRange(0, 20, 4, []intInterval{{0, 3}, {5, 10}})
	if !ok || lo != 10 || hi != 14 {
		t.Fatalf("got (%d,%d,%v), want (10,14,true)", lo, hi, ok)
	}
	// Exhausted pool returns false.
	if _, _, ok := findFreeRange(1, 5, 2, []intInterval{{1, 4}}); ok {
		t.Fatal("expected exhausted range pool")
	}
	// Large int64 range near extremes (no signed overflow).
	lo, hi, ok = findFreeRange(math.MinInt64, math.MaxInt64, 10, []intInterval{{math.MinInt64, math.MinInt64 + 100}})
	if !ok || lo != math.MinInt64+100 || hi != math.MinInt64+110 {
		t.Fatalf("extreme int64: got (%d,%d,%v)", lo, hi, ok)
	}
	// Pool validation rejects bad bounds.
	for name, req := range map[string]PoolAllocRequest{
		"branch0":      {BranchID: 0, SupernetCIDR: "10.0.0.0/24", PrefixLen: 30},
		"bothModes":    {BranchID: 1, SupernetCIDR: "10.0.0.0/24", PrefixLen: 30, RangeKind: "int4range", PoolMin: 1, PoolMax: 10, SpanSize: 1},
		"noMode":       {BranchID: 1},
		"int4Overflow": {BranchID: 1, RangeKind: "int4range", PoolMin: 0, PoolMax: math.MaxInt32 + 1, SpanSize: 1},
		"spanTooBig":   {BranchID: 1, RangeKind: "int8range", PoolMin: 0, PoolMax: 5, SpanSize: 6},
	} {
		if _, _, _, _, err := validatePoolAllocReq(req); err == nil {
			t.Fatalf("%s: expected validation error", name)
		}
	}
}

func assertCode(t *testing.T, err error, want string) {
	t.Helper()
	var ce *ConstraintError
	if !errors.As(err, &ce) || ce.Code != want {
		t.Fatalf("got err=%v, want ConstraintError Code=%q", err, want)
	}
}

func TestOverlayCursorHMACAndContextBinding(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	kActive := CursorKey{KID: "k2", Secret: []byte("secret-two-active"), NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour)}
	kGrace := CursorKey{KID: "k1", Secret: []byte("secret-one-grace"), NotBefore: now.Add(-48 * time.Hour), NotAfter: now.Add(-time.Hour)}
	kExpired := CursorKey{KID: "k0", Secret: []byte("secret-zero-dead"), NotBefore: now.Add(-72 * time.Hour), NotAfter: now.Add(-25 * time.Hour)}
	keys := []CursorKey{kExpired, kGrace, kActive}

	baseQ := OverlayQuery{
		BranchID:        10,
		NamespaceID:     defaultNamespaceID,
		KindID:          "test.Item",
		IncludeIntended: true,
		EqualsFilters:   map[string]any{"b": 2, "a": "x"},
	}
	dBase, err := computeQueryDigest(baseQ)
	if err != nil {
		t.Fatal(err)
	}
	// Map insertion order must not affect canonical digest.
	dPerm, err := computeQueryDigest(OverlayQuery{
		BranchID:        10,
		NamespaceID:     defaultNamespaceID,
		KindID:          "test.Item",
		IncludeIntended: true,
		EqualsFilters:   map[string]any{"a": "x", "b": 2},
	})
	if err != nil || dBase != dPerm {
		t.Fatalf("digest mismatch for identical filters: %q vs %q err=%v", dBase, dPerm, err)
	}

	tok, err := signOverlayCursor(cursorPayload{
		RestoreEpoch: "00000000-0000-7000-8000-000000000001",
		SnapshotID:   "10@3",
		QueryDigest:  dBase,
		LastEntityID: "00000000-0000-7000-8000-000000000009",
	}, "k2", keys, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifyOverlayCursor(tok, dBase, keys, now); err != nil {
		t.Fatalf("valid cursor rejected: %v", err)
	}
	// Tamper payload bytes (flip one character while keeping base64 length).
	parts := strings.Split(tok, ".")
	rawBody, _ := base64.RawURLEncoding.DecodeString(parts[0])
	var p cursorPayload
	_ = json.Unmarshal(rawBody, &p)
	p.LastEntityID = "00000000-0000-7000-8000-0000000000aa"
	mutBody, _ := json.Marshal(p)
	_, err = verifyOverlayCursor(base64.RawURLEncoding.EncodeToString(mutBody)+"."+parts[1], dBase, keys, now)
	assertCode(t, err, "CURSOR_INVALID")

	// Tamper signature.
	_, err = verifyOverlayCursor(parts[0]+".AAAA", dBase, keys, now)
	assertCode(t, err, "CURSOR_INVALID")

	// 24h overlap: key expired 1h ago verifies OK, key expired 25h ago fails; signing skips grace key.
	tokGrace, err := signOverlayCursor(cursorPayload{RestoreEpoch: "ep", SnapshotID: "10@1", QueryDigest: dBase}, "k1", []CursorKey{{KID: "k1", Secret: kGrace.Secret, NotAfter: now.Add(time.Minute)}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifyOverlayCursor(tokGrace, dBase, keys, now); err != nil {
		t.Fatalf("expected 24h grace key verify to succeed: %v", err)
	}
	if _, err := signOverlayCursor(cursorPayload{QueryDigest: dBase}, "k1", keys, now); err == nil {
		t.Fatal("expected grace key to be rejected for new signing")
	}
	tokDead, _ := signOverlayCursor(cursorPayload{RestoreEpoch: "ep", SnapshotID: "10@1", QueryDigest: dBase}, "k0", []CursorKey{{KID: "k0", Secret: kExpired.Secret}}, now)
	_, err = verifyOverlayCursor(tokDead, dBase, keys, now)
	assertCode(t, err, "CURSOR_INVALID")

	// Cross-Branch, cross-Namespace, cross-Kind, cross-plane, cross-filter replays -> CURSOR_INVALID.
	variants := []OverlayQuery{
		{BranchID: 11, NamespaceID: defaultNamespaceID, KindID: "test.Item", IncludeIntended: true, EqualsFilters: baseQ.EqualsFilters},
		{BranchID: 10, NamespaceID: "11111111-1111-1111-1111-111111111111", KindID: "test.Item", IncludeIntended: true, EqualsFilters: baseQ.EqualsFilters},
		{BranchID: 10, NamespaceID: defaultNamespaceID, KindID: "test.Other", IncludeIntended: true, EqualsFilters: baseQ.EqualsFilters},
		{BranchID: 10, NamespaceID: defaultNamespaceID, KindID: "test.Item", IncludeObserved: true, EqualsFilters: baseQ.EqualsFilters},
		{BranchID: 10, NamespaceID: defaultNamespaceID, KindID: "test.Item", IncludeIntended: true, EqualsFilters: map[string]any{"a": "y", "b": 2}},
	}
	for i, vq := range variants {
		vd, _ := computeQueryDigest(vq)
		_, err = verifyOverlayCursor(tok, vd, keys, now)
		assertCode(t, err, "CURSOR_INVALID")
		_ = i
	}

	// Pre-DB query validation checks.
	var s PGStore
	_, err = s.QueryOverlay(context.Background(), OverlayQuery{BranchID: 0, KindID: "test.Item", Offset: 1})
	assertCode(t, err, "CURSOR_INVALID")
	_, err = s.QueryOverlay(context.Background(), OverlayQuery{BranchID: 0, KindID: "test.Item", EqualsFilters: map[string]any{"a": 1}})
	assertCode(t, err, "CONSTRAINT_BUDGET_EXCEEDED")
}

func TestNormalizePGPlaneVal_RangeAny(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	t1 := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		in   any
		want any
	}{
		{"null_range_any", pgtype.Range[any]{Valid: false}, nil},
		{"empty_range_any", pgtype.Range[any]{LowerType: pgtype.Empty, UpperType: pgtype.Empty, Valid: true}, "empty"},
		{"int4_range_any", pgtype.Range[any]{Lower: int32(10), Upper: int32(20), LowerType: pgtype.Inclusive, UpperType: pgtype.Exclusive, Valid: true}, "[10,20)"},
		{"int8_closed_any", pgtype.Range[any]{Lower: int64(100), Upper: int64(200), LowerType: pgtype.Exclusive, UpperType: pgtype.Inclusive, Valid: true}, "(100,200]"},
		{"unbounded_hi_any", pgtype.Range[any]{Lower: int32(5), LowerType: pgtype.Inclusive, UpperType: pgtype.Unbounded, Valid: true}, "[5,)"},
		{"unbounded_lo_any", pgtype.Range[any]{Upper: int64(50), LowerType: pgtype.Unbounded, UpperType: pgtype.Exclusive, Valid: true}, "(,50)"},
		{"tstz_range_any", pgtype.Range[any]{Lower: t0, Upper: t1, LowerType: pgtype.Inclusive, UpperType: pgtype.Exclusive, Valid: true}, "[2026-06-01T12:00:00Z,2026-06-02T12:00:00Z)"},
		{"cidr_prefix", mustPrefix(t, "10.90.0.0/16"), "10.90.0.0/16"},
		{"invalid_prefix", netip.Prefix{}, nil},
	}
	for _, tc := range cases {
		if got := normalizePGPlaneVal(tc.in); got != tc.want {
			t.Fatalf("%s: normalizePGPlaneVal(%#v) = %#v, want %#v", tc.name, tc.in, got, tc.want)
		}
	}
}
