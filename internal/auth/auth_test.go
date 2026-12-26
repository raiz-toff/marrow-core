package auth

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const (
	vecPubHex = "1eb9dbbbbc047c03fd70604e0071f0987e16b28b757225c11f00415d0e20b1a2"
	vecSecHex = "b4cbfb43df4ce210727d953e4a713307fa19bb7d9f85041438d9e11b942a37741eb9dbbbbc047c03fd70604e0071f0987e16b28b757225c11f00415d0e20b1a2"
	vecMsg    = `{"data":"this is a signed message","exp":"2022-01-01T00:00:00+00:00"}`
	vecFooter = `{"kid":"zVhMiPBP9fRf2snEcT7gFTioeA9COcNy9DfgL1W60haN"}`
	vec4S1Tok = "v4.public.eyJkYXRhIjoidGhpcyBpcyBhIHNpZ25lZCBtZXNzYWdlIiwiZXhwIjoiMjAyMi0wMS0wMVQwMDowMDowMCswMDowMCJ9bg_XBBzds8lTZShVlwwKSgeKpLT3yukTw6JUz3W4h_ExsQV-P0V54zemZDcAxFaSeef1QlXEFtkqxT1ciiQEDA"
	vec4S2Tok = "v4.public.eyJkYXRhIjoidGhpcyBpcyBhIHNpZ25lZCBtZXNzYWdlIiwiZXhwIjoiMjAyMi0wMS0wMVQwMDowMDowMCswMDowMCJ9v3Jt8mx_TdM2ceTGoqwrh4yDFn0XsHvvV_D0DtwQxVrJEBMl0F2caAdgnpKlt4p7xBnx1HcO-SPo8FPp214HDw.eyJraWQiOiJ6VmhNaVBCUDlmUmYyc25FY1Q3Z0ZUaW9lQTlDT2NOeTlEZmdMMVc2MGhhTiJ9"
)

func mustDecodeHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("decode hex: %v", err)
	}
	return b
}

func makeCapability(principalType string, iat, exp time.Time, ops, branches, namespaces []string) Capability {
	return Capability{
		CapVersion:        "1.0",
		TokenID:           "cap_01",
		PrincipalID:       "prn_test",
		PrincipalType:     principalType,
		IssuedAt:          iat,
		ExpiresAt:         exp,
		AllowedNamespaces: namespaces,
		AllowedBranches:   branches,
		AllowedPlanes:     []string{"intended", "observed"},
		AllowedOperations: ops,
		MaxEntitiesBatch:  100,
	}
}

func signCap(t *testing.T, priv ed25519.PrivateKey, footer []byte, cap Capability) string {
	t.Helper()
	payload, err := json.Marshal(cap)
	if err != nil {
		t.Fatalf("marshal capability: %v", err)
	}
	tok, err := SignToken(priv, footer, payload, nil)
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	return tok
}

func TestOfficialPASETOv4Vectors(t *testing.T) {
	pub := ed25519.PublicKey(mustDecodeHex(t, vecPubHex))
	priv := ed25519.PrivateKey(mustDecodeHex(t, vecSecHex))

	v, err := NewVerifier([]KeyEntry{{KID: "zVhMiPBP9fRf2snEcT7gFTioeA9COcNy9DfgL1W60haN", PublicKey: pub}})
	if err != nil {
		t.Fatalf("new verifier: %v", err)
	}

	got1, err := SignToken(priv, nil, []byte(vecMsg), nil)
	if err != nil {
		t.Fatalf("sign 4-S-1: %v", err)
	}
	if got1 != vec4S1Tok {
		t.Fatalf("4-S-1 mismatch:\ngot:  %s\nwant: %s", got1, vec4S1Tok)
	}
	p1, f1, err := v.VerifyRaw(vec4S1Tok, nil)
	if err != nil {
		t.Fatalf("verify 4-S-1: %v", err)
	}
	if string(p1) != vecMsg || len(f1) != 0 {
		t.Fatalf("4-S-1 recovered payload=%q footer=%q", p1, f1)
	}

	got2, err := SignToken(priv, []byte(vecFooter), []byte(vecMsg), nil)
	if err != nil {
		t.Fatalf("sign 4-S-2: %v", err)
	}
	if got2 != vec4S2Tok {
		t.Fatalf("4-S-2 mismatch:\ngot:  %s\nwant: %s", got2, vec4S2Tok)
	}
	p2, f2, err := v.VerifyRaw(vec4S2Tok, nil)
	if err != nil {
		t.Fatalf("verify 4-S-2: %v", err)
	}
	if string(p2) != vecMsg || string(f2) != vecFooter {
		t.Fatalf("4-S-2 recovered payload=%q footer=%q", p2, f2)
	}
}

func TestVerifyRawRejections(t *testing.T) {
	pub := ed25519.PublicKey(mustDecodeHex(t, vecPubHex))
	priv := ed25519.PrivateKey(mustDecodeHex(t, vecSecHex))
	v, err := NewVerifier([]KeyEntry{{KID: "k1", PublicKey: pub}})
	if err != nil {
		t.Fatalf("new verifier: %v", err)
	}

	// Padding '=' rejection.
	if _, _, err := v.VerifyRaw(vec4S1Tok+"=", nil); err == nil {
		t.Fatal("expected error for '=' padding")
	}

	// Trailing dot rejection.
	if _, _, err := v.VerifyRaw(vec4S1Tok+".", nil); err == nil {
		t.Fatal("expected error for trailing dot")
	}

	// Non-zero unused trailing base64 bit rejection (7+64=71 bytes -> 2 unused bits).
	shortTok, err := SignToken(priv, nil, []byte(`{"a":1}`), nil)
	if err != nil {
		t.Fatalf("sign short: %v", err)
	}
	sParts := strings.Split(shortTok, ".")
	const b64Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	lastIdx := strings.IndexByte(b64Alphabet, sParts[2][len(sParts[2])-1])
	if lastIdx < 0 {
		t.Fatalf("unexpected base64url char")
	}
	badBits := sParts[2][:len(sParts[2])-1] + string(b64Alphabet[lastIdx^1])
	if _, _, err := v.VerifyRaw(strings.Join([]string{sParts[0], sParts[1], badBits}, "."), nil); err == nil {
		t.Fatal("expected error for non-zero trailing base64 bits")
	}

	// Tampered signature rejection.
	parts := strings.Split(vec4S1Tok, ".")
	sigIdx := strings.IndexByte(b64Alphabet, parts[2][len(parts[2])-2])
	mutated := parts[2][:len(parts[2])-2] + string(b64Alphabet[sigIdx^1]) + parts[2][len(parts[2])-1:]
	if _, _, err := v.VerifyRaw(strings.Join([]string{parts[0], parts[1], mutated}, "."), nil); err == nil {
		t.Fatal("expected error for tampered signature")
	}

	// Duplicate JSON key rejection (even with valid signature).
	dupPayload := []byte(`{"data":"a","data":"b"}`)
	dupTok, err := SignToken(priv, nil, dupPayload, nil)
	if err != nil {
		t.Fatalf("sign dup: %v", err)
	}
	if _, _, err := v.VerifyRaw(dupTok, nil); err == nil {
		t.Fatal("expected error for duplicate JSON key")
	}

	// Non-object JSON payload rejection.
	arrTok, err := SignToken(priv, nil, []byte(`["a","b"]`), nil)
	if err != nil {
		t.Fatalf("sign arr: %v", err)
	}
	if _, _, err := v.VerifyRaw(arrTok, nil); err == nil {
		t.Fatal("expected error for non-object JSON payload")
	}

	// Tampered footer rejection.
	parts2 := strings.Split(vec4S2Tok, ".")
	badFooter := base64.RawURLEncoding.EncodeToString([]byte(`{"kid":"other"}`))
	if _, _, err := v.VerifyRaw(strings.Join([]string{parts2[0], parts2[1], parts2[2], badFooter}, "."), nil); err == nil {
		t.Fatal("expected error for tampered footer")
	}

	// Implicit assertion mismatch rejection.
	iaTok, err := SignToken(priv, nil, []byte(vecMsg), []byte("ctx-a"))
	if err != nil {
		t.Fatalf("sign ia: %v", err)
	}
	if _, _, err := v.VerifyRaw(iaTok, []byte("ctx-b")); err == nil {
		t.Fatal("expected error for implicit assertion mismatch")
	}
	if got, _, err := v.VerifyRaw(iaTok, []byte("ctx-a")); err != nil || !bytes.Equal(got, []byte(vecMsg)) {
		t.Fatalf("expected valid verify with matching implicit assertion: %v", err)
	}
}

func TestKeyRotationOverlap24h(t *testing.T) {
	pubOld, privOld, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("gen old key: %v", err)
	}
	pubNew, privNew, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("gen new key: %v", err)
	}
	t0 := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	v, err := NewVerifier([]KeyEntry{
		{KID: "old", PublicKey: pubOld, NotBefore: t0.Add(-24 * time.Hour), NotAfter: t0.Add(24 * time.Hour)},
		{KID: "new", PublicKey: pubNew, NotBefore: t0, NotAfter: t0.Add(72 * time.Hour)},
	})
	if err != nil {
		t.Fatalf("new verifier: %v", err)
	}
	ns := []string{"00000000-0000-0000-0000-000000000000"}
	oldTok := signCap(t, privOld, []byte(`{"kid":"old"}`), makeCapability("human", t0, t0.Add(30*time.Minute), []string{"read_snapshot"}, []string{"main"}, ns))
	newTok := signCap(t, privNew, []byte(`{"kid":"new"}`), makeCapability("human", t0, t0.Add(30*time.Minute), []string{"read_snapshot"}, []string{"main"}, ns))

	mid := t0.Add(12 * time.Minute)
	if _, err := v.Verify(oldTok, mid); err != nil {
		t.Fatalf("old key failed during 24h overlap: %v", err)
	}
	if _, err := v.Verify(newTok, mid); err != nil {
		t.Fatalf("new key failed during 24h overlap: %v", err)
	}
	after := t0.Add(25 * time.Hour)
	oldLate := signCap(t, privOld, []byte(`{"kid":"old"}`), makeCapability("human", after, after.Add(10*time.Minute), []string{"read_snapshot"}, []string{"main"}, ns))
	if _, err := v.Verify(oldLate, after.Add(time.Minute)); err == nil {
		t.Fatal("expected old key rejected after 24h overlap")
	}
}

func TestVerifyTTLAndAgentRestrictions(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("gen key: %v", err)
	}
	v, err := NewVerifier([]KeyEntry{{KID: "k1", PublicKey: pub}})
	if err != nil {
		t.Fatalf("new verifier: %v", err)
	}
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	ns := []string{"ns-1"}
	footer := []byte(`{"kid":"k1"}`)

	cases := []struct {
		name    string
		cap     Capability
		wantErr bool
	}{
		{"agent_15m_ok", makeCapability("agent", now, now.Add(15*time.Minute), []string{"read_snapshot", "write_intended"}, []string{"branch-1"}, ns), false},
		{"agent_16m_reject", makeCapability("agent", now, now.Add(16*time.Minute), []string{"read_snapshot"}, []string{"branch-1"}, ns), true},
		{"reconciler_15m_ok", makeCapability("reconciler", now, now.Add(15*time.Minute), []string{"write_observed"}, []string{"main"}, ns), false},
		{"reconciler_16m_reject", makeCapability("reconciler", now, now.Add(16*time.Minute), []string{"write_observed"}, []string{"main"}, ns), true},
		{"human_1h_ok", makeCapability("human", now, now.Add(time.Hour), []string{"write_intended"}, []string{"main"}, ns), false},
		{"human_61m_reject", makeCapability("human", now, now.Add(61*time.Minute), []string{"write_intended"}, []string{"main"}, ns), true},
		{"system_1h_ok", makeCapability("system", now, now.Add(time.Hour), []string{"read_outbox"}, []string{"main"}, ns), false},
		{"agent_revert_force_reject", makeCapability("agent", now, now.Add(10*time.Minute), []string{"revert:force"}, []string{"branch-1"}, ns), true},
		{"agent_untrusted_text_reject", makeCapability("agent", now, now.Add(10*time.Minute), []string{"read:untrusted_text"}, []string{"branch-1"}, ns), true},
		{"agent_main_write_reject", makeCapability("agent", now, now.Add(10*time.Minute), []string{"write_intended"}, []string{"main"}, ns), true},
		{"agent_main_id0_write_reject", makeCapability("agent", now, now.Add(10*time.Minute), []string{"write_observed"}, []string{"0"}, ns), true},
		{"agent_main_branch_patch_reject", makeCapability("agent", now, now.Add(10*time.Minute), []string{"branch.patch"}, []string{"main"}, ns), true},
		{"agent_main_proposal_submit_reject", makeCapability("agent", now, now.Add(10*time.Minute), []string{"proposal.submit"}, []string{"main"}, ns), true},
		{"agent_main_rebase_branch_reject", makeCapability("agent", now, now.Add(10*time.Minute), []string{"rebase_branch"}, []string{"main"}, ns), true},
		{"agent_main_branch_abort_reject", makeCapability("agent", now, now.Add(10*time.Minute), []string{"branch.abort"}, []string{"main"}, ns), true},
		{"agent_main_pool_allocate_next_reject", makeCapability("agent", now, now.Add(10*time.Minute), []string{"pool.allocate_next"}, []string{"main"}, ns), true},
		{"agent_main_read_ok", makeCapability("agent", now, now.Add(10*time.Minute), []string{"read_snapshot"}, []string{"main"}, ns), false},
		{"agent_main_read_ops_ok", makeCapability("agent", now, now.Add(10*time.Minute), []string{"read_snapshot", "schema.digest", "entity.query", "drift.list"}, []string{"main"}, ns), false},
		{"expired_reject", makeCapability("human", now.Add(-20*time.Minute), now, []string{"read_snapshot"}, []string{"main"}, ns), true},
		{"future_iat_reject", makeCapability("human", now.Add(31*time.Second), now.Add(10*time.Minute), []string{"read_snapshot"}, []string{"main"}, ns), true},
		{"zero_iat_reject", makeCapability("human", time.Time{}, now.Add(10*time.Minute), []string{"read_snapshot"}, []string{"main"}, ns), true},
		{"empty_principal_id_reject", func() Capability {
			c := makeCapability("human", now, now.Add(10*time.Minute), []string{"read_snapshot"}, []string{"main"}, ns)
			c.PrincipalID = ""
			return c
		}(), true},
		{"whitespace_principal_id_reject", func() Capability {
			c := makeCapability("human", now, now.Add(10*time.Minute), []string{"read_snapshot"}, []string{"main"}, ns)
			c.PrincipalID = "   \t "
			return c
		}(), true},
		{"future_nbf_reject", func() Capability {
			c := makeCapability("human", now, now.Add(10*time.Minute), []string{"read_snapshot"}, []string{"main"}, ns)
			nbf := now.Add(31 * time.Second)
			c.NotBefore = &nbf
			return c
		}(), true},
		{"within_skew_nbf_ok", func() Capability {
			c := makeCapability("human", now, now.Add(10*time.Minute), []string{"read_snapshot"}, []string{"main"}, ns)
			nbf := now.Add(30 * time.Second)
			c.NotBefore = &nbf
			return c
		}(), false},
		{"agent_main_ingest_reject", makeCapability("agent", now, now.Add(10*time.Minute), []string{"ingest"}, []string{"main"}, ns), true},
		{"agent_main_merge_reject", makeCapability("agent", now, now.Add(10*time.Minute), []string{"merge"}, []string{"main"}, ns), true},
		{"agent_main_merge_prefix_reject", makeCapability("agent", now, now.Add(10*time.Minute), []string{"merge_branch"}, []string{"main"}, ns), true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tok := signCap(t, priv, footer, tc.cap)
			_, err := v.Verify(tok, now)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error for %s: %v", tc.name, err)
			}
		})
	}
}

func TestCapabilityAllowsHelpers(t *testing.T) {
	c := Capability{
		AllowedNamespaces: nil,
		AllowedBranches:   []string{"0", "feat-a"},
		AllowedPlanes:     []string{"observed"},
		AllowedOperations: []string{"read_snapshot"},
	}
	if c.AllowsNamespace("ns-1") {
		t.Fatal("empty AllowedNamespaces must deny")
	}
	c.AllowedNamespaces = []string{"ns-1"}
	if !c.AllowsNamespace("ns-1") || c.AllowsNamespace("ns-2") {
		t.Fatal("namespace check mismatch")
	}
	if !c.AllowsBranch("main", 0) || !c.AllowsBranch("", 0) || !c.AllowsBranch("feat-a", 7) || c.AllowsBranch("other", 9) {
		t.Fatal("branch check mismatch")
	}
	if !c.AllowsPlane("observed") || c.AllowsPlane("intended") {
		t.Fatal("plane check mismatch")
	}
	if !c.AllowsOperation("read_snapshot") || c.AllowsOperation("write_intended") {
		t.Fatal("operation check mismatch")
	}
	wild := Capability{AllowedNamespaces: []string{"*"}, AllowedBranches: []string{"*"}}
	if !wild.AllowsNamespace("any") || !wild.AllowsBranch("any", 99) {
		t.Fatal("wildcard check mismatch")
	}
}

func TestActorIDAndSensitivityOps(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("gen key: %v", err)
	}
	v, err := NewVerifier([]KeyEntry{{KID: "k1", PublicKey: pub}})
	if err != nil {
		t.Fatalf("new verifier: %v", err)
	}
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	footer := []byte(`{"kid":"k1"}`)
	ns := []string{"ns-1"}

	withActor := makeCapability("human", now, now.Add(30*time.Minute), []string{"read_snapshot", "read:confidential", "read:pii"}, []string{"main"}, ns)
	withActor.ActorID = "agt_01950000-0000-7000-8000-000000000001"
	got, err := v.Verify(signCap(t, priv, footer, withActor), now)
	if err != nil {
		t.Fatalf("verify with actor_id: %v", err)
	}
	if got.ActorID != withActor.ActorID {
		t.Fatalf("actor_id mismatch: got %q want %q", got.ActorID, withActor.ActorID)
	}
	if !got.AllowsOperation("read:confidential") || !got.AllowsOperation("read:pii") {
		t.Fatal("expected read:confidential and read:pii allowed")
	}

	legacy := makeCapability("agent", now, now.Add(10*time.Minute), []string{"read_snapshot", "read:confidential", "read:pii"}, []string{"main"}, ns)
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("marshal legacy cap: %v", err)
	}
	if strings.Contains(string(raw), "actor_id") {
		t.Fatalf("expected actor_id omitted when empty, got %s", raw)
	}
	gotLegacy, err := v.Verify(signCap(t, priv, footer, legacy), now)
	if err != nil {
		t.Fatalf("verify legacy without actor_id: %v", err)
	}
	if gotLegacy.ActorID != "" {
		t.Fatalf("expected empty actor_id, got %q", gotLegacy.ActorID)
	}
	if !gotLegacy.AllowsOperation("read:confidential") || !gotLegacy.AllowsOperation("read:pii") {
		t.Fatal("expected agent read:confidential and read:pii allowed on main")
	}
}
