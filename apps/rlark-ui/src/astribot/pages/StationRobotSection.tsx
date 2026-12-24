import { Power } from "lucide-react";
import type { StationItem } from "../api";
import { NodeCameras } from "../components/NodeCameras";
import { RobotPoseButton, RobotPoseStatus, RobotStopButton } from "../components/RobotControls";
import { StatusPill } from "../components/StatusPill";
import { bilingual } from "../i18n";
import type { CameraView } from "../lib/cameras";
import {
  robotMaintenanceLabel,
  robotMaintenanceState,
  robotPowerActions,
  robotPowerDesired,
  robotPowerState,
  robotPowerStateClass,
  robotPowerStateLabel,
  robotSelfCheckLabel,
  robotSelfCheckState,
  type ControlledRobot,
  type RobotPowerAction,
} from "../lib/robotPower.js";
import { robotRepair, robotRepairStepLabel, type RobotRepair } from "../lib/robotRepair";
import type { SiteNode } from "../lib/siteNodeDisplay";

type OnPower = (action: RobotPowerAction, label: string) => void;

// In the order an operator works through them: up, then down again.
const powerSequence = (["power_on", "driver_on", "driver_off", "power_off"] as const).map(
  (action) => robotPowerActions.find((item) => item.action === action)!,
);

const selfCheckClasses: Record<string, string> = { ok: "status-online", failed: "status-failed" };

function formatClock(seconds: number | null | undefined, zh: boolean): string {
  return seconds
    ? new Date(seconds * 1000).toLocaleTimeString(zh ? "zh-CN" : "en-GB", { hour12: false })
    : "—";
}

function RobotPowerFacts({ labels, zh }: { labels?: Record<string, string>; zh: boolean }) {
  const t = bilingual(zh);
  const powerNow = robotPowerState(labels);
  const powerDesired = robotPowerDesired(labels);
  const selfCheck = robotSelfCheckState(labels);
  const maintenance = robotMaintenanceState(labels);
  return (
    <div className="station-detail-power-facts">
      <span>
        <small>{t("期望", "Desired")}</small>
        <strong>{robotPowerStateLabel(powerDesired, zh)}</strong>
      </span>
      <span>
        <small>{t("现在", "Now")}</small>
        {powerNow ? (
          <StatusPill tone={robotPowerStateClass(powerNow)}>
            {robotPowerStateLabel(powerNow, zh)}
          </StatusPill>
        ) : (
          <span className="muted">{t("插件未上报", "No Addon report")}</span>
        )}
      </span>
      <span>
        <small>{t("自检", "Self-check")}</small>
        {selfCheck ? (
          <StatusPill tone={selfCheckClasses[selfCheck] ?? "status-pending"}>
            {robotSelfCheckLabel(selfCheck, zh)}
          </StatusPill>
        ) : (
          <span className="muted">{t("未上报", "No report")}</span>
        )}
      </span>
      {maintenance && (
        <span>
          <small>{t("维护", "Maintenance")}</small>
          <StatusPill tone="status-pending">{robotMaintenanceLabel(maintenance, zh)}</StatusPill>
        </span>
      )}
    </div>
  );
}

function RecentRepairs({ history, zh }: { history: RobotRepair["history"]; zh: boolean }) {
  const t = bilingual(zh);
  const repairs = history
    .map((item) => {
      const steps = item.steps.map((step) => robotRepairStepLabel(step, zh)).join("→");
      const phase = t(`（${item.phase}）`, ` (${item.phase})`);
      return `${formatClock(item.started_at, zh)} ${item.cause} → ${steps}${phase}`;
    })
    .join(t("；", "; "));
  return (
    <small>
      {t("近几次：", "Recent: ")}
      {repairs}
    </small>
  );
}

function RobotRepairHistory({ repair, zh }: { repair: RobotRepair; zh: boolean }) {
  const t = bilingual(zh);
  const waiting = repair.phase === "waiting" ? ` · ${t("等待：", "waiting: ")}${repair.waiting}` : "";
  return (
    <div className="station-detail-diagnostics">
      <h5>
        {t("自动修复", "Automatic repair")} · {repair.phase} · {repair.cause}
        {waiting}
      </h5>
      <ol>
        {repair.steps.map((step, index) => (
          <li key={index}>
            <strong>
              {formatClock(step.at, zh)} {robotRepairStepLabel(step.step, zh)} ·{" "}
              {step.result || "…"}
              {step.verdict ? ` · ${step.verdict}` : ""}
            </strong>
            {step.evidence && (
              <small>
                <code className="inline-code">{step.evidence}</code>
              </small>
            )}
          </li>
        ))}
      </ol>
      {repair.history.length > 1 && <RecentRepairs history={repair.history} zh={zh} />}
    </div>
  );
}

function RobotActions({
  poseRobot,
  zh,
  onPower,
}: {
  poseRobot: ControlledRobot;
  zh: boolean;
  onPower: OnPower;
}) {
  return (
    <div className="station-detail-action-row">
      {powerSequence.map((item) => {
        const label = bilingual(zh)(item.zh, item.en);
        return (
          <button
            key={item.action}
            type="button"
            className="secondary-button"
            onClick={() => onPower(item.action, label)}
          >
            {label}
          </button>
        );
      })}
      <RobotPoseButton robots={[poseRobot]} zh={zh} />
      <RobotStopButton robots={[poseRobot]} zh={zh} />
      <RobotPoseStatus robot={poseRobot} zh={zh} />
    </div>
  );
}

function PowerRules({ zh }: { zh: boolean }) {
  const t = bilingual(zh);
  return (
    <details className="station-detail-rules">
      <summary>{t("电源与维护规则", "Power and maintenance rules")}</summary>
      <p>
        {t(
          "期望状态保存在节点上；该上电没电或该运行的驱动停止时会自动恢复。急停或硬件故障时不会重拉。机器人正被 Run 使用时，下电和停驱动不等它结束，会立即打断它；先停驱动、等手臂落下，再下电。",
          "The desired state stays on the Node and is reconciled when power or the driver is unexpectedly lost. It is not restored during an emergency stop or hardware fault. Power-off and driver-off do not wait for a Run that is using the robot: they interrupt it at once. The driver stops first, the arms sink, then the power goes off.",
        )}
      </p>
    </details>
  );
}

export function StationRobotSection({
  station,
  siteNode,
  labels,
  powerNote,
  repairNote,
  cameraActive,
  zh,
  onPower,
  onZoom,
}: {
  station: StationItem;
  siteNode?: SiteNode;
  labels?: Record<string, string>;
  powerNote?: string;
  // The annotation rlark.io/repair: the robot's repair pipeline (repair.py).
  repairNote?: string;
  // False while the camera zoom dialog owns the picture: the wall pauses its loops and resumes on return.
  cameraActive: boolean;
  zh: boolean;
  onPower: OnPower;
  onZoom: (view: CameraView, trigger: HTMLElement) => void;
}) {
  const t = bilingual(zh);
  const { name, namespace } = station.metadata;
  const repair = robotRepair(repairNote);
  const poseRobot = { key: `${namespace}/${name}`, node: name, namespace, labels, powerNote };
  return (
    <section className="station-detail-robot" aria-label={t("机器人", "Robot")}>
      <div className="station-detail-robot-head">
        <h4>
          <Power size={14} aria-hidden="true" />
          {t("机器人电源", "Robot power")}
        </h4>
        <RobotPowerFacts labels={labels} zh={zh} />
      </div>
      <RobotActions poseRobot={poseRobot} zh={zh} onPower={onPower} />
      {repair && repair.phase !== "idle" && <RobotRepairHistory repair={repair} zh={zh} />}
      {powerNote && (
        <p className="station-detail-power-note">
          <strong>{t("电源服务：", "Power service: ")}</strong>
          {powerNote}
        </p>
      )}
      <PowerRules zh={zh} />
      <NodeCameras
        node={name}
        namespace={namespace}
        labels={labels}
        published={siteNode?.cameras}
        zh={zh}
        heading={t("实时相机", "Live cameras")}
        onOpen={onZoom}
        active={cameraActive}
      />
    </section>
  );
}
