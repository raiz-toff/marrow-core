import React from "react";
import {
  Button,
  HairlineTable,
  OwnerLock,
  PlaneChip,
  SecretPill,
  StatusDot,
} from "@marrow/ui-primitives";
import type { HairlineColumn } from "@marrow/ui-primitives";
import "../styles/extensions.css";
import {
  MAX_AST_DEPTH,
  MAX_AST_NODES,
  validateDeclarativeAst,
} from "./protocol";
import type {
  DeclarativeGap,
  DeclarativeNode,
  DeclarativeTableRow,
} from "./protocol";

export interface DeclarativeRendererProps {
  ast: unknown;
  maxDepth?: number;
  maxNodes?: number;
  onAction?: (actionId: string) => void;
  onValidationFailure?: (reason: string) => void;
}

function resolveGapToken(
  raw: DeclarativeGap | undefined,
): "none" | "xs" | "sm" | "md" | "lg" {
  if (raw === "none" || raw === 0) {
    return "none";
  }
  if (raw === "xs" || raw === 4) {
    return "xs";
  }
  if (raw === "md" || raw === 12) {
    return "md";
  }
  if (raw === "lg" || raw === 16) {
    return "lg";
  }
  return "sm";
}

function renderDeclarativeNode(
  node: DeclarativeNode,
  keyPath: string,
  onAction: ((actionId: string) => void) | undefined,
  parentKind: DeclarativeNode["kind"] | null,
): React.ReactNode {
  switch (node.kind) {
    case "stack": {
      const gap = resolveGapToken(node.gap);
      const classes = [
        "marrow-ext-stack",
        `marrow-ext-stack--gap-${gap}`,
        node.bordered ? "marrow-ext-box--bordered" : "",
        node.padded ? "marrow-ext-box--padded" : "",
      ]
        .filter(Boolean)
        .join(" ");
      return (
        <div key={keyPath} className={classes}>
          {node.children.map((child, idx) =>
            renderDeclarativeNode(child, `${keyPath}.${idx}`, onAction, "stack"),
          )}
        </div>
      );
    }

    case "row": {
      const gap = resolveGapToken(node.gap);
      const align = node.align ?? "center";
      const justify = node.justify ?? "start";
      const wrap = node.wrap ?? true;
      const classes = [
        "marrow-ext-row",
        `marrow-ext-row--gap-${gap}`,
        `marrow-ext-row--align-${align}`,
        `marrow-ext-row--justify-${justify}`,
        wrap ? "marrow-ext-row--wrap" : "",
        node.bordered ? "marrow-ext-box--bordered" : "",
        node.padded ? "marrow-ext-box--padded" : "",
      ]
        .filter(Boolean)
        .join(" ");
      return (
        <div key={keyPath} className={classes}>
          {node.children.map((child, idx) =>
            renderDeclarativeNode(child, `${keyPath}.${idx}`, onAction, "row"),
          )}
        </div>
      );
    }

    case "grid": {
      const cols = node.columns ?? 2;
      const classes = [
        "marrow-ext-grid",
        `marrow-ext-grid--cols-${cols}`,
        node.bordered ? "marrow-ext-box--bordered" : "",
        node.padded ? "marrow-ext-box--padded" : "",
      ]
        .filter(Boolean)
        .join(" ");
      return (
        <div key={keyPath} className={classes}>
          {node.children.map((child, idx) =>
            renderDeclarativeNode(child, `${keyPath}.${idx}`, onAction, "grid"),
          )}
        </div>
      );
    }

    case "text": {
      const variantClass =
        node.variant === "heading"
          ? "marrow-ext-text--heading"
          : node.variant === "caption"
            ? "marrow-ext-text--caption"
            : "";
      const toneClass =
        node.tone === "ok"
          ? "marrow-ext-text--ok"
          : node.tone === "drift"
            ? "marrow-ext-text--drift"
            : node.tone === "error"
              ? "marrow-ext-text--error"
              : node.tone === "muted" || node.muted
                ? "marrow-ext-text--muted"
                : "";
      const classes = [
        "marrow-ext-text",
        variantClass,
        toneClass,
        node.strong ? "marrow-ext-text--strong" : "",
      ]
        .filter(Boolean)
        .join(" ");
      return (
        <span key={keyPath} className={classes}>
          {node.text}
        </span>
      );
    }

    case "mono": {
      if (node.code) {
        return (
          <code
            key={keyPath}
            className={[
              "marrow-ext-mono",
              "marrow-ext-mono--code",
              node.muted ? "marrow-ext-mono--muted" : "",
            ]
              .filter(Boolean)
              .join(" ")}
          >
            {node.text}
          </code>
        );
      }
      return (
        <span
          key={keyPath}
          className={[
            "marrow-ext-mono",
            node.muted ? "marrow-ext-mono--muted" : "",
          ]
            .filter(Boolean)
            .join(" ")}
        >
          {node.text}
        </span>
      );
    }

    case "badge": {
      const tone = node.tone ?? "neutral";
      const toneClass =
        tone === "ok"
          ? "marrow-ext-badge--ok"
          : tone === "drift" || tone === "warn"
            ? "marrow-ext-badge--drift"
            : tone === "error"
              ? "marrow-ext-badge--error"
              : tone === "muted"
                ? "marrow-ext-badge--muted"
                : tone === "accent"
                  ? "marrow-ext-badge--accent"
                  : "";
      const classes = [
        "marrow-ext-badge",
        toneClass,
        node.mono ? "marrow-ext-badge--mono" : "",
      ]
        .filter(Boolean)
        .join(" ");
      return (
        <span key={keyPath} className={classes}>
          {node.label}
        </span>
      );
    }

    case "status_dot": {
      return (
        <StatusDot
          key={keyPath}
          status={node.status}
          label={node.label}
          mono={node.mono}
        />
      );
    }

    case "plane_chip": {
      return (
        <PlaneChip
          key={keyPath}
          plane={node.plane}
          untrustedText={node.untrusted_text}
        />
      );
    }

    case "secret_pill": {
      return <SecretPill key={keyPath} value={node.value} label={node.label} />;
    }

    case "owner_lock": {
      return <OwnerLock key={keyPath} principalId={node.principal_id} />;
    }

    case "kv_list": {
      return (
        <dl
          key={keyPath}
          className="marrow-ext-kv-list"
          aria-label={node.label}
        >
          {node.children.map((item, idx) =>
            renderDeclarativeNode(
              item,
              `${keyPath}.${idx}`,
              onAction,
              "kv_list",
            ),
          )}
        </dl>
      );
    }

    case "kv_item": {
      const hasChildren =
        Array.isArray(node.children) && node.children.length > 0;
      const scalarValue = node.value ?? "";
      const renderedScalar =
        scalarValue.length > 0 ? (
          node.mono ? (
            <span className="marrow-ext-mono">{scalarValue}</span>
          ) : (
            scalarValue
          )
        ) : null;

      const itemElement = (
        <div key={keyPath} className="marrow-ext-kv-item">
          <dt className="marrow-ext-kv-term">{node.label}</dt>
          <dd className="marrow-ext-kv-desc">
            {renderedScalar}
            {hasChildren
              ? node.children!.map((child, idx) =>
                  renderDeclarativeNode(
                    child,
                    `${keyPath}.c.${idx}`,
                    onAction,
                    "kv_item",
                  ),
                )
              : null}
          </dd>
        </div>
      );

      if (parentKind !== "kv_list") {
        return (
          <dl key={keyPath} className="marrow-ext-kv-list">
            {itemElement}
          </dl>
        );
      }
      return itemElement;
    }

    case "divider": {
      return <hr key={keyPath} className="marrow-ext-divider" />;
    }

    case "button": {
      return (
        <Button
          key={keyPath}
          variant={node.variant ?? "secondary"}
          compact={node.compact ?? true}
          disabled={node.disabled ?? false}
          onClick={() => {
            onAction?.(node.action_id);
          }}
        >
          {node.label}
        </Button>
      );
    }

    case "table": {
      interface IndexedTableRow {
        rowKey: string;
        cells: DeclarativeTableRow;
      }

      const columns: ReadonlyArray<HairlineColumn<IndexedTableRow>> =
        node.columns.map((col) => ({
          key: col.key,
          header: col.header,
          mono: col.mono,
          render: (row) => {
            const val = row.cells[col.key];
            if (val === null || val === undefined) {
              return "";
            }
            return String(val);
          },
        }));

      const rows: ReadonlyArray<IndexedTableRow> = node.rows.map(
        (rawRow, rowIdx) => ({
          rowKey: `row_${rowIdx}`,
          cells: rawRow,
        }),
      );

      return (
        <HairlineTable
          key={keyPath}
          caption={node.caption}
          columns={columns}
          rows={rows}
          getRowKey={(row) => row.rowKey}
          emptyMessage={
            node.empty_message ?? "No items exist in this extension view."
          }
          truncatedMessage={node.truncated_message}
        />
      );
    }
  }
}

export function DeclarativeRenderer({
  ast,
  maxDepth,
  maxNodes,
  onAction,
  onValidationFailure,
}: DeclarativeRendererProps): React.JSX.Element | null {
  const effectiveMaxDepth = maxDepth ?? MAX_AST_DEPTH;
  const effectiveMaxNodes = maxNodes ?? MAX_AST_NODES;

  const validation = React.useMemo(
    () =>
      validateDeclarativeAst(ast, {
        maxDepth: effectiveMaxDepth,
        maxNodes: effectiveMaxNodes,
      }),
    [ast, effectiveMaxDepth, effectiveMaxNodes],
  );

  const failureCallbackRef = React.useRef(onValidationFailure);
  failureCallbackRef.current = onValidationFailure;

  const failureReason = !validation.ok ? validation.reason : null;

  React.useEffect(() => {
    if (!validation.ok && failureReason !== null) {
      failureCallbackRef.current?.(failureReason);
    }
  }, [validation.ok, failureReason]);

  if (!validation.ok) {
    return null;
  }

  return (
    <div className="marrow-ext-root">
      {renderDeclarativeNode(validation.node, "root", onAction, null)}
    </div>
  );
}
