# ADR-0010: Security Threat Model and Supply-Chain Trust Boundaries

## Title: Zero-Dereference `secret_ref` Kernel, Signed Bundles, and Defense-in-Depth

## Status: Accepted

## Context & Problem Statement
- `THE SYSTEM SHALL` prevent plaintext secrets from entering the database, outbox, logs, Branch diffs, or MCP responses (`NG-2`).
- `THE SYSTEM SHALL` verify Ed25519 signatures and `.tar.gz`/OCI digests across Schema Packs, Migration Bundles, UI Extensions, and Theme Packs.
- `THE SYSTEM SHALL` classify field `sensitivity` (`public | internal | confidential | pii`) in `marrow.pack/v1` and redact restricted values.
- `THE SYSTEM SHALL` chain SHA-256 hashes across `provenance_records` and `security_audit_log` for offline verification via `marrow audit verify`.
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
| **Tampering** | Packs, Bundles, UI, Themes | Ed25519 signatures + `.tar.gz`/OCI `sha256` digest pinning + fail-closed capability diffs | Compromised org signing key |
| **Repudiation** | `main` & control-plane actions | SHA-256 hash-chained `provenance_records` and `security_audit_log` verified by `marrow audit verify` | External clock skew on client logs |
| **Info Disclosure** | Secrets, PII & host cookies | Zero-dereference `secret_ref`, `sensitivity` field redaction, Profile 1/2 sandbox origins | Operator embeds secret in `public` string |
| **DoS** | CEL / Queries / `dry_run` | `max_cost_units <= 10000`, `dry_run` semaphore `8`, `500ms` timeout, `LIMIT 10001` DAG cap | Burst `DRY_RUN_BUSY` shedding |
| **Elevation** | Agents & Tier B XSS | `DIRECT_MAIN_WRITE_FORBIDDEN`, `untrusted_observed` stripping, host-chrome diff sheet, no `revert:force` for agents | Schema-valid bad intent (`RES-04`) |

- **Strictly IN Core:** Ed25519 keyring, `.tar.gz`/OCI `sha256` verification, `sensitivity` classification, hash-chain verification, `secret_ref` URI rejection, CSP headers, and `observed` text redaction.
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
