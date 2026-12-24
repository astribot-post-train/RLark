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
  robotPowerActions,
  type RobotPowerAction,
} from "../lib/robotPower";
import { stationExpanderID } from "../lib/stationElementIDs";
import { keyOf } from "../lib/stationKeys";
import { actualPowerPill, stationTileState, type StationTileState } from "../lib/stationTile";
import { RobotPowerButton } from "./RobotPowerButton";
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

function PowerPill({ tile, zh }: { tile: StationTileState; zh: boolean }) {
  const { tone, text } = actualPowerPill(tile, zh);
  // A row marks a robot that has not reported like one that cannot be read.
  return <span className={`station-tile-pill is-actual is-${tone === "none" ? "unknown" : tone}`}>{text}</span>;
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
    const reported = item.annotations?.["rlark.io/cameras"] || item.site?.cameras;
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

function IdentityCells({ item, node, robot, chosen, zh, onChoose, holder }: Pick<
  RowProps, "item" | "node" | "chosen" | "zh" | "onChoose" | "holder"
> & { robot: boolean }) {
  const { namespace, name } = item.metadata;
  return (
    <>
      <span role="cell">
        {(robot || item.labels?.["rlark.io/robot-holder"]) && (
          <input
            type="checkbox"
            checked={chosen}
            aria-label={bilingual(zh)(`选中 ${name}`, `Select ${name}`)}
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
    </>
  );
}

function ActionsCell({
  item, tile, robot, busy, rechecking, zh, onPower, onRecheck, onRejoin, onDetails,
}: Pick<
  RowProps, "item" | "busy" | "rechecking" | "zh" | "onPower" | "onRecheck" | "onRejoin" | "onDetails"
> & { tile: StationTileState; robot: boolean }) {
  return (
    <span role="cell" className="stations-table-actions">
      {robot && tile.phase === "Bound" && robotPowerActions.map((action) => (
        <RobotPowerButton
          key={action.action}
          item={action}
          powerNow={tile.power}
          disabled={busy}
          zh={zh}
          onPress={(pressed, label) => onPower(item, pressed, label)}
        />
      ))}
      {tile.phase === "Offline" && (
        <RecoveryButtons item={item} rechecking={rechecking} zh={zh} onRecheck={onRecheck} onRejoin={onRejoin} />
      )}
      <button
        id={stationExpanderID(item)}
        type="button"
        className="stations-table-details"
        aria-haspopup="dialog"
        onClick={() => onDetails(item)}
      >
        {bilingual(zh)("详情", "Details")}
      </button>
    </span>
  );
}

function StationRow(row: RowProps) {
  const { item, meta, now, zh } = row;
  const t = bilingual(zh);
  // The card's rule: power and camera states of a robot the plane does not see are only its last report.
  const tile = stationTileState(item, item.labels);
  const { phase, offline } = tile;
  const robot = isRobotNode(item.labels) && phase !== "Retired";
  const alertLabel = fleetAlertLabel(meta, zh);
  return (
    <div
      role="row"
      aria-rowindex={row.rowIndex}
      className="stations-table-row stations-table-columns"
      data-severity={meta.alertSeverity}
    >
      <IdentityCells {...row} robot={robot} />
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
      <span role="cell">{robot ? <PowerPill tile={tile} zh={zh} /> : "—"}</span>
      <span role="cell">
        {robot ? (
          <CameraButton item={item} cameraFault={meta.cameraFault} offline={offline} zh={zh} onPreview={row.onPreview} />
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
      <ActionsCell {...row} tile={tile} robot={robot} />
    </div>
  );
}

// The scroll area and the rows of a list of rowCount in view in it.
function useVisibleRows(rowCount: number) {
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
  // A filter can shorten the list under the scroll position before the browser reports the new one.
  const boundedTop = Math.min(scrollTop, Math.max(0, rowCount * ROW_HEIGHT - height));
  const visible = computeVirtualWindow({
    totalCount: rowCount,
    scrollTop: boundedTop,
    viewportHeight: height,
    rowHeight: ROW_HEIGHT,
    overscan: 8,
  });
  return { ref, setScrollTop, ...visible };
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
  const { ref, setScrollTop, startIndex, endIndex, offsetTop, totalHeight } = useVisibleRows(items.length);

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
              const key = keyOf(item);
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
