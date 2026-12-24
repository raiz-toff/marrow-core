package schema

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

var validMigrationOps = map[string]bool{
	"set_default_if_null": true,
	"clamp_range":         true,
	"reject_on_cycle":     true,
}

// CanonicalMigrationDigestYAML returns the canonical sha256 digest for a migration YAML file.
func CanonicalMigrationDigestYAML(raw []byte) (string, error) {
	var m migrationBundle
	if diags := decodeYAMLStrict("migration.yaml", raw, &m, false); len(diags) > 0 {
		return "", fmt.Errorf("%s", diags[0].Message)
	}
	_, digest, err := canonicalMigrationPayload(&m)
	return digest, err
}

func canonicalMigrationPayload(m *migrationBundle) ([]byte, string, error) {
	payload, err := json.Marshal(struct {
		APIVersion  string          `json:"api_version"`
		PackID      string          `json:"pack_id"`
		FromVersion string          `json:"from_version"`
		ToVersion   string          `json:"to_version"`
		Rules       []migrationRule `json:"rules"`
	}{
		APIVersion:  m.APIVersion,
		PackID:      m.PackID,
		FromVersion: m.FromVersion,
		ToVersion:   m.ToVersion,
		Rules:       m.Rules,
	})
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(payload)
	return payload, "sha256:" + hex.EncodeToString(sum[:]), nil
}

func validateMigration(fileLabel string, m *migrationBundle, opts LintOptions) []Diagnostic {
	var d []Diagnostic
	add := func(code, path, msg, hint string) { d = append(d, newError(code, path, "migration", msg, hint, nil)) }

	if m.APIVersion != "marrow.migration/v1" {
		add("INVALID_API_VERSION", fileLabel+":api_version", fmt.Sprintf("api_version %q must be marrow.migration/v1.", m.APIVersion), "Set api_version to marrow.migration/v1.")
	}
	if !packIDRe.MatchString(m.PackID) {
		add("INVALID_PACK_ID", fileLabel+":pack_id", fmt.Sprintf("pack_id %q is invalid.", m.PackID), "Use a dotted pack id such as net.core.")
	}
	if !semverRe.MatchString(m.FromVersion) || !semverRe.MatchString(m.ToVersion) {
		add("INVALID_SEMVER", fileLabel, "from_version and to_version must use SemVer 2.0.0.", "Use MAJOR.MINOR.PATCH format.")
	}
	if len(m.Rules) == 0 {
		add("EMPTY_MIGRATION_RULES", fileLabel+":rules", "Migration bundle must declare at least one rule.", "Add one or more migration rules.")
	}
	needsSig := false
	for i, r := range m.Rules {
		rp := fmt.Sprintf("%s:rules[%d]", fileLabel, i)
		if !validMigrationOps[r.Op] {
			add("INVALID_MIGRATION_OP", rp, fmt.Sprintf("Migration op %q is not supported.", r.Op), "Use set_default_if_null, clamp_range, or reject_on_cycle.")
			continue
		}
		if r.Plane == "observed" {
			d = append(d, newError("OBSERVED_PLANE_MUTATION_FORBIDDEN", rp, "migration", "Migration rules must never mutate the observed plane.", "Set plane to intended or remove the rule.", map[string]any{"op": r.Op}))
		}
		switch r.Op {
		case "clamp_range":
			needsSig = true
			if r.Plane != "intended" {
				add("INVALID_MIGRATION_PLANE", rp, "clamp_range requires plane: intended.", "Set plane to intended.")
			}
			if r.Min == nil || r.Max == nil || *r.Min > *r.Max {
				add("INVALID_MIGRATION_BOUNDS", rp, "clamp_range requires min <= max.", "Provide numeric min and max with min <= max.")
			}
		case "set_default_if_null":
			needsSig = true
			if r.Plane != "intended" {
				add("INVALID_MIGRATION_PLANE", rp, "set_default_if_null requires plane: intended.", "Set plane to intended.")
			}
			if r.Value == nil {
				add("MISSING_MIGRATION_VALUE", rp, "set_default_if_null requires a non-null value.", "Set value on the rule.")
			}
		}
	}
	if needsSig || m.Signature != nil {
		d = append(d, validateMigrationSignature(fileLabel, m, opts)...)
	}
	return d
}

func validateMigrationSignature(fileLabel string, m *migrationBundle, opts LintOptions) []Diagnostic {
	sig := m.Signature
	if sig == nil || sig.Alg != "ed25519" || strings.TrimSpace(sig.KeyID) == "" || !sha256DigestRe.MatchString(sig.Digest) {
		return []Diagnostic{newError("UNSIGNED_MIGRATION_RULE", fileLabel+":signature", "migration",
			"Migration requires ed25519 alg, key_id, sha256 digest, and 64-byte sig.",
			"Sign the migration bundle with Ed25519 before applying.", nil)}
	}
	sigBytes, ok := decodeFixedBytes(sig.Sig, ed25519.SignatureSize)
	if !ok {
		return []Diagnostic{newError("UNSIGNED_MIGRATION_RULE", fileLabel+":signature.sig", "migration",
			"Migration signature.sig must decode to 64 bytes (base64 or hex).",
			"Provide a valid 64-byte Ed25519 signature.", nil)}
	}

	payload, expectedDigest, err := canonicalMigrationPayload(m)
	if err != nil {
		return []Diagnostic{newError("MIGRATION_DIGEST_MISMATCH", fileLabel+":signature.digest", "migration",
			fmt.Sprintf("Failed to canonicalize migration payload: %s.", err.Error()),
			"Fix malformed rule values.", nil)}
	}
	if sig.Digest != expectedDigest {
		return []Diagnostic{newError("MIGRATION_DIGEST_MISMATCH", fileLabel+":signature.digest", "migration",
			"Migration signature.digest does not match canonical payload SHA-256.",
			"Recompute signature.digest over canonical migration JSON.",
			map[string]any{"expected_digest": expectedDigest, "actual_digest": sig.Digest})}
	}

	if len(opts.PubKeys) == 0 {
		if opts.RequirePubKeys {
			return []Diagnostic{newError("MIGRATION_SIGNATURE_INVALID", fileLabel+":signature", "migration",
				"Ed25519 verification requires at least one trusted public key.",
				"Provide at least one trusted Ed25519 public key.",
				map[string]any{"key_id": sig.KeyID})}
		}
		return nil
	}
	pub, found := opts.PubKeys[sig.KeyID]
	if !found || len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, payload, sigBytes) {
		return []Diagnostic{newError("MIGRATION_SIGNATURE_INVALID", fileLabel+":signature", "migration",
			fmt.Sprintf("Ed25519 verification failed for key_id %q.", sig.KeyID),
			"Sign the canonical payload with the trusted Ed25519 key.",
			map[string]any{"key_id": sig.KeyID})}
	}
	return nil
}

func decodeFixedBytes(encoded string, wantLen int) ([]byte, bool) {
	s := strings.TrimSpace(encoded)
	if s == "" {
		return nil, false
	}
	if b, err := hex.DecodeString(s); err == nil && len(b) == wantLen {
		return b, true
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil && len(b) == wantLen {
			return b, true
		}
	}
	return nil, false
}
