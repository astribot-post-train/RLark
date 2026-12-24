import { useEffect, useRef } from "react";
import { ChevronRight } from "lucide-react";
import type { storageCopy } from "../i18n";

// Calls onPress when the pointer goes down outside the element.
function usePressOutside<T extends HTMLElement>(onPress: () => void) {
  const element = useRef<T>(null);
  useEffect(() => {
    const handlePointerDown = (event: PointerEvent) => {
      if (!element.current!.contains(event.target as Node)) onPress();
    };
    document.addEventListener("pointerdown", handlePointerDown);
    return () => document.removeEventListener("pointerdown", handlePointerDown);
  }, [onPress]);
  return element;
}

export function StorageClusterSelect({
  selected,
  options,
  open,
  s,
  onToggleOpen,
  onClose,
  onChange,
}: {
  selected: string[];
  options: { id: string; name: string }[];
  open: boolean;
  s: ReturnType<typeof storageCopy>;
  onToggleOpen: () => void;
  onClose: () => void;
  onChange: (clusters: string[]) => void;
}) {
  const menuRef = usePressOutside<HTMLDivElement>(onClose);
  const countLabel =
    selected.length === 0 ? s.selectClusters : s.selectedClustersCount(selected.length);
  // A chosen cluster that is no longer offered stays in the list, under its ID.
  const allIDs = [...new Set([...options.map((cluster) => cluster.id), ...selected])].sort();
  const toggle = (id: string) =>
    onChange(selected.includes(id) ? selected.filter((cluster) => cluster !== id) : [...selected, id].sort());

  return (
    <div className="form-section">
      <strong>{s.associatedClusters}</strong>
      <div className="registry-cluster-select" ref={menuRef}>
        <button
          type="button"
          className="registry-cluster-trigger"
          aria-expanded={open}
          aria-haspopup="listbox"
          onClick={onToggleOpen}
        >
          <span>{countLabel}</span>
          <ChevronRight size={16} className={open ? "open" : ""} />
        </button>
        {open && (
          <div className="registry-cluster-options" role="listbox">
            {allIDs.map((id) => {
              const option = options.find((cluster) => cluster.id === id);
              const checked = selected.includes(id);
              return (
                <label key={id} className={checked ? "active" : ""}>
                  <input type="checkbox" checked={checked} onChange={() => toggle(id)} />
                  <span>
                    <strong>{option?.name ?? id}</strong>
                  </span>
                </label>
              );
            })}
            {options.length === 0 && selected.length === 0 && <p>{s.noClustersAvailable}</p>}
          </div>
        )}
      </div>
    </div>
  );
}
