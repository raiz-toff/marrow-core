package auth

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

const sampleStandardACL = `
api_version: marrow.acl/v1
policy_profile: standard
enabled_adapters:
  - cli-login
  - passkey
  - bot-keypair
  - userpass
roles:
  admin:
    description: Full operator access
    is_admin: true
    allowed_namespaces: ["*"]
    allowed_branches: ["*"]
    allowed_planes: ["intended", "observed"]
    allowed_operations: ["*"]
  editor:
    allowed_namespaces: ["ns-a", "ns-b"]
    allowed_branches: ["b/*"]
    allowed_planes: ["intended"]
    allowed_operations: ["read_snapshot", "write_intended"]
    schema_scopes:
      - pack_id: core.net
        kind: Device
        field_mask: ["serial"]
        entity_filter: "entity.site == 'nyc'"
    mutation_budget:
      max_entities_per_batch: 250
      max_mutations_per_minute: 1000
bindings:
  - principal_id: usr_admin
    roles: ["admin"]
  - oidc_group: net-editors
    roles: ["editor"]
    namespaces: ["ns-a"]
approval_policies:
  - namespace: ns-a
    require_4eyes: true
    enforce_on_admins: false
    break_glass_allowed: true
    max_break_glass_ttl_seconds: 900
  - namespace: ns-strict
    require_4eyes: true
    enforce_on_admins: true
    break_glass_allowed: false
`

func TestParseACLAndReload(t *testing.T) {
	p, err := ParseACL([]byte(sampleStandardACL))
	if err != nil {
		t.Fatalf("ParseACL valid standard: %v", err)
	}
	if !p.AllowsAdapter("userpass") || p.AllowsAdapter("oidc") {
		t.Fatalf("unexpected AllowsAdapter result: %v", p.EnabledAdapters)
	}

	// Enterprise + userpass fails closed with AUTH_POLICY_VIOLATION.
	entBad := strings.Replace(sampleStandardACL, "policy_profile: standard", "policy_profile: enterprise", 1)
	if _, err := ParseACL([]byte(entBad)); !errors.Is(err, ErrAuthPolicyViolation) {
		t.Fatalf("expected ErrAuthPolicyViolation for enterprise+userpass, got %v", err)
	}

	// Unknown field rejected (strict additionalProperties: false).
	unknownField := sampleStandardACL + "\nextra_field: 123\n"
	if _, err := ParseACL([]byte(unknownField)); err == nil {
		t.Fatal("expected error for unknown YAML field")
	}

	// Atomic reload preserves last good policy on invalid update.
	var store ACLStore
	if err := store.ReloadBytes([]byte(sampleStandardACL)); err != nil {
		t.Fatalf("initial ReloadBytes: %v", err)
	}
	if err := store.ReloadBytes([]byte(entBad)); !errors.Is(err, ErrAuthPolicyViolation) {
		t.Fatalf("expected reload rejection, got %v", err)
	}
	if got := store.Load(); got == nil || got.PolicyProfile != "standard" {
		t.Fatalf("expected previous policy preserved, got %+v", got)
	}
}

func TestACLResolve4EyesAndGrantRole(t *testing.T) {
	p, err := ParseACL([]byte(sampleStandardACL))
	if err != nil {
		t.Fatalf("ParseACL: %v", err)
	}

	// Binding namespace filter scopes editor from ["ns-a", "ns-b"] down to ["ns-a"].
	cap, ok, err := p.ResolvePrincipalCapability("usr_alice", "human", []string{"net-editors"}, nil, "agt_1", 30*time.Minute)
	if err != nil || !ok {
		t.Fatalf("resolve editor: ok=%v err=%v", ok, err)
	}
	if cap.ActorID != "agt_1" || len(cap.AllowedNamespaces) != 1 || cap.AllowedNamespaces[0] != "ns-a" || cap.MaxEntitiesBatch != 250 {
		t.Fatalf("unexpected resolved editor capability: %+v", cap)
	}
	if roles, isAdmin := p.RolesForPrincipal("usr_alice", "human", []string{"net-editors"}, nil); isAdmin || len(roles) != 1 || roles[0] != "editor" {
		t.Fatalf("unexpected roles: %v isAdmin=%v", roles, isAdmin)
	}

	// Unmatched principal returns ok=false.
	if _, ok, err := p.ResolvePrincipalCapability("usr_nobody", "human", nil, nil, "", 10*time.Minute); err != nil || ok {
		t.Fatalf("expected unmatched principal, ok=%v err=%v", ok, err)
	}

	// 4-Eyes default admin bypass vs enforce_on_admins.
	if p.Requires4Eyes("ns-a", true) {
		t.Fatal("expected admin bypass on ns-a")
	}
	if !p.Requires4Eyes("ns-a", false) {
		t.Fatal("expected 4-Eyes enforced for non-admin on ns-a")
	}
	if !p.Requires4Eyes("ns-strict", true) {
		t.Fatal("expected 4-Eyes enforced for admin on ns-strict")
	}

	// GrantRoleYAML is idempotent and preserves strict validation.
	updated, err := GrantRoleYAML([]byte(sampleStandardACL), "usr_bob", "editor")
	if err != nil {
		t.Fatalf("GrantRoleYAML: %v", err)
	}
	updated2, err := GrantRoleYAML(updated, "usr_bob", "editor")
	if err != nil {
		t.Fatalf("GrantRoleYAML second: %v", err)
	}
	p2, err := ParseACL(updated2)
	if err != nil {
		t.Fatalf("ParseACL updated: %v", err)
	}
	if roles, _ := p2.RolesForPrincipal("usr_bob", "human", nil, nil); len(roles) != 1 || roles[0] != "editor" {
		t.Fatalf("expected usr_bob to hold editor once, got %v", roles)
	}
	if _, err := GrantRoleYAML([]byte(sampleStandardACL), "usr_bob", "nonexistent"); err == nil {
		t.Fatal("expected error for unknown role")
	}
}

func TestCLILoginAdapterSingleUse(t *testing.T) {
	var cli CLILoginAdapter
	now := time.Now().UTC()
	if _, _, err := cli.IssueTicket("usr_a", "human", 6*time.Minute); err == nil {
		t.Fatal("expected error for TTL > 5m")
	}
	ticket, _, err := cli.IssueTicket("usr_a", "human", 2*time.Minute)
	if err != nil {
		t.Fatalf("IssueTicket: %v", err)
	}
	pid, ptype, err := cli.RedeemTicket(ticket, now)
	if err != nil || pid != "usr_a" || ptype != "human" {
		t.Fatalf("RedeemTicket: pid=%q ptype=%q err=%v", pid, ptype, err)
	}
	if _, _, err := cli.RedeemTicket(ticket, now); err == nil {
		t.Fatal("expected second redeem to fail")
	}
}

func TestPasskeyAdapterES256AndEd25519(t *testing.T) {
	var pk PasskeyAdapter
	now := time.Now().UTC()
	const origin = "https://marrow.local"

	// Registration challenge check.
	regCh, _, err := pk.BeginChallenge("register", "usr_p", 2*time.Minute)
	if err != nil {
		t.Fatalf("BeginChallenge register: %v", err)
	}
	regCD, _ := json.Marshal(map[string]string{"type": "webauthn.create", "challenge": regCh, "origin": origin})
	if err := pk.VerifyRegistration(regCh, origin, regCD, now); err != nil {
		t.Fatalf("VerifyRegistration: %v", err)
	}
	if err := pk.VerifyRegistration(regCh, origin, regCD, now); err == nil {
		t.Fatal("expected replay registration to fail")
	}

	// ES256 P-256 assertion.
	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen P-256: %v", err)
	}
	ecSPKI, err := x509.MarshalPKIXPublicKey(&ecPriv.PublicKey)
	if err != nil {
		t.Fatalf("marshal SPKI: %v", err)
	}
	ch1, _, err := pk.BeginChallenge("assert", "usr_p", 2*time.Minute)
	if err != nil {
		t.Fatalf("BeginChallenge assert 1: %v", err)
	}
	cd1, _ := json.Marshal(map[string]string{"type": "webauthn.get", "challenge": ch1, "origin": origin})
	authData := make([]byte, 37)
	authData[32] = 0x01 // UP flag
	chHash := sha256.Sum256(cd1)
	signed := append(append([]byte{}, authData...), chHash[:]...)
	sigDigest := sha256.Sum256(signed)
	ecSig, err := ecdsa.SignASN1(rand.Reader, ecPriv, sigDigest[:])
	if err != nil {
		t.Fatalf("sign ES256: %v", err)
	}
	if err := pk.VerifyAssertion(ch1, origin, ecSPKI, authData, cd1, ecSig, now); err != nil {
		t.Fatalf("VerifyAssertion ES256: %v", err)
	}

	// Ed25519 assertion.
	edPub, edPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("gen Ed25519: %v", err)
	}
	ch2, _, err := pk.BeginChallenge("assert", "usr_p", 2*time.Minute)
	if err != nil {
		t.Fatalf("BeginChallenge assert 2: %v", err)
	}
	cd2, _ := json.Marshal(map[string]string{"type": "webauthn.get", "challenge": ch2, "origin": origin})
	chHash2 := sha256.Sum256(cd2)
	signed2 := append(append([]byte{}, authData...), chHash2[:]...)
	edSig := ed25519.Sign(edPriv, signed2)
	if err := pk.VerifyAssertion(ch2, origin, edPub, authData, cd2, edSig, now); err != nil {
		t.Fatalf("VerifyAssertion Ed25519: %v", err)
	}
}

func TestBotKeypairAdapterExchange(t *testing.T) {
	srvPub, srvPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("gen server key: %v", err)
	}
	botPub, botPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("gen bot key: %v", err)
	}
	var bot BotKeypairAdapter
	ch, _, err := bot.BeginChallenge("rcn_netbox", 2*time.Minute)
	if err != nil {
		t.Fatalf("BeginChallenge: %v", err)
	}
	now := time.Now().UTC()
	sig := ed25519.Sign(botPriv, []byte(ch))
	cap := Capability{
		CapVersion:        "1.0",
		TokenID:           "cap_bot_1",
		AllowedNamespaces: []string{"ns-a"},
		AllowedBranches:   []string{"main"},
		AllowedPlanes:     []string{"observed"},
		AllowedOperations: []string{"write_observed"},
	}
	tok, err := bot.Exchange(srvPriv, "k1", "rcn_netbox", ch, botPub, sig, cap, now)
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	v, err := NewVerifier([]KeyEntry{{KID: "k1", PublicKey: srvPub}})
	if err != nil {
		t.Fatalf("NewVerifier: %v", err)
	}
	verified, err := v.Verify(tok, now)
	if err != nil {
		t.Fatalf("Verify bot token: %v", err)
	}
	if verified.PrincipalID != "rcn_netbox" || verified.PrincipalType != "reconciler" || verified.ExpiresAt.Sub(verified.IssuedAt) > 15*time.Minute {
		t.Fatalf("unexpected bot capability: %+v", verified)
	}
	// Replay must fail.
	if _, err := bot.Exchange(srvPriv, "k1", "rcn_netbox", ch, botPub, sig, cap, now); err == nil {
		t.Fatal("expected bot challenge replay to fail")
	}
}

func TestUserPassAdapterPolicyAndPBKDF2(t *testing.T) {
	if _, err := NewUserPassAdapter("enterprise", true); !errors.Is(err, ErrAuthPolicyViolation) {
		t.Fatalf("expected enterprise+enabled rejected, got %v", err)
	}
	disabled, err := NewUserPassAdapter("standard", false)
	if err != nil {
		t.Fatalf("NewUserPassAdapter disabled: %v", err)
	}
	if _, err := disabled.HashPassword("secret"); !errors.Is(err, ErrAuthPolicyViolation) {
		t.Fatalf("expected disabled HashPassword rejected, got %v", err)
	}
	up, err := NewUserPassAdapter("standard", true)
	if err != nil {
		t.Fatalf("NewUserPassAdapter standard enabled: %v", err)
	}
	hash, err := up.HashPassword("correct-horse-battery-staple")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !strings.HasPrefix(string(hash), "pbkdf2-sha256$600000$") {
		t.Fatalf("unexpected PBKDF2 prefix: %s", hash)
	}
	if err := up.VerifyPassword("correct-horse-battery-staple", hash); err != nil {
		t.Fatalf("VerifyPassword valid: %v", err)
	}
	if err := up.VerifyPassword("wrong-password", hash); err == nil {
		t.Fatal("expected wrong password rejected")
	}
}
