import { useEffect, useId, useState, type ChangeEvent } from "react";
import { listNamespaces } from "../api/client";
import { DEFAULT_NAMESPACE_ID, type NamespaceRecord } from "../api/types";

export interface NamespaceSwitcherProps {
  activeNamespaceId: string;
  onSelectNamespace: (namespaceId: string) => void;
  refreshTick?: number;
}

const DEFAULT_NAMESPACE: NamespaceRecord = {
  namespace_id: DEFAULT_NAMESPACE_ID,
  name: "default",
  enforce_4eyes_on_admins: false,
  created_at: "",
};

export function NamespaceSwitcher({
  activeNamespaceId,
  onSelectNamespace,
  refreshTick = 0,
}: NamespaceSwitcherProps) {
  const selectId = useId();
  const [namespaces, setNamespaces] = useState<ReadonlyArray<NamespaceRecord>>(
    () => [DEFAULT_NAMESPACE],
  );

  useEffect(() => {
    let cancelled = false;
    const ac = new AbortController();

    async function loadNamespaces(): Promise<void> {
      try {
        const items = await listNamespaces(false, { signal: ac.signal });
        if (cancelled) {
          return;
        }
        if (items.length === 0) {
          setNamespaces([DEFAULT_NAMESPACE]);
          return;
        }
        setNamespaces(items);
        if (!items.some((item) => item.namespace_id === activeNamespaceId)) {
          onSelectNamespace(items[0]!.namespace_id);
        }
      } catch {
        if (!cancelled) {
          setNamespaces([DEFAULT_NAMESPACE]);
        }
      }
    }

    void loadNamespaces();
    return () => {
      cancelled = true;
      ac.abort();
    };
  }, [refreshTick, activeNamespaceId, onSelectNamespace]);

  function handleChange(event: ChangeEvent<HTMLSelectElement>): void {
    const nextId = event.target.value;
    if (nextId.length > 0) {
      onSelectNamespace(nextId);
    }
  }

  return (
    <div className="marrow-branch-switcher">
      <label className="marrow-branch-label" htmlFor={selectId}>
        Namespace
      </label>
      <select
        id={selectId}
        className="marrow-branch-select"
        aria-label="Active Namespace"
        value={
          namespaces.some((ns) => ns.namespace_id === activeNamespaceId)
            ? activeNamespaceId
            : namespaces[0]!.namespace_id
        }
        onChange={handleChange}
      >
        {namespaces.map((ns) => (
          <option key={ns.namespace_id} value={ns.namespace_id}>
            {ns.name}
          </option>
        ))}
      </select>
    </div>
  );
}
