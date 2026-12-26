import React from "react";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { cn } from "cn";

export interface HairlineColumn<T> {
  key: string;
  header: string;
  mono?: boolean;
  render: (row: T) => React.ReactNode;
}

export interface HairlineTableProps<T> {
  caption: string;
  columns: ReadonlyArray<HairlineColumn<T>>;
  rows: ReadonlyArray<T>;
  getRowKey: (row: T) => string;
  selectedIndex?: number;
  onSelectRow?: (index: number, row: T) => void;
  onActivateRow?: (row: T) => void;
  emptyMessage: string;
  truncatedMessage?: string;
}

export function HairlineTable<T>({
  caption,
  columns,
  rows,
  getRowKey,
  selectedIndex,
  onSelectRow,
  onActivateRow,
  emptyMessage,
  truncatedMessage,
}: HairlineTableProps<T>): React.JSX.Element {
  const interactive = Boolean(onSelectRow || onActivateRow);
  const [rovingIndex, setRovingIndex] = React.useState<number>(
    selectedIndex ?? 0,
  );
  const [prevSelectedIndex, setPrevSelectedIndex] = React.useState<
    number | undefined
  >(selectedIndex);

  if (selectedIndex !== prevSelectedIndex) {
    setPrevSelectedIndex(selectedIndex);
    if (selectedIndex !== undefined) {
      setRovingIndex(selectedIndex);
    }
  }

  const clampedFocusIndex =
    rows.length === 0
      ? 0
      : Math.min(Math.max(rovingIndex, 0), rows.length - 1);

  return (
    <div className="w-full overflow-hidden">
      <Table className="marrow-table">
        <caption className="marrow-sr-only sr-only">{caption}</caption>
        <TableHeader className="bg-muted/30">
          <TableRow className="hover:bg-transparent">
            {columns.map((col) => (
              <TableHead
                key={col.key}
                scope="col"
                className="px-4 text-xs font-semibold tracking-wide text-muted-foreground"
              >
                {col.header}
              </TableHead>
            ))}
          </TableRow>
        </TableHeader>
        <TableBody>
          {rows.length === 0 ? (
            <TableRow className="hover:bg-transparent">
              <TableCell
                colSpan={Math.max(columns.length, 1)}
                className="h-24 px-4 text-center text-sm text-muted-foreground"
              >
                {emptyMessage}
              </TableCell>
            </TableRow>
          ) : (
            rows.map((row, index) => {
              const isSelected = selectedIndex === index;
              const isFocusable = interactive && index === clampedFocusIndex;

              return (
                <TableRow
                  key={getRowKey(row)}
                  className={cn(
                    interactive &&
                      "cursor-pointer focus-visible:bg-muted/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring",
                    isSelected && "bg-muted/50",
                  )}
                  data-row-index={interactive ? index : undefined}
                  data-selected={isSelected ? "true" : undefined}
                  tabIndex={interactive ? (isFocusable ? 0 : -1) : undefined}
                  onClick={
                    interactive
                      ? () => {
                          setRovingIndex(index);
                          onSelectRow?.(index, row);
                        }
                      : undefined
                  }
                  onDoubleClick={
                    onActivateRow
                      ? () => {
                          onActivateRow(row);
                        }
                      : undefined
                  }
                  onKeyDown={
                    interactive
                      ? (event) => {
                          if (
                            event.target !== event.currentTarget &&
                            event.target instanceof Element &&
                            event.target.closest(
                              "input, textarea, select, button, a, [contenteditable]",
                            ) !== null
                          ) {
                            return;
                          }
                          if (
                            event.key === "ArrowDown" ||
                            event.key === "ArrowUp" ||
                            event.key === "Home" ||
                            event.key === "End"
                          ) {
                            event.preventDefault();
                            if (rows.length === 0) {
                              return;
                            }
                            let nextIndex = index;
                            if (event.key === "ArrowDown") {
                              nextIndex = Math.min(index + 1, rows.length - 1);
                            } else if (event.key === "ArrowUp") {
                              nextIndex = Math.max(index - 1, 0);
                            } else if (event.key === "Home") {
                              nextIndex = 0;
                            } else if (event.key === "End") {
                              nextIndex = rows.length - 1;
                            }
                            const nextRow = rows[nextIndex];
                            if (nextRow === undefined) {
                              return;
                            }
                            setRovingIndex(nextIndex);
                            onSelectRow?.(nextIndex, nextRow);
                            const tbody = event.currentTarget.parentElement;
                            const nextTr =
                              tbody?.querySelector<HTMLTableRowElement>(
                                `tr[data-row-index="${nextIndex}"]`,
                              );
                            if (nextTr) {
                              nextTr.focus({ preventScroll: true });
                              if (
                                typeof nextTr.scrollIntoView === "function"
                              ) {
                                nextTr.scrollIntoView({ block: "nearest" });
                              }
                            }
                          } else if (event.key === "Enter") {
                            event.preventDefault();
                            if (onActivateRow) {
                              onActivateRow(row);
                            } else {
                              setRovingIndex(index);
                              onSelectRow?.(index, row);
                            }
                          } else if (event.key === " ") {
                            event.preventDefault();
                            setRovingIndex(index);
                            onSelectRow?.(index, row);
                          }
                        }
                      : undefined
                  }
                >
                  {columns.map((col) => (
                    <TableCell
                      key={col.key}
                      className={cn(
                        "px-4 py-2.5 text-sm",
                        col.mono && "marrow-mono font-mono text-xs tabular-nums",
                      )}
                    >
                      {col.render(row)}
                    </TableCell>
                  ))}
                </TableRow>
              );
            })
          )}
        </TableBody>
      </Table>
      {truncatedMessage ? (
        <div
          className="border-t border-border bg-muted/30 px-4 py-2 text-xs text-muted-foreground"
          role="status"
        >
          {truncatedMessage}
        </div>
      ) : null}
    </div>
  );
}
