package cli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDataCLI_ImportExportAndStarterPacks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/branches/0/import":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"branch_id":42,"staged_count":1,"skipped_count":0,"errors":[]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/branches/42/export":
			w.Header().Set("Content-Type", "application/x-ndjson")
			_, _ = w.Write([]byte("{\"entity_id\":\"1\",\"kind_id\":\"net.dcim.Device\"}\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	inPath := filepath.Join(dir, "devices.ndjson")
	if err := os.WriteFile(inPath, []byte(`{"name":"edge-1"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	if code := RunDataImport([]string{"--url", srv.URL, "--branch", "0", "--create-branch", "b/imp", "--kind", "net.dcim.Device", "--file", inPath, "--token", "tok-test"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), `"branch_id":42`) {
		t.Fatalf("data import exit=%d out=%s err=%s", code, out.String(), errBuf.String())
	}

	outPath := filepath.Join(dir, "export.ndjson")
	out.Reset()
	errBuf.Reset()
	if code := RunDataExport([]string{"--url", srv.URL, "--branch", "42", "--kind", "net.dcim.Device", "--format", "ndjson", "--out", outPath, "--token", "tok-test"}, &out, &errBuf); code != 0 {
		t.Fatalf("data export exit=%d err=%s", code, errBuf.String())
	}
	expData, err := os.ReadFile(outPath)
	if err != nil || !strings.Contains(string(expData), "net.dcim.Device") {
		t.Fatalf("exported file mismatch: err=%v data=%q", err, string(expData))
	}

	// Starter pack copy does not overwrite existing user files.
	ws := filepath.Join(dir, "ws")
	if err := copyStarterPacks(ws); err != nil {
		t.Fatalf("copyStarterPacks: %v", err)
	}
	sentinel := filepath.Join(ws, "packs", "net-dcim", "USER_EDIT.txt")
	if err := os.WriteFile(sentinel, []byte("keep-me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := copyStarterPacks(ws); err != nil {
		t.Fatalf("second copyStarterPacks: %v", err)
	}
	if got, err := os.ReadFile(sentinel); err != nil || string(got) != "keep-me" {
		t.Fatalf("starter pack copy overwrote existing directory: err=%v got=%q", err, string(got))
	}
}
