import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import { AlertTriangle, SlidersHorizontal, X } from "lucide-react";
import { OptionSelect, type Option } from "../components/OptionSelect";
import { bilingual, type ZhEn } from "../i18n";
import type {
  FleetOccupancyFilter,
  FleetPowerFilter,
  FleetSortKey,
  SummaryFilter,
} from "../lib/stationFleetFilters";
import { CardStreamSelect, type StationsViewControl } from "./StationsTabsRow";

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
  ["place", ["按位置", "By place"]],
  ["name", ["按名称", "By name"]],
  ["alert", ["异常优先", "Alerts first"]],
];
const nodeSortOptions: LabelledOption<FleetSortKey>[] = [
  ["heartbeat", ["最近上报", "Latest report"]],
  ["restarts", ["重启次数", "Reboots"]],
];

function activeSecondaryCount(filters: StationsFilterControl): number {
  let count = 0;
  if (filters.alertOnly) count++;
  if (filters.power !== "all") count++;
  if (filters.sort !== "place") count++;
  if (filters.node?.model) count++;
  if (filters.node?.zone) count++;
  if (filters.node && filters.node.occupancy !== "all") count++;
  if (filters.summary && !["occupied", "alerts", "vendor"].includes(filters.summary)) count++;
  return count;
}

function FleetSelects({ filters, zh }: { filters: StationsFilterControl; zh: boolean }) {
  const t = bilingual(zh);
  const { node } = filters;
  const named = (names: string[]) => names.map((name): Option<string> => [name, name]);
  const labelled = <T,>(options: LabelledOption<T>[]) =>
    options.map(([value, label]): Option<T> => [value, t(...label)]);
  return (
    <div className="stations-filter-fields">
      {node && (
        <>
          <label className="stations-filter-field">
            <span>{t("型号", "Model")}</span>
            <OptionSelect
              aria-label={t("型号", "Model")}
              options={[["", t("所有型号", "All models")], ...named(node.models)]}
              value={node.model}
              onChange={node.onModel}
            />
          </label>
          <label className="stations-filter-field">
            <span>{t("区域", "Zone")}</span>
            <OptionSelect
              aria-label={t("区域", "Zone")}
              options={[["", t("所有区域", "All zones")], ...named(node.zones)]}
              value={node.zone}
              onChange={node.onZone}
            />
          </label>
        </>
      )}
      <label className="stations-filter-field">
        <span>{t("电源与驱动", "Power and driver")}</span>
        <OptionSelect
          aria-label={t("电源与驱动", "Power and driver")}
          options={labelled(powerOptions)}
          value={filters.power}
          onChange={filters.onPower}
        />
      </label>
      {node && (
        <label className="stations-filter-field">
          <span>{t("占用态", "Occupancy")}</span>
          <OptionSelect
            aria-label={t("占用态", "Occupancy")}
            options={labelled(occupancyOptions)}
            value={node.occupancy}
            onChange={node.onOccupancy}
          />
        </label>
      )}
      <label className="stations-filter-field">
        <span>{t("排序", "Sort")}</span>
        <OptionSelect
          aria-label={t("排序", "Sort")}
          options={labelled(node ? [...sortOptions, ...nodeSortOptions] : sortOptions)}
          value={filters.sort}
          onChange={filters.onSort}
        />
      </label>
    </div>
  );
}

function resetSecondaryFilters(filters: StationsFilterControl) {
  filters.onAlertOnly(false);
  filters.onPower("all");
  filters.onSort("place");
  filters.node?.onModel("");
  filters.node?.onZone("");
  filters.node?.onOccupancy("all");
  if (filters.summary && !["occupied", "alerts", "vendor"].includes(filters.summary)) {
    filters.onSummary(filters.summary);
  }
}

export function StationsFleetFilters({
  filters,
  view,
  extras,
  zh,
}: {
  filters: StationsFilterControl;
  view?: StationsViewControl;
  // Secondary admin actions (node operations, robot models, batch selection toggle) folded into the popover.
  extras?: ReactNode;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const [open, setOpen] = useState(false);
  const wrapRef = useRef<HTMLDivElement>(null);
  const panelID = useId();
  const activeCount = activeSecondaryCount(filters);

  useEffect(() => {
    if (!open) return;
    const onMouseDown = (event: MouseEvent) => {
      if (!wrapRef.current?.contains(event.target as Node)) setOpen(false);
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.stopPropagation();
        setOpen(false);
      }
    };
    document.addEventListener("mousedown", onMouseDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onMouseDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [open]);

  return (
    <div ref={wrapRef} className="stations-filter-popover-wrap">
      <button
        type="button"
        className={`secondary-button stations-filter-trigger${activeCount > 0 ? " has-active" : ""}`}
        aria-expanded={open}
        aria-controls={panelID}
        onClick={() => setOpen((value) => !value)}
      >
        <SlidersHorizontal size={14} aria-hidden="true" />
        <span>{t("筛选", "Filters")}</span>
        {activeCount > 0 && <strong className="stations-filter-count">{activeCount}</strong>}
      </button>
      {open && (
        <div
          id={panelID}
          className="stations-filter-popover"
          role="dialog"
          aria-label={t("筛选与视图设置", "Filters and view settings")}
        >
          <div className="stations-filter-popover-head">
            <strong>{t("筛选与设置", "Filters & settings")}</strong>
            <div className="stations-filter-popover-head-actions">
              {activeCount > 0 && (
                <button
                  type="button"
                  className="stations-filter-reset"
                  onClick={() => resetSecondaryFilters(filters)}
                >
                  {t("重置", "Reset")}
                </button>
              )}
              <button
                type="button"
                className="icon-button stations-filter-close"
                aria-label={t("关闭筛选", "Close filters")}
                onClick={() => setOpen(false)}
              >
                <X size={14} aria-hidden="true" />
              </button>
            </div>
          </div>

          <FleetSelects filters={filters} zh={zh} />

          <div className="stations-filter-section">
            <button
              type="button"
              className="secondary-button stations-filter-alert-btn"
              aria-pressed={filters.alertOnly}
              onClick={() => filters.onAlertOnly(!filters.alertOnly)}
            >
              <AlertTriangle size={14} aria-hidden="true" />
              {t("仅看异常", "Alerts only")}
            </button>
          </div>

          {view && view.mode === "cards" && (
            <div className="stations-filter-fields is-compact">
              <label className="stations-filter-field">
                <span>{t("每页卡片", "Cards per page")}</span>
                <select
                  value={view.cardPageSize}
                  onChange={(event) => view.onCardPageSize(Number(event.target.value))}
                >
                  {[12, 24, 48, 96].map((size) => (
                    <option key={size}>{size}</option>
                  ))}
                </select>
              </label>
              {view.live && (
                <label className="stations-filter-field">
                  <span>{t("实时视频上限", "Max live streams")}</span>
                  <CardStreamSelect live={view.live} zh={zh} />
                </label>
              )}
            </div>
          )}

          {filters.kpis.length > 0 && (
            <div className="stations-filter-section">
              <small className="stations-filter-label">{t("机群态势细分", "Fleet breakdown")}</small>
              <div className="stations-kpis" role="group" aria-label={t("机群态势", "Site summary")}>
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
            </div>
          )}

          {extras && (
            <div className="stations-filter-extras" onClick={() => setOpen(false)}>
              {extras}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
