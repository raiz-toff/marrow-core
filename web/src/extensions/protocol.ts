import { maskSecretsInText } from "../api/secretMask";
import type { PluginSlotLayout } from "../api/types";

export const PROTOCOL_VERSION = "1.0" as const;

export const DECLARATIVE_PRIMITIVE_KINDS = [
  "stack",
  "row",
  "grid",
  "text",
  "mono",
  "badge",
  "status_dot",
  "plane_chip",
  "secret_pill",
  "owner_lock",
  "kv_list",
  "kv_item",
  "divider",
  "button",
  "table",
] as const;

export type DeclarativePrimitiveKind =
  (typeof DECLARATIVE_PRIMITIVE_KINDS)[number];

export const MAX_AST_DEPTH = 8;
export const MAX_AST_NODES = 250;
export const MAX_BADGE_AST_NODES = 8;
export const MAX_AST_STRING_LENGTH = 2048;
export const MIN_FRAME_HEIGHT_PX = 120;
export const MAX_FRAME_HEIGHT_PX = 2400;

const MAX_TABLE_COLUMNS = 16;
const MAX_TABLE_ROWS = 200;

export type DeclarativeGap =
  | "none"
  | "xs"
  | "sm"
  | "md"
  | "lg"
  | 0
  | 4
  | 8
  | 12
  | 16;

export interface DeclarativeStackNode {
  kind: "stack";
  gap?: DeclarativeGap;
  bordered?: boolean;
  padded?: boolean;
  children: ReadonlyArray<DeclarativeNode>;
}

export interface DeclarativeRowNode {
  kind: "row";
  gap?: DeclarativeGap;
  wrap?: boolean;
  align?: "start" | "center" | "end";
  justify?: "start" | "between" | "end";
  bordered?: boolean;
  padded?: boolean;
  children: ReadonlyArray<DeclarativeNode>;
}

export interface DeclarativeGridNode {
  kind: "grid";
  columns?: 1 | 2 | 3 | 4;
  gap?: DeclarativeGap;
  bordered?: boolean;
  padded?: boolean;
  children: ReadonlyArray<DeclarativeNode>;
}

export interface DeclarativeTextNode {
  kind: "text";
  text: string;
  variant?: "body" | "heading" | "caption";
  tone?: "default" | "muted" | "ok" | "drift" | "error";
  strong?: boolean;
  muted?: boolean;
}

export interface DeclarativeMonoNode {
  kind: "mono";
  text: string;
  muted?: boolean;
  code?: boolean;
}

export interface DeclarativeBadgeNode {
  kind: "badge";
  label: string;
  tone?: "neutral" | "default" | "muted" | "ok" | "drift" | "warn" | "error" | "accent";
  mono?: boolean;
}

export interface DeclarativeStatusDotNode {
  kind: "status_dot";
  status: "ok" | "drift" | "error" | "muted";
  label: string;
  mono?: boolean;
}

export interface DeclarativePlaneChipNode {
  kind: "plane_chip";
  plane: "intended" | "observed";
  untrusted_text?: boolean;
}

export interface DeclarativeSecretPillNode {
  kind: "secret_pill";
  value: string;
  label?: string;
}

export interface DeclarativeOwnerLockNode {
  kind: "owner_lock";
  principal_id: string;
}

export interface DeclarativeKvListNode {
  kind: "kv_list";
  label?: string;
  children: ReadonlyArray<DeclarativeNode>;
}

export interface DeclarativeKvItemNode {
  kind: "kv_item";
  label: string;
  value?: string;
  mono?: boolean;
  children?: ReadonlyArray<DeclarativeNode>;
}

export interface DeclarativeDividerNode {
  kind: "divider";
}

export interface DeclarativeButtonNode {
  kind: "button";
  label: string;
  action_id: string;
  variant?: "primary" | "secondary" | "ghost" | "danger";
  compact?: boolean;
  disabled?: boolean;
}

export interface DeclarativeTableColumn {
  key: string;
  header: string;
  mono?: boolean;
}

export type DeclarativeTableCellScalar = string | number | boolean | null;
export type DeclarativeTableRow = Readonly<
  Record<string, DeclarativeTableCellScalar>
>;

export interface DeclarativeTableNode {
  kind: "table";
  caption: string;
  columns: ReadonlyArray<DeclarativeTableColumn>;
  rows: ReadonlyArray<DeclarativeTableRow>;
  empty_message?: string;
  truncated_message?: string;
}

export type DeclarativeNode =
  | DeclarativeStackNode
  | DeclarativeRowNode
  | DeclarativeGridNode
  | DeclarativeTextNode
  | DeclarativeMonoNode
  | DeclarativeBadgeNode
  | DeclarativeStatusDotNode
  | DeclarativePlaneChipNode
  | DeclarativeSecretPillNode
  | DeclarativeOwnerLockNode
  | DeclarativeKvListNode
  | DeclarativeKvItemNode
  | DeclarativeDividerNode
  | DeclarativeButtonNode
  | DeclarativeTableNode;

export interface AstValidationOptions {
  maxDepth?: number;
  maxNodes?: number;
}

export type AstValidationResult =
  | {
      ok: true;
      node: DeclarativeNode;
      nodeCount: number;
      maxDepthReached: number;
    }
  | {
      ok: false;
      error: string;
      reason: string;
      path: string;
    };

export interface ActiveBranchContextWire {
  branch_id: number;
  branch_name: string;
  snapshot_id: string;
  snapshot_seq: number;
  mode: "read_only" | "branch_write" | "dry_run";
  can_mutate_main: false;
}

export interface TargetEntityWire {
  entity_id: string;
  slug: string;
  schema_kind: string;
  namespace_id?: string;
}

export interface HostInitContext {
  protocol_version: "1.0";
  extension_id: string;
  extension_version: string;
  extension_instance_id: string;
  slot_id: string;
  context_epoch: number;
  active_branch_context: ActiveBranchContextWire;
  target_entity?: TargetEntityWire;
  granted_capabilities: string[];
  design_tokens: Record<string, string>;
  color_scheme: "light" | "dark";
  density: "default" | "compact";
}

export interface ThemeSyncPayload {
  design_tokens: Record<string, string>;
  color_scheme: "light" | "dark";
  density: "default" | "compact";
}

export interface TypedArraysSubgraphChunk {
  encoding: "typed-arrays-v1";
  truncated: boolean;
  kindTable: string[];
  nodeIds: string[];
  nodeKindIdx: Uint16Array;
  nodeDriftFlag: Uint8Array;
  edgeSrcIdx: Uint32Array;
  edgeDstIdx: Uint32Array;
  edgeKindIdx: Uint16Array;
}

export interface JsonSubgraphNode {
  entity_id: string;
  kind_id: string;
  has_open_drift: boolean;
  intended?: Record<string, unknown> | null;
  observed?: Record<string, unknown> | null;
}

export interface JsonSubgraphEdge {
  from_kind: string;
  from_id: string;
  to_kind: string;
  to_id: string;
  rel_type: string;
  plane: string;
}

export interface JsonSubgraphChunk {
  encoding: "json-v1";
  snapshot_id: string;
  truncated: boolean;
  nodes: JsonSubgraphNode[];
  edges: JsonSubgraphEdge[];
}

export type SubgraphQueryChunk = JsonSubgraphChunk | TypedArraysSubgraphChunk;

const PRIMITIVE_KIND_SET = new Set<string>(DECLARATIVE_PRIMITIVE_KINDS);

const FORBIDDEN_OWN_KEYS = new Set<string>([
  "__proto__",
  "constructor",
  "prototype",
]);

const ALLOWED_KEYS_BY_KIND: Readonly<
  Record<DeclarativePrimitiveKind, ReadonlySet<string>>
> = {
  stack: new Set(["kind", "gap", "bordered", "padded", "children"]),
  row: new Set([
    "kind",
    "gap",
    "wrap",
    "align",
    "justify",
    "bordered",
    "padded",
    "children",
  ]),
  grid: new Set(["kind", "columns", "gap", "bordered", "padded", "children"]),
  text: new Set(["kind", "text", "value", "variant", "tone", "strong", "muted"]),
  mono: new Set(["kind", "text", "value", "tone", "muted", "code"]),
  badge: new Set(["kind", "label", "tone", "mono"]),
  status_dot: new Set(["kind", "status", "label", "mono"]),
  plane_chip: new Set(["kind", "plane", "untrusted_text", "untrustedText"]),
  secret_pill: new Set(["kind", "value", "label"]),
  owner_lock: new Set(["kind", "principal_id", "principalId"]),
  kv_list: new Set(["kind", "label", "children", "items"]),
  kv_item: new Set(["kind", "label", "value", "mono", "children"]),
  divider: new Set(["kind"]),
  button: new Set([
    "kind",
    "label",
    "action_id",
    "actionId",
    "variant",
    "compact",
    "disabled",
  ]),
  table: new Set([
    "kind",
    "caption",
    "columns",
    "rows",
    "empty_message",
    "truncated_message",
  ]),
};

const TABLE_COLUMN_ALLOWED_KEYS = new Set<string>(["key", "header", "mono"]);

const VALID_GAP_STRINGS = new Set<string>(["none", "xs", "sm", "md", "lg"]);
const VALID_GAP_NUMBERS = new Set<number>([0, 4, 8, 12, 16]);
const VALID_ROW_ALIGN = new Set<string>(["start", "center", "end"]);
const VALID_ROW_JUSTIFY = new Set<string>(["start", "between", "end"]);
const VALID_TEXT_VARIANTS = new Set<string>(["body", "heading", "caption"]);
const VALID_TEXT_TONES = new Set<string>([
  "default",
  "muted",
  "ok",
  "drift",
  "warn",
  "error",
  "heading",
  "caption",
  "strong",
]);
const VALID_BADGE_TONES = new Set<string>([
  "neutral",
  "default",
  "muted",
  "ok",
  "drift",
  "warn",
  "error",
  "accent",
]);
const VALID_STATUS_DOT_VALUES = new Set<string>([
  "ok",
  "drift",
  "error",
  "muted",
]);
const VALID_BUTTON_VARIANTS = new Set<string>([
  "primary",
  "secondary",
  "ghost",
  "danger",
]);

const RAW_HTML_TAG_RE =
  /<\s*\/?\s*(?:script|iframe|object|embed|svg|math|link|meta|base|form|input|textarea|select|option|button|img|video|audio|source|track|canvas|applet|frame|frameset|html|head|body|div|span|p|a|table|tr|td|th|ul|ol|li|h[1-6]|br|hr)\b[^>]*>/i;

const HEX32_LOWER_RE = /^[0-9a-f]{32}$/;

function failAst(path: string, message: string): AstValidationResult {
  const full = `${path}: ${message}`;
  return {
    ok: false,
    error: full,
    reason: full,
    path,
  };
}

function isStrictPlainObject(
  value: unknown,
): value is Record<string, unknown> {
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    return false;
  }
  const proto = Object.getPrototypeOf(value) as unknown;
  if (proto !== Object.prototype && proto !== null) {
    return false;
  }
  if (Object.getOwnPropertySymbols(value).length > 0) {
    return false;
  }
  return true;
}

function validateAllowedObjectKeys(
  obj: Record<string, unknown>,
  allowedKeys: ReadonlySet<string>,
  path: string,
): string | null {
  const ownNames = Object.getOwnPropertyNames(obj);
  for (const key of ownNames) {
    if (FORBIDDEN_OWN_KEYS.has(key)) {
      return `Forbidden prototype key "${key}" at ${path}.`;
    }
    if (!allowedKeys.has(key)) {
      return `Disallowed property "${key}" at ${path}.`;
    }
    const val = obj[key];
    if (typeof val === "function" || typeof val === "symbol") {
      return `Non-serializable value on "${key}" at ${path}.`;
    }
  }
  return null;
}

function validatePlainText(
  value: unknown,
  fieldName: string,
  maxLen = MAX_AST_STRING_LENGTH,
  preserveSecretRef = false,
): { ok: true; value: string } | { ok: false; message: string } {
  if (typeof value !== "string") {
    return { ok: false, message: `Property "${fieldName}" must be a string.` };
  }
  if (value.length > maxLen) {
    return {
      ok: false,
      message: `Property "${fieldName}" exceeds ${maxLen} characters.`,
    };
  }
  if (value.includes("\u0000")) {
    return {
      ok: false,
      message: `Property "${fieldName}" contains a forbidden NUL character.`,
    };
  }
  if (RAW_HTML_TAG_RE.test(value)) {
    return {
      ok: false,
      message: `Property "${fieldName}" contains forbidden raw HTML markup.`,
    };
  }
  return {
    ok: true,
    value: preserveSecretRef ? value : maskSecretsInText(value),
  };
}

function validateOptionalBoolean(
  value: unknown,
  fieldName: string,
): { ok: true; value: boolean | undefined } | { ok: false; message: string } {
  if (value === undefined) {
    return { ok: true, value: undefined };
  }
  if (typeof value !== "boolean") {
    return {
      ok: false,
      message: `Property "${fieldName}" must be a boolean.`,
    };
  }
  return { ok: true, value };
}

function validateOptionalGap(
  value: unknown,
):
  | { ok: true; value: DeclarativeGap | undefined }
  | { ok: false; message: string } {
  if (value === undefined) {
    return { ok: true, value: undefined };
  }
  if (typeof value === "string" && VALID_GAP_STRINGS.has(value)) {
    return { ok: true, value: value as DeclarativeGap };
  }
  if (typeof value === "number" && VALID_GAP_NUMBERS.has(value)) {
    return { ok: true, value: value as DeclarativeGap };
  }
  return {
    ok: false,
    message:
      'Property "gap" must be "none" | "xs" | "sm" | "md" | "lg" or 0 | 4 | 8 | 12 | 16.',
  };
}

interface AstWalkState {
  maxDepth: number;
  maxNodes: number;
  nodeCount: number;
  maxDepthReached: number;
  ancestors: WeakSet<object>;
}

function validateNodeInternal(
  raw: unknown,
  depth: number,
  path: string,
  state: AstWalkState,
): AstValidationResult {
  if (depth > state.maxDepth) {
    return failAst(
      path,
      `AST depth ${depth} exceeds maximum depth ${state.maxDepth}.`,
    );
  }

  if (!isStrictPlainObject(raw)) {
    return failAst(path, "AST node must be a plain object.");
  }

  if (state.ancestors.has(raw)) {
    return failAst(path, "Cyclic AST reference is forbidden.");
  }

  state.nodeCount += 1;
  if (state.nodeCount > state.maxNodes) {
    return failAst(
      path,
      `AST node count ${state.nodeCount} exceeds maximum ${state.maxNodes} nodes.`,
    );
  }
  if (depth > state.maxDepthReached) {
    state.maxDepthReached = depth;
  }

  const rawKind = raw.kind;
  if (typeof rawKind !== "string" || !PRIMITIVE_KIND_SET.has(rawKind)) {
    return failAst(
      path,
      `Unknown or forbidden primitive kind "${String(rawKind)}".`,
    );
  }

  const kind = rawKind as DeclarativePrimitiveKind;
  const keyError = validateAllowedObjectKeys(
    raw,
    ALLOWED_KEYS_BY_KIND[kind],
    path,
  );
  if (keyError !== null) {
    return failAst(path, keyError);
  }

  state.ancestors.add(raw);
  try {
    const validateChildren = (
      rawChildren: unknown,
    ):
      | { ok: true; children: DeclarativeNode[] }
      | { ok: false; failure: AstValidationResult } => {
      if (!Array.isArray(rawChildren)) {
        return {
          ok: false,
          failure: failAst(path, 'Property "children" must be an array.'),
        };
      }
      const children: DeclarativeNode[] = [];
      for (let i = 0; i < rawChildren.length; i += 1) {
        const childRes = validateNodeInternal(
          rawChildren[i],
          depth + 1,
          `${path}.children[${i}]`,
          state,
        );
        if (!childRes.ok) {
          return { ok: false, failure: childRes };
        }
        children.push(childRes.node);
      }
      return { ok: true, children };
    };

    switch (kind) {
      case "stack": {
        const gap = validateOptionalGap(raw.gap);
        if (!gap.ok) return failAst(path, gap.message);
        const bordered = validateOptionalBoolean(raw.bordered, "bordered");
        if (!bordered.ok) return failAst(path, bordered.message);
        const padded = validateOptionalBoolean(raw.padded, "padded");
        if (!padded.ok) return failAst(path, padded.message);
        const ch = validateChildren(raw.children);
        if (!ch.ok) return ch.failure;
        const node: DeclarativeStackNode = {
          kind: "stack",
          children: ch.children,
        };
        if (gap.value !== undefined) node.gap = gap.value;
        if (bordered.value !== undefined) node.bordered = bordered.value;
        if (padded.value !== undefined) node.padded = padded.value;
        return {
          ok: true,
          node,
          nodeCount: state.nodeCount,
          maxDepthReached: state.maxDepthReached,
        };
      }

      case "row": {
        const gap = validateOptionalGap(raw.gap);
        if (!gap.ok) return failAst(path, gap.message);
        const wrap = validateOptionalBoolean(raw.wrap, "wrap");
        if (!wrap.ok) return failAst(path, wrap.message);
        const bordered = validateOptionalBoolean(raw.bordered, "bordered");
        if (!bordered.ok) return failAst(path, bordered.message);
        const padded = validateOptionalBoolean(raw.padded, "padded");
        if (!padded.ok) return failAst(path, padded.message);
        if (
          raw.align !== undefined &&
          (typeof raw.align !== "string" || !VALID_ROW_ALIGN.has(raw.align))
        ) {
          return failAst(
            path,
            'Property "align" must be "start" | "center" | "end".',
          );
        }
        if (
          raw.justify !== undefined &&
          (typeof raw.justify !== "string" ||
            !VALID_ROW_JUSTIFY.has(raw.justify))
        ) {
          return failAst(
            path,
            'Property "justify" must be "start" | "between" | "end".',
          );
        }
        const ch = validateChildren(raw.children);
        if (!ch.ok) return ch.failure;
        const node: DeclarativeRowNode = {
          kind: "row",
          children: ch.children,
        };
        if (gap.value !== undefined) node.gap = gap.value;
        if (wrap.value !== undefined) node.wrap = wrap.value;
        if (raw.align !== undefined) {
          node.align = raw.align as DeclarativeRowNode["align"];
        }
        if (raw.justify !== undefined) {
          node.justify = raw.justify as DeclarativeRowNode["justify"];
        }
        if (bordered.value !== undefined) node.bordered = bordered.value;
        if (padded.value !== undefined) node.padded = padded.value;
        return {
          ok: true,
          node,
          nodeCount: state.nodeCount,
          maxDepthReached: state.maxDepthReached,
        };
      }

      case "grid": {
        const gap = validateOptionalGap(raw.gap);
        if (!gap.ok) return failAst(path, gap.message);
        const bordered = validateOptionalBoolean(raw.bordered, "bordered");
        if (!bordered.ok) return failAst(path, bordered.message);
        const padded = validateOptionalBoolean(raw.padded, "padded");
        if (!padded.ok) return failAst(path, padded.message);
        if (
          raw.columns !== undefined &&
          raw.columns !== 1 &&
          raw.columns !== 2 &&
          raw.columns !== 3 &&
          raw.columns !== 4
        ) {
          return failAst(path, 'Property "columns" must be 1, 2, 3, or 4.');
        }
        const ch = validateChildren(raw.children);
        if (!ch.ok) return ch.failure;
        const node: DeclarativeGridNode = {
          kind: "grid",
          children: ch.children,
        };
        if (raw.columns !== undefined) node.columns = raw.columns;
        if (gap.value !== undefined) node.gap = gap.value;
        if (bordered.value !== undefined) node.bordered = bordered.value;
        if (padded.value !== undefined) node.padded = padded.value;
        return {
          ok: true,
          node,
          nodeCount: state.nodeCount,
          maxDepthReached: state.maxDepthReached,
        };
      }

      case "text": {
        const rawTextVal = raw.text !== undefined ? raw.text : raw.value;
        const txt = validatePlainText(rawTextVal, "text");
        if (!txt.ok) return failAst(path, txt.message);
        if (
          raw.variant !== undefined &&
          (typeof raw.variant !== "string" ||
            !VALID_TEXT_VARIANTS.has(raw.variant))
        ) {
          return failAst(
            path,
            'Property "variant" must be "body" | "heading" | "caption".',
          );
        }
        if (
          raw.tone !== undefined &&
          (typeof raw.tone !== "string" || !VALID_TEXT_TONES.has(raw.tone))
        ) {
          return failAst(
            path,
            'Property "tone" is not an allowed text tone.',
          );
        }
        const strong = validateOptionalBoolean(raw.strong, "strong");
        if (!strong.ok) return failAst(path, strong.message);
        const muted = validateOptionalBoolean(raw.muted, "muted");
        if (!muted.ok) return failAst(path, muted.message);
        const node: DeclarativeTextNode = {
          kind: "text",
          text: txt.value,
        };
        if (raw.variant !== undefined) {
          node.variant = raw.variant as DeclarativeTextNode["variant"];
        } else if (raw.tone === "heading" || raw.tone === "caption") {
          node.variant = raw.tone;
        }
        if (
          raw.tone === "default" ||
          raw.tone === "muted" ||
          raw.tone === "ok" ||
          raw.tone === "drift" ||
          raw.tone === "error"
        ) {
          node.tone = raw.tone;
        } else if (raw.tone === "warn") {
          node.tone = "drift";
        }
        if (strong.value !== undefined) {
          node.strong = strong.value;
        } else if (raw.tone === "strong") {
          node.strong = true;
        }
        if (muted.value !== undefined) node.muted = muted.value;
        return {
          ok: true,
          node,
          nodeCount: state.nodeCount,
          maxDepthReached: state.maxDepthReached,
        };
      }

      case "mono": {
        const rawMonoVal = raw.text !== undefined ? raw.text : raw.value;
        const txt = validatePlainText(rawMonoVal, "text");
        if (!txt.ok) return failAst(path, txt.message);
        if (
          raw.tone !== undefined &&
          raw.tone !== "default" &&
          raw.tone !== "muted"
        ) {
          return failAst(path, 'Property "tone" must be "default" | "muted".');
        }
        const muted = validateOptionalBoolean(raw.muted, "muted");
        if (!muted.ok) return failAst(path, muted.message);
        const code = validateOptionalBoolean(raw.code, "code");
        if (!code.ok) return failAst(path, code.message);
        const node: DeclarativeMonoNode = {
          kind: "mono",
          text: txt.value,
        };
        if (muted.value !== undefined) {
          node.muted = muted.value;
        } else if (raw.tone === "muted") {
          node.muted = true;
        }
        if (code.value !== undefined) node.code = code.value;
        return {
          ok: true,
          node,
          nodeCount: state.nodeCount,
          maxDepthReached: state.maxDepthReached,
        };
      }

      case "badge": {
        const lbl = validatePlainText(raw.label, "label", 256);
        if (!lbl.ok) return failAst(path, lbl.message);
        if (
          raw.tone !== undefined &&
          (typeof raw.tone !== "string" || !VALID_BADGE_TONES.has(raw.tone))
        ) {
          return failAst(path, 'Property "tone" is not an allowed badge tone.');
        }
        const mono = validateOptionalBoolean(raw.mono, "mono");
        if (!mono.ok) return failAst(path, mono.message);
        const node: DeclarativeBadgeNode = { kind: "badge", label: lbl.value };
        if (raw.tone !== undefined) {
          node.tone = raw.tone as DeclarativeBadgeNode["tone"];
        }
        if (mono.value !== undefined) node.mono = mono.value;
        return {
          ok: true,
          node,
          nodeCount: state.nodeCount,
          maxDepthReached: state.maxDepthReached,
        };
      }

      case "status_dot": {
        if (
          typeof raw.status !== "string" ||
          !VALID_STATUS_DOT_VALUES.has(raw.status)
        ) {
          return failAst(
            path,
            'Property "status" must be "ok" | "drift" | "error" | "muted".',
          );
        }
        const lbl = validatePlainText(raw.label, "label", 256);
        if (!lbl.ok) return failAst(path, lbl.message);
        const mono = validateOptionalBoolean(raw.mono, "mono");
        if (!mono.ok) return failAst(path, mono.message);
        const node: DeclarativeStatusDotNode = {
          kind: "status_dot",
          status: raw.status as DeclarativeStatusDotNode["status"],
          label: lbl.value,
        };
        if (mono.value !== undefined) node.mono = mono.value;
        return {
          ok: true,
          node,
          nodeCount: state.nodeCount,
          maxDepthReached: state.maxDepthReached,
        };
      }

      case "plane_chip": {
        if (raw.plane !== "intended" && raw.plane !== "observed") {
          return failAst(
            path,
            'Property "plane" must be "intended" or "observed".',
          );
        }
        const rawUntrusted =
          raw.untrusted_text !== undefined
            ? raw.untrusted_text
            : raw.untrustedText;
        const untrusted = validateOptionalBoolean(
          rawUntrusted,
          "untrusted_text",
        );
        if (!untrusted.ok) return failAst(path, untrusted.message);
        const node: DeclarativePlaneChipNode = {
          kind: "plane_chip",
          plane: raw.plane,
        };
        if (untrusted.value !== undefined) {
          node.untrusted_text = untrusted.value;
        }
        return {
          ok: true,
          node,
          nodeCount: state.nodeCount,
          maxDepthReached: state.maxDepthReached,
        };
      }

      case "secret_pill": {
        const val = validatePlainText(raw.value, "value", 512, true);
        if (!val.ok) return failAst(path, val.message);
        const node: DeclarativeSecretPillNode = {
          kind: "secret_pill",
          value: val.value,
        };
        if (raw.label !== undefined) {
          const lbl = validatePlainText(raw.label, "label", 128);
          if (!lbl.ok) return failAst(path, lbl.message);
          node.label = lbl.value;
        }
        return {
          ok: true,
          node,
          nodeCount: state.nodeCount,
          maxDepthReached: state.maxDepthReached,
        };
      }

      case "owner_lock": {
        const rawPid =
          raw.principal_id !== undefined ? raw.principal_id : raw.principalId;
        const pid = validatePlainText(rawPid, "principal_id", 256);
        if (!pid.ok || pid.value.trim().length === 0) {
          return failAst(
            path,
            pid.ok
              ? 'Property "principal_id" must be non-empty.'
              : pid.message,
          );
        }
        return {
          ok: true,
          node: { kind: "owner_lock", principal_id: pid.value },
          nodeCount: state.nodeCount,
          maxDepthReached: state.maxDepthReached,
        };
      }

      case "kv_list": {
        const rawItems =
          raw.children !== undefined ? raw.children : raw.items;
        const ch = validateChildren(rawItems);
        if (!ch.ok) return ch.failure;
        const node: DeclarativeKvListNode = {
          kind: "kv_list",
          children: ch.children,
        };
        if (raw.label !== undefined) {
          const lbl = validatePlainText(raw.label, "label", 256);
          if (!lbl.ok) return failAst(path, lbl.message);
          node.label = lbl.value;
        }
        return {
          ok: true,
          node,
          nodeCount: state.nodeCount,
          maxDepthReached: state.maxDepthReached,
        };
      }

      case "kv_item": {
        const lbl = validatePlainText(raw.label, "label", 256);
        if (!lbl.ok) return failAst(path, lbl.message);
        const mono = validateOptionalBoolean(raw.mono, "mono");
        if (!mono.ok) return failAst(path, mono.message);
        const node: DeclarativeKvItemNode = {
          kind: "kv_item",
          label: lbl.value,
        };
        if (mono.value !== undefined) node.mono = mono.value;
        let valueAsChild: DeclarativeNode | null = null;
        if (raw.value !== undefined) {
          if (isStrictPlainObject(raw.value)) {
            const nestedRes = validateNodeInternal(
              raw.value,
              depth + 1,
              `${path}.value`,
              state,
            );
            if (!nestedRes.ok) return nestedRes;
            valueAsChild = nestedRes.node;
          } else if (
            typeof raw.value === "number" &&
            Number.isFinite(raw.value)
          ) {
            node.value = String(raw.value);
          } else if (typeof raw.value === "boolean") {
            node.value = String(raw.value);
          } else {
            const val = validatePlainText(raw.value, "value");
            if (!val.ok) return failAst(path, val.message);
            node.value = val.value;
          }
        }
        if (raw.children !== undefined) {
          const ch = validateChildren(raw.children);
          if (!ch.ok) return ch.failure;
          node.children =
            valueAsChild !== null ? [valueAsChild, ...ch.children] : ch.children;
        } else if (valueAsChild !== null) {
          node.children = [valueAsChild];
        }
        if (node.value === undefined && node.children === undefined) {
          return failAst(
            path,
            'Primitive "kv_item" requires "value" or "children".',
          );
        }
        return {
          ok: true,
          node,
          nodeCount: state.nodeCount,
          maxDepthReached: state.maxDepthReached,
        };
      }

      case "divider": {
        return {
          ok: true,
          node: { kind: "divider" },
          nodeCount: state.nodeCount,
          maxDepthReached: state.maxDepthReached,
        };
      }

      case "button": {
        const lbl = validatePlainText(raw.label, "label", 128);
        if (!lbl.ok || lbl.value.trim().length === 0) {
          return failAst(
            path,
            lbl.ok ? 'Property "label" must be non-empty.' : lbl.message,
          );
        }
        const rawAct =
          raw.action_id !== undefined ? raw.action_id : raw.actionId;
        const act = validatePlainText(rawAct, "action_id", 128);
        if (!act.ok || act.value.trim().length === 0) {
          return failAst(
            path,
            act.ok ? 'Property "action_id" must be non-empty.' : act.message,
          );
        }
        if (
          raw.variant !== undefined &&
          (typeof raw.variant !== "string" ||
            !VALID_BUTTON_VARIANTS.has(raw.variant))
        ) {
          return failAst(
            path,
            'Property "variant" must be "primary" | "secondary" | "ghost" | "danger".',
          );
        }
        const compact = validateOptionalBoolean(raw.compact, "compact");
        if (!compact.ok) return failAst(path, compact.message);
        const disabled = validateOptionalBoolean(raw.disabled, "disabled");
        if (!disabled.ok) return failAst(path, disabled.message);
        const node: DeclarativeButtonNode = {
          kind: "button",
          label: lbl.value,
          action_id: act.value,
        };
        if (raw.variant !== undefined) {
          node.variant = raw.variant as DeclarativeButtonNode["variant"];
        }
        if (compact.value !== undefined) node.compact = compact.value;
        if (disabled.value !== undefined) node.disabled = disabled.value;
        return {
          ok: true,
          node,
          nodeCount: state.nodeCount,
          maxDepthReached: state.maxDepthReached,
        };
      }

      case "table": {
        const cap = validatePlainText(raw.caption, "caption", 256);
        if (!cap.ok || cap.value.trim().length === 0) {
          return failAst(
            path,
            cap.ok ? 'Property "caption" must be non-empty.' : cap.message,
          );
        }
        if (
          !Array.isArray(raw.columns) ||
          raw.columns.length === 0 ||
          raw.columns.length > MAX_TABLE_COLUMNS
        ) {
          return failAst(
            path,
            `Property "columns" must be an array of 1..${MAX_TABLE_COLUMNS} columns.`,
          );
        }
        const cols: DeclarativeTableColumn[] = [];
        for (let i = 0; i < raw.columns.length; i += 1) {
          const rawCol = raw.columns[i];
          const colPath = `${path}.columns[${i}]`;
          if (!isStrictPlainObject(rawCol)) {
            return failAst(colPath, "Table column must be a plain object.");
          }
          const colKeyErr = validateAllowedObjectKeys(
            rawCol,
            TABLE_COLUMN_ALLOWED_KEYS,
            colPath,
          );
          if (colKeyErr !== null) return failAst(colPath, colKeyErr);
          const keyTxt = validatePlainText(rawCol.key, "key", 128);
          if (!keyTxt.ok || keyTxt.value.trim().length === 0) {
            return failAst(
              colPath,
              keyTxt.ok ? 'Column "key" must be non-empty.' : keyTxt.message,
            );
          }
          const hdrTxt = validatePlainText(rawCol.header, "header", 128);
          if (!hdrTxt.ok) return failAst(colPath, hdrTxt.message);
          const colMono = validateOptionalBoolean(rawCol.mono, "mono");
          if (!colMono.ok) return failAst(colPath, colMono.message);
          const col: DeclarativeTableColumn = {
            key: keyTxt.value,
            header: hdrTxt.value,
          };
          if (colMono.value !== undefined) col.mono = colMono.value;
          cols.push(col);
        }

        if (!Array.isArray(raw.rows) || raw.rows.length > MAX_TABLE_ROWS) {
          return failAst(
            path,
            `Property "rows" must be an array of at most ${MAX_TABLE_ROWS} rows.`,
          );
        }
        const rows: DeclarativeTableRow[] = [];
        for (let r = 0; r < raw.rows.length; r += 1) {
          const rawRow = raw.rows[r];
          const rowPath = `${path}.rows[${r}]`;
          if (!isStrictPlainObject(rawRow)) {
            return failAst(rowPath, "Table row must be a plain object.");
          }
          const ownKeys = Object.getOwnPropertyNames(rawRow);
          if (ownKeys.length > MAX_TABLE_COLUMNS * 2) {
            return failAst(rowPath, "Table row exceeds maximum field count.");
          }
          const cleanRow: Record<string, DeclarativeTableCellScalar> = {};
          for (const k of ownKeys) {
            if (FORBIDDEN_OWN_KEYS.has(k)) {
              return failAst(
                rowPath,
                `Forbidden prototype key "${k}" in table row.`,
              );
            }
            const cellVal = rawRow[k];
            if (cellVal === null || typeof cellVal === "boolean") {
              cleanRow[k] = cellVal;
            } else if (typeof cellVal === "number") {
              if (!Number.isFinite(cellVal)) {
                return failAst(
                  rowPath,
                  `Non-finite numeric value in column "${k}".`,
                );
              }
              cleanRow[k] = cellVal;
            } else if (typeof cellVal === "string") {
              const txt = validatePlainText(cellVal, k);
              if (!txt.ok) return failAst(rowPath, txt.message);
              cleanRow[k] = txt.value;
            } else {
              return failAst(
                rowPath,
                `Table cell "${k}" must be string, finite number, boolean, or null.`,
              );
            }
          }
          rows.push(cleanRow);
        }

        const node: DeclarativeTableNode = {
          kind: "table",
          caption: cap.value,
          columns: cols,
          rows,
        };
        if (raw.empty_message !== undefined) {
          const emp = validatePlainText(
            raw.empty_message,
            "empty_message",
            256,
          );
          if (!emp.ok) return failAst(path, emp.message);
          node.empty_message = emp.value;
        }
        if (raw.truncated_message !== undefined) {
          const trn = validatePlainText(
            raw.truncated_message,
            "truncated_message",
            256,
          );
          if (!trn.ok) return failAst(path, trn.message);
          node.truncated_message = trn.value;
        }
        return {
          ok: true,
          node,
          nodeCount: state.nodeCount,
          maxDepthReached: state.maxDepthReached,
        };
      }
    }
  } finally {
    state.ancestors.delete(raw);
  }
}

export function validateDeclarativeAst(
  raw: unknown,
  options?: AstValidationOptions,
): AstValidationResult {
  const maxDepth =
    options?.maxDepth !== undefined ? options.maxDepth : MAX_AST_DEPTH;
  const maxNodes =
    options?.maxNodes !== undefined ? options.maxNodes : MAX_AST_NODES;

  if (
    typeof maxDepth !== "number" ||
    !Number.isInteger(maxDepth) ||
    maxDepth < 1
  ) {
    return failAst("$", "Invalid maxDepth option.");
  }
  if (
    typeof maxNodes !== "number" ||
    !Number.isInteger(maxNodes) ||
    maxNodes < 1
  ) {
    return failAst("$", "Invalid maxNodes option.");
  }

  const state: AstWalkState = {
    maxDepth,
    maxNodes,
    nodeCount: 0,
    maxDepthReached: 0,
    ancestors: new WeakSet<object>(),
  };

  return validateNodeInternal(raw, 1, "$", state);
}

export function generateHandshakeNonce(): string {
  const bytes = new Uint8Array(16);
  globalThis.crypto.getRandomValues(bytes);
  let out = "";
  for (let i = 0; i < bytes.length; i += 1) {
    const byteVal = bytes[i] ?? 0;
    out += byteVal.toString(16).padStart(2, "0");
  }
  return out;
}

export function constantTimeNonceEquals(
  expected: string,
  actual: unknown,
): boolean {
  if (typeof expected !== "string" || !HEX32_LOWER_RE.test(expected)) {
    return false;
  }
  if (typeof actual !== "string" || actual.length !== 32) {
    return false;
  }
  const formatValid = HEX32_LOWER_RE.test(actual) ? 0 : 1;
  let diff = formatValid;
  for (let i = 0; i < 32; i += 1) {
    diff |= expected.charCodeAt(i) ^ actual.charCodeAt(i);
  }
  return diff === 0;
}

export function clampFrameHeightPx(
  rawHeight: unknown,
  layout?: PluginSlotLayout,
): number | null {
  if (typeof rawHeight !== "number" || !Number.isFinite(rawHeight)) {
    return null;
  }
  const effMin = Math.max(
    MIN_FRAME_HEIGHT_PX,
    Math.min(
      MAX_FRAME_HEIGHT_PX,
      Math.round(
        typeof layout?.min_height_px === "number" &&
          Number.isFinite(layout.min_height_px)
          ? layout.min_height_px
          : MIN_FRAME_HEIGHT_PX,
      ),
    ),
  );
  const effMax = Math.max(
    effMin,
    Math.min(
      MAX_FRAME_HEIGHT_PX,
      Math.round(
        typeof layout?.max_height_px === "number" &&
          Number.isFinite(layout.max_height_px)
          ? layout.max_height_px
          : MAX_FRAME_HEIGHT_PX,
      ),
    ),
  );
  if (layout?.resizable === false) {
    return effMin;
  }
  return Math.max(effMin, Math.min(effMax, Math.round(rawHeight)));
}
