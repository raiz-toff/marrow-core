import type {
  EntityRecord,
  FieldDescriptor,
  KindDescriptor,
  SchemaKindRecord,
} from "../api/types";
import { isSecretRefField } from "../views/schemaHints";

export type NsotDomainId = "dcim" | "ipam" | "routing" | "custom";

export interface NsotKindMeta {
  readonly kindId: string;
  readonly packId: string;
  readonly domain: NsotDomainId;
  readonly domainLabel: string;
  readonly singular: string;
  readonly plural: string;
  readonly subtitle: string;
  readonly iconKey:
    | "device"
    | "rack"
    | "slot"
    | "interface"
    | "endpoint"
    | "prefix"
    | "vrf"
    | "bgp"
    | "generic";
  readonly order: number;
  readonly isSubResource: boolean;
}

const DOMAIN_LABELS: Record<NsotDomainId, string> = {
  dcim: "DCIM",
  ipam: "IPAM",
  routing: "Routing",
  custom: "Custom Models",
};

const KNOWN_ACRONYMS = new Set([
  "ip",
  "ipv4",
  "ipv6",
  "cidr",
  "bgp",
  "asn",
  "mtu",
  "vrf",
  "vlan",
  "rd",
  "os",
  "id",
  "mac",
  "ssh",
  "dns",
  "ntp",
  "acl",
  "dcim",
  "ipam",
  "gbps",
  "mbps",
  "pdu",
  "sfp",
  "qsfp",
]);

const EXACT_FIELD_LABELS: Readonly<Record<string, string>> = {
  hostname: "Hostname",
  admin_state: "Admin State",
  oper_status: "Operational Status",
  os_version: "OS Version",
  mgmt_credential_ref: "Management Credential",
  bgp_auth_ref: "BGP Auth Secret",
  md5_auth_ref: "MD5 Auth Secret",
  mgmt_secret: "Management Secret",
  u_height: "Height",
  u_span: "Rack Units",
  speed_gbps: "Speed",
  router_id: "Router ID",
  local_asn: "Local ASN",
  peer_asn: "Peer ASN",
  session_state: "Session State",
  rd: "Route Distinguisher",
  cidr: "Prefix",
  device_id: "Device",
  rack_id: "Rack",
  vrf_id: "VRF",
  site_id: "Site",
  serial_number: "Serial Number",
  mtu: "MTU",
  face: "Rack Face",
  role: "Role",
  site: "Site",
  name: "Name",
};

const UUID_LIKE_RE =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

export function isUuidLike(value: string): boolean {
  return UUID_LIKE_RE.test(value.trim());
}

export function formatShortId(rawId: string): string {
  const trimmed = rawId.trim();
  if (isUuidLike(trimmed)) {
    const tail = trimmed.slice(-6);
    return `#${tail}`;
  }
  return trimmed;
}

function splitWords(raw: string): string[] {
  return raw
    .replace(/([a-z0-9])([A-Z])/g, "$1 $2")
    .replace(/[._-]+/g, " ")
    .trim()
    .split(/\s+/)
    .filter((part) => part.length > 0);
}

function titleWord(word: string): string {
  const lower = word.toLowerCase();
  if (KNOWN_ACRONYMS.has(lower)) {
    return lower.toUpperCase();
  }
  return lower.charAt(0).toUpperCase() + lower.slice(1);
}

function pluralizeNoun(singular: string): string {
  if (singular.endsWith("s") || singular.endsWith("S")) {
    return singular;
  }
  if (singular.endsWith("x") || singular.endsWith("ch") || singular.endsWith("sh")) {
    return `${singular}es`;
  }
  if (
    singular.endsWith("y") &&
    singular.length > 1 &&
    !"aeiou".includes(singular.charAt(singular.length - 2).toLowerCase())
  ) {
    return `${singular.slice(0, -1)}ies`;
  }
  return `${singular}s`;
}

export function describeNsotKind(
  kind: Pick<KindDescriptor, "kind_id" | "pack_id" | "name"> | SchemaKindRecord,
): NsotKindMeta {
  const kindId = kind.kind_id;
  const packId = kind.pack_id;
  const rawName = "name" in kind ? kind.name : kind.kind_name;
  const baseName = rawName || kindId.split(".").pop() || kindId;
  const lower = baseName.toLowerCase();

  if (lower === "device") {
    return {
      kindId,
      packId,
      domain: "dcim",
      domainLabel: DOMAIN_LABELS.dcim,
      singular: "Device",
      plural: "Devices",
      subtitle: "Physical switches, routers, and operational state",
      iconKey: "device",
      order: 10,
      isSubResource: false,
    };
  }
  if (lower === "rack") {
    return {
      kindId,
      packId,
      domain: "dcim",
      domainLabel: DOMAIN_LABELS.dcim,
      singular: "Rack",
      plural: "Racks",
      subtitle: "Equipment cabinets and 42U rack elevations",
      iconKey: "rack",
      order: 20,
      isSubResource: false,
    };
  }
  if (lower === "rackunitallocation") {
    return {
      kindId,
      packId,
      domain: "dcim",
      domainLabel: DOMAIN_LABELS.dcim,
      singular: "Rack Allocation",
      plural: "Rack Allocations",
      subtitle: "Rack unit positions and front/rear slot assignments",
      iconKey: "slot",
      order: 25,
      isSubResource: true,
    };
  }
  if (lower === "interface") {
    return {
      kindId,
      packId,
      domain: "dcim",
      domainLabel: DOMAIN_LABELS.dcim,
      singular: "Interface",
      plural: "Interfaces",
      subtitle: "Network ports, speeds, and parent device bindings",
      iconKey: "interface",
      order: 30,
      isSubResource: false,
    };
  }
  if (lower === "endpoint") {
    return {
      kindId,
      packId,
      domain: "dcim",
      domainLabel: DOMAIN_LABELS.dcim,
      singular: "Endpoint",
      plural: "Endpoints",
      subtitle: "Link terminations, MTU policy, and uplink topology",
      iconKey: "endpoint",
      order: 40,
      isSubResource: false,
    };
  }
  if (lower === "prefix") {
    return {
      kindId,
      packId,
      domain: "ipam",
      domainLabel: DOMAIN_LABELS.ipam,
      singular: "IP Prefix",
      plural: "IP Prefixes",
      subtitle: "Hierarchical CIDR subnets and VRF address blocks",
      iconKey: "prefix",
      order: 50,
      isSubResource: false,
    };
  }
  if (lower === "vrf") {
    return {
      kindId,
      packId,
      domain: "ipam",
      domainLabel: DOMAIN_LABELS.ipam,
      singular: "VRF",
      plural: "VRFs",
      subtitle: "Virtual routing tables and route distinguishers",
      iconKey: "vrf",
      order: 60,
      isSubResource: false,
    };
  }
  if (lower === "peeraspect" || lower === "bgppeer" || lower === "bgpsession") {
    return {
      kindId,
      packId,
      domain: "routing",
      domainLabel: DOMAIN_LABELS.routing,
      singular: "BGP Session",
      plural: "BGP Sessions",
      subtitle: "BGP router IDs, autonomous systems, and session health",
      iconKey: "bgp",
      order: 70,
      isSubResource: false,
    };
  }

  let domain: NsotDomainId = "custom";
  if (
    lower.includes("site") ||
    lower.includes("rack") ||
    lower.includes("device") ||
    lower.includes("cable") ||
    lower.includes("port") ||
    lower.includes("interface") ||
    packId.toLowerCase().includes("dcim")
  ) {
    domain = "dcim";
  } else if (
    lower.includes("ip") ||
    lower.includes("prefix") ||
    lower.includes("vlan") ||
    lower.includes("vrf") ||
    lower.includes("asn") ||
    packId.toLowerCase().includes("ipam")
  ) {
    domain = "ipam";
  } else if (
    lower.includes("bgp") ||
    lower.includes("peer") ||
    lower.includes("route") ||
    lower.includes("ospf")
  ) {
    domain = "routing";
  }

  const cleanWords = splitWords(baseName.replace(/Aspect$/, "")).map(titleWord);
  const singular = cleanWords.join(" ") || baseName;
  const plural = pluralizeNoun(singular);

  return {
    kindId,
    packId,
    domain,
    domainLabel: DOMAIN_LABELS[domain],
    singular,
    plural,
    subtitle: `${DOMAIN_LABELS[domain]} inventory records`,
    iconKey: "generic",
    order: 100,
    isSubResource: false,
  };
}

export function groupKindsByNsotDomain(
  kinds: ReadonlyArray<KindDescriptor | SchemaKindRecord>,
): ReadonlyArray<{
  readonly domain: NsotDomainId;
  readonly label: string;
  readonly items: ReadonlyArray<NsotKindMeta>;
}> {
  const metas = kinds.map(describeNsotKind).sort((a, b) => {
    if (a.order !== b.order) {
      return a.order - b.order;
    }
    return a.plural.localeCompare(b.plural);
  });

  const order: NsotDomainId[] = ["dcim", "ipam", "routing", "custom"];
  const result: Array<{
    readonly domain: NsotDomainId;
    readonly label: string;
    readonly items: ReadonlyArray<NsotKindMeta>;
  }> = [];

  for (const domain of order) {
    const items = metas.filter((m) => m.domain === domain);
    if (items.length > 0) {
      result.push({
        domain,
        label: DOMAIN_LABELS[domain],
        items,
      });
    }
  }
  return result;
}

export function humanizeFieldLabel(
  fieldName: string,
  field?: FieldDescriptor,
): string {
  const exact = EXACT_FIELD_LABELS[fieldName];
  if (exact !== undefined) {
    return exact;
  }
  let cleaned = fieldName;
  if (field?.type === "entity_ref" && cleaned.endsWith("_id")) {
    cleaned = cleaned.slice(0, -3);
  } else if (field?.type === "secret_ref" && cleaned.endsWith("_ref")) {
    cleaned = cleaned.slice(0, -4);
  }
  const words = splitWords(cleaned).map(titleWord);
  return words.length > 0 ? words.join(" ") : fieldName;
}

export function resolveEntityHumanLabel(
  entity: EntityRecord,
  kind?: KindDescriptor | null,
  fallbackKind?: SchemaKindRecord | null,
): string {
  const candidates: string[] = [];
  if (kind?.ui_hints?.display_field) {
    candidates.push(kind.ui_hints.display_field);
  }
  candidates.push(
    "hostname",
    "name",
    "slug",
    "cidr",
    "router_id",
    "rd",
    "u_span",
  );
  if (fallbackKind) {
    for (const col of fallbackKind.spec_columns) {
      if (!candidates.includes(col)) {
        candidates.push(col);
      }
    }
  }

  for (const key of candidates) {
    const raw = entity.intended?.[key] ?? entity.observed?.[key];
    if (
      (typeof raw === "string" || typeof raw === "number") &&
      String(raw).trim().length > 0 &&
      !isSecretRefField(undefined, raw)
    ) {
      const str = String(raw).trim();
      if (!isUuidLike(str)) {
        return str;
      }
    }
  }
  return formatShortId(entity.entity_id);
}

export function cleanBranchName(name: string, branchId?: number): string {
  if (branchId === 0 || name === "main") {
    return "Production";
  }
  return name.replace(/^b\//, "");
}

export function humanizeBranchStatus(
  status: string,
  branchId?: number,
): {
  readonly label: string;
  readonly tone: "ok" | "warn" | "error" | "info" | "muted";
} {
  if (branchId === 0) {
    return { label: "Live", tone: "ok" };
  }
  switch (status) {
    case "open":
      return { label: "Draft", tone: "info" };
    case "pending_human_approval":
      return { label: "In Review", tone: "warn" };
    case "conflict_requires_rebase":
      return { label: "Needs Sync", tone: "warn" };
    case "merged":
      return { label: "Applied", tone: "ok" };
    case "aborted":
      return { label: "Discarded", tone: "muted" };
    case "expired_retry_limit":
      return { label: "Expired", tone: "error" };
    default:
      return { label: status, tone: "muted" };
  }
}
