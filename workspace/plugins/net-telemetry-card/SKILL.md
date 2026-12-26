---
name: org-net-telemetry-card
description: Author and verify this Marrow extension with local CLI checks.
license: Apache-2.0
compatibility: Requires marrow CLI; live pack tests require PostgreSQL 18.
metadata: { marrow_pack_api: "marrow.pack/v1", marrow_ui_sdk: "marrow.ui.sdk/v1" }
allowed-tools: Read Write Edit Bash
---

# Extension Authoring Rules

1. Assign every field to intended, observed, or paired.
2. Store secrets outside Marrow. Use secret_ref URIs only.
3. Limit ui_hints to the six ratified keys.
4. Use --marrow-* CSS tokens only. Avoid raw hex values.
5. Run until exit code 0: marrow plugin verify . --json.
