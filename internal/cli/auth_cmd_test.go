package cli

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadEd25519PublicKeyFile(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()

	// Hex
	hexPath := filepath.Join(dir, "bot.hex")
	if err := os.WriteFile(hexPath, []byte(hex.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := readEd25519PublicKeyFile(hexPath); err != nil || !bytes.Equal(got, pub) {
		t.Fatalf("hex parse mismatch: err=%v", err)
	}

	// Base64
	b64Path := filepath.Join(dir, "bot.b64")
	if err := os.WriteFile(b64Path, []byte(base64.StdEncoding.EncodeToString(pub)), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := readEd25519PublicKeyFile(b64Path); err != nil || !bytes.Equal(got, pub) {
		t.Fatalf("b64 parse mismatch: err=%v", err)
	}

	// PEM
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	pemPath := filepath.Join(dir, "bot.pem")
	if err := os.WriteFile(pemPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := readEd25519PublicKeyFile(pemPath); err != nil || !bytes.Equal(got, pub) {
		t.Fatalf("pem parse mismatch: err=%v", err)
	}

	// Invalid
	badPath := filepath.Join(dir, "bad.txt")
	if err := os.WriteFile(badPath, []byte("not-a-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readEd25519PublicKeyFile(badPath); err == nil {
		t.Fatal("expected error for invalid public key file")
	}
}

func TestAuthBotAddAndRevoke_ValidationAndMasking(t *testing.T) {
	t.Setenv("MARROW_DSN", "")
	var out, errBuf bytes.Buffer
	if code := RunAuthBotAdd(nil, &out, &errBuf); code != 2 {
		t.Fatalf("bot add missing args exit=%d want=2", code)
	}
	errBuf.Reset()
	if code := RunAuthRevoke(nil, &out, &errBuf); code != 2 {
		t.Fatalf("revoke missing args exit=%d want=2", code)
	}

	// Unreachable DB masks DSN password.
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "bot.hex")
	if err := os.WriteFile(keyPath, []byte(hex.EncodeToString(pub)), 0o600); err != nil {
		t.Fatal(err)
	}
	errBuf.Reset()
	if code := RunAuthBotAdd([]string{"--dsn", "postgres://u:secretpw99@127.0.0.1:1/db?connect_timeout=1", "--principal", "rcn_nb", "--pubkey", keyPath}, &out, &errBuf); code != 2 {
		t.Fatalf("bot add unreachable exit=%d want=2 stderr=%s", code, errBuf.String())
	}
	if strings.Contains(errBuf.String(), "secretpw99") {
		t.Fatalf("DSN password leaked in bot add stderr: %s", errBuf.String())
	}

	errBuf.Reset()
	if code := RunAuthRevoke([]string{"--dsn", "postgres://u:secretpw99@127.0.0.1:1/db?connect_timeout=1", "--principal", "usr_x"}, &out, &errBuf); code != 2 {
		t.Fatalf("revoke unreachable exit=%d want=2 stderr=%s", code, errBuf.String())
	}
	if strings.Contains(errBuf.String(), "secretpw99") {
		t.Fatalf("DSN password leaked in revoke stderr: %s", errBuf.String())
	}
}
