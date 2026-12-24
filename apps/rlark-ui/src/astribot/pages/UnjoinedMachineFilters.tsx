import { Plus, Search } from "lucide-react";
import { bilingual } from "../i18n";
import type { Machine } from "../lib/machine.js";
import { machineKindLabel, type MachineFilter } from "../lib/machineSelection";

type FilterOption<T> = { id: T; label: string; count: number };

function FilterGroup<T extends string>({
  label,
  options,
  value,
  onChange,
}: {
  label: string;
  options: FilterOption<T>[];
  value: T;
  onChange: (value: T) => void;
}) {
  return (
    <div className="join-machine-filter" role="group" aria-label={label}>
      {options.map((option) => (
        <button
          key={option.id}
          type="button"
          className={value === option.id ? "is-active" : ""}
          onClick={() => onChange(option.id)}
        >
          {option.label} <span>{option.count}</span>
        </button>
      ))}
    </div>
  );
}

function sourceOptions(
  scannedCount: number,
  manualCount: number,
  zh: boolean,
): FilterOption<MachineFilter["source"]>[] {
  const t = bilingual(zh);
  return [
    { id: "all", label: t("全部", "All"), count: scannedCount + manualCount },
    { id: "scanned", label: t("扫描发现", "Scanned"), count: scannedCount },
    { id: "manual", label: t("手动添加", "Manual"), count: manualCount },
  ];
}

function kindOptions(scanned: Machine[], zh: boolean): FilterOption<MachineFilter["kind"]>[] {
  return [
    { id: "all", label: bilingual(zh)("全部类型", "All types"), count: scanned.length },
    ...(["Robot", "Server", "Unknown"] as const).map((type) => ({
      id: type,
      label: machineKindLabel(type, zh),
      count: scanned.filter((machine) => machine.machine_type === type).length,
    })),
  ];
}

export function UnjoinedMachineFilters({
  zh,
  scanned,
  manualCount,
  filter: { source, kind, query },
  onFilter,
  onAddOverSSH,
}: {
  zh: boolean;
  scanned: Machine[];
  manualCount: number;
  filter: MachineFilter;
  onFilter: (change: Partial<MachineFilter>) => void;
  onAddOverSSH: () => void;
}) {
  const t = bilingual(zh);
  return (
    <div className="join-machine-filters">
      <div className="join-filter-groups">
        <FilterGroup
          label={t("机器来源", "Machine source")}
          options={sourceOptions(scanned.length, manualCount, zh)}
          value={source}
          onChange={(id) => onFilter({ source: id })}
        />
        {source !== "manual" && (
          <FilterGroup
            label={t("机器类型", "Machine type")}
            options={kindOptions(scanned, zh)}
            value={kind}
            onChange={(id) => onFilter({ kind: id })}
          />
        )}
      </div>
      <div className="join-filter-tools">
        <label className="join-machine-search astribot-focus-ring">
          <Search size={14} />
          <input
            value={query}
            onChange={(event) => onFilter({ query: event.target.value })}
            placeholder={t("搜索序列号、MAC、地址", "Search serial, MAC, address")}
            aria-label={t("搜索机器", "Search machines")}
          />
        </label>
        <button type="button" className="secondary-button join-add-ssh-btn" onClick={onAddOverSSH}>
          <Plus size={14} />
          {t("添加普通电脑/GPU", "Add computer/GPU")}
        </button>
      </div>
    </div>
  );
}
