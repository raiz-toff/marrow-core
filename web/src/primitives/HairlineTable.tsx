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
              const isFocusable =
                interactive &&
                (isSelected || (selectedIndex === undefined && index === 0));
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
                  data-selected={isSelected ? "true" : undefined}
                  tabIndex={interactive ? (isFocusable ? 0 : -1) : undefined}
                  onClick={
                    interactive
                      ? () => {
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
                          if (event.key === "Enter") {
                            event.preventDefault();
                            if (onActivateRow) {
                              onActivateRow(row);
                            } else {
                              onSelectRow?.(index, row);
                            }
                          } else if (event.key === " ") {
                            event.preventDefault();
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
