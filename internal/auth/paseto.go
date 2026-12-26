package auth

import (
	"bytes"
	"crypto/ed25519"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	pasetoV4Header = "v4.public."
	maxClockSkew   = 30 * time.Second
	maxAgentTTL    = 15 * time.Minute
	maxHumanTTL    = time.Hour
	maxJSONDepth   = 64
	paeLenMask     = uint64(0x7FFFFFFFFFFFFFFF)
)

// SchemaScope limits a capability to one kind and optional field mask.
type SchemaScope struct {
	PackID       string   `json:"pack_id"`
	Kind         string   `json:"kind"`
	FieldMask    []string `json:"field_mask"`
	EntityFilter string   `json:"entity_filter"`
}

// Capability holds signed least-privilege permissions for one principal.
type Capability struct {
	CapVersion            string        `json:"cap_version"`
	TokenID               string        `json:"token_id"`
	PrincipalID           string        `json:"principal_id"`
	ActorID               string        `json:"actor_id,omitempty"`
	PrincipalType         string        `json:"principal_type"`
	IssuedAt              time.Time     `json:"iat"`
	NotBefore             *time.Time    `json:"nbf,omitempty"`
	ExpiresAt             time.Time     `json:"exp"`
	AllowedNamespaces     []string      `json:"allowed_namespaces"`
	AllowedBranches       []string      `json:"allowed_branches"`
	AllowedPlanes         []string      `json:"allowed_planes"`
	AllowedOperations     []string      `json:"allowed_operations"`
	SchemaScopes          []SchemaScope `json:"schema_scopes"`
	MaxEntitiesBatch      int           `json:"max_entities_per_batch"`
	MaxMutationsPerMinute int           `json:"max_mutations_per_minute,omitempty"`
	DelegationDepth       int           `json:"delegation_depth"`
}

// KeyEntry pairs an Ed25519 public key with its identifier and validity window.
type KeyEntry struct {
	KID       string
	PublicKey ed25519.PublicKey
	NotBefore time.Time
	NotAfter  time.Time
}

// Verifier checks PASETO v4.public tokens against configured Ed25519 keys.
type Verifier struct {
	keys []KeyEntry
}

// NewVerifier builds a Verifier from a non-empty list of Ed25519 public keys.
func NewVerifier(keys []KeyEntry) (*Verifier, error) {
	if len(keys) == 0 {
		return nil, errors.New("at least one public key is required")
	}
	copied := make([]KeyEntry, len(keys))
	for i, k := range keys {
		if len(k.PublicKey) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("key %q has invalid Ed25519 length %d", k.KID, len(k.PublicKey))
		}
		if !k.NotBefore.IsZero() && !k.NotAfter.IsZero() && k.NotAfter.Before(k.NotBefore) {
			return nil, fmt.Errorf("key %q has NotAfter before NotBefore", k.KID)
		}
		pub := make(ed25519.PublicKey, ed25519.PublicKeySize)
		copy(pub, k.PublicKey)
		copied[i] = KeyEntry{KID: k.KID, PublicKey: pub, NotBefore: k.NotBefore, NotAfter: k.NotAfter}
	}
	return &Verifier{keys: copied}, nil
}

// SignToken signs payload, footer, and implicitAssertion as a PASETO v4.public token.
func SignToken(priv ed25519.PrivateKey, footer, payload, implicitAssertion []byte) (string, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return "", fmt.Errorf("invalid Ed25519 private key length %d", len(priv))
	}
	sig := ed25519.Sign(priv, preAuthEncode([]byte(pasetoV4Header), payload, footer, implicitAssertion))
	body := make([]byte, len(payload)+len(sig))
	copy(body, payload)
	copy(body[len(payload):], sig)
	tok := pasetoV4Header + base64.RawURLEncoding.EncodeToString(body)
	if len(footer) > 0 {
		tok += "." + base64.RawURLEncoding.EncodeToString(footer)
	}
	return tok, nil
}

// VerifyRaw verifies a PASETO v4.public signature and JSON payload structure.
func (v *Verifier) VerifyRaw(token string, implicitAssertion []byte) (payload, footer []byte, err error) {
	return v.verifyCore(token, implicitAssertion, time.Time{})
}

// Verify validates signature, key window, timestamps, TTL, and agent restrictions.
func (v *Verifier) Verify(token string, now time.Time) (Capability, error) {
	payload, _, err := v.verifyCore(token, nil, now)
	if err != nil {
		return Capability{}, err
	}
	var cap Capability
	if err := json.Unmarshal(payload, &cap); err != nil {
		return Capability{}, fmt.Errorf("decode capability: %w", err)
	}
	if err := validateCapabilityClaims(cap, now); err != nil {
		return Capability{}, err
	}
	return cap, nil
}

// AllowsNamespace reports whether c grants access to nsID.
func (c Capability) AllowsNamespace(nsID string) bool {
	return nsID != "" && allowsEntry(c.AllowedNamespaces, nsID)
}

// AllowsBranch reports whether c grants access to the target branch.
func (c Capability) AllowsBranch(branchName string, branchID int64) bool {
	idStr, isMain := strconv.FormatInt(branchID, 10), branchID == 0 || branchName == "main"
	for _, a := range c.AllowedBranches {
		if a == "*" || (isMain && (a == "main" || a == "0")) || (branchName != "" && a == branchName) || a == idStr {
			return true
		}
	}
	return false
}

// AllowsPlane reports whether c grants access to plane.
func (c Capability) AllowsPlane(plane string) bool {
	return plane != "" && allowsEntry(c.AllowedPlanes, plane)
}

// AllowsOperation reports whether c grants access to op.
func (c Capability) AllowsOperation(op string) bool {
	return op != "" && allowsEntry(c.AllowedOperations, op)
}

func (v *Verifier) verifyCore(token string, implicitAssertion []byte, now time.Time) ([]byte, []byte, error) {
	payload, sig, footer, err := parseToken(token)
	if err != nil {
		return nil, nil, err
	}
	if err := validateUniqueJSONObject(payload); err != nil {
		return nil, nil, fmt.Errorf("invalid payload JSON: %w", err)
	}
	kid, hasKID, err := extractFooterKID(footer)
	if err != nil {
		return nil, nil, err
	}
	candidates := v.selectKeys(kid, hasKID, now)
	if len(candidates) == 0 {
		return nil, nil, errors.New("no valid verification key")
	}
	m2 := preAuthEncode([]byte(pasetoV4Header), payload, footer, implicitAssertion)
	for _, k := range candidates {
		if ed25519.Verify(k.PublicKey, m2, sig) {
			return payload, footer, nil
		}
	}
	return nil, nil, errors.New("invalid token signature")
}

func (v *Verifier) selectKeys(kid string, hasKID bool, now time.Time) []KeyEntry {
	checkTime := !now.IsZero()
	out := make([]KeyEntry, 0, len(v.keys))
	for _, k := range v.keys {
		if hasKID && (len(k.KID) != len(kid) || subtle.ConstantTimeCompare([]byte(k.KID), []byte(kid)) != 1) {
			continue
		}
		if checkTime && ((!k.NotBefore.IsZero() && now.Before(k.NotBefore)) || (!k.NotAfter.IsZero() && now.After(k.NotAfter))) {
			continue
		}
		out = append(out, k)
	}
	return out
}

func allowsEntry(allowed []string, target string) bool {
	for _, a := range allowed {
		if a == "*" || a == target {
			return true
		}
	}
	return false
}

func parseToken(token string) ([]byte, []byte, []byte, error) {
	if strings.ContainsAny(token, " \t\r\n=") {
		return nil, nil, nil, errors.New("token contains whitespace or padding")
	}
	parts := strings.Split(token, ".")
	if (len(parts) != 3 && len(parts) != 4) || parts[0] != "v4" || parts[1] != "public" || parts[2] == "" {
		return nil, nil, nil, errors.New("invalid PASETO v4.public token format")
	}
	strict := base64.RawURLEncoding.Strict()
	body, err := strict.DecodeString(parts[2])
	if err != nil || len(body) < ed25519.SignatureSize {
		return nil, nil, nil, errors.New("invalid token body encoding")
	}
	split := len(body) - ed25519.SignatureSize
	if len(parts) == 3 {
		return body[:split], body[split:], []byte{}, nil
	}
	if parts[3] == "" {
		return nil, nil, nil, errors.New("token has empty trailing footer")
	}
	footer, err := strict.DecodeString(parts[3])
	if err != nil || len(footer) == 0 {
		return nil, nil, nil, errors.New("invalid token footer encoding")
	}
	return body[:split], body[split:], footer, nil
}

func preAuthEncode(parts ...[]byte) []byte {
	var b [8]byte
	buf := make([]byte, 0, 8+len(parts)*8)
	binary.LittleEndian.PutUint64(b[:], uint64(len(parts))&paeLenMask)
	buf = append(buf, b[:]...)
	for _, p := range parts {
		binary.LittleEndian.PutUint64(b[:], uint64(len(p))&paeLenMask)
		buf = append(buf, b[:]...)
		buf = append(buf, p...)
	}
	return buf
}

func extractFooterKID(footer []byte) (string, bool, error) {
	if len(footer) == 0 {
		return "", false, nil
	}
	if err := validateUniqueJSONObject(footer); err != nil {
		return "", false, fmt.Errorf("invalid footer JSON: %w", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(footer, &fields); err != nil {
		return "", false, fmt.Errorf("decode footer JSON: %w", err)
	}
	raw, ok := fields["kid"]
	if !ok {
		return "", false, nil
	}
	var kid string
	if err := json.Unmarshal(raw, &kid); err != nil || kid == "" {
		return "", false, errors.New("footer kid must be a non-empty string")
	}
	return kid, true, nil
}

func validateCapabilityClaims(c Capability, now time.Time) error {
	if strings.TrimSpace(c.PrincipalID) == "" {
		return errors.New("capability requires non-empty principal_id")
	}
	if c.IssuedAt.IsZero() || c.ExpiresAt.IsZero() {
		return errors.New("capability requires non-zero iat and exp")
	}
	if c.NotBefore != nil && now.Add(maxClockSkew).Before(*c.NotBefore) {
		return errors.New("capability not yet valid")
	}
	if !now.Before(c.ExpiresAt) || c.IssuedAt.After(now.Add(maxClockSkew)) {
		return errors.New("capability timestamp out of validity window")
	}
	ttl := c.ExpiresAt.Sub(c.IssuedAt)
	if ttl <= 0 {
		return errors.New("capability exp must be after iat")
	}
	switch c.PrincipalType {
	case "agent", "reconciler":
		if ttl > maxAgentTTL {
			return fmt.Errorf("%s token TTL %s exceeds %s", c.PrincipalType, ttl, maxAgentTTL)
		}
	case "human", "system":
		if ttl > maxHumanTTL {
			return fmt.Errorf("%s token TTL %s exceeds %s", c.PrincipalType, ttl, maxHumanTTL)
		}
	default:
		return fmt.Errorf("unknown principal_type %q", c.PrincipalType)
	}
	if c.PrincipalType == "agent" {
		if c.AllowsOperation("revert:force") || c.AllowsOperation("read:untrusted_text") {
			return errors.New("agent capability cannot hold break-glass operation")
		}
		if c.AllowsBranch("main", 0) && hasWriteOperation(c.AllowedOperations) {
			return errors.New("agent capability cannot hold write access to main")
		}
	}
	return nil
}

func hasWriteOperation(ops []string) bool {
	for _, op := range ops {
		if strings.HasPrefix(op, "write") || strings.HasPrefix(op, "revert") || strings.HasPrefix(op, "merge") {
			return true
		}
		switch op {
		case "*", "create", "update", "delete", "commit", "ingest",
			"branch.open", "branch.patch", "proposal.submit", "proposal.revert",
			"rebase_branch", "branch.abort", "pool.allocate_next", "drift.adopt_to_branch",
			"patch", "propose", "rebase", "abort", "adopt", "allocate":
			return true
		}
	}
	return false
}

func validateUniqueJSONObject(data []byte) error {
	if !utf8.Valid(data) {
		return errors.New("payload is not valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return errors.New("JSON value must be an object")
	}
	if err := walkJSONContainer(dec, '{', 1); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing data after JSON object")
	}
	return nil
}

func walkJSONContainer(dec *json.Decoder, open json.Delim, depth int) error {
	if depth > maxJSONDepth {
		return errors.New("JSON nesting exceeds maximum depth")
	}
	var seen map[string]struct{}
	wantClose := json.Delim(']')
	if open == '{' {
		seen, wantClose = make(map[string]struct{}), '}'
	}
	for dec.More() {
		if seen != nil {
			keyTok, err := dec.Token()
			key, ok := keyTok.(string)
			if err != nil || !ok {
				return errors.New("JSON object key must be a string")
			}
			if _, dup := seen[key]; dup {
				return fmt.Errorf("duplicate JSON key %q", key)
			}
			seen[key] = struct{}{}
		}
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		if d, ok := tok.(json.Delim); ok {
			if err := walkJSONContainer(dec, d, depth+1); err != nil {
				return err
			}
		}
	}
	end, err := dec.Token()
	if d, ok := end.(json.Delim); err != nil || !ok || d != wantClose {
		return fmt.Errorf("expected closing JSON delimiter %q", wantClose)
	}
	return nil
}
