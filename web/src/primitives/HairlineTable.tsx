import React from "react";
import "../styles/primitives.css";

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
    <div className="marrow-table-wrap">
      <table className="marrow-table">
        <caption className="marrow-table__caption">{caption}</caption>
        <thead>
          <tr>
            {columns.map((col) => (
              <th key={col.key} scope="col" className="marrow-table__th">
                {col.header}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.length === 0 ? (
            <tr>
              <td
                colSpan={Math.max(columns.length, 1)}
                className="marrow-table__empty"
              >
                {emptyMessage}
              </td>
            </tr>
          ) : (
            rows.map((row, index) => {
              const isSelected = selectedIndex === index;
              const isFocusable = interactive && index === clampedFocusIndex;
              const rowClasses = [
                "marrow-table__row",
                interactive ? "marrow-table__row--interactive" : "",
                isSelected ? "marrow-table__row--selected" : "",
              ]
                .filter(Boolean)
                .join(" ");

              return (
                <tr
                  key={getRowKey(row)}
                  className={rowClasses}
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
                    <td
                      key={col.key}
                      className={
                        col.mono
                          ? "marrow-table__td marrow-mono"
                          : "marrow-table__td"
                      }
                    >
                      {col.render(row)}
                    </td>
                  ))}
                </tr>
              );
            })
          )}
        </tbody>
      </table>
      {truncatedMessage ? (
        <div className="marrow-table__truncated" role="status">
          {truncatedMessage}
        </div>
      ) : null}
    </div>
  );
}
