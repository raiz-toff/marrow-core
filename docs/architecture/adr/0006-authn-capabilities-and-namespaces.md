# ADR-0006: AuthN, Capability Tokens, and Multi-Namespace Isolation

## Title: PASETO `v4.public` Capabilities and Immutable `namespace_id` Slot Prefixing

## Status: Accepted

## Context & Problem Statement
- `THE SYSTEM SHALL` bind every Principal to signed, least-privilege Capabilities with explicit expiry and revocation (`FR-12`, `FR-15`).
- `THE SYSTEM SHALL` isolate Entities and Constraint Primitive slots per tenant or site without rewriting GiST tables after v1.
- `WHEN` a Principal opens a cross-namespace Branch, `THE SYSTEM SHALL` allow atomic writes only if its Capability authorizes every target `namespace_id`.
- `WHERE` a Principal requests `read:untrusted_text` or `revert:force`, `THE SYSTEM SHALL` require short-lived human-approved break-glass elevation.

## Considered Alternatives
1. **Attribute-Only CEL Filters:** Uses dynamic predicates on existing tables. Cannot isolate GiST exclusion or uniqueness slots without post-v1 schema rewrites.
2. **Physical Database per Tenant:** Gives hard storage isolation. Breaks `FR-05` single-store simplicity and blocks atomic cross-namespace Branches.
3. **Immutable `namespace_id` + PASETO `v4.public` Capabilities (Selected):** Stores `namespace_id uuid` on `entity_index` and prefixes every Constraint slot `scope_key`.

## Trade-off Matrix

| Alternative | Isolation Strength | Cross-Namespace Branches | Post-v1 Migration Risk | Operational Cost |
| :--- | :--- | :--- | :--- | :--- |
| **`namespace_id` + PASETO `v4.public`** | Hard index prefix + lock-time check | Atomic when Capability allows all | None (`NOT NULL` Day 1) | Low (1 database) |
| **Attribute-Only CEL Filters** | Soft (risks leak on filter change) | Allowed | High (slot rewrite) | Low |
| **Database per Tenant** | Physical | Impossible atomically | Low | High (N pools/migrations) |

## Decision & Hard Boundaries
- **Identity Binding:** Pluggable Auth Adapters verify `cli-login`, `passkey`, `bot-keypair`, `oidc`, `iap`, and `mtls`.
  Opt-in `userpass` stays disabled by default.
  Under `policy_profile: "enterprise"`, `userpass` fails closed with `AUTH_POLICY_VIOLATION`.
- **Token & Session Model:** The auth module mints short-lived PASETO `v4.public` (Ed25519) tokens (`<= 15m` agents/Reconcilers; `<= 1h` humans).
  Browser sessions live in memory or `HttpOnly; SameSite=Strict` cookies with an idle timeout.
- **Dual Identity & GDPR PII:** Tokens carry opaque `principal_id` plus optional `actor_id` (`agt_<uuidv7>` or `ext_<id>`).
  `auth_principals` isolates mutable PII outside kernel and audit hash chains so erasure nulls PII safely.
- **Declarative `marrow.acl/v1`:** `workspace/auth/acl.yaml` defines Namespace access, read `field_mask` hiding, CEL `entity_filter` write scoping, and 4-Eyes rules (`approver != proposer`).
  Admins bypass 4-Eyes by default unless a Namespace sets `enforce_4eyes_on_admins: true`.
  Atomic reload validates new `acl.yaml` files and rejects invalid updates while keeping the last good policy.
- **Revocation & Security Audit:** `revoked_principals (principal_id, min_issued_at)` checks run inside `branches FOR UPDATE`.
  `security_audit_log` chains events in a separate short transaction under `pg_advisory_xact_lock(0, 1)` with zero `branches` lock contention.
- **Storage Prefix:** Add `namespace_id uuid NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000'` to `entity_index`. Prefix every Constraint slot `scope_key` with the 16-byte `namespace_id`.
- **Cross-Namespace Branches:** One Branch may span multiple namespaces atomically. The kernel verifies write Capabilities for every touched `namespace_id` inside the commit lock.
- **Break-Glass Elevation:** OS-local `marrow auth mint-break-glass` mints a `<= 15m` token for `read:untrusted_text` or `revert:force`.
  It writes a `break_glass_elevated` entry to `security_audit_log` and records provenance.
  Agent Principals never receive `revert:force`.
- **Key Rotation:** Rotate Ed25519 signing keys via `kid` with a `24h` overlap window.

- **Strictly IN Core:** Pluggable Auth Adapters, `marrow.acl/v1` loader, PASETO `v4.public` verifier, `auth_principals`, `revoked_principals`, `security_audit_log`, `namespace_id` prefixing, lock-time `entity_filter`, and key rotation.
- **Strictly OUT of Core:** Default-enabled password databases, LDAP servers, full RBAC web admin suites, and secret vault storage (`NG-2`).

## Consequences
- **Positive:** Single-tenant Day-1 installs use the default UUID with zero extra setup.
- **Positive:** Multi-tenant splits need zero GiST or uniqueness index rewrites.
- **Negative:** Every Capability check parses one Ed25519 signature and reads `revoked_principals`.
- **Neutral:** Fine-grained site or role scopes still execute via `entity_filter` inside `branches FOR UPDATE`.

### What This Makes Harder / Slower
- Cross-namespace writes widen the lock set and must acquire `pg_advisory_xact_lock` keys sorted ascending.
- Prefixing `scope_key` adds `16` bytes per row in every Constraint slot index.
- Short `15m` token TTLs require Reconcilers and agents to implement automated token refresh loops.
