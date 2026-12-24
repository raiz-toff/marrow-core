# Marrow Core Quickstart

Run a local Marrow Core instance on PostgreSQL 18, authenticate with a PASETO `v4.public` capability token, load a workspace Schema Pack and UI Extension, and execute a Branch merge cycle.

## 1. Build the Binary and Start PostgreSQL 18

```bash
go build -o marrow ./cmd/marrow

# Start PostgreSQL 18 locally (Podman or Docker)
podman run -d --name marrow-pg18 \
  -e POSTGRES_USER=marrow \
  -e POSTGRES_PASSWORD=local_dev_pw_change_me \
  -e POSTGRES_DB=marrow \
  -p 127.0.0.1:5432:5432 \
  docker.io/library/postgres:18
```

*( Note: `./marrow` and `paseto-keys.json` are excluded by `.gitignore`.)*

## 2. Scaffold a Local Workspace

Create a local overlay workspace containing a starter Schema Pack and a Tier B Profile 2 UI Extension:

```bash
mkdir -p workspace/packs workspace/plugins workspace/ui

./marrow init pack demo.starter --out workspace/packs/starter
./marrow pack lint workspace/packs/starter

./marrow init plugin org/starter-view --tier=webview --out workspace/plugins/starter-view
./marrow plugin verify workspace/plugins/starter-view
```

Optional theme and view overrides live in `workspace/ui/theme.yaml` and `workspace/ui/views.yaml`:

```yaml
# workspace/ui/views.yaml
kinds:
  demo.starter.Item:
    list_columns: [code, state, priority]
    default_plugin: "org/starter-view"
```

## 3. Mint an Ed25519 Keyring and Human Capability Token

Marrow verifies stateless PASETO `v4.public` tokens against an Ed25519 public keyring (`<= 1 hour` TTL for `human`, `<= 15 minutes` TTL for `agent`). Run this self-contained Go stdlib helper to write `paseto-keys.json` and print a 55-minute operator token:

```bash
cat <<'EOF' > /tmp/marrow_mint_dev.go
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"time"
)

func pae(parts ...[]byte) []byte {
	var b [8]byte
	out := make([]byte, 0, 8+len(parts)*8)
	binary.LittleEndian.PutUint64(b[:], uint64(len(parts)))
	out = append(out, b[:]...)
	for _, p := range parts {
		binary.LittleEndian.PutUint64(b[:], uint64(len(p)))
		out = append(out, b[:]...)
		out = append(out, p...)
	}
	return out
}

func main() {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	keyring := fmt.Sprintf("[{\"kid\":\"dev-1\",\"public_key\":%q}]\n", hex.EncodeToString(pub))
	if err := os.WriteFile("paseto-keys.json", []byte(keyring), 0o600); err != nil {
		panic(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	claims, _ := json.Marshal(map[string]any{
		"cap_version":        "1",
		"principal_id":       "usr_local_admin",
		"principal_type":     "human",
		"iat":                now,
		"exp":                now.Add(55 * time.Minute),
		"allowed_namespaces": []string{"*"},
		"allowed_branches":   []string{"*"},
		"allowed_planes":     []string{"intended", "observed"},
		"allowed_operations": []string{"*"},
		"schema_scopes":      []map[string]any{{"kind": "*"}},
	})
	footer := []byte(`{"kid":"dev-1"}`)
	sig := ed25519.Sign(priv, pae([]byte("v4.public."), claims, footer, nil))
	body := append(append([]byte{}, claims...), sig...)
	tok := "v4.public." + base64.RawURLEncoding.EncodeToString(body) + "." + base64.RawURLEncoding.EncodeToString(footer)
	fmt.Println(tok)
}
EOF
export MARROW_TOKEN="$(go run /tmp/marrow_mint_dev.go)"
rm -f /tmp/marrow_mint_dev.go
```

## 4. Start `marrow serve`

```bash
./marrow serve \
  --dsn "postgres://marrow:local_dev_pw_change_me@127.0.0.1:5432/marrow?sslmode=disable" \
  --paseto-key ./paseto-keys.json \
  --workspace ./workspace \
  --mcp-enable
```

- **Health Probe (unauthenticated):** `curl -s http://127.0.0.1:8080/readyz` -> `{"status":"ok"}`
- **Host Shell UI:** Open `http://127.0.0.1:8080` and paste `$MARROW_TOKEN` into the authentication prompt (stored strictly in JS module memory, never `localStorage`).

## 5. Branch, Stage, Diff, and Merge via HTTP

Direct Intended-plane writes to `main` (`branch_id = 0`) are rejected with `DIRECT_MAIN_WRITE_FORBIDDEN`. Always open an isolated Branch first:

```bash
# 1. Open a Branch forked from main
BRANCH_JSON=$(curl -sS -X POST http://127.0.0.1:8080/v1/branches \
  -H "Authorization: Bearer $MARROW_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name":"b/quickstart-1"}')
echo "$BRANCH_JSON"

# 2. Inspect active UI bootstrap catalog, theme, and verified extensions
curl -sS http://127.0.0.1:8080/v1/ui/bootstrap \
  -H "Authorization: Bearer $MARROW_TOKEN"

# 3. Validate merge readiness and merge Branch <ID> into main
# Replace 42 with BranchID from step 1:
curl -sS -X POST http://127.0.0.1:8080/v1/branches/42/validate-merge \
  -H "Authorization: Bearer $MARROW_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"target_branch_id":0}'

curl -sS -X POST http://127.0.0.1:8080/v1/branches/42/merge \
  -H "Authorization: Bearer $MARROW_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"target_branch_id":0}'
```
