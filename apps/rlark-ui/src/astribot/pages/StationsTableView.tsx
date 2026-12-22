import {
  useLayoutEffect,
  useRef,
  useState,
  type MouseEvent,
  type ReactNode,
} from "react";
import { Camera } from "lucide-react";
import { NodeName } from "../components/NodeName";
import type { CRDNode } from "../../types";
import {
  fleetAlertLabel,
  type FleetStation,
  type StationFleetMeta,
} from "../lib/stationFleet";
import { computeVirtualWindow } from "../lib/virtualWindow";
import {
  stationPhase,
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
import "./StationsTableView.css";

const ROW_HEIGHT = 50;

export const fleetKey = (item: FleetStation) =>
  `${item.metadata.namespace}/${item.metadata.name}`;

export function StationsTableView({
  items,
  metaByKey,
  nodesByKey,
  chosen,
  now,
  zh,
  restartBusy,
  recheckKey,
  onChoose,
  onPower,
  onPreview,
  holder,
  onDetails,
  onRecheck,
  onRejoin,
}: {
  items: FleetStation[];
  metaByKey: ReadonlyMap<string, StationFleetMeta>;
  nodesByKey: Record<string, CRDNode>;
  chosen: ReadonlySet<string>;
  now: number;
  zh: boolean;
  restartBusy: (item: FleetStation) => boolean;
  recheckKey: string;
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
}) {
  const viewport = useRef<HTMLDivElement>(null);
  const [height, setHeight] = useState(650);
  const [scrollTop, setScrollTop] = useState(0);

  useLayoutEffect(() => {
    const element = viewport.current;
    if (!element) return;
    const measure = () => {
      setHeight(element.clientHeight);
      setScrollTop(element.scrollTop);
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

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

  const columns = zh
    ? [
        "",
        "节点 / 集群",
        "型号 / 区域",
        "生命周期 / 告警",
        "电源 / 驱动",
        "相机",
        "运行 / 上报 / 重启",
        "快捷操作",
      ]
    : [
        "",
        "Node / Cluster",
        "Model / Zone",
        "Lifecycle / Alert",
        "Power / Driver",
        "Camera",
        "Uptime / Report / Reboots",
        "Quick actions",
      ];

  return (
    <div
      className="stations-fleet-table"
      role="table"
      aria-label={zh ? "场站列表" : "Station list"}
      aria-rowcount={items.length + 1}
    >
      <div
        className="stations-table-scroll"
        ref={viewport}
        tabIndex={0}
        onScroll={(event) => setScrollTop(event.currentTarget.scrollTop)}
      >
        <div
          className="stations-table-head stations-table-columns"
          role="row"
          aria-rowindex={1}
        >
          {columns.map((column, index) => (
            <span key={index} role="columnheader">
              {column}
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
              const meta = metaByKey.get(key)!;
              const phase = stationPhase(item);
              const robot = isRobotNode(item.labels) && phase !== "Retired";
              const power = robotPowerState(item.labels);
              // The card's rule: power and camera states of a robot the plane does not see are only its last report.
              const offline = !meta.vendorHeld && phase !== "Bound";
              const powerTone = offline
                ? "offline"
                : meta.powerBucket === "running" ? "ready" : meta.powerBucket;
              const lastSeen = meta.heartbeatMs
                ? new Date(meta.heartbeatMs)
                : undefined;
              const alertLabel = fleetAlertLabel(meta, zh);
              const cameraKnown = Boolean(
                item.site?.cameras || item.annotations?.["rlark.io/cameras"],
              );
              const preview = (event: MouseEvent<HTMLButtonElement>) =>
                onPreview(item, event.currentTarget);
              return (
                <div
                  key={key}
                  role="row"
                  aria-rowindex={startIndex + index + 2}
                  className="stations-table-row stations-table-columns"
                  data-severity={meta.alertSeverity}
                >
                  <span role="cell">
                    {(robot || item.labels?.["rlark.io/robot-holder"]) && (
                      <input
                        type="checkbox"
                        checked={chosen.has(key)}
                        aria-label={
                          zh
                            ? `选中 ${item.metadata.name}`
                            : `Select ${item.metadata.name}`
                        }
                        onChange={(event) =>
                          onChoose(item, event.target.checked)
                        }
                      />
                    )}
                  </span>
                  <span role="cell">
                    <strong>
                      <NodeName
                        node={nodesByKey[key] ?? { metadata: item.metadata }}
                      />
                    </strong>
                    <small>{item.clusterName || item.metadata.namespace}</small>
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
                      <small
                        className="stations-table-alert"
                        title={alertLabel}
                      >
                        {alertLabel}
                      </small>
                    )}
                  </span>
                  <span role="cell">
                    {robot ? (
                      <span
                        className={`station-tile-pill is-actual is-${powerTone}`}
                      >
                        {offline
                          ? zh ? "离线" : "Offline"
                          : robotPowerShortLabel(power, zh) || (zh ? "未上报" : "No report")}
                      </span>
                    ) : (
                      "—"
                    )}
                  </span>
                  <span role="cell">
                    {robot ? (
                      <button
                        type="button"
                        className={`stations-camera-health${meta.cameraFault && !offline ? " is-fault" : ""}`}
                        aria-haspopup="dialog"
                        onClick={preview}
                      >
                        <Camera size={14} />
                        {offline
                          ? zh
                            ? "离线"
                            : "Offline"
                          : meta.cameraFault
                          ? zh
                            ? "异常"
                            : "Fault"
                          : cameraKnown
                            ? zh
                              ? "预览"
                              : "Preview"
                            : zh
                              ? "未上报"
                              : "No report"}
                      </button>
                    ) : (
                      "—"
                    )}
                  </span>
                  <span role="cell" className="stations-table-times">
                    <strong>
                      {stationUptime(item.status?.node?.bootTime, now, zh)} ·{" "}
                      {meta.restarts} {zh ? "次" : "reboots"}
                    </strong>
                    <small title={lastSeen?.toLocaleString()}>
                      {lastSeen?.toLocaleTimeString(zh ? "zh-CN" : "en-GB") ??
                        "—"}
                    </small>
                  </span>
                  <span role="cell" className="stations-table-actions">
                    {robot &&
                      phase === "Bound" &&
                      robotPowerActions.map((itemAction) => {
                        const blocked = robotPowerActionBlocked(
                          itemAction.action,
                          power,
                          zh,
                        );
                        const label = zh ? itemAction.zh : itemAction.en;
                        return (
                          <button
                            key={itemAction.action}
                            type="button"
                            disabled={restartBusy(item) || Boolean(blocked)}
                            title={blocked || label}
                            onClick={() => onPower(item, itemAction.action, label)}
                          >
                            {label}
                          </button>
                        );
                      })}
                    {phase === "Offline" && (
                      <>
                        <button
                          type="button"
                          disabled={recheckKey === key}
                          onClick={() => onRecheck(item)}
                        >
                          {zh ? "重新检测" : "Re-check"}
                        </button>
                        <button type="button" onClick={() => onRejoin(item)}>
                          {zh ? "重新接入" : "Rejoin"}
                        </button>
                      </>
                    )}
                    <button
                      id={`station-expand-${item.metadata.namespace}-${item.metadata.name}`}
                      type="button"
                      className="stations-table-details"
                      aria-haspopup="dialog"
                      onClick={() => onDetails(item)}
                    >
                      {zh ? "详情" : "Details"}
                    </button>
                  </span>
                </div>
              );
            })}
          </div>
        </div>
      </div>
    </div>
  );
}
