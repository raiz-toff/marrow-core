import { describe, expect, it } from "vitest";
import {
  isSecretRefUri,
  maskSecretUri,
  maskSecretsInText,
  sanitizeSecretPayload,
} from "../src/api/secretMask";

describe("secretMask defensive URI redaction and recursive DTO sanitizer", () => {
  it("masks vault, env, sops, and k8s-secret URIs to <scheme>://…/<leaf>", () => {
    expect(maskSecretUri("vault://prod/network/spine-01/bgp-md5")).toBe(
      "vault://\u2026/bgp-md5",
    );
    expect(maskSecretUri("ENV://BGP_NEIGHBOR_KEY")).toBe(
      "env://\u2026/BGP_NEIGHBOR_KEY",
    );
    expect(maskSecretUri("sops://infra/dc2/secrets.enc.yaml")).toBe(
      "sops://\u2026/secrets.enc.yaml",
    );
    expect(maskSecretUri("k8s-secret://netops/arista-creds/tacacs-key")).toBe(
      "k8s-secret://\u2026/tacacs-key",
    );
  });

  it("preserves #<6hex> content digest suffixes while stripping non-digest fragments", () => {
    expect(maskSecretUri("vault://prod/core/leaf-02/bgp-md5#4a7c12")).toBe(
      "vault://\u2026/bgp-md5#4a7c12",
    );
    expect(maskSecretUri("k8s-secret://ns/sec/token#ABCDEF")).toBe(
      "k8s-secret://\u2026/token#ABCDEF",
    );
    expect(maskSecretUri("sops://secrets/router.yaml#private_password_key")).toBe(
      "sops://\u2026/router.yaml",
    );
    expect(maskSecretUri("vault://kv/data/api-key?version=4")).toBe(
      "vault://\u2026/api-key",
    );
  });

  it("is idempotent on already-masked secret_ref chips", () => {
    expect(maskSecretUri("vault://\u2026/bgp-md5")).toBe(
      "vault://\u2026/bgp-md5",
    );
    expect(maskSecretUri("vault://\u2026/bgp-md5#9f0e1d")).toBe(
      "vault://\u2026/bgp-md5#9f0e1d",
    );
    expect(isSecretRefUri("vault://\u2026/bgp-md5#9f0e1d")).toBe(true);
    expect(isSecretRefUri("https://artifacts.internal/diff.txt")).toBe(false);
  });

  it("masks embedded secret URIs inside diagnostic or observed strings without altering non-secret URIs", () => {
    const raw =
      "Check s3://artifacts/42@2/diff.txt failed reading vault://dc1/core/snmp-v3#00ff11 and env://API_SECRET.";
    expect(maskSecretsInText(raw)).toBe(
      "Check s3://artifacts/42@2/diff.txt failed reading vault://\u2026/snmp-v3#00ff11 and env://\u2026/API_SECRET.",
    );
  });

  it("recursively sanitizes nested DTO payloads and handles circular references safely", () => {
    const payload = {
      entity_id: "01940b12-1111-7000-8000-000000000009",
      count: 42,
      active: true,
      intended: {
        auth_ref: "vault://dc1/leaf01/isis-key",
        backup_refs: [
          "sops://gitops/leaf01/keys.yaml#a1b2c3",
          "k8s-secret://system/creds/netconf-pass",
        ],
      },
      observed: {
        banner: "Synced from env://RECONCILER_SECRET_REF on leaf01",
        artifact_uri: "https://example.internal/status.json",
      },
    };

    const sanitized = sanitizeSecretPayload(payload);
    expect(sanitized).toEqual({
      entity_id: "01940b12-1111-7000-8000-000000000009",
      count: 42,
      active: true,
      intended: {
        auth_ref: "vault://\u2026/isis-key",
        backup_refs: [
          "sops://\u2026/keys.yaml#a1b2c3",
          "k8s-secret://\u2026/netconf-pass",
        ],
      },
      observed: {
        banner: "Synced from env://\u2026/RECONCILER_SECRET_REF on leaf01",
        artifact_uri: "https://example.internal/status.json",
      },
    });

    const cyclic: Record<string, unknown> = {
      secret: "vault://secret/path/leaf-key",
    };
    cyclic.self = cyclic;
    const cleanCyclic = sanitizeSecretPayload(cyclic);
    expect(cleanCyclic.secret).toBe("vault://\u2026/leaf-key");
    expect(cleanCyclic.self).toBeNull();
  });
});
