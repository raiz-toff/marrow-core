package cli

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marrow-nsot/marrow/internal/schema"
)

func TestInitThemeBuildAndSign(t *testing.T) {
	base := t.TempDir()
	themeDir := filepath.Join(base, "acme-zinc")
	var out, errBuf bytes.Buffer
	if code := RunInitTheme([]string{"--out", themeDir, "acme.zinc"}, &out, &errBuf); code != 0 {
		t.Fatalf("init theme exit=%d stderr=%s", code, errBuf.String())
	}
	raw, err := os.ReadFile(filepath.Join(themeDir, "theme.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if _, diags := schema.LoadThemePack(raw); len(diags) != 0 {
		t.Fatalf("scaffolded theme.yaml invalid: %+v", diags)
	}

	// Build deterministic .tar.gz bundle.
	archive := filepath.Join(base, "acme.zinc.tar.gz")
	out.Reset()
	errBuf.Reset()
	if code := RunExtensionBuild([]string{"--out", archive, "--json", themeDir}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), `"bundle_digest"`) {
		t.Fatalf("extension build exit=%d out=%s err=%s", code, out.String(), errBuf.String())
	}

	// Sign manifest with Ed25519 private key.
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(base, "priv.hex")
	if err := os.WriteFile(keyPath, []byte(hex.EncodeToString(priv.Seed())), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	if code := RunExtensionSign([]string{"--key", keyPath, "--key-id", "k1", "--json", themeDir}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), `"signed"`) {
		t.Fatalf("extension sign exit=%d out=%s err=%s", code, out.String(), errBuf.String())
	}
	signedRaw, err := os.ReadFile(filepath.Join(themeDir, "theme.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if tp, diags := schema.LoadThemePack(signedRaw); len(diags) != 0 || tp.Signature == nil {
		t.Fatalf("signed theme.yaml failed validation: %+v", diags)
	}
}
