package auth

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultChallengeTTL = 5 * time.Minute
	maxChallengeTTL     = 5 * time.Minute
	pbkdf2Iterations    = 600000
	pbkdf2SaltLen       = 16
	pbkdf2KeyLen        = 32
	pbkdf2Prefix        = "pbkdf2-sha256"
)

type cliTicketEntry struct {
	hash          [32]byte
	principalID   string
	principalType string
	expiresAt     time.Time
}

// CLILoginAdapter issues and redeems single-use CSPRNG CLI login tickets.
type CLILoginAdapter struct {
	mu      sync.Mutex
	tickets []cliTicketEntry
}

// IssueTicket creates a single-use login ticket expiring within five minutes.
func (a *CLILoginAdapter) IssueTicket(principalID, principalType string, ttl time.Duration) (string, time.Time, error) {
	pid := strings.TrimSpace(principalID)
	ptype := strings.TrimSpace(principalType)
	if pid == "" || !validTypes[ptype] {
		return "", time.Time{}, errors.New("valid principal_id and principal_type are required")
	}
	effTTL, err := boundChallengeTTL(ttl)
	if err != nil {
		return "", time.Time{}, err
	}
	ticket, digest, err := randomChallengeAndHash()
	if err != nil {
		return "", time.Time{}, err
	}
	now := time.Now().UTC()
	exp := now.Add(effTTL)

	a.mu.Lock()
	defer a.mu.Unlock()
	a.purgeExpiredLocked(now)
	a.tickets = append(a.tickets, cliTicketEntry{hash: digest, principalID: pid, principalType: ptype, expiresAt: exp})
	return ticket, exp, nil
}

// RedeemTicket validates and consumes a single-use ticket in constant time.
func (a *CLILoginAdapter) RedeemTicket(ticket string, now time.Time) (string, string, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if strings.TrimSpace(ticket) == "" {
		return "", "", errors.New("ticket is required")
	}
	digest := sha256.Sum256([]byte(ticket))

	a.mu.Lock()
	defer a.mu.Unlock()
	a.purgeExpiredLocked(now)

	matchIdx := -1
	for i := range a.tickets {
		if subtle.ConstantTimeCompare(a.tickets[i].hash[:], digest[:]) == 1 {
			matchIdx = i
		}
	}
	if matchIdx < 0 {
		return "", "", errors.New("invalid or expired CLI login ticket")
	}
	ent := a.tickets[matchIdx]
	a.tickets = append(a.tickets[:matchIdx], a.tickets[matchIdx+1:]...)
	if now.After(ent.expiresAt) {
		return "", "", errors.New("invalid or expired CLI login ticket")
	}
	return ent.principalID, ent.principalType, nil
}

// IssuePersistedTicket returns a CSPRNG ticket and its 32-byte SHA-256 hash.
func (a *CLILoginAdapter) IssuePersistedTicket() (string, []byte, error) {
	ticket, digest, err := randomChallengeAndHash()
	if err != nil {
		return "", nil, err
	}
	out := make([]byte, len(digest))
	copy(out, digest[:])
	return ticket, out, nil
}

// VerifyPersistedTicketHash checks rawTicket against expectedHash in constant time.
func (a *CLILoginAdapter) VerifyPersistedTicketHash(rawTicket string, expectedHash []byte) bool {
	if strings.TrimSpace(rawTicket) == "" || len(expectedHash) != sha256.Size {
		return false
	}
	digest := sha256.Sum256([]byte(rawTicket))
	return subtle.ConstantTimeCompare(digest[:], expectedHash) == 1
}

func (a *CLILoginAdapter) purgeExpiredLocked(now time.Time) {
	kept := a.tickets[:0]
	for _, ent := range a.tickets {
		if !now.After(ent.expiresAt) {
			kept = append(kept, ent)
		}
	}
	a.tickets = kept
}

type challengeEntry struct {
	hash        [32]byte
	purpose     string
	principalID string
	expiresAt   time.Time
}

// PasskeyAdapter verifies WebAuthn challenges with stdlib ES256 and Ed25519.
type PasskeyAdapter struct {
	mu         sync.Mutex
	challenges []challengeEntry
}

// BeginChallenge stores a single-use WebAuthn challenge for register or assert.
func (a *PasskeyAdapter) BeginChallenge(purpose, principalID string, ttl time.Duration) (string, time.Time, error) {
	if purpose != "register" && purpose != "assert" {
		return "", time.Time{}, fmt.Errorf("unknown passkey challenge purpose %q", purpose)
	}
	effTTL, err := boundChallengeTTL(ttl)
	if err != nil {
		return "", time.Time{}, err
	}
	ch, digest, err := randomChallengeAndHash()
	if err != nil {
		return "", time.Time{}, err
	}
	now := time.Now().UTC()
	exp := now.Add(effTTL)

	a.mu.Lock()
	defer a.mu.Unlock()
	a.purgeExpiredLocked(now)
	a.challenges = append(a.challenges, challengeEntry{
		hash:        digest,
		purpose:     purpose,
		principalID: strings.TrimSpace(principalID),
		expiresAt:   exp,
	})
	return ch, exp, nil
}

// VerifyRegistration consumes a register challenge and checks WebAuthn clientDataJSON.
func (a *PasskeyAdapter) VerifyRegistration(challenge, origin string, clientDataJSON []byte, now time.Time) error {
	if _, err := a.consumeChallenge("register", "", challenge, now); err != nil {
		return err
	}
	return verifyClientDataJSON(clientDataJSON, "webauthn.create", challenge, origin)
}

// VerifyAssertion consumes an assert challenge and verifies ES256 or Ed25519 signatures.
func (a *PasskeyAdapter) VerifyAssertion(challenge, origin string, pubKeyBytes, authenticatorData, clientDataJSON, signature []byte, now time.Time) error {
	if _, err := a.consumeChallenge("assert", "", challenge, now); err != nil {
		return err
	}
	if err := verifyClientDataJSON(clientDataJSON, "webauthn.get", challenge, origin); err != nil {
		return err
	}
	if len(authenticatorData) < 37 || (authenticatorData[32]&0x01) == 0 {
		return errors.New("invalid WebAuthn authenticatorData or missing user presence bit")
	}
	clientHash := sha256.Sum256(clientDataJSON)
	signed := make([]byte, len(authenticatorData)+len(clientHash))
	copy(signed, authenticatorData)
	copy(signed[len(authenticatorData):], clientHash[:])

	pub, err := parsePasskeyPublicKey(pubKeyBytes)
	if err != nil {
		return err
	}
	switch k := pub.(type) {
	case *ecdsa.PublicKey:
		digest := sha256.Sum256(signed)
		if !ecdsa.VerifyASN1(k, digest[:], signature) {
			return errors.New("invalid ES256 passkey signature")
		}
		return nil
	case ed25519.PublicKey:
		if !ed25519.Verify(k, signed, signature) {
			return errors.New("invalid Ed25519 passkey signature")
		}
		return nil
	default:
		return errors.New("unsupported passkey public key type")
	}
}

func (a *PasskeyAdapter) consumeChallenge(purpose, principalID, challenge string, now time.Time) (challengeEntry, error) {
	return consumeChallengeEntry(&a.mu, &a.challenges, purpose, principalID, challenge, now)
}

func (a *PasskeyAdapter) purgeExpiredLocked(now time.Time) {
	purgeChallengeEntries(&a.challenges, now)
}

// BotKeypairAdapter exchanges Ed25519 keypair signatures for short-lived tokens.
type BotKeypairAdapter struct {
	mu         sync.Mutex
	challenges []challengeEntry
}

// BeginChallenge issues a single-use challenge bound to principalID.
func (a *BotKeypairAdapter) BeginChallenge(principalID string, ttl time.Duration) (string, time.Time, error) {
	pid := strings.TrimSpace(principalID)
	if pid == "" {
		return "", time.Time{}, errors.New("principal_id is required")
	}
	effTTL, err := boundChallengeTTL(ttl)
	if err != nil {
		return "", time.Time{}, err
	}
	ch, digest, err := randomChallengeAndHash()
	if err != nil {
		return "", time.Time{}, err
	}
	now := time.Now().UTC()
	exp := now.Add(effTTL)

	a.mu.Lock()
	defer a.mu.Unlock()
	purgeChallengeEntries(&a.challenges, now)
	a.challenges = append(a.challenges, challengeEntry{hash: digest, purpose: "bot", principalID: pid, expiresAt: exp})
	return ch, exp, nil
}

// Exchange verifies the Ed25519 challenge signature and mints a <=15m PASETO token.
func (a *BotKeypairAdapter) Exchange(priv ed25519.PrivateKey, footerKID, principalID, challenge string, pubKey ed25519.PublicKey, signature []byte, cap Capability, now time.Time) (string, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	pid := strings.TrimSpace(principalID)
	if _, err := consumeChallengeEntry(&a.mu, &a.challenges, "bot", pid, challenge, now); err != nil {
		return "", err
	}
	if len(pubKey) != ed25519.PublicKeySize {
		return "", fmt.Errorf("invalid bot Ed25519 public key length %d", len(pubKey))
	}
	if !ed25519.Verify(pubKey, []byte(challenge), signature) {
		return "", errors.New("invalid bot keypair signature")
	}
	cap.PrincipalID = pid
	if cap.PrincipalType == "" {
		cap.PrincipalType = "reconciler"
	}
	if cap.PrincipalType != "agent" && cap.PrincipalType != "reconciler" {
		return "", fmt.Errorf("bot keypair principal_type must be agent or reconciler, got %q", cap.PrincipalType)
	}
	if cap.IssuedAt.IsZero() {
		cap.IssuedAt = now.UTC()
	}
	if cap.ExpiresAt.IsZero() {
		cap.ExpiresAt = cap.IssuedAt.Add(maxAgentTTL)
	}
	if err := validateCapabilityClaims(cap, now); err != nil {
		return "", err
	}
	payload, err := json.Marshal(cap)
	if err != nil {
		return "", fmt.Errorf("marshal bot capability: %w", err)
	}
	var footer []byte
	if footerKID != "" {
		footer, err = json.Marshal(map[string]string{"kid": footerKID})
		if err != nil {
			return "", err
		}
	}
	return SignToken(priv, footer, payload, nil)
}

// UserPassAdapter provides opt-in PBKDF2 password auth forbidden under enterprise.
type UserPassAdapter struct {
	policyProfile string
	enabled       bool
}

// NewUserPassAdapter constructs a UserPassAdapter and rejects enterprise enablement.
func NewUserPassAdapter(policyProfile string, enabled bool) (*UserPassAdapter, error) {
	if policyProfile != "standard" && policyProfile != "enterprise" {
		return nil, fmt.Errorf("policy_profile must be standard or enterprise, got %q", policyProfile)
	}
	if policyProfile == "enterprise" && enabled {
		return nil, fmt.Errorf("%w: userpass adapter is forbidden under policy_profile enterprise", ErrAuthPolicyViolation)
	}
	return &UserPassAdapter{policyProfile: policyProfile, enabled: enabled}, nil
}

// HashPassword derives a PBKDF2-SHA256 hash using 600,000 iterations and a 16-byte salt.
func (a *UserPassAdapter) HashPassword(password string) ([]byte, error) {
	if err := a.checkAllowed(); err != nil {
		return nil, err
	}
	if password == "" {
		return nil, errors.New("password must not be empty")
	}
	salt := make([]byte, pbkdf2SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, pbkdf2Iterations, pbkdf2KeyLen)
	if err != nil {
		return nil, err
	}
	encoded := fmt.Sprintf("%s$%d$%s$%s", pbkdf2Prefix, pbkdf2Iterations, base64.RawURLEncoding.EncodeToString(salt), base64.RawURLEncoding.EncodeToString(key))
	return []byte(encoded), nil
}

// VerifyPassword checks password against an encoded PBKDF2-SHA256 hash in constant time.
func (a *UserPassAdapter) VerifyPassword(password string, encoded []byte) error {
	if err := a.checkAllowed(); err != nil {
		return err
	}
	parts := strings.Split(string(encoded), "$")
	if len(parts) != 4 || parts[0] != pbkdf2Prefix {
		return errors.New("invalid password hash format")
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < pbkdf2Iterations {
		return errors.New("invalid password hash iteration count")
	}
	salt, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(salt) < pbkdf2SaltLen {
		return errors.New("invalid password hash salt")
	}
	want, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil || len(want) != pbkdf2KeyLen {
		return errors.New("invalid password hash digest")
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iter, len(want))
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return errors.New("invalid username or password")
	}
	return nil
}

func (a *UserPassAdapter) checkAllowed() error {
	if a == nil || !a.enabled || a.policyProfile == "enterprise" {
		return fmt.Errorf("%w: userpass adapter is disabled", ErrAuthPolicyViolation)
	}
	return nil
}

func boundChallengeTTL(ttl time.Duration) (time.Duration, error) {
	if ttl == 0 {
		return defaultChallengeTTL, nil
	}
	if ttl < 0 || ttl > maxChallengeTTL {
		return 0, fmt.Errorf("challenge TTL %s exceeds %s", ttl, maxChallengeTTL)
	}
	return ttl, nil
}

func randomChallengeAndHash() (string, [32]byte, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", [32]byte{}, err
	}
	ch := base64.RawURLEncoding.EncodeToString(raw[:])
	return ch, sha256.Sum256([]byte(ch)), nil
}

func consumeChallengeEntry(mu *sync.Mutex, entries *[]challengeEntry, purpose, principalID, challenge string, now time.Time) (challengeEntry, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if strings.TrimSpace(challenge) == "" {
		return challengeEntry{}, errors.New("challenge is required")
	}
	digest := sha256.Sum256([]byte(challenge))

	mu.Lock()
	defer mu.Unlock()
	purgeChallengeEntries(entries, now)

	matchIdx := -1
	for i := range *entries {
		ent := (*entries)[i]
		if subtle.ConstantTimeCompare(ent.hash[:], digest[:]) == 1 && ent.purpose == purpose && (principalID == "" || ent.principalID == principalID) {
			matchIdx = i
		}
	}
	if matchIdx < 0 {
		return challengeEntry{}, errors.New("invalid or expired challenge")
	}
	ent := (*entries)[matchIdx]
	*entries = append((*entries)[:matchIdx], (*entries)[matchIdx+1:]...)
	if now.After(ent.expiresAt) {
		return challengeEntry{}, errors.New("invalid or expired challenge")
	}
	return ent, nil
}

func purgeChallengeEntries(entries *[]challengeEntry, now time.Time) {
	list := *entries
	kept := list[:0]
	for _, ent := range list {
		if !now.After(ent.expiresAt) {
			kept = append(kept, ent)
		}
	}
	*entries = kept
}

func verifyClientDataJSON(raw []byte, wantType, wantChallenge, wantOrigin string) error {
	var cd struct {
		Type      string `json:"type"`
		Challenge string `json:"challenge"`
		Origin    string `json:"origin"`
	}
	if err := json.Unmarshal(raw, &cd); err != nil {
		return fmt.Errorf("decode clientDataJSON: %w", err)
	}
	if cd.Type != wantType {
		return fmt.Errorf("unexpected WebAuthn type %q", cd.Type)
	}
	if subtle.ConstantTimeCompare([]byte(cd.Challenge), []byte(wantChallenge)) != 1 {
		return errors.New("WebAuthn challenge mismatch")
	}
	if wantOrigin != "" && cd.Origin != wantOrigin {
		return fmt.Errorf("WebAuthn origin mismatch: got %q", cd.Origin)
	}
	return nil
}

func parsePasskeyPublicKey(raw []byte) (any, error) {
	if len(raw) == ed25519.PublicKeySize {
		pub := make(ed25519.PublicKey, ed25519.PublicKeySize)
		copy(pub, raw)
		return pub, nil
	}
	if len(raw) == 65 && raw[0] == 0x04 {
		x := new(big.Int).SetBytes(raw[1:33])
		y := new(big.Int).SetBytes(raw[33:65])
		if !elliptic.P256().IsOnCurve(x, y) {
			return nil, errors.New("P-256 public key point is not on curve")
		}
		return &ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}, nil
	}
	pub, err := x509.ParsePKIXPublicKey(raw)
	if err != nil {
		return nil, fmt.Errorf("parse passkey public key: %w", err)
	}
	switch k := pub.(type) {
	case *ecdsa.PublicKey:
		if k.Curve != elliptic.P256() {
			return nil, errors.New("only P-256 ECDSA passkey keys are supported")
		}
		return k, nil
	case ed25519.PublicKey:
		return k, nil
	default:
		return nil, fmt.Errorf("unsupported passkey public key algorithm %T", pub)
	}
}
