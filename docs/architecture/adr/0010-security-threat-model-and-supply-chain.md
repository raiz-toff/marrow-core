# ADR-0010: Security Threat Model and Supply-Chain Trust Boundaries

## Title: Zero-Dereference `secret_ref` Kernel, Signed Bundles, and Defense-in-Depth

## Status: Accepted

## Context & Problem Statement
- `THE SYSTEM SHALL` prevent plaintext secrets from entering the database, outbox, logs, Branch diffs, or MCP responses (`NG-2`).
- `THE SYSTEM SHALL` verify Ed25519 signatures and `sha256` digests on every Schema Pack, Migration Bundle, and UI Extension before activation.
- `THE SYSTEM SHALL` contain indirect prompt injection (`RES-04`), Reconciler key compromise, and browser XSS inside Tier B `<iframe>` UI Extensions.

## Considered Alternatives
1. **Perimeter-Only TLS Auth:** Fast to build. Fails completely when a Reconciler token leaks, a plugin ships malicious JS, or an agent reads untrusted `observed` text.
2. **Kernel-Embedded Vault Client + Wasm Sandbox:** Centralizes secret fetches and custom code. Expands kernel CVE surface and contradicts `NG-2` and `VETO-10`.
3. **Zero-Dereference Kernel + Signed Supply Chain (Selected):** Strips all secret client SDKs and VMs from `marrow`. Enforces capability, origin, and plane boundaries at every seam.

## Trade-off Matrix

| Alternative | Kernel Attack Surface | Secret Leak Risk | Prompt-Injection Blast Radius | Ops Effort |
| :--- | :--- | :--- | :--- | :--- |
| **Zero-Dereference + Signed Bundles** | Minimal | None in kernel | Bounded by Branch + CEL | Moderate |
| **Perimeter-Only Auth** | High | High | Unbounded on `main` | Low |
| **Embedded Vault + Wasm** | High (SDKs + JIT) | High if breached | Moderate | High |

## Decision & Hard Boundaries
### STRIDE Threat Matrix

| Threat | Target Surface | Control | Residual Risk |
| :--- | :--- | :--- | :--- |
| **Spoofing** | API / Reconciler / UI | OIDC/mTLS + PASETO `v4.public` + `handshake_nonce` | Stolen short-lived token (`<= 15m`) |
| **Tampering** | Schema Packs / `migration.yaml` | Ed25519 trust roots + `sha256` digest pinning + fail-closed capability diffs | Compromised org signing key |
| **Repudiation** | `main` mutations | Immutable `provenance_records` + `causal_request_id` + `diff_digest` | External clock skew on client logs |
| **Info Disclosure** | Secrets & host cookies | **Zero-dereference `secret_ref` kernel** (no Vault/SOPS/K8s SDKs in binary) + Profile 1 eTLD+1 / Profile 2 `null` origin | Operator embeds raw secret inside a `string` field |
| **DoS** | CEL / Queries / `dry_run` | `max_cost_units <= 10000`, `dry_run` semaphore `8`, `500ms` timeout, `LIMIT 10001` DAG cap | Burst `DRY_RUN_BUSY` shedding |
| **Elevation** | Agents & Tier B XSS | `DIRECT_MAIN_WRITE_FORBIDDEN`, `untrusted_observed` stripping, host-chrome diff sheet, no `revert:force` for agents | Schema-valid bad intent (`RES-04`) |

- **Strictly IN Core:** Ed25519 trust-root keyring, `sha256` digest checks, `secret_ref` URI regex rejection, CSP header enforcement, and default-untrusted `observed` string redaction.
- **Strictly OUT of Core:** Vault, SOPS, or Kubernetes Secret client libraries, KMS decryption inside the kernel, secret scanning ML models, and plaintext secret storage (`NG-2`).

## Consequences
- **Positive:** A kernel memory dump contains zero plaintext infrastructure secrets.
- **Positive:** Compromised third-party Schema Packs cannot execute code or widen permissions silently.
- **Negative:** External Tier 2 Reconcilers must hold their own secret-dereference credentials outside Marrow.
- **Neutral:** Operators rotate trust-root Ed25519 public keys via config reload without rebuilding the binary.

### What This Makes Harder / Slower
- Operators must configure one external trust-root keyring and sign internal Schema Packs and `migration.yaml` bundles in CI.
- Keeping secret SDKs out of core prevents built-in "test SSH connection" buttons inside the Host Shell.
- Default `strip_and_mark` on `observed` strings forces an explicit `read:untrusted_text` break-glass step when agents inspect device descriptions.
- The mandatory host-chrome confirmation sheet adds one click to every Tier B UI Extension mutation (`ADR-0005`).
