package schema

import (
	"archive/tar"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBundleTarGz_DeterministicAndSafe(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("beta"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("alpha"), 0o600); err != nil {
		t.Fatal(err)
	}
	out1 := filepath.Join(t.TempDir(), "one.tar.gz")
	out2 := filepath.Join(t.TempDir(), "two.tar.gz")
	d1, assets1, err := BuildDeterministicTarGz(dir, out1)
	if err != nil {
		t.Fatal(err)
	}
	d2, _, err := BuildDeterministicTarGz(dir, out2)
	if err != nil {
		t.Fatal(err)
	}
	if d1 != d2 || len(assets1) != 2 {
		t.Fatalf("bundle not deterministic: d1=%s d2=%s assets=%+v", d1, d2, assets1)
	}
	extracted, err := ExtractSafeTarGz(out1)
	if err != nil || string(extracted["a.txt"]) != "alpha" || string(extracted["b.txt"]) != "beta" {
		t.Fatalf("ExtractSafeTarGz failed: err=%v got=%+v", err, extracted)
	}

	// Reject path traversal and symlinks in crafted tar.gz archives.
	for _, tc := range []struct {
		name string
		hdr  *tar.Header
		body string
	}{
		{"traversal", &tar.Header{Name: "../escape.txt", Mode: 0o644, Size: 2}, "no"},
		{"absolute", &tar.Header{Name: "/etc/passwd", Mode: 0o644, Size: 2}, "no"},
		{"symlink", &tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}, ""},
	} {
		badPath := filepath.Join(t.TempDir(), tc.name+".tar.gz")
		f, err := os.Create(badPath)
		if err != nil {
			t.Fatal(err)
		}
		gw := gzip.NewWriter(f)
		tw := tar.NewWriter(gw)
		_ = tw.WriteHeader(tc.hdr)
		if tc.body != "" {
			_, _ = tw.Write([]byte(tc.body))
		}
		_ = tw.Close()
		_ = gw.Close()
		_ = f.Close()
		if _, err := ExtractSafeTarGz(badPath); err == nil {
			t.Fatalf("expected ExtractSafeTarGz to reject %s", tc.name)
		}
	}
}

func TestSignManifestYAML_AndVerifyThemePack(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signed, dig, err := SignManifestYAML([]byte(validThemePackYAML), priv, "k1")
	if err != nil || !strings.HasPrefix(dig, "sha256:") {
		t.Fatalf("SignManifestYAML failed: dig=%q err=%v", dig, err)
	}
	tp, diags := LoadThemePack(signed)
	if len(diags) != 0 || tp.Signature == nil {
		t.Fatalf("signed theme pack failed LoadThemePack: %+v", diags)
	}
	if d := verifyOptionalSignature("theme.yaml", signed, tp.Signature, LintOptions{PubKeys: map[string]ed25519.PublicKey{"k1": pub}, RequirePubKeys: true}, "THEME_PACK"); len(d) != 0 {
		t.Fatalf("expected valid Ed25519 verification, got %+v", d)
	}

	// Tampered content must fail digest mismatch.
	tampered := strings.Replace(string(signed), "cobalt", "evil", 1)
	tampered = strings.Replace(tampered, "compact", "default", 1)
	if _, d := LoadThemePack([]byte(tampered)); !hasDiagCode(LintReport{Diagnostics: d}, "THEME_PACK_DIGEST_MISMATCH") {
		t.Fatalf("expected THEME_PACK_DIGEST_MISMATCH on tamper, got %+v", d)
	}
}
