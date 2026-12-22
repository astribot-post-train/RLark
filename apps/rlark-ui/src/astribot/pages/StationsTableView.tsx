import {
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { Camera } from "lucide-react";
import { NodeName } from "../components/NodeName";
import type { CRDNode } from "../../types";
import { bilingual } from "../i18n";
import {
  fleetAlertLabel,
  type FleetStation,
  type StationFleetMeta,
} from "../lib/stationFleet";
import { computeVirtualWindow } from "../lib/virtualWindow";
import {
  stationPhaseLabel,
  stationStatusClass,
  stationUptime,
} from "../lib/stationDisplay";
import {
  isRobotNode,
  robotPowerActionBlocked,
  robotPowerActions,
  robotPowerShortLabel,
  robotPowerState,
  type RobotPowerAction,
} from "../lib/robotPower";
import { stationExpanderID } from "../lib/stationElementIDs";
import { stationTileState } from "../lib/stationTile";
import "./StationsTableView.css";

const ROW_HEIGHT = 50;

const columns: (readonly [zh: string, en: string])[] = [
  ["", ""],
  ["节点 / 集群", "Node / Cluster"],
  ["型号 / 区域", "Model / Zone"],
  ["生命周期 / 告警", "Lifecycle / Alert"],
  ["电源 / 驱动", "Power / Driver"],
  ["相机", "Camera"],
  ["运行 / 上报 / 重启", "Uptime / Report / Reboots"],
  ["快捷操作", "Quick actions"],
];

export const fleetKey = (item: FleetStation) =>
  `${item.metadata.namespace}/${item.metadata.name}`;

type RowActions = {
  onChoose: (item: FleetStation, checked: boolean) => void;
  onPower: (
    item: FleetStation,
    action: RobotPowerAction,
    label: string,
  ) => void;
  onPreview: (item: FleetStation, trigger: HTMLElement) => void;
  holder?: (item: FleetStation) => ReactNode;
  onDetails: (item: FleetStation) => void;
  onRecheck: (item: FleetStation) => void;
  onRejoin: (item: FleetStation) => void;
};

type RowProps = RowActions & {
  item: FleetStation;
  meta: StationFleetMeta;
  node?: CRDNode;
  rowIndex: number;
  chosen: boolean;
  now: number;
  zh: boolean;
  busy: boolean;
  rechecking: boolean;
};

function PowerPill({
  item,
  powerBucket,
  offline,
  zh,
}: {
  item: FleetStation;
  powerBucket: StationFleetMeta["powerBucket"];
  offline: boolean;
  zh: boolean;
}) {
  const t = bilingual(zh);
  if (offline) {
    return <span className="station-tile-pill is-actual is-offline">{t("离线", "Offline")}</span>;
  }
  return (
    <span className={`station-tile-pill is-actual is-${powerBucket === "running" ? "ready" : powerBucket}`}>
      {robotPowerShortLabel(robotPowerState(item.labels), zh) || t("未上报", "No report")}
    </span>
  );
}

function CameraButton({
  item,
  cameraFault,
  offline,
  zh,
  onPreview,
}: {
  item: FleetStation;
  cameraFault: boolean;
  offline: boolean;
  zh: boolean;
  onPreview: RowActions["onPreview"];
}) {
  const t = bilingual(zh);
  const label = () => {
    if (offline) return t("离线", "Offline");
    if (cameraFault) return t("异常", "Fault");
    const reported = item.site?.cameras || item.annotations?.["rlark.io/cameras"];
    return reported ? t("预览", "Preview") : t("未上报", "No report");
  };
  return (
    <button
      type="button"
      className={`stations-camera-health${cameraFault && !offline ? " is-fault" : ""}`}
      aria-haspopup="dialog"
      onClick={(event) => onPreview(item, event.currentTarget)}
    >
      <Camera size={14} />
      {label()}
    </button>
  );
}

function PowerButtons({ item, busy, zh, onPower }: Pick<RowProps, "item" | "busy" | "zh" | "onPower">) {
  const power = robotPowerState(item.labels);
  return robotPowerActions.map(({ action, zh: zhLabel, en }) => {
    const blocked = robotPowerActionBlocked(action, power, zh);
    const label = bilingual(zh)(zhLabel, en);
    return (
      <button
        key={action}
        type="button"
        disabled={busy || Boolean(blocked)}
        title={blocked || label}
        onClick={() => onPower(item, action, label)}
      >
        {label}
      </button>
    );
  });
}

function RecoveryButtons({
  item, rechecking, zh, onRecheck, onRejoin,
}: Pick<RowProps, "item" | "rechecking" | "zh" | "onRecheck" | "onRejoin">) {
  const t = bilingual(zh);
  return (
    <>
      <button type="button" disabled={rechecking} onClick={() => onRecheck(item)}>
        {t("重新检测", "Re-check")}
      </button>
      <button type="button" onClick={() => onRejoin(item)}>
        {t("重新接入", "Rejoin")}
      </button>
    </>
  );
}

function LastReport({ heartbeatMs, zh }: { heartbeatMs: number; zh: boolean }) {
  if (!heartbeatMs) return <small>—</small>;
  const lastSeen = new Date(heartbeatMs);
  return (
    <small title={lastSeen.toLocaleString()}>
      {lastSeen.toLocaleTimeString(zh ? "zh-CN" : "en-GB")}
    </small>
  );
}

function StationRow({
  item, meta, node, rowIndex, chosen, now, zh, busy, rechecking,
  onChoose, onPower, onPreview, holder, onDetails, onRecheck, onRejoin,
}: RowProps) {
  const t = bilingual(zh);
  const { namespace, name } = item.metadata;
  // The card's rule: power and camera states of a robot the plane does not see are only its last report.
  const { phase, offline } = stationTileState(item, item.labels);
  const robot = isRobotNode(item.labels) && phase !== "Retired";
  const alertLabel = fleetAlertLabel(meta, zh);
  return (
    <div
      role="row"
      aria-rowindex={rowIndex}
      className="stations-table-row stations-table-columns"
      data-severity={meta.alertSeverity}
    >
      <span role="cell">
        {(robot || item.labels?.["rlark.io/robot-holder"]) && (
          <input
            type="checkbox"
            checked={chosen}
            aria-label={t(`选中 ${name}`, `Select ${name}`)}
            onChange={(event) => onChoose(item, event.target.checked)}
          />
        )}
      </span>
      <span role="cell">
        <strong>
          <NodeName node={node ?? { metadata: item.metadata }} />
        </strong>
        <small>{item.clusterName || namespace}</small>
        {holder?.(item)}
      </span>
      <span role="cell">
        <strong>{meta.model || "—"}</strong>
        <small>{meta.zone || "—"}</small>
      </span>
      <span role="cell">
        <span className={`status ${stationStatusClass(phase)}`}>
          <i />
          {stationPhaseLabel(phase, zh)}
        </span>
        {alertLabel && (
          <small className="stations-table-alert" title={alertLabel}>
            {alertLabel}
          </small>
        )}
      </span>
      <span role="cell">
        {robot ? (
          <PowerPill item={item} powerBucket={meta.powerBucket} offline={offline} zh={zh} />
        ) : (
          "—"
        )}
      </span>
      <span role="cell">
        {robot ? (
          <CameraButton
            item={item}
            cameraFault={meta.cameraFault}
            offline={offline}
            zh={zh}
            onPreview={onPreview}
          />
        ) : (
          "—"
        )}
      </span>
      <span role="cell" className="stations-table-times">
        <strong>
          {stationUptime(item.status?.node?.bootTime, now, zh)} · {meta.restarts} {t("次", "reboots")}
        </strong>
        <LastReport heartbeatMs={meta.heartbeatMs} zh={zh} />
      </span>
      <span role="cell" className="stations-table-actions">
        {robot && phase === "Bound" && (
          <PowerButtons item={item} busy={busy} zh={zh} onPower={onPower} />
        )}
        {phase === "Offline" && (
          <RecoveryButtons item={item} rechecking={rechecking} zh={zh} onRecheck={onRecheck} onRejoin={onRejoin} />
        )}
        <button
          id={stationExpanderID(item)}
          type="button"
          className="stations-table-details"
          aria-haspopup="dialog"
          onClick={() => onDetails(item)}
        >
          {t("详情", "Details")}
        </button>
      </span>
    </div>
  );
}

function useScrollViewport() {
  const ref = useRef<HTMLDivElement>(null);
  const [height, setHeight] = useState(650);
  const [scrollTop, setScrollTop] = useState(0);
  useLayoutEffect(() => {
    const element = ref.current!;
    const measure = () => {
      setHeight(element.clientHeight);
      setScrollTop(element.scrollTop);
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, []);
  return { ref, height, scrollTop, setScrollTop };
}

export function StationsTableView({
  items,
  metaByKey,
  nodesByKey,
  chosen,
  now,
  zh,
  restartBusy,
  recheckKey,
  ...actions
}: RowActions & {
  items: FleetStation[];
  metaByKey: ReadonlyMap<string, StationFleetMeta>;
  nodesByKey: Record<string, CRDNode>;
  chosen: ReadonlySet<string>;
  now: number;
  zh: boolean;
  restartBusy: (item: FleetStation) => boolean;
  recheckKey: string;
}) {
  const t = bilingual(zh);
  const { ref, height, scrollTop, setScrollTop } = useScrollViewport();
  // A filter can shorten the list under the scroll position before the browser reports the new one.
  const boundedTop = Math.min(
    scrollTop,
    Math.max(0, items.length * ROW_HEIGHT - height),
  );
  const { startIndex, endIndex, offsetTop, totalHeight } = computeVirtualWindow(
    {
      totalCount: items.length,
      scrollTop: boundedTop,
      viewportHeight: height,
      rowHeight: ROW_HEIGHT,
      overscan: 8,
    },
  );

  return (
    <div
      className="stations-fleet-table"
      role="table"
      aria-label={t("场站列表", "Station list")}
      aria-rowcount={items.length + 1}
    >
      <div
        className="stations-table-scroll"
        ref={ref}
        tabIndex={0}
        onScroll={(event) => setScrollTop(event.currentTarget.scrollTop)}
      >
        <div
          className="stations-table-head stations-table-columns"
          role="row"
          aria-rowindex={1}
        >
          {columns.map((column) => (
            <span key={column[1]} role="columnheader">
              {t(...column)}
            </span>
          ))}
        </div>
        <div
          className="stations-table-spacer"
          style={{ height: totalHeight }}
          role="rowgroup"
        >
          <div
            style={{ transform: `translateY(${offsetTop}px)` }}
            role="presentation"
          >
            {items.slice(startIndex, endIndex).map((item, index) => {
              const key = fleetKey(item);
              return (
                <StationRow
                  key={key}
                  item={item}
                  meta={metaByKey.get(key)!}
                  node={nodesByKey[key]}
                  rowIndex={startIndex + index + 2}
                  chosen={chosen.has(key)}
                  now={now}
                  zh={zh}
                  busy={restartBusy(item)}
                  rechecking={recheckKey === key}
                  {...actions}
                />
              );
            })}
          </div>
        </div>
      </div>
    </div>
  );
}
