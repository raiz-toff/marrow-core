package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCatalogHTTP_UnconfiguredAndQuery(t *testing.T) {
	baseSrv, baseStore, priv := newAuthTestServer(t, standardACLYAML, true)
	cap, _ := baseSrv.buildIssuedCapability("usr_alice", "human", "", 0, baseSrv.now().UTC())
	tok, _ := signCapToken(priv, "k1", cap)

	// Unconfigured returns empty entries cleanly.
	rEmpty := doJSONReq(baseSrv, http.MethodGet, "/v1/extensions/catalog", tok, nil)
	if rEmpty.Code != 200 || !strings.Contains(rEmpty.Body.String(), `"catalog_id":""`) || !strings.Contains(rEmpty.Body.String(), `"entries":[]`) {
		t.Fatalf("unconfigured catalog status=%d body=%s", rEmpty.Code, rEmpty.Body.String())
	}

	catPath := filepath.Join(t.TempDir(), "catalog.yaml")
	catYAML := `
api_version: marrow.catalog/v1
catalog_id: marrow.store
generated_at: "2026-12-25T23:00:00Z"
entries:
  - id: acme.cobalt
    kind: theme
    title: Cobalt Theme
    description: Zinc cobalt
    publisher: acme
    latest_version: 1.0.0
    versions:
      - version: 1.0.0
        download_url: https://example.com/cobalt.tar.gz
        bundle_digest: sha256:0000000000000000000000000000000000000000000000000000000000000000
  - id: net.ipam
    kind: pack
    title: Net IPAM
    description: Prefix pools
    publisher: marrow
    latest_version: 1.0.0
    versions:
      - version: 1.0.0
        download_url: oci://ghcr.io/marrow/net-ipam:1.0.0
        bundle_digest: sha256:1111111111111111111111111111111111111111111111111111111111111111
`
	if err := os.WriteFile(catPath, []byte(catYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(Config{
		Store: baseStore, Verifier: baseSrv.verifier, ACLStore: baseSrv.aclStore,
		CatalogPath: catPath, Now: baseSrv.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := doJSONReq(srv, http.MethodGet, "/v1/extensions/catalog?q=cobalt&kind=theme", tok, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"acme.cobalt"`) || strings.Contains(rec.Body.String(), `"net.ipam"`) {
		t.Fatalf("filtered catalog status=%d body=%s", rec.Code, rec.Body.String())
	}
}
