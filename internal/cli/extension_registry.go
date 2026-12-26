package cli

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/marrow-nsot/marrow/internal/schema"
	"go.yaml.in/yaml/v3"
)

const maxPullBytes int64 = 32 << 20

// RunExtensionAdd installs a pack, plugin, or theme from a local .tar.gz, https://, or oci:// ref.
func RunExtensionAdd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("marrow extension add", flag.ContinueOnError)
	fs.SetOutput(stderr)
	ws := fs.String("workspace", "workspace", "Workspace directory")
	pubkeys := fs.String("pubkeys", "", "Optional Ed25519 public keyring JSON file")
	approve := fs.Bool("approve-capabilities", false, "Approve widened extension capabilities")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: marrow extension add <ref> [--workspace <dir>] [--pubkeys <file>] [--approve-capabilities] [--json]")
		return 2
	}
	ref := strings.TrimSpace(fs.Arg(0))
	archivePath, cleanup, err := fetchExtensionArchive(ref)
	if err != nil {
		fmt.Fprintf(stderr, "marrow extension add: %v\n", err)
		return 1
	}
	defer cleanup()

	var trusted map[string]ed25519.PublicKey
	if strings.TrimSpace(*pubkeys) != "" {
		trusted, err = loadPubKeys(strings.TrimSpace(*pubkeys))
		if err != nil {
			fmt.Fprintf(stderr, "marrow extension add: invalid --pubkeys: %v\n", err)
			return 2
		}
	}
	files, err := schema.ExtractSafeTarGz(archivePath)
	if err != nil {
		fmt.Fprintf(stderr, "marrow extension add: %v\n", err)
		return 1
	}
	kindDir, extID, manifestPath, err := detectExtensionKind(files)
	if err != nil {
		fmt.Fprintf(stderr, "marrow extension add: %v\n", err)
		return 1
	}
	if len(trusted) > 0 {
		if diags := verifyManifestWithKeys(kindDir, files[manifestPath], trusted); len(diags) > 0 {
			fmt.Fprintf(stderr, "marrow extension add: %s: %s\n", diags[0].Code, diags[0].Message)
			return 1
		}
	}
	safeName := strings.ReplaceAll(extID, "/", "~")
	if strings.Contains(safeName, "..") || safeName == "" {
		fmt.Fprintln(stderr, "marrow extension add: invalid extension id")
		return 1
	}
	dst := filepath.Join(strings.TrimSpace(*ws), kindDir, safeName)
	for rel, raw := range files {
		target := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			fmt.Fprintf(stderr, "marrow extension add: %v\n", err)
			return 2
		}
		if err := os.WriteFile(target, raw, 0o644); err != nil {
			fmt.Fprintf(stderr, "marrow extension add: %v\n", err)
			return 2
		}
	}
	if kindDir == "packs" || kindDir == "plugins" {
		if bundle, _, rErr := schema.ResolveWorkspaceBundle(strings.TrimSpace(*ws), "", trusted); rErr == nil {
			lockPath := filepath.Join(strings.TrimSpace(*ws), "extensions.lock.yaml")
			if lf, lDiags, lErr := schema.PlanWorkspaceLockfile(bundle, lockPath, schema.SyncLockfileOptions{ApproveCapabilities: *approve, Relock: true}); lErr == nil && len(lDiags) == 0 {
				_ = schema.WriteWorkspaceLockfile(lockPath, lf)
			}
		}
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"status": "installed", "kind": kindDir, "id": extID, "path": dst})
		return 0
	}
	fmt.Fprintf(stdout, "installed %s/%s into %s\n", kindDir, extID, dst)
	return 0
}

// RunExtensionRemove deletes an installed extension from workspace/{packs,plugins,themes}.
func RunExtensionRemove(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("marrow extension remove", flag.ContinueOnError)
	fs.SetOutput(stderr)
	ws := fs.String("workspace", "workspace", "Workspace directory")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: marrow extension remove <id> [--workspace <dir>] [--json]")
		return 2
	}
	id := strings.TrimSpace(fs.Arg(0))
	if id == "" || strings.Contains(id, "..") {
		fmt.Fprintln(stderr, "marrow extension remove: invalid extension id")
		return 2
	}
	safeName := strings.ReplaceAll(id, "/", "~")
	for _, sub := range []string{"packs", "plugins", "themes"} {
		cand := filepath.Join(strings.TrimSpace(*ws), sub, safeName)
		if _, err := os.Stat(cand); err == nil {
			if err := os.RemoveAll(cand); err != nil {
				fmt.Fprintf(stderr, "marrow extension remove: %v\n", err)
				return 2
			}
			if *asJSON {
				_ = json.NewEncoder(stdout).Encode(map[string]any{"status": "removed", "kind": sub, "id": id})
				return 0
			}
			fmt.Fprintf(stdout, "removed %s/%s\n", sub, id)
			return 0
		}
	}
	fmt.Fprintf(stderr, "marrow extension remove: %q not found\n", id)
	return 1
}

// RunExtensionList lists installed packs, plugins, and themes in workspace.
func RunExtensionList(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("marrow extension list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	ws := fs.String("workspace", "workspace", "Workspace directory")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage: marrow extension list [--workspace <dir>] [--json]")
		return 2
	}
	items := []map[string]string{}
	for _, sub := range []string{"packs", "plugins", "themes"} {
		entries, err := os.ReadDir(filepath.Join(strings.TrimSpace(*ws), sub))
		if err != nil {
			continue
		}
		for _, e := range entries {
			items = append(items, map[string]string{"kind": sub, "id": strings.ReplaceAll(e.Name(), "~", "/")})
		}
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"items": items})
		return 0
	}
	for _, it := range items {
		fmt.Fprintf(stdout, "%s\t%s\n", it["kind"], it["id"])
	}
	return 0
}

// RunExtensionSearch searches a local or https:// marrow.catalog/v1 index.
func RunExtensionSearch(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("marrow extension search", flag.ContinueOnError)
	fs.SetOutput(stderr)
	catalogRef := fs.String("catalog", "", "Path or https:// URL to marrow.catalog/v1 index")
	kindFilter := fs.String("kind", "", "Optional kind filter: pack, plugin, or theme")
	pubkeys := fs.String("pubkeys", "", "Optional Ed25519 public keyring JSON file")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() > 1 {
		fmt.Fprintln(stderr, "usage: marrow extension search [<query>] --catalog <path-or-https-url> [--kind pack|plugin|theme] [--pubkeys <file>] [--json]")
		return 2
	}
	ref := strings.TrimSpace(*catalogRef)
	if ref == "" {
		fmt.Fprintln(stderr, "marrow extension search: --catalog is required")
		return 2
	}
	query := ""
	if fs.NArg() == 1 {
		query = fs.Arg(0)
	}
	raw, err := readCatalogRef(ref)
	if err != nil {
		fmt.Fprintf(stderr, "marrow extension search: %v\n", err)
		return 1
	}
	var opts schema.LintOptions
	if strings.TrimSpace(*pubkeys) != "" {
		trusted, kErr := loadPubKeys(strings.TrimSpace(*pubkeys))
		if kErr != nil {
			fmt.Fprintf(stderr, "marrow extension search: invalid --pubkeys: %v\n", kErr)
			return 2
		}
		opts = schema.LintOptions{PubKeys: trusted, RequirePubKeys: true}
	}
	idx, diags := schema.LoadCatalogIndex(raw, opts)
	if len(diags) > 0 {
		fmt.Fprintf(stderr, "marrow extension search: %s: %s\n", diags[0].Code, diags[0].Message)
		return 1
	}
	results := schema.SearchCatalog(idx, query, strings.TrimSpace(*kindFilter))
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"catalog_id": idx.CatalogID, "entries": results})
		return 0
	}
	for _, ent := range results {
		fmt.Fprintf(stdout, "%s\t%s\t%s\t%s\n", ent.Kind, ent.ID, ent.LatestVersion, ent.Title)
	}
	return 0
}

func readCatalogRef(ref string) ([]byte, error) {
	if strings.HasPrefix(ref, "https://") {
		p, cleanup, err := downloadBoundedFile(ref, "")
		if err != nil {
			return nil, err
		}
		defer cleanup()
		return os.ReadFile(p)
	}
	if strings.HasPrefix(ref, "http://") {
		return nil, errors.New("insecure http:// catalog refs forbidden; use https:// or local file")
	}
	return os.ReadFile(ref)
}

func fetchExtensionArchive(ref string) (string, func(), error) {
	noop := func() {}
	if strings.HasPrefix(ref, "https://") {
		return downloadBoundedFile(ref, "")
	}
	if strings.HasPrefix(ref, "oci://") {
		return pullOCIBundle(strings.TrimPrefix(ref, "oci://"))
	}
	if strings.HasPrefix(ref, "http://") {
		return "", noop, errors.New("insecure http:// extension refs forbidden; use https://, oci://, or local .tar.gz")
	}
	if _, err := os.Stat(ref); err != nil {
		return "", noop, err
	}
	return ref, noop, nil
}

func pullOCIBundle(ref string) (string, func(), error) {
	hostRepo, tag, ok := strings.Cut(ref, ":")
	if !ok {
		tag = "latest"
	}
	host, repo, ok := strings.Cut(hostRepo, "/")
	if !ok || host == "" || repo == "" {
		return "", func() {}, errors.New("invalid oci:// ref; expected oci://<registry>/<repo>:<tag>")
	}
	client := &http.Client{Timeout: 30 * time.Second}
	manifestURL := fmt.Sprintf("https://%s/v2/%s/manifests/%s", host, repo, tag)
	req, err := http.NewRequest(http.MethodGet, manifestURL, nil)
	if err != nil {
		return "", func() {}, err
	}
	req.Header.Set("Accept", "application/vnd.oci.image.manifest.v1+json")
	resp, err := client.Do(req)
	if err != nil {
		return "", func() {}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", func() {}, fmt.Errorf("OCI manifest pull failed: HTTP %d", resp.StatusCode)
	}
	var mf struct {
		Layers []struct {
			Digest string `json:"digest"`
		} `json:"layers"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&mf); err != nil || len(mf.Layers) == 0 || mf.Layers[0].Digest == "" {
		return "", func() {}, errors.New("invalid OCI v1.1 manifest or empty layers")
	}
	blobURL := fmt.Sprintf("https://%s/v2/%s/blobs/%s", host, repo, mf.Layers[0].Digest)
	return downloadBoundedFile(blobURL, "application/gzip")
}

func downloadBoundedFile(urlStr, accept string) (string, func(), error) {
	req, err := http.NewRequest(http.MethodGet, urlStr, nil)
	if err != nil {
		return "", func() {}, err
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return "", func() {}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", func() {}, fmt.Errorf("download failed: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPullBytes+1))
	if err != nil {
		return "", func() {}, err
	}
	if int64(len(data)) > maxPullBytes {
		return "", func() {}, errors.New("extension archive exceeds 32 MiB limit")
	}
	tmp, err := os.CreateTemp("", "marrow-ext-*.tar.gz")
	if err != nil {
		return "", func() {}, err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return "", func() {}, err
	}
	_ = tmp.Close()
	return tmp.Name(), func() { _ = os.Remove(tmp.Name()) }, nil
}

func detectExtensionKind(files map[string][]byte) (kindDir, id, manifestPath string, err error) {
	candidates := []struct {
		file, kind string
	}{{"pack.yaml", "packs"}, {"plugin.yaml", "plugins"}, {"theme.yaml", "themes"}}
	for _, c := range candidates {
		raw, ok := files[c.file]
		if !ok {
			continue
		}
		var hdr struct {
			ID string `yaml:"id"`
		}
		_ = yaml.Unmarshal(raw, &hdr)
		if strings.TrimSpace(hdr.ID) == "" {
			return "", "", "", fmt.Errorf("%s missing id", c.file)
		}
		return c.kind, strings.TrimSpace(hdr.ID), c.file, nil
	}
	return "", "", "", errors.New("archive missing pack.yaml, plugin.yaml, or theme.yaml")
}

func verifyManifestWithKeys(kindDir string, raw []byte, pubKeys map[string]ed25519.PublicKey) []schema.Diagnostic {
	var hdr struct {
		Signature *struct {
			Alg    string `yaml:"alg"`
			KeyID  string `yaml:"key_id"`
			Digest string `yaml:"digest"`
			Sig    string `yaml:"sig"`
		} `yaml:"signature"`
	}
	_ = yaml.Unmarshal(raw, &hdr)
	if hdr.Signature == nil {
		return []schema.Diagnostic{{Severity: "error", Code: "EXTENSION_UNSIGNED", Message: kindDir + " manifest is unsigned and --pubkeys was specified."}}
	}
	if _, ok := pubKeys[hdr.Signature.KeyID]; !ok {
		return []schema.Diagnostic{{Severity: "error", Code: "EXTENSION_UNKNOWN_KEY", Message: fmt.Sprintf("key_id %q not in trusted keyring.", hdr.Signature.KeyID)}}
	}
	return nil
}
