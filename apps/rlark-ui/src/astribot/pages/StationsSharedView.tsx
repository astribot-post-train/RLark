import { Fragment, type ReactNode } from "react";
import { ChevronDown, ListFilter } from "lucide-react";
import { PageToolbar } from "../../components/shared";
import type { Copy } from "../../i18n";
import type { StationItem } from "../api";
import { ErrorNotice } from "../components/ErrorNotice";
import { FleetPagination } from "../components/FleetPagination";
import { OptionSelect, type Option } from "../components/OptionSelect";
import { bilingual } from "../i18n";
import { keyOf } from "../lib/stationKeys";
import { StationsFleetFilters, type StationsFilterControl } from "./StationsFleetFilters";
import {
  CardLiveToggle,
  StationsTabsRow,
  type StationsPhaseControl,
  type StationsViewControl,
} from "./StationsTabsRow";

export interface StationsToolbarControl {
  search: string;
  onSearch: (value: string) => void;
  searchCount: number;
  onRefresh: () => void | Promise<void>;
  refreshing: boolean;
  clusters: { id: string; name: string; agentNamespace: string }[];
  clusterID: string;
  onCluster: (id: string) => void;
  // Row 1 primary actions beside the view switch (admin: 归还厂商 / AstriGuard 接管 / 加入节点).
  primaryActions?: ReactNode;
  // Secondary admin actions folded into the Row 2 "筛选" popover.
  filterExtras?: ReactNode;
  // Inline Row 2 extras (guest: username + logout).
  extras?: ReactNode;
  below?: ReactNode;
}

export function CardGrid<T extends StationItem>({
  items,
  className,
  renderCard,
  children,
}: {
  items: T[];
  className: string;
  renderCard: (item: T) => ReactNode;
  // Cells before the items.
  children?: ReactNode;
}) {
  return (
    <div className={`stations-card-grid ${className}`}>
      {children}
      {items.map((item) => (
        <Fragment key={keyOf(item)}>{renderCard(item)}</Fragment>
      ))}
    </div>
  );
}

// One cluster's robots under a toggle that folds them away.
export function StationGroupToggle({
  name,
  online,
  total,
  alerts,
  collapsed,
  onToggle,
  zh,
}: {
  name: string;
  online: number;
  total: number;
  alerts: number;
  collapsed: boolean;
  onToggle: () => void;
  zh: boolean;
}) {
  const t = bilingual(zh);
  return (
    <button
      type="button"
      className="stations-group-toggle"
      aria-expanded={!collapsed}
      onClick={onToggle}
    >
      <ChevronDown size={14} aria-hidden="true" />
      <strong>{name}</strong>
      <small>
        {t("在线", "Online")} {online}/{total}
      </small>
      {alerts > 0 && (
        <small className="stations-table-alert">
          {t("异常", "Alerts")} {alerts}
        </small>
      )}
    </button>
  );
}

export function StationGroup(
  props: Parameters<typeof StationGroupToggle>[0] & { children: ReactNode },
) {
  return (
    <section className="stations-group stations-robot-group" aria-label={props.name}>
      <StationGroupToggle {...props} />
      {!props.collapsed && props.children}
    </section>
  );
}

function StationsToolbar({
  toolbar,
  filters,
  view,
  copy,
  zh,
}: {
  toolbar: StationsToolbarControl;
  filters: StationsFilterControl;
  view: StationsViewControl;
  copy: Copy;
  zh: boolean;
}) {
  const t = bilingual(zh);
  return (
    <div className="stations-toolbar">
      <PageToolbar
        placeholder={t("搜索节点名、位置或 UID", "Search Node, place or UID")}
        value={toolbar.search}
        onChange={toolbar.onSearch}
        count={toolbar.searchCount}
        copy={copy}
        onRefresh={toolbar.onRefresh}
        refreshing={toolbar.refreshing}
      />
      <label className="toolbar-filter stations-cluster-filter">
        <ListFilter size={15} aria-hidden="true" />
        <OptionSelect
          aria-label={t("成员集群", "Member cluster")}
          value={toolbar.clusterID}
          options={[
            ["", t("所有集群", "All clusters")],
            ...toolbar.clusters.map((cluster): Option<string> => [
              cluster.id,
              `${cluster.name} (${cluster.agentNamespace})`,
            ]),
          ]}
          onChange={toolbar.onCluster}
        />
      </label>
      <div className="stations-toolbar-right">
        <StationsFleetFilters filters={filters} view={view} extras={toolbar.filterExtras} zh={zh} />
        {view.mode === "cards" && view.live && <CardLiveToggle live={view.live} zh={zh} />}
        {view.mode === "cards" && view.cardPages > 1 && (
          <FleetPagination page={view.cardPage} pageCount={view.cardPages} zh={zh} onPage={view.onCardPage} />
        )}
        {filters.wallControls}
        {toolbar.extras}
      </div>
    </div>
  );
}

// The site-node page's frame shared by the administrator's page and the robot operator's (guest) page:
// Row 1 = status pills + view switch + primary actions; Row 2 = search + cluster + filters popover + live/still toggle.
export function StationsSharedView({
  zh,
  copy,
  phase,
  view,
  toolbar,
  filters,
  error,
  selection,
  children,
  footer,
  overlays,
}: {
  zh: boolean;
  copy: Copy;
  phase: StationsPhaseControl;
  view: StationsViewControl;
  toolbar: StationsToolbarControl;
  filters: StationsFilterControl;
  error?: string;
  selection?: ReactNode;
  children: ReactNode;
  footer?: ReactNode;
  overlays?: ReactNode;
}) {
  return (
    <div className="page-content resource-page stations-page">
      <div className="stations-frame">
        <StationsTabsRow phase={phase} view={view} primaryActions={toolbar.primaryActions} zh={zh} />

        <StationsToolbar toolbar={toolbar} filters={filters} view={view} copy={copy} zh={zh} />
        {toolbar.below}

        <ErrorNotice message={error ?? ""} className="stations-error" />

        {selection}
        {children}
        {footer}
      </div>
      {overlays}
    </div>
  );
}
