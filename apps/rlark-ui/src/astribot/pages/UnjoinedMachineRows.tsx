import type { NodeJoin } from "../lib/nodeJoin";
import { machineStateLabel, machineUnseen, seenTime, unseenFor, type Machine, type MachineList } from "../lib/machine.js";
import { hasRegisteredRobotClass, machineNotTickable, machineReach, reachLabel, type Reach } from "../lib/machineReach.js";

export type ManualJoinRow = {
  join: NodeJoin;
  record: string;
  name: string;
  address: string;
  user: string;
  phase: string;
  stage: string;
};

export const machineKindLabel = (kind: Machine["machine_type"], zh: boolean) =>
  ({
    Robot: zh ? "机器人" : "Robot",
    Server: zh ? "服务器" : "Server",
    Unknown: zh ? "类型待确认" : "Unclassified",
  })[kind];

function ReachCell({
  zh,
  reach,
  machine,
  now,
}: {
  zh: boolean;
  reach: Reach;
  machine: Machine;
  now: number;
}) {
  const looked = machine.inspected_at
    ? zh
      ? `检查于 ${seenTime(machine.inspected_at, now)}`
      : `checked ${seenTime(machine.inspected_at, now)}`
    : "";
  const title = [reach.reason, reach.state === "fail" ? machine.message : "", looked]
    .filter(Boolean)
    .join(zh ? "；" : "; ");
  const pill = {
    ok: "status-online",
    fail: "status-failed",
    checking: "status-pending",
    unknown: "",
  }[reach.state];

  return (
    <span className="join-reach-cell" title={title}>
      {pill ? (
        <span className={`status ${pill}`}>
          <i />
          {reachLabel(reach.state, zh)}
        </span>
      ) : (
        <span className="muted">{reachLabel(reach.state, zh)}</span>
      )}
      {reach.state !== "ok" && (
        <small
          className={
            reach.state === "fail"
              ? "join-missing join-reach-reason"
              : "muted join-reach-reason"
          }
        >
          {reach.reason}
        </small>
      )}
      {reach.state === "ok" && looked && (
        <small className="muted join-reach-reason">{looked}</small>
      )}
    </span>
  );
}

export function ScannedMachineCard({
  zh,
  machine,
  classes,
  clusterID,
  now,
  selectable,
  checked,
  onToggle,
  onJoin,
  onViewProgress,
}: {
  zh: boolean;
  machine: Machine;
  classes: MachineList["classes"];
  clusterID: string;
  now: number;
  selectable: boolean;
  checked: boolean;
  onToggle: () => void;
  onJoin: () => void;
  onViewProgress: () => void;
}) {
  const hasClassMatch = hasRegisteredRobotClass(machine, classes);
  const reach = hasClassMatch ? machineReach(machine, zh) : undefined;
  const why =
    machine.admissible && machine.problem
      ? machineStateLabel(machine, zh)
      : hasClassMatch
        ? machineNotTickable(machine, zh)
        : "";
  const inProgress = machine.joining && machine.admit_cluster_id === clusterID;
  const kindTitle =
    machine.identity_reason ||
    (machine.machine_type === "Unknown"
      ? zh
        ? "只发现 SSH 入口，入网时确认设备类型。"
        : "Only SSH was discovered. Confirm the device type when joining."
      : undefined);

  return (
    <article
      className={`join-machine-card${machine.admissible ? "" : " is-disabled"}${inProgress ? " is-joining" : ""}${checked ? " is-selected" : ""}`}
    >
      <label className="join-machine-check">
        <input
          type="checkbox"
          aria-label={machine.serial || machine.name}
          title={why || undefined}
          checked={checked}
          disabled={!selectable}
          onChange={onToggle}
        />
      </label>
      <div className="join-machine-identity">
        <strong title={machine.serial || machine.name}>
          {machine.body_serial || machine.serial || machine.name}
        </strong>
        <small>
          {machine.node_class || (zh ? "无 NodeClass" : "No NodeClass")} ·{" "}
          <span className="mono" title={machine.host_key}>
            {machine.mac || machine.host_key || "—"}
          </span>
          <span className="join-source-tag">{zh ? "扫描" : "scanned"}</span>
        </small>
        <span
          className={`join-machine-kind is-${machine.machine_type.toLowerCase()}`}
          title={kindTitle}
        >
          {machineKindLabel(machine.machine_type, zh)}
          {machine.machine_model ? ` · ${machine.machine_model}` : ""}
          {machine.identity_verified === "False"
            ? zh
              ? " · 身份不匹配"
              : " · identity mismatch"
            : ""}
        </span>
      </div>
      <div className="join-machine-location">
        <strong>{machine.site || "—"}</strong>
        <small className="mono">{machine.address || "—"}</small>
        <small>
          {zh ? "最近发现" : "Seen"} {seenTime(machine.last_seen, now)}
          {machineUnseen(machine, now) && (
            <span className="join-missing">
              {" "}
              · {unseenFor(machine.last_seen, now, zh)}
            </span>
          )}
        </small>
      </div>
      <div className="join-machine-reach">
        {reach ? (
          <>
            <div className="join-reach-pair">
              <div>
                <small>Orin {zh ? "上联" : "entry"}</small>
                <ReachCell zh={zh} reach={reach.orin} machine={machine} now={now} />
              </div>
              <div>
                <small>x86 {zh ? "计算机" : "computer"}</small>
                <ReachCell zh={zh} reach={reach.x86} machine={machine} now={now} />
              </div>
            </div>
            {!inProgress && machine.admissible && machine.phase === "Admitted" && (
              <small className="join-reach-reason">
                {zh
                  ? "入网停住了，点击加入可重新发起入网"
                  : "Its join stopped: click Join to retry"}
              </small>
            )}
          </>
        ) : machine.port ? (
          <small className="muted">
            SSH · {zh ? `端口 ${machine.port}` : `port ${machine.port}`}
          </small>
        ) : null}
      </div>
      <div className="join-machine-state">
        {inProgress ? (
          <span className="status status-pending">
            <i />
            {zh ? "已在入网中" : "Joining"}
          </span>
        ) : machine.admissible ? (
          <span className="status status-online">
            <i />
            {zh ? "可加入" : "Ready to join"}
          </span>
        ) : (
          <span className="status status-failed">
            <i />
            {zh ? "暂不可加入" : "Cannot join yet"}
          </span>
        )}
        {why && <small className="join-machine-blocker">{why}</small>}
        {machine.node_name && (
          <small className="muted join-machine-node">{machine.node_name}</small>
        )}
      </div>
      <div className="join-machine-action">
        {inProgress ? (
          <button type="button" className="table-action-button" onClick={onViewProgress}>
            {zh ? "查看进度" : "View progress"}
          </button>
        ) : machine.admissible ? (
          <button
            type="button"
            className="table-action-button is-primary"
            disabled={!clusterID}
            onClick={onJoin}
          >
            {zh ? "加入" : "Join"}
          </button>
        ) : (
          <span className="muted">—</span>
        )}
      </div>
    </article>
  );
}

export function ManualSSHRow({
  zh,
  item,
  site,
  onOpen,
}: {
  zh: boolean;
  item: ManualJoinRow;
  site: string;
  onOpen: () => void;
}) {
  const failed = item.phase === "Failed";
  const statusClass = failed ? "status-failed" : "status-pending";
  return (
    <article className="join-machine-card is-manual">
      <span className="join-machine-check join-machine-check-empty" aria-hidden="true">
        —
      </span>
      <div className="join-machine-identity">
        <strong>{item.address}</strong>
        <small>
          {item.user}@{item.address}
          <span className="join-source-tag">{zh ? "手动" : "manual"}</span>
        </small>
      </div>
      <div className="join-machine-location">
        <strong>{site || "—"}</strong>
        <small>{zh ? "SSH 手动添加" : "Added over SSH"}</small>
      </div>
      <div className="join-machine-reach">
        <span className={`status ${statusClass}`}>
          <i />
          {failed
            ? zh
              ? "SSH 停住"
              : "SSH stopped"
            : zh
              ? "SSH 进行中"
              : "SSH joining"}
        </span>
        {item.stage && (
          <small className="join-reach-reason">
            {failed
              ? zh
                ? `停在 ${item.stage}`
                : `Stopped at ${item.stage}`
              : zh
                ? `当前 ${item.stage}`
                : `At ${item.stage}`}
          </small>
        )}
      </div>
      <div className="join-machine-state">
        <span className={`status ${statusClass}`}>
          <i />
          {failed ? (zh ? "失败" : "Failed") : zh ? "进行中" : "Running"}
        </span>
        {item.name !== item.address && (
          <small className="muted join-machine-node">{item.name}</small>
        )}
      </div>
      <div className="join-machine-action">
        <button type="button" className="table-action-button" onClick={onOpen}>
          {zh ? "打开 SSH 记录" : "Open SSH record"}
        </button>
      </div>
    </article>
  );
}
