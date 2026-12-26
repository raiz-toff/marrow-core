import React from "react";
import { IconSearch } from "@tabler/icons-react";
import { Kbd } from "@/components/ui/kbd";
import { cn } from "cn";

export interface CommandItem {
  id: string;
  group: "Navigation" | "Schema Kinds" | "Branches";
  label: string;
  meta?: string;
  shortcut?: string;
  onSelect: () => void;
}

export interface CommandBarProps {
  open: boolean;
  items: ReadonlyArray<CommandItem>;
  onClose: () => void;
  placeholder?: string;
}

const GROUP_ORDER: ReadonlyArray<CommandItem["group"]> = [
  "Navigation",
  "Schema Kinds",
  "Branches",
];

export function CommandBar({
  open,
  items,
  onClose,
  placeholder = "Filter Schema Kinds, Branches, and views",
}: CommandBarProps): React.JSX.Element | null {
  const titleId = React.useId();
  const inputId = React.useId();
  const dialogRef = React.useRef<HTMLDialogElement | null>(null);
  const [query, setQuery] = React.useState("");
  const [activeIndex, setActiveIndex] = React.useState(0);

  React.useEffect(() => {
    if (!open) {
      setQuery("");
      setActiveIndex(0);
    }
  }, [open]);

  React.useLayoutEffect(() => {
    if (!open) {
      return;
    }
    const el = dialogRef.current;
    if (!el) {
      return;
    }
    if (!el.open) {
      if (typeof el.showModal === "function") {
        try {
          el.showModal();
        } catch {
          el.setAttribute("open", "");
        }
      } else {
        el.setAttribute("open", "");
      }
      if (!el.open) {
        el.setAttribute("open", "");
      }
    }
  }, [open]);

  if (!open) {
    return null;
  }

  const normalized = query.trim().toLowerCase();
  const filtered = items.filter((item) => {
    if (!normalized) {
      return true;
    }
    return (
      item.label.toLowerCase().includes(normalized) ||
      item.group.toLowerCase().includes(normalized) ||
      (item.meta ? item.meta.toLowerCase().includes(normalized) : false)
    );
  });

  const grouped: Array<{
    group: CommandItem["group"];
    entries: Array<{ item: CommandItem; flatIndex: number }>;
  }> = [];
  const orderedFlat: CommandItem[] = [];

  for (const groupName of GROUP_ORDER) {
    const groupItems = filtered.filter((item) => item.group === groupName);
    if (groupItems.length === 0) {
      continue;
    }
    const entries: Array<{ item: CommandItem; flatIndex: number }> = [];
    for (const item of groupItems) {
      entries.push({ item, flatIndex: orderedFlat.length });
      orderedFlat.push(item);
    }
    grouped.push({ group: groupName, entries });
  }

  const clampedIndex =
    orderedFlat.length === 0
      ? 0
      : Math.min(activeIndex, orderedFlat.length - 1);

  return (
    <dialog
      ref={dialogRef}
      className="marrow-command-dialog fixed inset-0 z-50 m-0 flex h-dvh max-h-dvh w-dvw max-w-none items-start justify-center bg-transparent p-4 pt-[14vh] text-popover-foreground backdrop:bg-black/50"
      aria-labelledby={titleId}
      tabIndex={-1}
      onCancel={(event) => {
        event.preventDefault();
        onClose();
      }}
      onClick={(event) => {
        if (event.target === dialogRef.current) {
          onClose();
        }
      }}
      onKeyDown={(event) => {
        if (event.key === "Escape") {
          event.stopPropagation();
          onClose();
        }
      }}
    >
      <div
        className="flex max-h-[65vh] w-full max-w-lg flex-col overflow-hidden rounded-xl border border-border bg-popover text-popover-foreground shadow-2xl"
        onClick={(event) => event.stopPropagation()}
      >
        <h2 id={titleId} className="marrow-sr-only sr-only">
          Command palette
        </h2>
        <div className="marrow-command-bar__search flex items-center gap-2.5 border-b border-border px-3.5">
          <IconSearch
            stroke={1.6}
            className="size-4 shrink-0 text-muted-foreground"
            aria-hidden="true"
          />
          <label htmlFor={inputId} className="marrow-sr-only sr-only">
            Filter commands
          </label>
          <input
            id={inputId}
            type="text"
            className="flex h-11 w-full bg-transparent text-sm text-foreground placeholder:text-muted-foreground focus-visible:outline-none"
            value={query}
            placeholder={placeholder}
            autoFocus
            onChange={(event) => {
              setQuery(event.target.value);
              setActiveIndex(0);
            }}
            onKeyDown={(event) => {
              if (event.key === "ArrowDown") {
                event.preventDefault();
                if (orderedFlat.length > 0) {
                  setActiveIndex((clampedIndex + 1) % orderedFlat.length);
                }
              } else if (event.key === "ArrowUp") {
                event.preventDefault();
                if (orderedFlat.length > 0) {
                  setActiveIndex(
                    (clampedIndex - 1 + orderedFlat.length) %
                      orderedFlat.length,
                  );
                }
              } else if (event.key === "Enter") {
                const target = orderedFlat[clampedIndex];
                if (target) {
                  event.preventDefault();
                  target.onSelect();
                  onClose();
                }
              }
            }}
          />
        </div>
        <div className="flex-1 space-y-2 overflow-y-auto p-2">
          {grouped.length === 0 ? (
            <div
              className="py-8 text-center text-sm text-muted-foreground"
              role="status"
            >
              No matching commands exist. Change the filter query.
            </div>
          ) : (
            grouped.map(({ group, entries }) => {
              const groupHeadingId = `${titleId}-${group.replace(/\s+/g, "-").toLowerCase()}`;
              return (
                <section
                  key={group}
                  className="space-y-0.5"
                  aria-labelledby={groupHeadingId}
                >
                  <h3
                    id={groupHeadingId}
                    className="px-2 py-1 text-xs font-medium text-muted-foreground"
                  >
                    {group}
                  </h3>
                  <ul className="space-y-0.5">
                    {entries.map(({ item, flatIndex }) => {
                      const isActive = flatIndex === clampedIndex;
                      return (
                        <li key={item.id}>
                          <button
                            type="button"
                            className={cn(
                              "flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-left text-sm transition-colors",
                              isActive
                                ? "bg-accent text-accent-foreground"
                                : "text-foreground hover:bg-accent/60",
                            )}
                            onMouseEnter={() => setActiveIndex(flatIndex)}
                            onClick={() => {
                              item.onSelect();
                              onClose();
                            }}
                          >
                            <span className="flex min-w-0 items-center gap-2">
                              <span className="truncate font-medium">
                                {item.label}
                              </span>
                              {item.meta ? (
                                <span className="marrow-mono truncate font-mono text-xs text-muted-foreground">
                                  {item.meta}
                                </span>
                              ) : null}
                            </span>
                            {item.shortcut ? (
                              <Kbd>{item.shortcut}</Kbd>
                            ) : null}
                          </button>
                        </li>
                      );
                    })}
                  </ul>
                </section>
              );
            })
          )}
        </div>
      </div>
    </dialog>
  );
}
