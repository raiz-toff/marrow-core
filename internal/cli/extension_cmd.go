package cli

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/marrow-nsot/marrow/internal/schema"
)

// RunExtensionBuild packs dir into a deterministic .tar.gz and prints digests.
func RunExtensionBuild(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("marrow extension build", flag.ContinueOnError)
	fs.SetOutput(stderr)
	outPath := fs.String("out", "", "Output .tar.gz path")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: marrow extension build [--out <file.tar.gz>] [--json] <dir>")
		return 2
	}
	dir := fs.Arg(0)
	archive := strings.TrimSpace(*outPath)
	if archive == "" {
		archive = filepath.Join(dir, filepath.Base(filepath.Clean(dir))+".tar.gz")
	}
	dig, assets, err := schema.BuildDeterministicTarGz(dir, archive)
	if err != nil {
		fmt.Fprintf(stderr, "marrow extension build: %v\n", err)
		return 1
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"status": "ok", "archive": archive, "bundle_digest": dig, "asset_digests": assets})
		return 0
	}
	fmt.Fprintf(stdout, "built %s (%s, %d files)\n", archive, dig, len(assets))
	return 0
}

// RunExtensionSign signs pack.yaml, plugin.yaml, or theme.yaml with Ed25519.
func RunExtensionSign(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("marrow extension sign", flag.ContinueOnError)
	fs.SetOutput(stderr)
	keyPath := fs.String("key", "", "Ed25519 private key file (JSON or PKCS8 PEM)")
	keyID := fs.String("key-id", "", "Key identifier")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: marrow extension sign --key <file> --key-id <id> [--json] <path>")
		return 2
	}
	if strings.TrimSpace(*keyPath) == "" || strings.TrimSpace(*keyID) == "" {
		fmt.Fprintln(stderr, "marrow extension sign: --key and --key-id are required")
		return 2
	}
	target, err := resolveManifestFile(fs.Arg(0))
	if err != nil {
		fmt.Fprintf(stderr, "marrow extension sign: %v\n", err)
		return 2
	}
	priv, err := readEd25519PrivateKeyFile(strings.TrimSpace(*keyPath))
	if err != nil {
		fmt.Fprintf(stderr, "marrow extension sign: invalid --key: %v\n", err)
		return 2
	}
	raw, err := os.ReadFile(target)
	if err != nil {
		fmt.Fprintf(stderr, "marrow extension sign: %v\n", err)
		return 2
	}
	signed, dig, err := schema.SignManifestYAML(raw, priv, strings.TrimSpace(*keyID))
	if err != nil {
		fmt.Fprintf(stderr, "marrow extension sign: %v\n", err)
		return 1
	}
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, signed, 0o600); err != nil {
		fmt.Fprintf(stderr, "marrow extension sign: %v\n", err)
		return 2
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		fmt.Fprintf(stderr, "marrow extension sign: %v\n", err)
		return 2
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"status": "signed", "path": target, "key_id": strings.TrimSpace(*keyID), "digest": dig})
		return 0
	}
	fmt.Fprintf(stdout, "signed %s (%s, key_id=%s)\n", target, dig, strings.TrimSpace(*keyID))
	return 0
}

func resolveManifestFile(p string) (string, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() {
		return p, nil
	}
	for _, name := range []string{"pack.yaml", "plugin.yaml", "theme.yaml"} {
		cand := filepath.Join(p, name)
		if _, err := os.Stat(cand); err == nil {
			return cand, nil
		}
	}
	return "", fmt.Errorf("no pack.yaml, plugin.yaml, or theme.yaml found in %s", p)
}

func readEd25519PrivateKeyFile(path string) (ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if blk, _ := pem.Decode(raw); blk != nil {
		parsed, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
		if err != nil {
			return nil, err
		}
		priv, ok := parsed.(ed25519.PrivateKey)
		if !ok {
			return nil, errors.New("key must be Ed25519")
		}
		return priv, nil
	}
	var spec struct {
		PrivateKey string `json:"private_key"`
	}
	if err := json.Unmarshal(raw, &spec); err == nil && strings.TrimSpace(spec.PrivateKey) != "" {
		return decodePrivBytes(strings.TrimSpace(spec.PrivateKey))
	}
	return decodePrivBytes(strings.TrimSpace(string(raw)))
}

func decodePrivBytes(s string) (ed25519.PrivateKey, error) {
	var b []byte
	var err error
	if b, err = hex.DecodeString(s); err != nil {
		for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
			if b, err = enc.DecodeString(s); err == nil {
				break
			}
		}
	}
	if err != nil {
		return nil, errors.New("expected PEM, JSON, hex, or base64 Ed25519 private key")
	}
	if len(b) == ed25519.SeedSize {
		return ed25519.NewKeyFromSeed(b), nil
	}
	if len(b) == ed25519.PrivateKeySize {
		return ed25519.PrivateKey(b), nil
	}
	return nil, fmt.Errorf("invalid Ed25519 private key length %d", len(b))
}
