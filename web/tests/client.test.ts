import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  assertSafeBranchId,
  clearBearerToken,
  createApiClient,
  hasBearerToken,
  onAuthInvalidated,
  publishActiveUiContext,
  setBearerToken,
  streamOutboxEvents,
  type ActiveUiContextPayload,
  type OutboxStreamEvent,
} from "../src/api/client";
import {
  MarrowApiError,
  extractCycleWitnessPath,
  extractFreeGapsHint,
  extractWitnessConflicts,
  formatApiError,
} from "../src/api/errors";
import {
  MAIN_BRANCH_FALLBACK,
  WorkbenchStore,
} from "../src/shell/workbenchStore";

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

describe("client memory-only auth, normalization, pagination, and branch bounds", () => {
  beforeEach(() => {
    clearBearerToken();
  });

  afterEach(() => {
    clearBearerToken();
    vi.restoreAllMocks();
  });

  it("keeps Bearer token in closure memory and attaches Authorization header only while active", async () => {
    expect(hasBearerToken()).toBe(false);
    expect(() => setBearerToken("   ")).toThrow(MarrowApiError);
    expect(() => setBearerToken("v4.public.bad token\r\nX-Inject: 1")).toThrow(
      MarrowApiError,
    );

    setBearerToken("  v4.public.valid_token_payload  ");
    expect(hasBearerToken()).toBe(true);

    const seenAuthHeaders: Array<string | null> = [];
    const fetchMock = vi.fn<typeof fetch>(async (_input, init) => {
      const headers = new Headers(init?.headers);
      seenAuthHeaders.push(headers.get("Authorization"));
      return jsonResponse({ branches: [] });
    });

    const api = createApiClient({ fetchImpl: fetchMock });
    await api.listBranches();
    expect(seenAuthHeaders[0]).toBe("Bearer v4.public.valid_token_payload");

    clearBearerToken();
    expect(hasBearerToken()).toBe(false);
    await api.listBranches();
    expect(seenAuthHeaders[1]).toBeNull();
  });

  it("auto-clears Bearer token and notifies listeners on 401 and PRINCIPAL_REVOKED", async () => {
    const reasons: string[] = [];
    const unsubscribe = onAuthInvalidated((reason) => {
      reasons.push(reason);
    });

    setBearerToken("v4.public.tok_one");
    const fetch401 = vi.fn<typeof fetch>(async () =>
      jsonResponse(
        {
          code: "UNAUTHENTICATED",
          message: "Bearer token verification failed.",
          fix_hint: "Authenticate with a valid PASETO v4.public token.",
        },
        401,
      ),
    );
    const api401 = createApiClient({ fetchImpl: fetch401 });

    await expect(api401.listKinds()).rejects.toThrow(MarrowApiError);
    expect(hasBearerToken()).toBe(false);
    expect(reasons).toEqual(["UNAUTHENTICATED"]);

    setBearerToken("v4.public.tok_two");
    const fetchRevoked = vi.fn<typeof fetch>(async () =>
      jsonResponse(
        {
          code: "PRINCIPAL_REVOKED",
          message: "Principal token was revoked.",
          fix_hint: "Obtain a token issued after revocation.",
        },
        401,
      ),
    );
    const apiRevoked = createApiClient({ fetchImpl: fetchRevoked });

    await expect(apiRevoked.fetchBootstrap()).rejects.toThrow(MarrowApiError);
    expect(hasBearerToken()).toBe(false);
    expect(reasons).toEqual(["UNAUTHENTICATED", "PRINCIPAL_REVOKED"]);

    unsubscribe();
    setBearerToken("v4.public.tok_three");
    await expect(api401.listKinds()).rejects.toThrow(MarrowApiError);
    expect(reasons).toHaveLength(2);
  });

  it("normalizes PascalCase /v1/branches and /v1/kinds alongside snake_case responses", async () => {
    setBearerToken("v4.public.norm_token");
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/v1/branches")) {
        return jsonResponse({
          branches: [
            {
              BranchID: 0,
              Name: "main",
              ParentBranchID: null,
              BaseSnapshotSeq: 0,
              LastSnapshotSeq: 14,
              LastIntendedSeq: 10,
              LastObservedSeq: 14,
              PinnedSchemaBundleID: "bndl_abc123",
              Status: "open",
              PinState: "pinned",
              HotPinExpiresAt: null,
            },
            {
              BranchID: 42,
              Name: "chg-leaf-uplinks",
              ParentBranchID: 0,
              BaseSnapshotSeq: 14,
              HeadSnapshotSeq: 17,
              Status: "conflict_requires_rebase",
            },
          ],
        });
      }
      if (url.endsWith("/v1/kinds")) {
        return jsonResponse({
          kinds: [
            {
              KindID: "dcim.Device",
              PackID: "dcim",
              KindName: "Device",
              SchemaBundleID: "bndl_abc123",
              StorageEpoch: 2,
              SpecTable: "m_dcim_device_e2_spec",
              ObsTable: "m_dcim_device_e2_obs",
              SpecColumns: ["hostname", "role"],
              ObsColumns: ["hostname", "serial"],
            },
            {
              kind_id: "net.BgpSession",
              storage_epoch: 1,
              spec_table: "m_net_bgp_spec",
              obs_table: "m_net_bgp_obs",
            },
          ],
        });
      }
      return jsonResponse({
        layers: ["workspace", "embedded"],
        theme: { color_scheme: "dark", density: "compact", tokens: {} },
        views: { kinds: {} },
        plugins: [],
        packs: [{ id: "dcim", version: "1.0.0", source: "workspace" }],
        disabled: [],
      });
    });

    const api = createApiClient({ fetchImpl: fetchMock });

    const branches = await api.listBranches();
    expect(branches).toHaveLength(2);
    expect(branches[0]).toMatchObject({
      branch_id: 0,
      name: "main",
      base_snapshot_seq: 0,
      head_snapshot_seq: 14,
      last_snapshot_seq: 14,
      last_intended_seq: 10,
      last_observed_seq: 14,
      status: "open",
      snapshot_id: "0@14",
    });
    expect(branches[1]).toMatchObject({
      branch_id: 42,
      name: "chg-leaf-uplinks",
      parent_branch_id: 0,
      base_snapshot_seq: 14,
      head_snapshot_seq: 17,
      last_snapshot_seq: 17,
      status: "conflict_requires_rebase",
      snapshot_id: "42@17",
    });

    const kinds = await api.listKinds();
    expect(kinds).toEqual([
      {
        kind_id: "dcim.Device",
        pack_id: "dcim",
        kind_name: "Device",
        schema_bundle_id: "bndl_abc123",
        storage_epoch: 2,
        spec_table: "m_dcim_device_e2_spec",
        obs_table: "m_dcim_device_e2_obs",
        spec_columns: ["hostname", "role"],
        obs_columns: ["hostname", "serial"],
      },
      {
        kind_id: "net.BgpSession",
        pack_id: "net",
        kind_name: "BgpSession",
        schema_bundle_id: "",
        storage_epoch: 1,
        spec_table: "m_net_bgp_spec",
        obs_table: "m_net_bgp_obs",
        spec_columns: [],
        obs_columns: [],
      },
    ]);

    const boot = await api.fetchBootstrap();
    expect(boot.layers).toEqual(["workspace", "embedded"]);
    expect(boot.theme.color_scheme).toBe("dark");
    expect(boot.theme.density).toBe("compact");
  });

  it("normalizes /v1/ui/bootstrap principal, kinds, constraints, ui_hints, and 1:1 sidecar_aspects", async () => {
    setBearerToken("v4.public.boot_token");
    const fetchMock = vi.fn<typeof fetch>(async () =>
      jsonResponse({
        layers: ["workspace", "embedded"],
        theme: { color_scheme: "light", density: "default", tokens: {} },
        views: { kinds: {} },
        plugins: [],
        packs: [
          { id: "dcim", version: "1.0.0", source: "workspace" },
          { id: "net", version: "1.0.0", source: "workspace" },
        ],
        disabled: [],
        Principal: {
          PrincipalID: "usr_netops",
          PrincipalType: "human",
          CanRevertForce: true,
        },
        Kinds: [
          {
            KindID: "dcim.Device",
            PackID: "dcim",
            Name: "Device",
            StorageEpoch: 2,
            Fields: [
              {
                name: "hostname",
                type: "string",
                plane: "paired",
                required: true,
                max_len: 128,
              },
              {
                name: "oper_state",
                type: "enum",
                plane: "observed",
                values: ["up", "down"],
                untrusted_observed: true,
              },
            ],
            Constraints: [
              {
                ID: "uniq_hostname",
                Primitive: "unique_tuple",
                Fields: ["hostname"],
                BindingID: 11,
              },
            ],
            UIHints: {
              display_field: "hostname",
              list_columns: ["hostname", "oper_state"],
              field_sections: [
                { label: "Identity", fields: ["hostname"] },
                { label: "Telemetry", fields: ["oper_state"] },
              ],
              status_mapping: { up: "ok", down: "error" },
              default_sort: { field: "hostname", dir: "asc" },
            },
            SidecarAspects: [
              {
                KindID: "net.DeviceRoutingAspect",
                PackID: "net",
                Name: "DeviceRoutingAspect",
                JoinField: "device_id",
                ConstraintID: "uniq_device_routing",
              },
            ],
          },
        ],
        Relations: [
          {
            Name: "uplinks_to",
            PackID: "net",
            FromKind: "dcim.Device",
            ToKind: "dcim.Device",
            Cardinality: "many_to_many",
            DAGAcyclic: true,
          },
        ],
      }),
    );

    const api = createApiClient({ fetchImpl: fetchMock });
    const boot = await api.fetchBootstrap();

    expect(boot.principal).toEqual({
      principal_id: "usr_netops",
      principal_type: "human",
      can_revert_force: true,
    });
    expect(boot.kinds).toHaveLength(1);
    expect(boot.kinds?.[0]).toMatchObject({
      kind_id: "dcim.Device",
      pack_id: "dcim",
      name: "Device",
      storage_epoch: 2,
      constraints: [
        {
          id: "uniq_hostname",
          primitive: "unique_tuple",
          fields: ["hostname"],
          binding_id: 11,
        },
      ],
      ui_hints: {
        display_field: "hostname",
        list_columns: ["hostname", "oper_state"],
        status_mapping: { up: "ok", down: "error" },
        default_sort: { field: "hostname", dir: "asc" },
      },
      sidecar_aspects: [
        {
          kind_id: "net.DeviceRoutingAspect",
          pack_id: "net",
          name: "DeviceRoutingAspect",
          join_field: "device_id",
          constraint_id: "uniq_device_routing",
        },
      ],
    });
    expect(boot.relations).toEqual([
      {
        name: "uplinks_to",
        pack_id: "net",
        from_kind: "dcim.Device",
        to_kind: "dcim.Device",
        cardinality: "many_to_many",
        dag_acyclic: true,
      },
    ]);
  });

  it("encodes eq.<field> filters in listEntities and supports next_cursor pagination with secret masking", async () => {
    setBearerToken("v4.public.page_token");
    const requestedUrls: string[] = [];

    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      requestedUrls.push(url);
      if (!url.includes("cursor=")) {
        return jsonResponse({
          items: [
            {
              branch_id: 7,
              kind_id: "net.BgpPeer",
              entity_id: "01940b12-0000-7000-8000-000000000001",
              intended: {
                peer_ip: "192.0.2.1",
                md5_secret: "vault://prod/core/rtr1/bgp-md5#4a7c12",
              },
              observed: {
                peer_ip: "192.0.2.1",
                raw_note: "Loaded sops://secrets/dc1/peer-auth",
              },
              untrusted_observed: true,
            },
          ],
          next_cursor: "cur_hmac_page_2",
          truncated: true,
          snapshot_seq: 9,
          scanned_rows: 500,
        });
      }
      return jsonResponse({
        snapshot_id: "7@9",
        items: [
          {
            branch_id: 7,
            kind_id: "net.BgpPeer",
            entity_id: "01940b12-0000-7000-8000-000000000002",
            intended: { peer_ip: "192.0.2.2" },
            observed: null,
          },
        ],
        next_cursor: "",
        truncated: false,
        scanned_rows: 1,
      });
    });

    const api = createApiClient({ fetchImpl: fetchMock });

    const page1 = await api.listEntities(7, {
      kind: "net.BgpPeer",
      limit: 1,
      equals: {
        device_id: "01940b12-0000-7000-8000-000000000099",
        asn: 65001,
        enabled: true,
      },
    });
    expect(requestedUrls[0]).toContain(
      "eq.device_id=01940b12-0000-7000-8000-000000000099",
    );
    expect(requestedUrls[0]).toContain("eq.asn=65001");
    expect(requestedUrls[0]).toContain("eq.enabled=true");
    expect(page1.snapshot_seq).toBe(9);
    expect(page1.snapshot_id).toBe("7@9");
    expect(page1.next_cursor).toBe("cur_hmac_page_2");
    expect(page1.truncated).toBe(true);
    expect(page1.items[0]?.intended?.md5_secret).toBe(
      "vault://\u2026/bgp-md5#4a7c12",
    );
    expect(page1.items[0]?.observed?.raw_note).toBe(
      "Loaded sops://\u2026/peer-auth",
    );

    const page2 = await api.listEntities(7, {
      kind: "net.BgpPeer",
      limit: 1,
      cursor: page1.next_cursor ?? undefined,
    });
    expect(requestedUrls[1]).toContain("cursor=cur_hmac_page_2");
    expect(page2.snapshot_seq).toBe(9);
    expect(page2.next_cursor).toBeNull();
    expect(page2.truncated).toBe(false);
    expect(page2.items).toHaveLength(1);
  });

  it("handles getBranchProposal 404 -> null, commitMutations, adoptDrift, validateMerge, revertProvenance conflicts, and queryNeighborhood", async () => {
    setBearerToken("v4.public.ops_token");
    const calls: Array<{ url: string; method: string; body: string | null }> =
      [];

    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      const body = typeof init?.body === "string" ? init.body : null;
      calls.push({ url, method, body });

      if (url.endsWith("/v1/branches/7/proposal") && method === "GET") {
        return jsonResponse(
          {
            code: "NOT_FOUND",
            message: "No proposal exists for branch 7.",
            fix_hint: "Submit a proposal first.",
          },
          404,
        );
      }

      if (url.endsWith("/v1/branches/7/mutations") && method === "POST") {
        return jsonResponse({
          branch_id: 7,
          receipts: [
            {
              BranchID: 7,
              SnapshotSeq: 3,
              SnapshotID: "7@3",
              ProvenanceID: "prov_01940b12-0000-7000-8000-000000000303",
            },
          ],
        });
      }

      if (url.endsWith("/v1/branches/0/drift/adopt") && method === "POST") {
        return jsonResponse(
          {
            branch_id: 19,
            created_branch: true,
            receipt: {
              BranchID: 19,
              SnapshotSeq: 1,
              SnapshotID: "19@1",
            },
          },
          201,
        );
      }

      if (url.endsWith("/v1/branches/7/validate-merge") && method === "POST") {
        return jsonResponse({
          mergeable: false,
          status: "conflict_requires_rebase",
          conflicts: [
            {
              ConflictKind: "value_vs_value",
              KindID: "dcim.Device",
              EntityID: "01940b12-0000-7000-8000-000000000010",
              Field: "mtu",
              BaseValue: 1500,
              SourceValue: 9000,
              TargetValue: 9216,
              Message: "Concurrent edit on mtu.",
            },
          ],
          trace_a_deltas: ["dcim.Device: e1 -> e2 additive_compatible"],
          truncated_witnesses: false,
        });
      }

      if (
        url.endsWith("/v1/provenance/prov_conflict/revert") &&
        method === "POST"
      ) {
        return jsonResponse(
          {
            code: "REVERT_CONFLICT",
            entity_id: "prov_conflict",
            message: "Later commits modified mtu.",
            fix_hint: "Resolve conflicts or force revert.",
            witness: {
              conflicts: [
                {
                  kind: "value_vs_value",
                  kind_id: "dcim.Device",
                  entity_id: "01940b12-0000-7000-8000-000000000010",
                  field: "mtu",
                  source_value: 1500,
                  target_value: 9216,
                },
              ],
            },
          },
          409,
        );
      }

      if (url.includes("/v1/branches/7/neighborhood?") && method === "GET") {
        return jsonResponse({
          branch_id: 7,
          snapshot_id: "7@3",
          entities: [
            {
              branch_id: 7,
              kind_id: "dcim.Device",
              entity_id: "01940b12-0000-7000-8000-000000000010",
              intended: { hostname: "spine-01" },
              observed: null,
            },
            {
              branch_id: 7,
              kind_id: "dcim.Device",
              entity_id: "01940b12-0000-7000-8000-000000000011",
              intended: { hostname: "leaf-01" },
              observed: null,
            },
          ],
          relations: [
            {
              relation_id: "01940b12-0000-7000-8000-000000000500",
              relation_kind: "uplinks_to",
              src_id: "01940b12-0000-7000-8000-000000000011",
              dst_id: "01940b12-0000-7000-8000-000000000010",
              plane: "intended",
            },
          ],
          truncated: true,
          frontier_truncated_ids: ["01940b12-0000-7000-8000-000000000012"],
        });
      }

      return jsonResponse({});
    });

    const api = createApiClient({ fetchImpl: fetchMock });

    const missingProposal = await api.getBranchProposal(7);
    expect(missingProposal).toBeNull();

    const commitRes = await api.commitMutations(7, [
      {
        op: "update",
        kind_id: "dcim.Device",
        entity_id: "01940b12-0000-7000-8000-000000000010",
        fields: { mtu: 9000 },
      },
    ]);
    expect(commitRes).toEqual({
      branch_id: 7,
      snapshot_seq: 3,
      snapshot_id: "7@3",
      provenance_id: "prov_01940b12-0000-7000-8000-000000000303",
    });

    const adoptRes = await api.adoptDrift(0, {
      drift_ids: ["drf_01", "drf_02"],
    });
    expect(adoptRes).toEqual({
      branch_id: 19,
      created_branch: true,
      snapshot_id: "19@1",
      adopted_count: 2,
    });

    const mergeReport = await api.validateMerge(7, 0);
    expect(mergeReport.mergeable).toBe(false);
    expect(mergeReport.status).toBe("conflict_requires_rebase");
    expect(mergeReport.conflicts[0]).toMatchObject({
      kind: "value_vs_value",
      kind_id: "dcim.Device",
      field: "mtu",
      source_value: 9000,
      target_value: 9216,
    });
    expect(mergeReport.trace_a_deltas).toEqual([
      "dcim.Device: e1 -> e2 additive_compatible",
    ]);

    let revertErr: MarrowApiError | null = null;
    try {
      await api.revertProvenance("prov_conflict", {
        staging_branch_id: 0,
        force: false,
      });
    } catch (err) {
      if (err instanceof MarrowApiError) {
        revertErr = err;
      }
    }
    expect(revertErr).not.toBeNull();
    expect(revertErr?.status).toBe(409);
    expect(revertErr?.code).toBe("REVERT_CONFLICT");
    expect(extractWitnessConflicts(revertErr?.payload)).toEqual([
      {
        kind: "value_vs_value",
        kind_id: "dcim.Device",
        entity_id: "01940b12-0000-7000-8000-000000000010",
        field: "mtu",
        source_value: 1500,
        target_value: 9216,
      },
    ]);

    const nb = await api.queryNeighborhood(7, {
      kind: "dcim.Device",
      entityId: "01940b12-0000-7000-8000-000000000010",
      maxHops: 4,
      maxEntities: 99,
      maxRelations: 250,
    });
    const nbCall = calls.find((c) => c.url.includes("/neighborhood?"));
    expect(nbCall?.url).toContain("max_hops=2");
    expect(nbCall?.url).toContain("max_entities=50");
    expect(nbCall?.url).toContain("max_relations=100");
    expect(nb.root_kind).toBe("dcim.Device");
    expect(nb.relations).toEqual([
      {
        from_kind: "dcim.Device",
        from_id: "01940b12-0000-7000-8000-000000000011",
        rel_type: "uplinks_to",
        to_kind: "dcim.Device",
        to_id: "01940b12-0000-7000-8000-000000000010",
        plane: "intended",
      },
    ]);
    expect(nb.truncated).toBe(true);
    expect(nb.frontier_truncated_ids).toEqual([
      "01940b12-0000-7000-8000-000000000012",
    ]);
  });

  it("enforces non-negative safe integer branchId on requests and responses", async () => {
    expect(assertSafeBranchId(0)).toBe(0);
    expect(assertSafeBranchId(Number.MAX_SAFE_INTEGER)).toBe(
      Number.MAX_SAFE_INTEGER,
    );

    const unsafeIds = [
      -1,
      1.25,
      Number.NaN,
      Number.POSITIVE_INFINITY,
      Number.MAX_SAFE_INTEGER + 1,
    ];

    const fetchMock = vi.fn<typeof fetch>(async () =>
      jsonResponse({ items: [], truncated: false }),
    );
    const api = createApiClient({ fetchImpl: fetchMock });

    for (const badId of unsafeIds) {
      expect(() => assertSafeBranchId(badId)).toThrow(MarrowApiError);
      await expect(
        api.listEntities(badId, { kind: "dcim.Device" }),
      ).rejects.toThrow(MarrowApiError);
      await expect(api.getBranch(badId)).rejects.toThrow(MarrowApiError);
    }
    expect(fetchMock).not.toHaveBeenCalled();

    const overflowBranchApi = createApiClient({
      fetchImpl: vi.fn<typeof fetch>(async () =>
        jsonResponse({
          branches: [{ BranchID: Number.MAX_SAFE_INTEGER + 1, Name: "bad" }],
        }),
      ),
    });
    await expect(overflowBranchApi.listBranches()).rejects.toThrow(
      MarrowApiError,
    );
  });

  it("formats structured API errors and extracts constraint witnesses according to DESIGN.md section 5", () => {
    expect(
      formatApiError({
        code: "CONSTRAINT_VIOLATION",
        constraint_kind: "unique_tuple",
        field: "loopback_ip",
        witness: { entity_id: "ent_01940b" },
        fix_hint: "pick an unused /32 address.",
      }),
    ).toBe(
      "CONSTRAINT_VIOLATION (unique_tuple): loopback_ip conflicts with ent_01940b. Use a valid value: pick an unused /32 address.",
    );

    expect(
      formatApiError({
        code: "FIELD_OWNER_VIOLATION",
        rejected: [{ owner: "rcn_eos_telemetry", field: "oper_mtu" }],
      }),
    ).toBe(
      "FIELD_OWNER_VIOLATION: rcn_eos_telemetry owns oper_mtu. Request an ownership handoff to edit.",
    );

    expect(
      formatApiError({
        code: "REVERT_CONFLICT",
        entity_id: "prov_01940b",
        witness: {
          conflicts: [{ kind: "value_vs_value", field: "mtu" }],
        },
      }),
    ).toBe(
      "REVERT_CONFLICT (prov_01940b): Later commits modified 1 target fields. Resolve Branch conflicts or force revert.",
    );

    expect(
      formatApiError({
        code: "MERGE_CONFLICT",
        error_count: 2,
      }),
    ).toBe(
      "MERGE_CONFLICT: Branch merge found 2 conflicting fields. Rebase the Branch to resolve conflicts.",
    );

    expect(
      extractFreeGapsHint({
        code: "CONSTRAINT_VIOLATION",
        witness: { free_gaps_hint: ["10.0.1.0/24", "10.0.2.0/24"] },
      }),
    ).toEqual(["10.0.1.0/24", "10.0.2.0/24"]);

    expect(
      extractCycleWitnessPath({
        code: "CONSTRAINT_VIOLATION",
        witness: { cycle_witness_path: ["n1", "n2", "n1"] },
      }),
    ).toEqual(["n1", "n2", "n1"]);

    expect(formatApiError({ code: "CONTEXT_CHANGED" })).toBe(
      "CONTEXT_CHANGED: The Active Branch Context changed. Check the target Branch and retry.",
    );

    expect(formatApiError({ code: "DRY_RUN_BUSY" })).toBe(
      "DRY_RUN_BUSY: The dry-run queue is full. Retry after 1 second.",
    );

    expect(
      formatApiError({
        code: "SCHEMA_INCOMPATIBLE",
        from_bundle: "bndl_01",
        to_bundle: "bndl_02",
        error_count: 3,
      }),
    ).toBe(
      "SCHEMA_INCOMPATIBLE (bndl_01 to bndl_02): Rebase the Branch to fix 3 errors.",
    );

    expect(formatApiError({ code: "DIRECT_MAIN_WRITE_FORBIDDEN" })).toBe(
      "DIRECT_MAIN_WRITE_FORBIDDEN: Branch main rejects direct writes. Open a Branch and merge.",
    );

    expect(formatApiError({ code: "UNAUTHENTICATED" })).toBe(
      "UNAUTHENTICATED: Request requires a valid PASETO Bearer token. Enter a Bearer token to continue.",
    );
  });

  it("publishes active UI context via PUT /v1/ui/context with Bearer auth, secret_ref masking, and AbortSignal support", async () => {
    const capturedCalls: Array<{
      url: string;
      method: string;
      authHeader: string | null;
      rawBody: string;
    }> = [];

    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      const headers = new Headers(init?.headers);
      if (init?.signal?.aborted) {
        throw new DOMException("The operation was aborted.", "AbortError");
      }
      if (url.includes("slow=1") && init?.signal) {
        return await new Promise<Response>((_resolve, reject) => {
          init.signal?.addEventListener(
            "abort",
            () => {
              reject(
                new DOMException("The operation was aborted.", "AbortError"),
              );
            },
            { once: true },
          );
        });
      }
      capturedCalls.push({
        url,
        method: init?.method ?? "GET",
        authHeader: headers.get("Authorization"),
        rawBody: typeof init?.body === "string" ? init.body : "",
      });
      return jsonResponse({ ok: true });
    });

    vi.spyOn(globalThis, "fetch").mockImplementation(fetchMock);

    const payload: ActiveUiContextPayload = {
      branch_id: 42,
      branch_name: "chg-rack-elev",
      snapshot_id: "42@15",
      route: "/@chg-rack-elev/entities/dcim.Device",
      selected_kind_id: "dcim.Device",
      selected_entity_ids: [
        "01940b12-0000-7000-8000-000000000001",
        "vault://prod/dc1/device-token",
      ],
      compare_branch_ref: "main",
      filter_expr: "secret=sops://prod/secrets/bgp-key#12ab34",
      plugin_model_context: {
        "net.core.rack-elevation": {
          focused_rack: "R12",
          credential_hint: "k8s-secret://infra/netops/api-key",
        },
      },
    };

    // Without an active Bearer token, publishActiveUiContext is a clean no-op.
    await publishActiveUiContext(payload);
    expect(fetchMock).not.toHaveBeenCalled();

    setBearerToken("v4.public.ctx_publish_tok");
    await publishActiveUiContext(payload);

    expect(capturedCalls).toHaveLength(1);
    const call = capturedCalls[0]!;
    expect(call.url).toBe("/v1/ui/context");
    expect(call.url).not.toContain("ctx_publish_tok");
    expect(call.method).toBe("PUT");
    expect(call.authHeader).toBe("Bearer v4.public.ctx_publish_tok");

    // Raw wire JSON must never leak unmasked secret_ref paths.
    expect(call.rawBody).not.toContain("prod/dc1/device-token");
    expect(call.rawBody).not.toContain("prod/secrets/bgp-key");
    expect(call.rawBody).not.toContain("infra/netops/api-key");

    const decoded = JSON.parse(call.rawBody) as Record<string, unknown>;
    expect(decoded).toEqual({
      branch_id: 42,
      branch_name: "chg-rack-elev",
      snapshot_id: "42@15",
      route: "/@chg-rack-elev/entities/dcim.Device",
      selected_kind_id: "dcim.Device",
      selected_entity_ids: [
        "01940b12-0000-7000-8000-000000000001",
        "vault://\u2026/device-token",
      ],
      compare_branch_ref: "main",
      filter_expr: "secret=sops://\u2026/bgp-key#12ab34",
      plugin_model_context: {
        "net.core.rack-elevation": {
          focused_rack: "R12",
          credential_hint: "k8s-secret://\u2026/api-key",
        },
      },
    });

    // Pre-aborted signal rejects with AbortError before hitting fetch.
    const preAborted = new AbortController();
    preAborted.abort();
    await expect(
      publishActiveUiContext(payload, { signal: preAborted.signal }),
    ).rejects.toMatchObject({ name: "AbortError" });
    expect(capturedCalls).toHaveLength(1);

    // In-flight AbortController cancellation rejects with AbortError.
    const inFlightController = new AbortController();
    const slowClient = createApiClient({
      baseUrl: "https://marrow.example?slow=1&p=",
      fetchImpl: fetchMock,
    });
    const pendingPublish = slowClient.publishActiveUiContext(payload, {
      signal: inFlightController.signal,
    });
    inFlightController.abort();
    await expect(pendingPublish).rejects.toMatchObject({ name: "AbortError" });
  });

  it("streams multi-chunk SSE frames from /v1/outbox?stream=true without query-string tokens, handles non-SSE JSON no-ops, and tears down on abort", async () => {
    setBearerToken("v4.public.sse_secret_tok");
    const encoder = new TextEncoder();
    const seenRequests: Array<{
      url: string;
      authHeader: string | null;
      acceptHeader: string | null;
    }> = [];

    // 1. Multi-chunk SSE stream parsing (: connected, : keepalive, split frames, CRLF + LF).
    const multiChunkFetch = vi.fn<typeof fetch>(async (input, init) => {
      const headers = new Headers(init?.headers);
      seenRequests.push({
        url: String(input),
        authHeader: headers.get("Authorization"),
        acceptHeader: headers.get("Accept"),
      });

      const chunks = [
        ": connected\n\n: keepalive\n\nid: 101\nevent: outbox\nda",
        'ta: {"seq":101,"branch_id":42,"note":"vault://prod/core/leaf-key"}\n\n',
        ": keepalive\r\n\r\nid: 102\r",
        '\nevent: outbox\r\ndata: {"seq":102,"branch_id":0}\r\n\r\n',
      ];
      const stream = new ReadableStream<Uint8Array>({
        start(controller) {
          for (const piece of chunks) {
            controller.enqueue(encoder.encode(piece));
          }
          controller.close();
        },
      });
      return new Response(stream, {
        status: 200,
        headers: { "Content-Type": "text/event-stream; charset=utf-8" },
      });
    });

    const apiSse = createApiClient({ fetchImpl: multiChunkFetch });
    const receivedEvents: OutboxStreamEvent[] = [];
    const ac1 = new AbortController();

    await apiSse.streamOutboxEvents({
      cursor: "cur_99",
      signal: ac1.signal,
      onEvent: (ev) => {
        receivedEvents.push(ev);
      },
    });

    expect(seenRequests).toHaveLength(1);
    expect(seenRequests[0]?.url).toBe("/v1/outbox?stream=true&cursor=cur_99");
    expect(seenRequests[0]?.url).not.toContain("sse_secret_tok");
    expect(seenRequests[0]?.url).not.toContain("token=");
    expect(seenRequests[0]?.authHeader).toBe("Bearer v4.public.sse_secret_tok");
    expect(seenRequests[0]?.acceptHeader).toBe("text/event-stream");

    expect(receivedEvents).toEqual([
      {
        id: "101",
        event: "outbox",
        data: {
          seq: 101,
          branch_id: 42,
          note: "vault://\u2026/leaf-key",
        },
      },
      {
        id: "102",
        event: "outbox",
        data: {
          seq: 102,
          branch_id: 0,
        },
      },
    ]);

    // 2. Non-SSE JSON mock response cleanly returns without throwing or hanging.
    vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
      jsonResponse({}),
    );
    const jsonEvents: OutboxStreamEvent[] = [];
    const acJson = new AbortController();
    await expect(
      streamOutboxEvents({
        signal: acJson.signal,
        onEvent: (ev) => jsonEvents.push(ev),
      }),
    ).resolves.toBeUndefined();
    expect(jsonEvents).toEqual([]);

    // 3. Open SSE stream tears down immediately when AbortController.abort() fires.
    let streamCanceled = false;
    vi.spyOn(globalThis, "fetch").mockImplementation(async () => {
      const openStream = new ReadableStream<Uint8Array>({
        start(controller) {
          controller.enqueue(
            encoder.encode(
              'id: 201\nevent: outbox\ndata: {"seq":201}\n\n: keepalive\n\n',
            ),
          );
        },
        cancel() {
          streamCanceled = true;
        },
      });
      return new Response(openStream, {
        status: 200,
        headers: { "Content-Type": "text/event-stream" },
      });
    });

    const liveEvents: OutboxStreamEvent[] = [];
    const acLive = new AbortController();
    const streamTask = streamOutboxEvents({
      signal: acLive.signal,
      onEvent: (ev) => {
        liveEvents.push(ev);
        acLive.abort();
      },
    });

    await expect(streamTask).resolves.toBeUndefined();
    expect(liveEvents).toEqual([
      { id: "201", event: "outbox", data: { seq: 201 } },
    ]);
    expect(streamCanceled).toBe(true);
  });

  it("coalesces rapid j/k row stepping and pluginModelContext updates with a 350 ms trailing debounce and cancels pending publish on dispose", () => {
    vi.useFakeTimers();
    try {
      const published: ActiveUiContextPayload[] = [];
      const branch42 = {
        ...MAIN_BRANCH_FALLBACK,
        branch_id: 42,
        name: "chg-leaf",
        head_snapshot_seq: 8,
        last_snapshot_seq: 8,
        last_intended_seq: 8,
        last_observed_seq: 8,
        snapshot_id: "42@8",
      };

      const store = new WorkbenchStore({
        syncHistory: false,
        initialBranchId: 42,
        initialBranches: [MAIN_BRANCH_FALLBACK, branch42],
        onPublishActiveContext: (ctx) => {
          published.push(ctx);
        },
      });

      store.selectKind("dcim.Device");
      expect(published).toHaveLength(0);

      // Simulate 10 rapid j/k row steps + plugin model context + filter edits (< 350 ms apart).
      for (let i = 0; i < 10; i += 1) {
        vi.advanceTimersByTime(25);
        store.reportSelectedEntityIds([`ent-row-${i}`]);
      }

      vi.advanceTimersByTime(50);
      store.setPluginModelContext("net.core.topology", {
        selected_node: "spine-02",
        auth_ref: "env://prod/NETOPS_SECRET",
      });

      vi.advanceTimersByTime(50);
      store.updateQueryTransient({
        filter: "role:spine",
        compare: "main",
      });

      // 349 ms after the final update: still coalescing, zero HTTP publishes fired.
      vi.advanceTimersByTime(349);
      expect(published).toHaveLength(0);

      // At 350 ms after the final update: exactly one coalesced context payload fires.
      vi.advanceTimersByTime(1);
      expect(published).toHaveLength(1);
      expect(published[0]).toEqual({
        branch_id: 42,
        branch_name: "chg-leaf",
        snapshot_id: "42@8",
        route:
          "/@chg-leaf/entities/dcim.Device?compare=main&filter=role%3Aspine",
        selected_kind_id: "dcim.Device",
        selected_entity_ids: ["ent-row-9"],
        compare_branch_ref: "main",
        filter_expr: "role:spine",
        plugin_model_context: {
          "net.core.topology": {
            selected_node: "spine-02",
            auth_ref: "env://\u2026/NETOPS_SECRET",
          },
        },
      });

      expect(store.getSnapshot().pluginModelContext).toEqual({
        "net.core.topology": {
          selected_node: "spine-02",
          auth_ref: "env://\u2026/NETOPS_SECRET",
        },
      });

      // Trigger another update, then dispose before 350 ms; pending publish must cancel.
      store.reportSelectedEntityIds(["ent-after-dispose"]);
      vi.advanceTimersByTime(200);
      store.dispose();
      vi.advanceTimersByTime(500);
      expect(published).toHaveLength(1);
    } finally {
      vi.useRealTimers();
    }
  });
});
