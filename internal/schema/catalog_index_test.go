package schema

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
)

const validCatalogYAML = `
api_version: marrow.catalog/v1
catalog_id: marrow.community
generated_at: "2026-12-25T23:00:00Z"
entries:
  - id: acme.cobalt
    kind: theme
    title: Cobalt Blueprint
    description: High-contrast zinc and cobalt theme
    publisher: acme
    latest_version: 1.0.0
    color_schemes: [light, dark]
    versions:
      - version: 1.0.0
        download_url: https://example.com/acme.cobalt.tar.gz
        bundle_digest: sha256:0000000000000000000000000000000000000000000000000000000000000000
  - id: net.dcim
    kind: pack
    title: Network DCIM
    description: Racks, devices, and interfaces
    publisher: marrow
    latest_version: 1.2.0
    versions:
      - version: 1.2.0
        download_url: oci://ghcr.io/marrow/net-dcim:1.2.0
        bundle_digest: sha256:1111111111111111111111111111111111111111111111111111111111111111
`

func TestLoadAndSearchCatalogIndex(t *testing.T) {
	idx, diags := LoadCatalogIndex([]byte(validCatalogYAML), LintOptions{})
	if len(diags) != 0 || idx.CatalogID != "marrow.community" || len(idx.Entries) != 2 {
		t.Fatalf("LoadCatalogIndex failed: diags=%+v idx=%+v", diags, idx)
	}
	if got := SearchCatalog(idx, "cobalt", ""); len(got) != 1 || got[0].ID != "acme.cobalt" {
		t.Fatalf("SearchCatalog query mismatch: %+v", got)
	}
	if got := SearchCatalog(idx, "", "pack"); len(got) != 1 || got[0].ID != "net.dcim" {
		t.Fatalf("SearchCatalog kind filter mismatch: %+v", got)
	}

	// Reject insecure http:// URL and invalid digest.
	badURL := strings.Replace(validCatalogYAML, "https://example.com", "http://example.com", 1)
	if _, d := LoadCatalogIndex([]byte(badURL), LintOptions{}); !hasDiagCode(LintReport{Diagnostics: d}, "CATALOG_INVALID_URL") {
		t.Fatalf("expected CATALOG_INVALID_URL, got %+v", d)
	}
	badDig := strings.Replace(validCatalogYAML, "sha256:0000", "sha256:zzzz", 1)
	if _, d := LoadCatalogIndex([]byte(badDig), LintOptions{}); !hasDiagCode(LintReport{Diagnostics: d}, "CATALOG_INVALID_DIGEST") {
		t.Fatalf("expected CATALOG_INVALID_DIGEST, got %+v", d)
	}

	// Ed25519 sign + verify + tamper rejection.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signed, _, err := SignManifestYAML([]byte(validCatalogYAML), priv, "k1")
	if err != nil {
		t.Fatal(err)
	}
	opts := LintOptions{PubKeys: map[string]ed25519.PublicKey{"k1": pub}, RequirePubKeys: true}
	if _, d := LoadCatalogIndex(signed, opts); len(d) != 0 {
		t.Fatalf("signed catalog verification failed: %+v", d)
	}
	tampered := strings.Replace(string(signed), "Network DCIM", "Tampered DCIM", 1)
	if _, d := LoadCatalogIndex([]byte(tampered), opts); !hasDiagCode(LintReport{Diagnostics: d}, "CATALOG_DIGEST_MISMATCH") {
		t.Fatalf("expected CATALOG_DIGEST_MISMATCH, got %+v", d)
	}
}
