package schema

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	maxBundleFiles      = 512
	maxBundleTotalBytes = 32 << 20
)

// BuildDeterministicTarGz packs dir into a deterministic .tar.gz at outPath
// and returns the bundle SHA-256 digest plus per-file SHA-256 digests.
func BuildDeterministicTarGz(dir, outPath string) (string, map[string]string, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", nil, err
	}
	var relFiles []string
	var totalBytes int64
	err = filepath.WalkDir(absDir, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink %q forbidden in bundle", p)
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("non-regular file %q forbidden in bundle", p)
		}
		rel, rErr := filepath.Rel(absDir, p)
		if rErr != nil {
			return rErr
		}
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			return fmt.Errorf("path escapes bundle root: %q", rel)
		}
		info, iErr := d.Info()
		if iErr != nil {
			return iErr
		}
		totalBytes += info.Size()
		if len(relFiles)+1 > maxBundleFiles {
			return fmt.Errorf("bundle exceeds %d file limit", maxBundleFiles)
		}
		if totalBytes > maxBundleTotalBytes {
			return fmt.Errorf("bundle exceeds %d byte limit", maxBundleTotalBytes)
		}
		relFiles = append(relFiles, rel)
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	sort.Strings(relFiles)

	assetDigests := make(map[string]string, len(relFiles))
	bundleHash := sha256.New()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	gw.Header.ModTime = gw.Header.ModTime.UTC()
	tw := tar.NewWriter(gw)

	for _, rel := range relFiles {
		raw, err := os.ReadFile(filepath.Join(absDir, filepath.FromSlash(rel)))
		if err != nil {
			return "", nil, err
		}
		fSum := sha256.Sum256(raw)
		fDig := "sha256:" + hex.EncodeToString(fSum[:])
		assetDigests[rel] = fDig
		_, _ = bundleHash.Write([]byte(rel + "\x00" + fDig + "\n"))

		hdr := &tar.Header{
			Name: rel,
			Mode: 0o644,
			Size: int64(len(raw)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return "", nil, err
		}
		if _, err := tw.Write(raw); err != nil {
			return "", nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return "", nil, err
	}
	if err := gw.Close(); err != nil {
		return "", nil, err
	}
	if outPath != "" {
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			return "", nil, err
		}
		if err := os.WriteFile(outPath, buf.Bytes(), 0o644); err != nil {
			return "", nil, err
		}
	}
	return "sha256:" + hex.EncodeToString(bundleHash.Sum(nil)), assetDigests, nil
}

// ExtractSafeTarGz reads a .tar.gz archive into memory while rejecting traversal,
// absolute paths, symlinks, hardlinks, and decompression bombs.
func ExtractSafeTarGz(archivePath string) (map[string][]byte, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("open gzip: %w", err)
	}
	defer gr.Close()

	tr := tar.NewReader(gr)
	out := map[string][]byte{}
	var total int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read tar entry: %w", err)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			return nil, fmt.Errorf("link entry %q forbidden in bundle", hdr.Name)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			return nil, fmt.Errorf("unsupported tar entry type %d for %q", hdr.Typeflag, hdr.Name)
		}
		clean := path.Clean(strings.TrimSpace(hdr.Name))
		if clean == "." || clean == ".." || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "../") || strings.Contains(hdr.Name, "..") {
			return nil, fmt.Errorf("path traversal forbidden: %q", hdr.Name)
		}
		if len(out)+1 > maxBundleFiles {
			return nil, fmt.Errorf("bundle exceeds %d file limit", maxBundleFiles)
		}
		rem := maxBundleTotalBytes - total
		if rem < 0 {
			return nil, fmt.Errorf("bundle exceeds %d byte limit", maxBundleTotalBytes)
		}
		data, err := io.ReadAll(io.LimitReader(tr, rem+1))
		if err != nil {
			return nil, err
		}
		total += int64(len(data))
		if total > maxBundleTotalBytes {
			return nil, fmt.Errorf("bundle exceeds %d byte limit", maxBundleTotalBytes)
		}
		out[clean] = data
	}
	return out, nil
}

// SignManifestYAML computes a canonical SHA-256 digest over raw YAML (excluding any
// top-level signature block), signs it with Ed25519, and returns the signed YAML and digest.
func SignManifestYAML(raw []byte, priv ed25519.PrivateKey, keyID string) ([]byte, string, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, "", errors.New("invalid Ed25519 private key length")
	}
	kid := strings.TrimSpace(keyID)
	if kid == "" {
		return nil, "", errors.New("key_id is required")
	}
	unsigned, digest, err := canonicalUnsignedYAML(raw)
	if err != nil {
		return nil, "", err
	}
	sig := ed25519.Sign(priv, unsigned)
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, "", err
	}
	doc["signature"] = map[string]string{
		"alg":    "ed25519",
		"key_id": kid,
		"digest": digest,
		"sig":    base64.StdEncoding.EncodeToString(sig),
	}
	out, err := yaml.Marshal(doc)
	if err != nil {
		return nil, "", err
	}
	return out, digest, nil
}

func canonicalUnsignedYAML(raw []byte) ([]byte, string, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, "", err
	}
	if doc == nil {
		return nil, "", errors.New("manifest YAML must be a mapping")
	}
	delete(doc, "signature")
	canon, err := yaml.Marshal(doc)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(canon)
	return canon, "sha256:" + hex.EncodeToString(sum[:]), nil
}

func verifyOptionalSignature(label string, raw []byte, sig *signatureSpec, opts LintOptions, codePrefix string) []Diagnostic {
	if sig == nil {
		if opts.RequirePubKeys {
			return []Diagnostic{newError(codePrefix+"_UNSIGNED", label+":signature", "signature", "Signature is required when pubkeys are enforced.", "Sign the manifest with marrow extension sign.", nil)}
		}
		return nil
	}
	if sig.Alg != "ed25519" || strings.TrimSpace(sig.KeyID) == "" || !sha256DigestRe.MatchString(sig.Digest) {
		return []Diagnostic{newError(codePrefix+"_INVALID_SIGNATURE", label+":signature", "signature", "Malformed ed25519 signature block.", "Provide alg ed25519, key_id, sha256 digest, and sig.", nil)}
	}
	sigBytes, ok := decodeFixedBytes(sig.Sig, ed25519.SignatureSize)
	if !ok {
		return []Diagnostic{newError(codePrefix+"_INVALID_SIGNATURE", label+":signature.sig", "signature", "Signature must decode to 64 bytes.", "Re-sign with marrow extension sign.", nil)}
	}
	payload, expectedDigest, err := canonicalUnsignedYAML(raw)
	if err != nil {
		return []Diagnostic{newError(codePrefix+"_DIGEST_MISMATCH", label+":signature.digest", "signature", "Failed to canonicalize manifest.", "Fix YAML syntax.", nil)}
	}
	if sig.Digest != expectedDigest {
		return []Diagnostic{newError(codePrefix+"_DIGEST_MISMATCH", label+":signature.digest", "signature", "Manifest digest does not match signature.digest.", "Re-sign manifest after edits.", map[string]any{"expected_digest": expectedDigest, "actual_digest": sig.Digest})}
	}
	if len(opts.PubKeys) == 0 {
		if opts.RequirePubKeys {
			return []Diagnostic{newError(codePrefix+"_SIGNATURE_INVALID", label+":signature", "signature", "Trusted public key required.", "Provide --pubkeys keyring.", nil)}
		}
		return nil
	}
	pub, found := opts.PubKeys[sig.KeyID]
	if !found || len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, payload, sigBytes) {
		return []Diagnostic{newError(codePrefix+"_SIGNATURE_INVALID", label+":signature", "signature", fmt.Sprintf("Ed25519 signature verification failed for key_id %q.", sig.KeyID), "Sign with a trusted Ed25519 key.", map[string]any{"key_id": sig.KeyID})}
	}
	return nil
}
