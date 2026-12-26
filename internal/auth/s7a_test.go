package auth

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestACLAdminWildcardScopesAndRateBudget(t *testing.T) {
	raw := `
api_version: marrow.acl/v1
policy_profile: standard
enabled_adapters: ["cli-login"]
roles:
  admin:
    is_admin: true
    allowed_namespaces: ["*"]
    allowed_branches: ["*"]
    allowed_planes: ["intended", "observed"]
    allowed_operations: ["*"]
    mutation_budget:
      max_entities_per_batch: 500
      max_mutations_per_minute: 60
  scoped_admin:
    is_admin: true
    allowed_namespaces: ["ns-a"]
    allowed_branches: ["main"]
    allowed_planes: ["intended"]
    allowed_operations: ["write_intended"]
    schema_scopes:
      - pack_id: core.net
        kind: Device
        field_mask: ["hostname"]
    mutation_budget:
      max_mutations_per_minute: 120
bindings:
  - principal_id: usr_admin
    roles: ["admin"]
  - principal_id: usr_scoped
    roles: ["scoped_admin"]
  - principal_id: usr_both
    roles: ["admin", "scoped_admin"]
`
	p, err := ParseACL([]byte(raw))
	if err != nil {
		t.Fatalf("ParseACL: %v", err)
	}

	adminCap, ok, err := p.ResolvePrincipalCapability("usr_admin", "human", nil, nil, "", 15*time.Minute)
	if err != nil || !ok {
		t.Fatalf("resolve admin: ok=%v err=%v", ok, err)
	}
	if len(adminCap.SchemaScopes) != 1 || adminCap.SchemaScopes[0].PackID != "*" || adminCap.SchemaScopes[0].Kind != "*" || len(adminCap.SchemaScopes[0].FieldMask) != 1 || adminCap.SchemaScopes[0].FieldMask[0] != "*" {
		t.Fatalf("expected wildcard schema_scopes for admin, got %+v", adminCap.SchemaScopes)
	}
	if adminCap.MaxMutationsPerMinute != 60 || adminCap.MaxEntitiesBatch != 500 {
		t.Fatalf("unexpected admin budget: perMin=%d batch=%d", adminCap.MaxMutationsPerMinute, adminCap.MaxEntitiesBatch)
	}

	// Explicit narrow schema_scopes on admin role are preserved (no wildcard injected).
	scopedCap, ok, err := p.ResolvePrincipalCapability("usr_scoped", "human", nil, nil, "", 15*time.Minute)
	if err != nil || !ok {
		t.Fatalf("resolve scoped_admin: ok=%v err=%v", ok, err)
	}
	if len(scopedCap.SchemaScopes) != 1 || scopedCap.SchemaScopes[0].PackID != "core.net" {
		t.Fatalf("expected explicit narrow scope preserved, got %+v", scopedCap.SchemaScopes)
	}
	if scopedCap.MaxMutationsPerMinute != 120 {
		t.Fatalf("expected MaxMutationsPerMinute=120, got %d", scopedCap.MaxMutationsPerMinute)
	}

	// Combined roles take max MaxMutationsPerMinute.
	bothCap, ok, err := p.ResolvePrincipalCapability("usr_both", "human", nil, nil, "", 15*time.Minute)
	if err != nil || !ok || bothCap.MaxMutationsPerMinute != 120 {
		t.Fatalf("expected combined max=120, ok=%v err=%v got=%d", ok, err, bothCap.MaxMutationsPerMinute)
	}
}

func TestMutationRateLimiterWindowEvictionAndRace(t *testing.T) {
	var lim MutationRateLimiter
	t0 := time.Date(2026, 12, 25, 23, 0, 0, 0, time.UTC)

	// Disabled limit allows everything.
	if ok, retry := lim.Allow("usr_a", 0, 100, t0); !ok || retry != 0 {
		t.Fatalf("expected unlimited when maxPerMinute=0, ok=%v retry=%v", ok, retry)
	}

	// Capacity 3/min refills 1 token per 20s.
	for i := range 3 {
		if ok, retry := lim.Allow("usr_b", 3, 1, t0); !ok || retry != 0 {
			t.Fatalf("call %d expected allow, ok=%v retry=%v", i+1, ok, retry)
		}
	}
	if ok, retry := lim.Allow("usr_b", 3, 1, t0); ok || retry < 20*time.Second {
		t.Fatalf("call 4 expected deny >=20s, ok=%v retry=%v", ok, retry)
	}
	if ok, _ := lim.Allow("usr_b", 3, 1, t0.Add(20*time.Second)); !ok {
		t.Fatal("expected refill after 20s")
	}
	if ok, _ := lim.Allow("usr_b", 3, 3, t0.Add(80*time.Second)); !ok {
		t.Fatal("expected full refill after 60s")
	}

	// Cost > maxPerMinute denied cleanly.
	if ok, retry := lim.Allow("usr_c", 2, 5, t0); ok || retry != time.Minute {
		t.Fatalf("expected deny for cost > capacity, ok=%v retry=%v", ok, retry)
	}

	// Bounded eviction caps map size at 4096.
	for i := range maxRateLimiterEntries + 50 {
		lim.Allow(fmt.Sprintf("p_%d", i), 10, 1, t0.Add(time.Duration(i)*time.Millisecond))
	}
	lim.mu.Lock()
	size := len(lim.buckets)
	lim.mu.Unlock()
	if size > maxRateLimiterEntries {
		t.Fatalf("expected bounded buckets <= %d, got %d", maxRateLimiterEntries, size)
	}

	// Concurrent safety under -race.
	var allowed atomic.Int64
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, _ := lim.Allow("usr_race", 5, 1, t0); ok {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	if allowed.Load() != 5 {
		t.Fatalf("expected exactly 5 concurrent allows, got %d", allowed.Load())
	}
}

func TestCLILoginPersistedTicketHash(t *testing.T) {
	var cli CLILoginAdapter
	raw, hash, err := cli.IssuePersistedTicket()
	if err != nil {
		t.Fatalf("IssuePersistedTicket: %v", err)
	}
	if raw == "" || len(hash) != 32 {
		t.Fatalf("unexpected ticket/hash: len(raw)=%d len(hash)=%d", len(raw), len(hash))
	}
	if !cli.VerifyPersistedTicketHash(raw, hash) {
		t.Fatal("expected valid ticket hash match")
	}
	if cli.VerifyPersistedTicketHash(raw+"x", hash) {
		t.Fatal("expected tampered ticket rejected")
	}
	if cli.VerifyPersistedTicketHash("", hash) || cli.VerifyPersistedTicketHash(raw, hash[:16]) {
		t.Fatal("expected empty ticket or short hash rejected")
	}
}
