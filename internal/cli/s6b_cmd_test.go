package cli

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marrow-nsot/marrow/internal/schema"
)

func TestExtensionAddListRemove_AndUpgradeFlags(t *testing.T) {
	base := t.TempDir()
	ws := filepath.Join(base, "ws")
	src := filepath.Join(base, "theme-src")
	var out, errBuf bytes.Buffer
	if code := RunInitTheme([]string{"--out", src, "acme.s6"}, &out, &errBuf); code != 0 {
		t.Fatalf("init theme exit=%d stderr=%s", code, errBuf.String())
	}
	archive := filepath.Join(base, "acme.s6.tar.gz")
	if _, _, err := schema.BuildDeterministicTarGz(src, archive); err != nil {
		t.Fatal(err)
	}

	// Reject insecure http:// URL.
	errBuf.Reset()
	if code := RunExtensionAdd([]string{"--workspace", ws, "http://evil.example.com/a.tar.gz"}, &out, &errBuf); code != 1 {
		t.Fatalf("http:// ref exit=%d want=1", code)
	}

	// Reject unsigned bundle when --pubkeys is supplied.
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubPath := filepath.Join(base, "pubkeys.json")
	pubData, _ := json.Marshal(map[string]string{"k1": base64.StdEncoding.EncodeToString(pub)})
	if err := os.WriteFile(pubPath, pubData, 0o600); err != nil {
		t.Fatal(err)
	}
	errBuf.Reset()
	if code := RunExtensionAdd([]string{"--workspace", ws, "--pubkeys", pubPath, archive}, &out, &errBuf); code != 1 || !strings.Contains(errBuf.String(), "EXTENSION_UNSIGNED") {
		t.Fatalf("unsigned with pubkeys exit=%d stderr=%s", code, errBuf.String())
	}

	// Install local .tar.gz, list, then remove.
	out.Reset()
	errBuf.Reset()
	if code := RunExtensionAdd([]string{"--workspace", ws, "--json", archive}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), `"acme.s6"`) {
		t.Fatalf("extension add exit=%d out=%s err=%s", code, out.String(), errBuf.String())
	}
	out.Reset()
	if code := RunExtensionList([]string{"--workspace", ws, "--json"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), `"acme.s6"`) {
		t.Fatalf("extension list exit=%d out=%s", code, out.String())
	}
	out.Reset()
	if code := RunExtensionRemove([]string{"--workspace", ws, "--json", "acme.s6"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), `"removed"`) {
		t.Fatalf("extension remove exit=%d out=%s", code, out.String())
	}

	// Upgrade flags & DSN masking.
	t.Setenv("MARROW_DSN", "")
	errBuf.Reset()
	if code := RunWorkspaceUpgrade(nil, &out, &errBuf); code != 2 {
		t.Fatalf("upgrade missing args exit=%d want=2", code)
	}
	migPath := filepath.Join(base, "mig.yaml")
	if err := os.WriteFile(migPath, []byte("from_bundle_id: b1\nto_bundle_id: b2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	errBuf.Reset()
	if code := RunWorkspaceUpgrade([]string{"--dsn", "postgres://u:topsecretpw@127.0.0.1:1/db?connect_timeout=1", "--migration", migPath}, &out, &errBuf); code != 2 {
		t.Fatalf("upgrade unreachable exit=%d want=2 stderr=%s", code, errBuf.String())
	}
	if strings.Contains(errBuf.String(), "topsecretpw") {
		t.Fatalf("DSN password leaked in upgrade stderr: %s", errBuf.String())
	}
}
