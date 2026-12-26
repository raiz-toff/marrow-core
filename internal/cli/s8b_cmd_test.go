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

func TestExtensionSearchAndDBCLIFlags(t *testing.T) {
	dir := t.TempDir()
	catYAML := `
api_version: marrow.catalog/v1
catalog_id: marrow.store
generated_at: "2026-12-25T23:00:00Z"
entries:
  - id: acme.cobalt
    kind: theme
    title: Cobalt Blueprint
    description: Zinc cobalt theme
    publisher: acme
    latest_version: 1.0.0
    versions:
      - version: 1.0.0
        download_url: https://example.com/cobalt.tar.gz
        bundle_digest: sha256:0000000000000000000000000000000000000000000000000000000000000000
  - id: net.dcim
    kind: pack
    title: Network DCIM
    description: Devices and racks
    publisher: marrow
    latest_version: 1.0.0
    versions:
      - version: 1.0.0
        download_url: oci://ghcr.io/marrow/net-dcim:1.0.0
        bundle_digest: sha256:1111111111111111111111111111111111111111111111111111111111111111
`
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signed, _, err := schema.SignManifestYAML([]byte(catYAML), priv, "k1")
	if err != nil {
		t.Fatal(err)
	}
	catPath := filepath.Join(dir, "catalog.yaml")
	if err := os.WriteFile(catPath, signed, 0o600); err != nil {
		t.Fatal(err)
	}
	pubPath := filepath.Join(dir, "pub.json")
	pubRaw, _ := json.Marshal(map[string]string{"k1": base64.StdEncoding.EncodeToString(pub)})
	if err := os.WriteFile(pubPath, pubRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	if code := RunExtensionSearch([]string{"--catalog", catPath, "--kind", "theme", "--pubkeys", pubPath, "--json", "cobalt"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), `"acme.cobalt"`) || strings.Contains(out.String(), `"net.dcim"`) {
		t.Fatalf("extension search exit=%d out=%s err=%s", code, out.String(), errBuf.String())
	}
	errBuf.Reset()
	if code := RunExtensionSearch([]string{"--catalog", "http://insecure.example.com/catalog.yaml"}, &out, &errBuf); code != 1 {
		t.Fatalf("insecure http catalog exit=%d want=1", code)
	}

	// DB CLI validation and DSN password masking.
	t.Setenv("MARROW_DSN", "")
	errBuf.Reset()
	if code := RunDBMaintenance(nil, &out, &errBuf); code != 2 {
		t.Fatalf("db maintenance missing dsn exit=%d want=2", code)
	}
	errBuf.Reset()
	if code := RunDBMaintenance([]string{"--dsn", "postgres://u:secretdbpw@127.0.0.1:1/db?connect_timeout=1", "--dry-run"}, &out, &errBuf); code != 2 {
		t.Fatalf("db maintenance unreachable exit=%d want=2 stderr=%s", code, errBuf.String())
	}
	if strings.Contains(errBuf.String(), "secretdbpw") {
		t.Fatalf("DSN password leaked in db maintenance: %s", errBuf.String())
	}

	errBuf.Reset()
	if code := RunDBRotateRestoreEpoch(nil, &out, &errBuf); code != 2 {
		t.Fatalf("rotate-restore-epoch missing dsn exit=%d want=2", code)
	}
	errBuf.Reset()
	if code := RunDBRotateRestoreEpoch([]string{"--dsn", "postgres://u:secretdbpw@127.0.0.1:1/db?connect_timeout=1"}, &out, &errBuf); code != 2 {
		t.Fatalf("rotate-restore-epoch unreachable exit=%d want=2 stderr=%s", code, errBuf.String())
	}
	if strings.Contains(errBuf.String(), "secretdbpw") {
		t.Fatalf("DSN password leaked in rotate-restore-epoch: %s", errBuf.String())
	}
}
