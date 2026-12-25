# Contract: AI & Agentic Safety Surface (`MCP / JSON-RPC`)

**Status:** Ratified Baseline (Phase 3)
**Date:** 2026-12-23
**Deliverable:** Deliverable 3c — Fixed context-lean introspection protocol, branch-gated mutation pipeline, deterministic policy gates, Provenance Record, and revert semantics.
**Constitution / Spec:** Principle 6, `FR-15`–`FR-18`, `QT-4`, `QT-5`.

---

## 1. Fixed 13-Method Surface (Progressive Disclosure)

Total tool-definition footprint: **~1.8k–2.5k tokens**, constant regardless of installed Schema Pack count. Code-Mode sandboxed programs, LLM hosting, prompt orchestration, agent memory, and vector DBs/RAG are **strictly OUT of core** (Code-Mode compiles externally against this same RPC contract).

| Group | Methods | Purpose |
| :--- | :--- | :--- |
| **Schema Discovery** | `schema.digest`, `schema.describe` | Kind catalog summaries (counts, names, constraints) → targeted Kind field/relation specs. |
| **Bounded Reads** | `entity.query`, `graph.neighborhood`, `drift.list` | Projected paginated reads and bounded topology expansion pinned to one `snapshot_id`. |
| **Branch & Staging** | `branch.open`, `branch.patch`, `branch.diff`, `branch.rebase_preview`, `rebase_branch`, `branch.abort` | Isolated mutation staging (`O(1)` branch creation), dry-run validation, and Trace A repair/abort. |
| **Proposals & Revert** | `proposal.submit`, `proposal.revert` | 4-stage pre-merge gate submission and conflict-checked inverse-delta rollback. |

*(Read/write methods enforce identical `snapshot_id: "<branch_id>@<seq>"` and canonical error codes from [data-model.md](../data-model.md).)*

---

## 2. Introspection Budget & Untrusted-Text Contract

| Parameter | Server Hard Ceiling | Notes |
| :--- | :--- | :--- |
| `max_hops` (`graph.neighborhood`) | `<= 4` | `max_hops == 1`: stateless keyset cursor (`paginatable: true`). `max_hops >= 2`: single-shot bounded BFS returning `frontier_truncated_ids` + `paginatable: false` (no unsound cycle-naive cursor!). |
| `max_entities` | `<= 200` | Per response page; deterministic `(hop, relation_kind, target_id)` ordering. |
| `max_relations` | `<= 500` | Per response page. |
| `max_bytes` | `<= 65536` | Frame-level serialized byte accounting; never silent truncation. |
| `max_field_bytes` | `<= 1024` | Truncates oversized scalar fields with explicit `truncated_fields[]`. |
| `max_scan_rows` (`allow_bounded_scan`) | Explicit cap (e.g., `5000`) | Returns `truncated: true`, `truncation_reasons: ["max_scan_rows"]`, and resume cursor **even when 0 rows match**. |

- **Truncation Guarantee:** Every capped response carries `truncated: true`, `truncation_reasons[]`, and lower-bound omitted counts.
- **Default-Untrusted Prompt-Injection Containment:** **ALL `observed`-plane string attributes** (including `serial_number`, `name`, `sysDescr`, interface descriptions) default to `trust: "untrusted_observed"` with `strip_and_mark` redaction (only kernel-validated enums/numeric scalars allowlisted). `rationale_ref` on `provenance_records` is **stripped by default** on agent reads. Reading raw text requires explicit operator Capability `read:untrusted_text` + caller `include_untrusted_text: true`.

---

## 3. Hard Branch Isolation & Four-Stage Pre-Merge Gate Pipeline

**Kernel Rule (`FR-15`):** Any mutation on `main` (`branch_id = 0`, `intended` plane) from `principal_type = "agent"` is rejected unconditionally at the transaction layer with `DIRECT_MAIN_WRITE_FORBIDDEN` (never prompt-enforced).

**`dry_run: true` Load Shedding (`CONV-01`):** Process-wide semaphore default **`8`** concurrent dry-runs (`DRY_RUN_BUSY` above cap; configurable up to `16`), `statement_timeout = '500ms'`, `lock_timeout = '100ms'`, zero `branches FOR UPDATE` locks.

Every `proposal.submit` executes four deterministic stages:
1. **Stage 1 — Static Schema & Field Owner Gate:** Checks types, `pinned_schema_bundle_id`, `allowed_planes`, lock-time `entity_filter`, and blast-radius budget (`max_entities_touched`, `max_relations_deleted`, sensitive-kind escalation).
2. **Stage 2 — Kernel Constraint Primitives:** Runs all Tier 0 indexed checks (`unique_tuple`, `range_non_overlap`, `prefix_containment_or_disjoint`, `dag_acyclic`, `FR-03` RI) on the candidate merged view. Emits bounded witness payloads (`max_witnesses = 5`, explicit `truncated_witnesses`) for 1–2 turn deterministic agent self-correction (e.g., `free_gaps_hint`, `required_parent_cidr`, `cycle_witness_path`).
3. **Stage 3 — Unified Embedded CEL Policy Gate:** Same non-Turing-complete CEL engine and AST cost cap (`max_cost_units <= 10000`) as Schema Pack `pre_merge_gate`s. Evaluates deterministically to `ALLOW | REQUIRE_HUMAN | DENY`.
4. **Stage 4 — Split-Watermark CAS & Merge Router:** Checks `expected_schema_bundle_id == main.pinned_schema_bundle_id` and footprint-scoped `intended` conflicts (`last_intended_seq`). **Disjoint `observed`-only advances do NOT trigger `STALE_SNAPSHOT` or invalidate `PENDING_HUMAN_APPROVAL`.**

### Retry-Loop & Hot-Pin Guards
- `rebase_attempts_max = 3`, `validation_failures_max = 5` → `RETRY_LIMIT_EXCEEDED` (`status: expired_retry_limit`).
- **16-Entry Hash Ring:** SHA-256 over `(branch_delta_canonical, target_schema_bundle_id, policy_eval_digest)`. Duplicate failed state returns `DUPLICATE_FAILED_STATE` immediately without re-running Stages 2–3, while allowing valid retries after a schema/policy update.
- **Hot-Pin Decoupling:** `hot_pin_ttl_seconds = 14400` (4h default; 6h cap). On expiry, even `PENDING_HUMAN_APPROVAL` branches transition `pin_state: 'pinned' -> 'cold_rebase_required'` releasing hot GiST `gc_watermark` pins while preserving delta rows.

---

## 4. Immutable Provenance Record & Deterministic Rollback

```json
{
  "provenance_id": "prov_01940b12-8a00-7000-8000-000000000042",
  "proposal_id": "prop_01940b12-89ff-7000-8000-000000000042",
  "principal_id": "agt_01940b12-7a00-7000-8000-000000000001",
  "principal_type": "agent",
  "capability_id": "cap_netops_planner_v3",
  "source_branch_id": 42,
  "base_snapshot_id": "0@0",
  "parent_main_snapshot_id": "0@1",
  "merged_snapshot_id": "0@2",
  "schema_bundle_id": "bndl_b1b0000000000200",
  "causal_request_id": "req_8c1f42b0-9b7a-4a51",
  "diff_digest": "sha256:9d4a...f71c",
  "policy_eval_digest": "sha256:2f10...88aa",
  "rationale_ref": { "trust": "untrusted_actor_note", "bytes": 46, "sha256": "4b92...e1a0" },
  "gate_verdicts": { "schema": "PASS", "constraints": "PASS", "cel_policy": "ALLOW", "threshold": "AUTO_MERGED" },
  "reverts_provenance_id": null,
  "committed_at": "2026-12-23T01:14:22.408Z"
}
```

**`proposal.revert(provenance_id, resolution_map)` Rules:**
- Never rewrites history; opens inverse revert Branch `b/revert-<id>` rooted at `main` head.
- Cell-level 3-way check: `current == post_image` restores `pre_image`; `current == pre_image` no-ops; any divergence halts with **`REVERT_CONFLICT`**.
- **RBAC Guard:** `force_pre_image` is hard-rejected with **`FIELD_OWNER_VIOLATION`** for `principal_type = "agent"`. Only a `human` Principal holding `revert:force` may override post-incident human edits.
- Never reverts concurrent `observed`-plane writes. Re-validates inverse delta against current `main.pinned_schema_bundle_id`.

---

## 5. Read-Only Co-Browsing Resources, Stdio Transport, and Human Escalation

The MCP server advertises two read-only resources via `resources/list` and `resources/read`.
Every resource request validates a PASETO `v4.public` Capability token with read permission and checks revocation.

| Resource URI | Purpose | Safety Rules |
| :--- | :--- | :--- |
| `workbench://context/active-view` | Exposes active Branch, Snapshot, Entity selection, and filter state from the operator workbench. | Enforces `AllowsBranch`, masks `secret_ref` URIs, and redacts `filter_expr` and `plugin_model_context` strings without `read:untrusted_text`. |
| `marrow://schema/digest` | Exposes active Schema Kind counts and Constraint Primitive counts as JSON. | Enforces the 2 KiB digest ceiling and requires a valid read Capability. |

- **Inactive Workbench Fallback:** When no active view exists, `workbench://context/active-view` returns `{"active":false}`.
- **Stdio CLI Transport:** `marrow mcp` serves newline-delimited JSON-RPC 2.0 frames over `stdin` and `stdout`.
- **Guaranteed Proposal Persistence:** A `REQUIRE_HUMAN` verdict creates or updates a `proposals` row with status `pending_human_approval`.
- **Operator Diff Review:** `proposal.submit` always returns a non-empty `proposal_id` so `BranchDiffView` can load pending escalations.
