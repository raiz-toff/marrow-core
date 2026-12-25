"use strict";

const IPV4_FULL_MASK = 0xffffffffn;
const IPV6_FULL_MASK = (1n << 128n) - 1n;
const MAX_CACHED_ENTITIES = 256;

let nextInboundRequestSeq = 1;

function formatGroupedBigInt(value) {
  const digits = value.toString(10);
  if (digits.length <= 3) {
    return digits;
  }
  let out = "";
  let rem = digits.length % 3;
  if (rem > 0) {
    out = digits.slice(0, rem);
  }
  for (let i = rem; i < digits.length; i += 3) {
    if (out.length > 0) {
      out += ",";
    }
    out += digits.slice(i, i + 3);
  }
  return out;
}

function parseIpv4Address(rawAddr) {
  if (typeof rawAddr !== "string") {
    return null;
  }
  const parts = rawAddr.split(".");
  if (parts.length !== 4) {
    return null;
  }
  let acc = 0n;
  for (let i = 0; i < 4; i += 1) {
    const seg = parts[i];
    if (!/^(?:0|[1-9]\d{0,2})$/.test(seg)) {
      return null;
    }
    const octet = Number(seg);
    if (octet < 0 || octet > 255) {
      return null;
    }
    acc = (acc << 8n) | BigInt(octet);
  }
  return acc;
}

function ipv4ToString(addr) {
  const a = Number((addr >> 24n) & 0xffn);
  const b = Number((addr >> 16n) & 0xffn);
  const c = Number((addr >> 8n) & 0xffn);
  const d = Number(addr & 0xffn);
  return `${a}.${b}.${c}.${d}`;
}

function classifyIpv4Scope(netAddr) {
  if (
    (netAddr & 0xff000000n) === 0x0a000000n ||
    (netAddr & 0xfff00000n) === 0xac100000n ||
    (netAddr & 0xffff0000n) === 0xc0a80000n
  ) {
    return "RFC1918 Private";
  }
  if ((netAddr & 0xffc00000n) === 0x64400000n) {
    return "RFC6598 CGNAT";
  }
  if ((netAddr & 0xff000000n) === 0x7f000000n) {
    return "Loopback";
  }
  if ((netAddr & 0xffff0000n) === 0xa9fe0000n) {
    return "Link-Local";
  }
  return "Global Unicast";
}

function parseIpv6Address(rawAddr) {
  if (typeof rawAddr !== "string" || !rawAddr.includes(":")) {
    return null;
  }
  const doubleParts = rawAddr.split("::");
  if (doubleParts.length > 2) {
    return null;
  }
  const expandSide = (segment) => {
    if (segment === "") {
      return [];
    }
    const tokens = segment.split(":");
    const out = [];
    for (let i = 0; i < tokens.length; i += 1) {
      const tok = tokens[i];
      if (i === tokens.length - 1 && tok.includes(".")) {
        const v4 = parseIpv4Address(tok);
        if (v4 === null) {
          return null;
        }
        out.push(Number((v4 >> 16n) & 0xffffn));
        out.push(Number(v4 & 0xffffn));
      } else {
        if (!/^[0-9a-fA-F]{1,4}$/.test(tok)) {
          return null;
        }
        out.push(parseInt(tok, 16));
      }
    }
    return out;
  };

  const left = expandSide(doubleParts[0]);
  if (left === null) {
    return null;
  }
  let hextets;
  if (doubleParts.length === 1) {
    if (left.length !== 8) {
      return null;
    }
    hextets = left;
  } else {
    const right = expandSide(doubleParts[1]);
    if (right === null || left.length + right.length > 7) {
      return null;
    }
    const zeros = new Array(8 - left.length - right.length).fill(0);
    hextets = left.concat(zeros, right);
  }

  let acc = 0n;
  for (let i = 0; i < 8; i += 1) {
    acc = (acc << 16n) | BigInt(hextets[i]);
  }
  return acc;
}

function ipv6ToString(addr) {
  const hextets = new Array(8);
  for (let i = 7; i >= 0; i -= 1) {
    hextets[i] = Number((addr >> BigInt((7 - i) * 16)) & 0xffffn);
  }
  let bestStart = -1;
  let bestLen = 0;
  let curStart = -1;
  let curLen = 0;
  for (let i = 0; i < 8; i += 1) {
    if (hextets[i] === 0) {
      if (curStart === -1) {
        curStart = i;
        curLen = 1;
      } else {
        curLen += 1;
      }
      if (curLen >= 2 && curLen > bestLen) {
        bestStart = curStart;
        bestLen = curLen;
      }
    } else {
      curStart = -1;
      curLen = 0;
    }
  }
  if (bestStart === -1) {
    return hextets.map((h) => h.toString(16)).join(":");
  }
  const left = hextets
    .slice(0, bestStart)
    .map((h) => h.toString(16))
    .join(":");
  const right = hextets
    .slice(bestStart + bestLen)
    .map((h) => h.toString(16))
    .join(":");
  if (left === "" && right === "") {
    return "::";
  }
  if (left === "") {
    return `::${right}`;
  }
  if (right === "") {
    return `${left}::`;
  }
  return `${left}::${right}`;
}

function classifyIpv6Scope(netAddr) {
  if ((netAddr & (0xffffffffn << 96n)) === 0x20010db8n << 96n) {
    return "Documentation 2001:db8::/32";
  }
  if ((netAddr & (0xfe00n << 112n)) === 0xfc00n << 112n) {
    return "ULA fc00::/7";
  }
  if ((netAddr & (0xffc0n << 112n)) === 0xfe80n << 112n) {
    return "Link-Local fe80::/10";
  }
  return "Global Unicast";
}

function formatPowerOfTwoCount(exponent) {
  if (exponent <= 32) {
    return formatGroupedBigInt(1n << BigInt(exponent));
  }
  return `2^${exponent}`;
}

function buildIpv4ChildSplits(netAddr, prefixLen) {
  if (prefixLen >= 32) {
    const host = ipv4ToString(netAddr);
    return [
      {
        child_prefix: `${host}/32`,
        split_tier: "1/1 (/32)",
        range: `${host} - ${host}`,
        capacity: "1 host",
      },
    ];
  }
  const childLen = prefixLen === 31 ? 32 : prefixLen + 2;
  const count = 1 << (childLen - prefixLen);
  const childHostBits = BigInt(32 - childLen);
  const step = 1n << childHostBits;
  const childTotal = step;
  const childUsable = childLen >= 31 ? childTotal : childTotal - 2n;
  const capText = `${formatGroupedBigInt(childUsable)} ${childUsable === 1n ? "host" : "hosts"}`;
  const rows = [];
  for (let i = 0; i < count; i += 1) {
    const start = netAddr + BigInt(i) * step;
    const end = start + step - 1n;
    rows.push({
      child_prefix: `${ipv4ToString(start)}/${childLen}`,
      split_tier: `${i + 1}/${count} (/${childLen})`,
      range: `${ipv4ToString(start)} - ${ipv4ToString(end)}`,
      capacity: capText,
    });
  }
  return rows;
}

function buildIpv6ChildSplits(netAddr, prefixLen) {
  if (prefixLen >= 128) {
    const host = ipv6ToString(netAddr);
    return [
      {
        child_prefix: `${host}/128`,
        split_tier: "1/1 (/128)",
        range: `${host} - ${host}`,
        capacity: "0 /64s (1 addr)",
      },
    ];
  }
  const childLen = prefixLen === 127 ? 128 : prefixLen + 2;
  const count = 1 << (childLen - prefixLen);
  const childHostBits = BigInt(128 - childLen);
  const step = 1n << childHostBits;
  const capText =
    childLen <= 64
      ? `${formatPowerOfTwoCount(64 - childLen)} /64s`
      : `0 /64s (2^${128 - childLen} addrs)`;
  const rows = [];
  for (let i = 0; i < count; i += 1) {
    const start = netAddr + BigInt(i) * step;
    const end = start + step - 1n;
    rows.push({
      child_prefix: `${ipv6ToString(start)}/${childLen}`,
      split_tier: `${i + 1}/${count} (/${childLen})`,
      range: `${ipv6ToString(start)} - ${ipv6ToString(end)}`,
      capacity: capText,
    });
  }
  return rows;
}

function parseCidrSummary(cidrStr) {
  const raw = typeof cidrStr === "string" ? cidrStr.trim() : "";
  const slashIdx = raw.indexOf("/");
  if (slashIdx <= 0 || slashIdx !== raw.lastIndexOf("/")) {
    return {
      valid: false,
      family: "CIDR",
      prefixLen: 0,
      normalizedCidr: raw || "—",
      scope: "Invalid CIDR",
      totalLabel: "—",
      usableLabel: "invalid",
      usableShort: "invalid",
      usableDetailLabel: "—",
      firstNetworkLabel: "—",
      lastBroadcastLabel: "—",
      splits: [],
    };
  }

  const addrPart = raw.slice(0, slashIdx).trim();
  const lenPart = raw.slice(slashIdx + 1).trim();
  if (!/^(?:0|[1-9]\d{0,2})$/.test(lenPart)) {
    return {
      valid: false,
      family: "CIDR",
      prefixLen: 0,
      normalizedCidr: raw,
      scope: "Invalid Prefix Length",
      totalLabel: "—",
      usableLabel: "invalid",
      usableShort: "invalid",
      usableDetailLabel: "—",
      firstNetworkLabel: "—",
      lastBroadcastLabel: "—",
      splits: [],
    };
  }

  const prefixLen = Number(lenPart);

  if (!addrPart.includes(":")) {
    const v4 = parseIpv4Address(addrPart);
    if (v4 === null || prefixLen < 0 || prefixLen > 32) {
      return {
        valid: false,
        family: "IPv4",
        prefixLen: 0,
        normalizedCidr: raw,
        scope: "Invalid IPv4 CIDR",
        totalLabel: "—",
        usableLabel: "invalid",
        usableShort: "invalid",
        usableDetailLabel: "—",
        firstNetworkLabel: "—",
        lastBroadcastLabel: "—",
        splits: [],
      };
    }
    const hostBits = BigInt(32 - prefixLen);
    const mask =
      prefixLen === 0 ? 0n : (IPV4_FULL_MASK << hostBits) & IPV4_FULL_MASK;
    const netAddr = v4 & mask;
    const bcastAddr = netAddr | (~mask & IPV4_FULL_MASK);
    const total = 1n << hostBits;
    const usable = prefixLen >= 31 ? total : total - 2n;
    const networkStr = ipv4ToString(netAddr);
    const broadcastStr = ipv4ToString(bcastAddr);
    const maskStr = ipv4ToString(mask);
    const scope = classifyIpv4Scope(netAddr);
    const usableFormatted = formatGroupedBigInt(usable);
    const hostUnit = usable === 1n ? "host" : "hosts";

    return {
      valid: true,
      family: "IPv4",
      prefixLen,
      normalizedCidr: `${networkStr}/${prefixLen}`,
      network: networkStr,
      broadcast: broadcastStr,
      mask: maskStr,
      total,
      usable,
      scope,
      totalLabel: formatGroupedBigInt(total),
      usableLabel: `${usableFormatted} ${hostUnit}`,
      usableShort: `${usableFormatted} ${hostUnit}`,
      usableDetailLabel: `${usableFormatted} (mask ${maskStr})`,
      firstNetworkLabel: networkStr,
      lastBroadcastLabel: broadcastStr,
      splits: buildIpv4ChildSplits(netAddr, prefixLen),
    };
  }

  const v6 = parseIpv6Address(addrPart);
  if (v6 === null || prefixLen < 0 || prefixLen > 128) {
    return {
      valid: false,
      family: "IPv6",
      prefixLen: 0,
      normalizedCidr: raw,
      scope: "Invalid IPv6 CIDR",
      totalLabel: "—",
      usableLabel: "invalid",
      usableShort: "invalid",
      usableDetailLabel: "—",
      firstNetworkLabel: "—",
      lastBroadcastLabel: "—",
      splits: [],
    };
  }

  const hostBits = BigInt(128 - prefixLen);
  const mask =
    prefixLen === 0 ? 0n : (IPV6_FULL_MASK << hostBits) & IPV6_FULL_MASK;
  const netAddr = v6 & mask;
  const lastAddr = netAddr | (~mask & IPV6_FULL_MASK);
  const networkStr = ipv6ToString(netAddr);
  const lastStr = ipv6ToString(lastAddr);
  const scope = classifyIpv6Scope(netAddr);
  const subnets64 = prefixLen <= 64 ? 1n << BigInt(64 - prefixLen) : 0n;
  const addrCountLabel =
    prefixLen === 128 ? "1" : `2^${128 - prefixLen}`;
  const subnetCountText =
    prefixLen <= 64 ? formatPowerOfTwoCount(64 - prefixLen) : "0";
  const usableLabel =
    prefixLen <= 64
      ? `${subnetCountText} ${subnets64 === 1n ? "/64" : "/64s"}`
      : `${addrCountLabel} ${prefixLen === 128 ? "host" : "addrs"}`;

  return {
    valid: true,
    family: "IPv6",
    prefixLen,
    normalizedCidr: `${networkStr}/${prefixLen}`,
    network: networkStr,
    lastAddress: lastStr,
    subnets64,
    scope,
    totalLabel: addrCountLabel,
    usableLabel,
    usableShort: usableLabel,
    usableDetailLabel:
      prefixLen <= 64 ? `${subnetCountText} /64 subnets` : "0 (sub-/64 prefix)",
    firstNetworkLabel: networkStr,
    lastBroadcastLabel: lastStr,
    splits: buildIpv6ChildSplits(netAddr, prefixLen),
  };
}

function resolveNextPrefixStatus(currentStatus) {
  return currentStatus === "active" ? "reserved" : "active";
}

function resolveStatusDotTone(status) {
  if (status === "active") {
    return "ok";
  }
  if (status === "reserved") {
    return "drift";
  }
  return "muted";
}

function resolveBadgeTone(role) {
  if (role === "aggregate") {
    return "accent";
  }
  if (role === "container") {
    return "ok";
  }
  return "neutral";
}

function resolveCidrFromContext(intended, targetEntity, fallbackValue) {
  if (intended && typeof intended.cidr === "string" && intended.cidr.trim() !== "") {
    return intended.cidr.trim();
  }
  if (fallbackValue !== undefined && fallbackValue !== null) {
    const candidate = String(fallbackValue).trim();
    if (candidate !== "") {
      return candidate;
    }
  }
  if (
    targetEntity &&
    typeof targetEntity.slug === "string" &&
    targetEntity.slug.includes("/")
  ) {
    return targetEntity.slug.trim();
  }
  return "";
}

function renderBadgeSlot(intended, targetEntity) {
  const cidr = resolveCidrFromContext(intended, targetEntity);
  const role =
    intended && typeof intended.role === "string" ? intended.role : "leaf";
  const summary = parseCidrSummary(cidr);
  const label = summary.valid
    ? `${summary.family} /${summary.prefixLen} · ${summary.usableLabel}`
    : "Prefix · unparsed";
  return {
    kind: "badge",
    label,
    tone: resolveBadgeTone(role),
    mono: true,
  };
}

function renderTableColumnCellSlot(payload, intended, targetEntity) {
  const fieldName =
    payload && typeof payload === "object"
      ? payload.field_name || payload.column
      : undefined;
  const rawValue =
    payload && typeof payload === "object" ? payload.value : undefined;
  if (fieldName === "cidr") {
    const cidr = resolveCidrFromContext(intended, targetEntity, rawValue);
    const summary = parseCidrSummary(cidr);
    return {
      kind: "row",
      gap: "xs",
      align: "center",
      children: [
        {
          kind: "mono",
          text: cidr === "" ? "—" : String(cidr),
          code: true,
        },
        {
          kind: "badge",
          label: summary.usableShort,
          tone: "muted",
          mono: true,
        },
      ],
    };
  }
  return {
    kind: "text",
    text: rawValue === null || rawValue === undefined ? "—" : String(rawValue),
  };
}

function renderSummaryCardSlot(intended, targetEntity, activeBranchContext) {
  const cidr = resolveCidrFromContext(intended, targetEntity);
  const role =
    intended && typeof intended.role === "string" ? intended.role : "leaf";
  const status =
    intended && typeof intended.status === "string"
      ? intended.status
      : "active";
  const summary = parseCidrSummary(cidr);
  const statusTone = resolveStatusDotTone(status);
  const nextStatus = resolveNextPrefixStatus(status);
  const isBranchWritable = Boolean(
    activeBranchContext && activeBranchContext.branch_id > 0,
  );
  const usableFieldLabel =
    summary.family === "IPv6" ? "/64 Subnets" : "Usable Hosts";

  return {
    kind: "stack",
    gap: "sm",
    bordered: true,
    padded: true,
    children: [
      {
        kind: "row",
        justify: "between",
        align: "center",
        children: [
          {
            kind: "text",
            text: "CIDR Capacity & Laminar Role",
            variant: "heading",
          },
          {
            kind: "status_dot",
            status: statusTone,
            label: `${role} · ${status}`,
            mono: true,
          },
        ],
      },
      {
        kind: "grid",
        columns: 2,
        gap: "sm",
        children: [
          {
            kind: "kv_list",
            children: [
              {
                kind: "kv_item",
                label: "Prefix",
                value: summary.normalizedCidr,
                mono: true,
              },
              {
                kind: "kv_item",
                label: "Family & Scope",
                value: `${summary.family} · ${summary.scope}`,
                mono: true,
              },
              {
                kind: "kv_item",
                label: "Total Addresses",
                value: summary.totalLabel,
                mono: true,
              },
            ],
          },
          {
            kind: "kv_list",
            children: [
              {
                kind: "kv_item",
                label: usableFieldLabel,
                value: summary.usableDetailLabel,
                mono: true,
              },
              {
                kind: "kv_item",
                label: "First/Network",
                value: summary.firstNetworkLabel,
                mono: true,
              },
              {
                kind: "kv_item",
                label: "Last/Broadcast",
                value: summary.lastBroadcastLabel,
                mono: true,
              },
            ],
          },
        ],
      },
      {
        kind: "row",
        gap: "sm",
        children: [
          {
            kind: "button",
            label: "Inspect Subnet Breakdown",
            action_id: "inspect_capacity",
            variant: "secondary",
            compact: true,
          },
          {
            kind: "button",
            label:
              nextStatus === "reserved"
                ? "Propose Reserve Prefix"
                : "Propose Activate Prefix",
            action_id: "toggle_prefix_status",
            variant: "primary",
            compact: true,
            disabled: !isBranchWritable,
          },
        ],
      },
    ],
  };
}

function buildSubnetBreakdownModalBody(intended, targetEntity) {
  const cidr = resolveCidrFromContext(intended, targetEntity);
  const role =
    intended && typeof intended.role === "string" ? intended.role : "leaf";
  const status =
    intended && typeof intended.status === "string"
      ? intended.status
      : "active";
  const summary = parseCidrSummary(cidr);
  const capacityHeader =
    summary.family === "IPv6" ? "/64 Capacity" : "Usable Hosts";

  return {
    kind: "stack",
    gap: "sm",
    children: [
      {
        kind: "row",
        gap: "sm",
        align: "center",
        children: [
          {
            kind: "badge",
            label: summary.normalizedCidr,
            tone: resolveBadgeTone(role),
            mono: true,
          },
          {
            kind: "text",
            text: `${summary.family} · ${summary.scope} · Role ${role} (${status})`,
            tone: "muted",
          },
        ],
      },
      {
        kind: "table",
        caption: `Child Subnet Partitions (${summary.normalizedCidr})`,
        columns: [
          { key: "child_prefix", header: "Child Prefix", mono: true },
          { key: "split_tier", header: "Partition", mono: true },
          { key: "range", header: "Address Span", mono: true },
          { key: "capacity", header: capacityHeader, mono: true },
        ],
        rows: summary.splits,
        empty_message: "No child subnet partitions available for this prefix.",
      },
    ],
  };
}

function rememberEntityIntended(portState, targetEntity, intended) {
  if (!intended || typeof intended !== "object") {
    return;
  }
  portState.lastIntended = intended;
  const entityId =
    targetEntity && typeof targetEntity.entity_id === "string"
      ? targetEntity.entity_id
      : "";
  if (entityId === "") {
    return;
  }
  if (
    !portState.intendedByEntity.has(entityId) &&
    portState.intendedByEntity.size >= MAX_CACHED_ENTITIES
  ) {
    const oldestKey = portState.intendedByEntity.keys().next().value;
    if (oldestKey !== undefined) {
      portState.intendedByEntity.delete(oldestKey);
    }
  }
  portState.intendedByEntity.set(entityId, intended);
}

function lookupEntityIntended(portState, targetEntity) {
  const entityId =
    targetEntity && typeof targetEntity.entity_id === "string"
      ? targetEntity.entity_id
      : "";
  if (entityId !== "" && portState.intendedByEntity.has(entityId)) {
    return portState.intendedByEntity.get(entityId);
  }
  return portState.lastIntended || {};
}

function handlePortMessage(port, portState, msg) {
  if (!msg || typeof msg !== "object") {
    return;
  }

  if (msg.id !== undefined && !("method" in msg)) {
    return;
  }

  if (typeof msg.method !== "string") {
    return;
  }

  const params =
    msg.params && typeof msg.params === "object" ? msg.params : {};

  if (msg.method === "theme.sync") {
    if (params.design_tokens && typeof params.design_tokens === "object") {
      portState.design_tokens = params.design_tokens;
    }
    if (typeof params.color_scheme === "string") {
      portState.color_scheme = params.color_scheme;
    }
    if (typeof params.density === "string") {
      portState.density = params.density;
    }
    if (msg.id !== undefined && msg.id !== null) {
      port.postMessage({ jsonrpc: "2.0", id: msg.id, result: { ok: true } });
    }
    return;
  }

  if (msg.method === "events.notify") {
    const data =
      params.data && typeof params.data === "object" ? params.data : {};
    if (typeof data.context_epoch === "number") {
      portState.context_epoch = data.context_epoch;
    }
    if (
      data.active_branch_context &&
      typeof data.active_branch_context === "object"
    ) {
      portState.active_branch_context = data.active_branch_context;
    }
    if (msg.id !== undefined && msg.id !== null) {
      port.postMessage({ jsonrpc: "2.0", id: msg.id, result: { ok: true } });
    }
    return;
  }

  if (msg.method === "slot.render") {
    if (typeof params.context_epoch === "number") {
      portState.context_epoch = params.context_epoch;
    }
    if (
      params.active_branch_context &&
      typeof params.active_branch_context === "object"
    ) {
      portState.active_branch_context = params.active_branch_context;
    }
    if (params.target_entity && typeof params.target_entity === "object") {
      portState.target_entity = params.target_entity;
    }
    const payload =
      params.payload && typeof params.payload === "object"
        ? params.payload
        : {};
    if (payload.intended && typeof payload.intended === "object") {
      rememberEntityIntended(
        portState,
        params.target_entity || portState.target_entity,
        payload.intended,
      );
    }

    const activeBranch =
      params.active_branch_context || portState.active_branch_context;
    const targetEntity = params.target_entity || portState.target_entity;
    const intended =
      payload.intended && typeof payload.intended === "object"
        ? payload.intended
        : lookupEntityIntended(portState, targetEntity);

    let ast;
    if (params.slot_id === "entity.badge") {
      ast = renderBadgeSlot(intended, targetEntity);
    } else if (params.slot_id === "table.column_cell") {
      ast = renderTableColumnCellSlot(payload, intended, targetEntity);
    } else if (params.slot_id === "entity.summary_card") {
      ast = renderSummaryCardSlot(intended, targetEntity, activeBranch);
    } else {
      ast = { kind: "text", text: "IPAM Prefix Inspector" };
    }

    if (msg.id !== undefined && msg.id !== null) {
      port.postMessage({ jsonrpc: "2.0", id: msg.id, result: ast });
    }
    return;
  }

  if (msg.method === "slot.action") {
    if (msg.id !== undefined && msg.id !== null) {
      port.postMessage({ jsonrpc: "2.0", id: msg.id, result: { ok: true } });
    }

    const contextEpoch =
      typeof params.context_epoch === "number"
        ? params.context_epoch
        : portState.context_epoch;
    const activeBranch =
      params.active_branch_context || portState.active_branch_context;
    const targetEntity = params.target_entity || portState.target_entity;
    const intended = lookupEntityIntended(portState, targetEntity);

    if (params.action_id === "inspect_capacity") {
      port.postMessage({
        jsonrpc: "2.0",
        id: `ipam-modal-${nextInboundRequestSeq++}`,
        method: "ui.openHostModal",
        params: {
          title: "CIDR Subnet Breakdown",
          confirm_label: "Close",
          body: buildSubnetBreakdownModalBody(intended, targetEntity),
        },
      });
      return;
    }

    if (
      params.action_id === "toggle_prefix_status" &&
      activeBranch &&
      activeBranch.branch_id > 0 &&
      targetEntity &&
      typeof targetEntity.entity_id === "string" &&
      targetEntity.entity_id.length > 0
    ) {
      const currentStatus =
        intended && typeof intended.status === "string"
          ? intended.status
          : "active";
      const nextStatus = resolveNextPrefixStatus(currentStatus);
      port.postMessage({
        jsonrpc: "2.0",
        id: `ipam-propose-${nextInboundRequestSeq++}`,
        method: "workbench/proposeDiff",
        params: {
          expected_context_epoch: contextEpoch,
          expected_branch_id: activeBranch.branch_id,
          idempotency_key: `ipam-status-${targetEntity.entity_id}-${contextEpoch}`,
          rationale:
            "Toggle net.ipam.Prefix operational status from IPAM Prefix Inspector",
          ops: [
            {
              op: "update",
              kind_id: "net.ipam.Prefix",
              entity_id: targetEntity.entity_id,
              plane: "intended",
              fields: { status: nextStatus },
            },
          ],
        },
      });
    }
    return;
  }

  if (msg.id !== undefined && msg.id !== null) {
    port.postMessage({
      jsonrpc: "2.0",
      id: msg.id,
      error: {
        code: -32601,
        message: `METHOD_NOT_FOUND: Unsupported worker method "${msg.method}".`,
      },
    });
  }
}

self.onmessage = (event) => {
  const data = event && event.data;
  if (!data || typeof data !== "object" || data.type !== "marrow:init") {
    return;
  }
  const port = event.ports && event.ports[0];
  if (!port) {
    return;
  }
  const initCtx =
    data.context && typeof data.context === "object" ? data.context : {};
  const portState = {
    context_epoch:
      typeof initCtx.context_epoch === "number" ? initCtx.context_epoch : 0,
    active_branch_context: initCtx.active_branch_context || null,
    target_entity: initCtx.target_entity || null,
    design_tokens: initCtx.design_tokens || {},
    color_scheme: initCtx.color_scheme || "light",
    density: initCtx.density || "default",
    intendedByEntity: new Map(),
    lastIntended: null,
  };
  port.onmessage = (msgEvent) => {
    handlePortMessage(port, portState, msgEvent ? msgEvent.data : null);
  };
  if (typeof port.start === "function") {
    port.start();
  }
};
