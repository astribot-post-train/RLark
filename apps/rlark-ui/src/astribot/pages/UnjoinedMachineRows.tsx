import { StatusPill } from "../components/StatusPill";
import { bilingual } from "../i18n";
import { seenTime, unseenFor } from "../lib/format";
import { machineStateLabel, machineUnseen, type Machine, type MachineList } from "../lib/machine.js";
import { hasRegisteredRobotClass, machineNotTickable, machineReach, reachLabel, type Reach } from "../lib/machineReach.js";
import { joiningCluster, machineKindLabel, type ManualJoinRow } from "../lib/machineSelection";

const reachPills = {
  ok: "status-online",
  fail: "status-failed",
  checking: "status-pending",
  unknown: "",
};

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
  const t = bilingual(zh);
  const inspectedAt = machine.inspected_at && seenTime(machine.inspected_at, now);
  const looked = inspectedAt ? t(`检查于 ${inspectedAt}`, `checked ${inspectedAt}`) : "";
  const failed = reach.state === "fail";
  const title = [reach.reason, failed ? machine.message : "", looked]
    .filter(Boolean)
    .join(t("；", "; "));
  const pill = reachPills[reach.state];
  const label = reachLabel(reach.state, zh);

  return (
    <span className="join-reach-cell" title={title}>
      {pill ? (
        <StatusPill tone={pill}>{label}</StatusPill>
      ) : (
        <span className="muted">{label}</span>
      )}
      {reach.state !== "ok" && (
        <small className={`${failed ? "join-missing" : "muted"} join-reach-reason`}>
          {reach.reason}
        </small>
      )}
      {reach.state === "ok" && looked && (
        <small className="muted join-reach-reason">{looked}</small>
      )}
    </span>
  );
}

function IdentityColumn({ zh, machine }: { zh: boolean; machine: Machine }) {
  const t = bilingual(zh);
  const unknownKind =
    machine.machine_type === "Unknown"
      ? t(
          "只发现 SSH 入口，入网时确认设备类型。",
          "Only SSH was discovered. Confirm the device type when joining.",
        )
      : undefined;
  return (
    <div className="join-machine-identity">
      <strong title={machine.serial || machine.name}>
        {machine.body_serial || machine.serial || machine.name}
      </strong>
      <small>
        {machine.node_class || t("无 NodeClass", "No NodeClass")} ·{" "}
        <span className="mono" title={machine.host_key}>
          {machine.mac || machine.host_key || "—"}
        </span>
        <span className="join-source-tag">{t("扫描", "scanned")}</span>
      </small>
      <span
        className={`join-machine-kind is-${machine.machine_type.toLowerCase()}`}
        title={machine.identity_reason || unknownKind}
      >
        {machineKindLabel(machine.machine_type, zh)}
        {machine.machine_model ? ` · ${machine.machine_model}` : ""}
        {machine.identity_verified === "False" ? t(" · 身份不匹配", " · identity mismatch") : ""}
      </span>
    </div>
  );
}

function LocationColumn({ zh, machine, now }: { zh: boolean; machine: Machine; now: number }) {
  return (
    <div className="join-machine-location">
      <strong>{machine.site || "—"}</strong>
      <small className="mono">{machine.address || "—"}</small>
      <small>
        {bilingual(zh)("最近发现", "Seen")} {seenTime(machine.last_seen, now)}
        {machineUnseen(machine, now) && (
          <span className="join-missing">
            {" "}
            · {unseenFor(machine.last_seen, now, zh)}
          </span>
        )}
      </small>
    </div>
  );
}

// A robot of a known class is logged in to on both computers; of another machine only the SSH port is known.
function ReachColumn({
  zh,
  machine,
  reach,
  joinStopped,
  now,
}: {
  zh: boolean;
  machine: Machine;
  reach: ReturnType<typeof machineReach> | undefined;
  joinStopped: boolean;
  now: number;
}) {
  const t = bilingual(zh);
  return (
    <div className="join-machine-reach">
      {reach && (
        <div className="join-reach-pair">
          <div>
            <small>Orin {t("上联", "entry")}</small>
            <ReachCell zh={zh} reach={reach.orin} machine={machine} now={now} />
          </div>
          <div>
            <small>x86 {t("计算机", "computer")}</small>
            <ReachCell zh={zh} reach={reach.x86} machine={machine} now={now} />
          </div>
        </div>
      )}
      {reach && joinStopped && (
        <small className="join-reach-reason">
          {t("入网停住了，点击加入可重新发起入网", "Its join stopped: click Join to retry")}
        </small>
      )}
      {!reach && Boolean(machine.port) && (
        <small className="muted">SSH · {t(`端口 ${machine.port}`, `port ${machine.port}`)}</small>
      )}
    </div>
  );
}

function StateColumn({
  zh,
  machine,
  inProgress,
  blocker,
}: {
  zh: boolean;
  machine: Machine;
  inProgress: boolean;
  blocker: string;
}) {
  const t = bilingual(zh);
  const idleState = machine.admissible ? "ready" : "blocked";
  const pills = {
    joining: ["status-pending", t("已在入网中", "Joining")],
    ready: ["status-online", t("可加入", "Ready to join")],
    blocked: ["status-failed", t("暂不可加入", "Cannot join yet")],
  };
  const [tone, label] = pills[inProgress ? "joining" : idleState];
  return (
    <div className="join-machine-state">
      <StatusPill tone={tone}>{label}</StatusPill>
      {blocker && <small className="join-machine-blocker">{blocker}</small>}
      {machine.node_name && (
        <small className="muted join-machine-node">{machine.node_name}</small>
      )}
    </div>
  );
}

function JoinAction({
  zh,
  machine,
  inProgress,
  joinDisabled,
  onJoin,
  onViewProgress,
}: {
  zh: boolean;
  machine: Machine;
  inProgress: boolean;
  joinDisabled: boolean;
  onJoin: () => void;
  onViewProgress: () => void;
}) {
  const t = bilingual(zh);
  if (inProgress) {
    return (
      <button type="button" className="table-action-button" onClick={onViewProgress}>
        {t("查看进度", "View progress")}
      </button>
    );
  }
  if (!machine.admissible) return <span className="muted">—</span>;
  return (
    <button
      type="button"
      className="table-action-button is-primary"
      disabled={joinDisabled}
      onClick={onJoin}
    >
      {t("加入", "Join")}
    </button>
  );
}

// What keeps the machine from being joined, or did last time; a machine of no known class says nothing of itself.
function joinBlocker(machine: Machine, knownClass: boolean, zh: boolean) {
  if (machine.admissible && machine.problem) return machineStateLabel(machine, zh);
  return knownClass ? machineNotTickable(machine, zh) : "";
}

type ScannedMachineCardProps = {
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
};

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
}: ScannedMachineCardProps) {
  const reach = hasRegisteredRobotClass(machine, classes) ? machineReach(machine, zh) : undefined;
  const inProgress = joiningCluster(machine, clusterID);
  const blocker = joinBlocker(machine, Boolean(reach), zh);
  const className = [
    "join-machine-card",
    !machine.admissible && "is-disabled",
    inProgress && "is-joining",
    checked && "is-selected",
  ]
    .filter(Boolean)
    .join(" ");

  return (
    <article className={className}>
      <label className="join-machine-check">
        <input
          type="checkbox"
          aria-label={machine.serial || machine.name}
          title={blocker || undefined}
          checked={checked}
          disabled={!selectable}
          onChange={onToggle}
        />
      </label>
      <IdentityColumn zh={zh} machine={machine} />
      <LocationColumn zh={zh} machine={machine} now={now} />
      <ReachColumn
        zh={zh}
        machine={machine}
        reach={reach}
        joinStopped={!inProgress && machine.admissible && machine.phase === "Admitted"}
        now={now}
      />
      <StateColumn zh={zh} machine={machine} inProgress={inProgress} blocker={blocker} />
      <div className="join-machine-action">
        <JoinAction
          zh={zh}
          machine={machine}
          inProgress={inProgress}
          joinDisabled={!clusterID}
          onJoin={onJoin}
          onViewProgress={onViewProgress}
        />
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
  const t = bilingual(zh);
  const failed = item.phase === "Failed";
  const tone = failed ? "status-failed" : "status-pending";
  const text = failed
    ? {
        join: t("SSH 停住", "SSH stopped"),
        stage: t(`停在 ${item.stage}`, `Stopped at ${item.stage}`),
        state: t("失败", "Failed"),
      }
    : {
        join: t("SSH 进行中", "SSH joining"),
        stage: t(`当前 ${item.stage}`, `At ${item.stage}`),
        state: t("进行中", "Running"),
      };
  return (
    <article className="join-machine-card is-manual">
      <span className="join-machine-check join-machine-check-empty" aria-hidden="true">
        —
      </span>
      <div className="join-machine-identity">
        <strong>{item.address}</strong>
        <small>
          {item.user}@{item.address}
          <span className="join-source-tag">{t("手动", "manual")}</span>
        </small>
      </div>
      <div className="join-machine-location">
        <strong>{site || "—"}</strong>
        <small>{t("SSH 手动添加", "Added over SSH")}</small>
      </div>
      <div className="join-machine-reach">
        <StatusPill tone={tone}>{text.join}</StatusPill>
        {item.stage && <small className="join-reach-reason">{text.stage}</small>}
      </div>
      <div className="join-machine-state">
        <StatusPill tone={tone}>{text.state}</StatusPill>
        {item.name !== item.address && (
          <small className="muted join-machine-node">{item.name}</small>
        )}
      </div>
      <div className="join-machine-action">
        <button type="button" className="table-action-button" onClick={onOpen}>
          {t("打开 SSH 记录", "Open SSH record")}
        </button>
      </div>
    </article>
  );
}
