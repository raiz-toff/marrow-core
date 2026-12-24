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
- **Identity Binding:** Humans authenticate via OIDC. Machines, Reconcilers, and AI agents authenticate via mTLS or OIDC workload tokens.
- **Token Format:** The auth module mints short-lived PASETO `v4.public` (Ed25519) Capability tokens (`<= 15m` TTL for agents and Reconcilers; `<= 1h` for humans).
- **Revocation:** A compact `revoked_principals (principal_id, min_issued_at)` table sits in PostgreSQL 18. The kernel checks it inside `branches FOR UPDATE`.
- **Storage Prefix:** Add `namespace_id uuid NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000'` to `entity_index`. Prefix every Constraint slot `scope_key` with the 16-byte `namespace_id`.
- **Cross-Namespace Branches:** One Branch may span multiple namespaces atomically. The kernel verifies write Capabilities for every touched `namespace_id` inside the commit lock.
- **Break-Glass Elevation:** `read:untrusted_text` and `revert:force` require explicit human approval, `<= 15m` TTL, and a Provenance Record. Agent Principals never receive `revert:force`.
- **Key Rotation:** Rotate Ed25519 signing keys via `kid` with a `24h` overlap window.

- **Strictly IN Core:** OIDC/mTLS verification, PASETO `v4.public` verifier, `revoked_principals`, `namespace_id` prefixing, lock-time `entity_filter` check, and key-rotation overlap.
- **Strictly OUT of Core:** Built-in user password database, LDAP server, full RBAC web admin suite, and secret vault storage (`NG-2`).

## Consequences
- **Positive:** Single-tenant Day-1 installs use the default UUID with zero extra setup.
- **Positive:** Multi-tenant splits need zero GiST or uniqueness index rewrites.
- **Negative:** Every Capability check parses one Ed25519 signature and reads `revoked_principals`.
- **Neutral:** Fine-grained site or role scopes still execute via `entity_filter` inside `branches FOR UPDATE`.

### What This Makes Harder / Slower
- Cross-namespace writes widen the lock set and must acquire `pg_advisory_xact_lock` keys sorted ascending.
- Prefixing `scope_key` adds `16` bytes per row in every Constraint slot index.
- Short `15m` token TTLs require Reconcilers and agents to implement automated token refresh loops.
