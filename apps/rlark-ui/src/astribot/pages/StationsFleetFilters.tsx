import type { ReactNode } from "react";
import { AlertTriangle } from "lucide-react";
import { bilingual, type ZhEn } from "../i18n";
import type {
  FleetOccupancyFilter,
  FleetPowerFilter,
  FleetSortKey,
  SummaryFilter,
} from "../lib/stationFleet";

export interface StationsFilterControl {
  kpis: { id: SummaryFilter; label: string; count: number }[];
  summary: SummaryFilter;
  onSummary: (id: SummaryFilter) => void;
  alertOnly: boolean;
  onAlertOnly: (on: boolean) => void;
  // What only a page that reads the Nodes can filter by; without it the sorts by report and reboots are left out too.
  node?: {
    models: string[];
    model: string;
    onModel: (value: string) => void;
    zones: string[];
    zone: string;
    onZone: (value: string) => void;
    occupancy: FleetOccupancyFilter;
    onOccupancy: (value: FleetOccupancyFilter) => void;
  };
  power: FleetPowerFilter;
  onPower: (value: FleetPowerFilter) => void;
  sort: FleetSortKey;
  onSort: (value: FleetSortKey) => void;
  wallControls?: ReactNode;
}

type Option<T> = [value: T, label: string];
type LabelledOption<T> = [value: T, label: ZhEn];

const powerOptions: LabelledOption<FleetPowerFilter>[] = [
  ["all", ["所有电源与驱动态", "All power and driver states"]],
  ["running", ["驱动就绪", "Driver ready"]],
  ["powered", ["已上电", "Powered"]],
  ["off", ["未上电", "Off"]],
  ["alert", ["电源或驱动异常", "Power or driver alert"]],
];
const occupancyOptions: LabelledOption<FleetOccupancyFilter>[] = [
  ["all", ["所有占用态", "All occupancy states"]],
  ["idle", ["空闲", "Idle"]],
  ["occupied", ["占用中", "Occupied"]],
];
const sortOptions: LabelledOption<FleetSortKey>[] = [
  ["name", ["按名称", "By name"]],
  ["alert", ["异常优先", "Alerts first"]],
];
const nodeSortOptions: LabelledOption<FleetSortKey>[] = [
  ["heartbeat", ["最近上报", "Latest report"]],
  ["restarts", ["重启次数", "Reboots"]],
];

function FilterSelect<T extends string>({
  label,
  options,
  value,
  onChange,
}: {
  label: string;
  options: Option<T>[];
  value: T;
  onChange: (value: T) => void;
}) {
  return (
    <select
      aria-label={label}
      value={value}
      onChange={(event) => onChange(event.target.value as T)}
    >
      {options.map(([id, text]) => (
        <option key={id} value={id}>
          {text}
        </option>
      ))}
    </select>
  );
}

function FleetSelects({ filters, zh }: { filters: StationsFilterControl; zh: boolean }) {
  const t = bilingual(zh);
  const { node } = filters;
  const named = (names: string[]) => names.map((name): Option<string> => [name, name]);
  const labelled = <T,>(options: LabelledOption<T>[]) =>
    options.map(([value, label]): Option<T> => [value, t(...label)]);
  return (
    <>
      {node && (
        <>
          <FilterSelect
            label={t("型号", "Model")}
            options={[["", t("所有型号", "All models")], ...named(node.models)]}
            value={node.model}
            onChange={node.onModel}
          />
          <FilterSelect
            label={t("区域", "Zone")}
            options={[["", t("所有区域", "All zones")], ...named(node.zones)]}
            value={node.zone}
            onChange={node.onZone}
          />
        </>
      )}
      <FilterSelect
        label={t("电源与驱动", "Power and driver")}
        options={labelled(powerOptions)}
        value={filters.power}
        onChange={filters.onPower}
      />
      {node && (
        <FilterSelect
          label={t("占用态", "Occupancy")}
          options={labelled(occupancyOptions)}
          value={node.occupancy}
          onChange={node.onOccupancy}
        />
      )}
      <FilterSelect
        label={t("排序", "Sort")}
        options={labelled(node ? [...sortOptions, ...nodeSortOptions] : sortOptions)}
        value={filters.sort}
        onChange={filters.onSort}
      />
    </>
  );
}

export function StationsFleetFilters({
  filters,
  zh,
}: {
  filters: StationsFilterControl;
  zh: boolean;
}) {
  const t = bilingual(zh);
  return (
    <div className="stations-fleet-filters">
      <div className="stations-kpis" role="group" aria-label={t("机群态势", "Fleet summary")}>
        {filters.kpis.map(({ id, label, count }) => (
          <button
            type="button"
            key={id}
            data-metric={id}
            aria-pressed={filters.summary === id}
            onClick={() => filters.onSummary(id)}
          >
            <span>{label}</span>
            <strong>{count}</strong>
          </button>
        ))}
      </div>
      <button
        type="button"
        className="secondary-button"
        aria-pressed={filters.alertOnly}
        onClick={() => filters.onAlertOnly(!filters.alertOnly)}
      >
        <AlertTriangle size={14} />
        {t("仅看异常", "Alerts only")}
      </button>
      <FleetSelects filters={filters} zh={zh} />
      {filters.wallControls}
    </div>
  );
}
