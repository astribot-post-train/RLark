import { House, OctagonX, Power } from "lucide-react";
import { createPortal } from "react-dom";
import type { CRDNode } from "../../types";
import { hasNodeCategory } from "../../utils/nodes";
import { homeBlocked } from "../lib/robotPose";
import {
  controlledRobot,
  heldByVendor,
  type ControlledRobot,
  type RobotPowerDesired,
} from "../lib/siteNodeDisplay";
import { confirmInPage, useConfirmHost } from "./ConfirmDialog";
import { askHome, askStop, usePoseViews } from "./useRobotPose";
import { useRobotPower, type RobotPower } from "./useRobotPower";
import "./robotControls.css";

export const homeCaution = (zh: boolean) =>
  zh
    ? "按下后不用按住，关掉页面也会走完；软件不看人和物。现场清场，手放在急停上。"
    : "No need to hold it: the movement goes on even if this page is closed, and the software sees no people or objects. Clear the area and keep a hand on the emergency stop.";

// 初始姿势 in one press: one robot moves at once; for several the dialog lists which move and which cannot and why, and
// exactly the listed ones are asked.
export function RobotPoseButton({
  robots,
  zh,
}: {
  robots: ControlledRobot[];
  zh: boolean;
}) {
  const views = usePoseViews(robots, zh);
  const reasons = robots.map((robot, index) =>
    homeBlocked(robot, views[index], zh),
  );
  const able = robots.filter((_, index) => !reasons[index]);
  const refused = robots.flatMap((robot, index) =>
    reasons[index]
      ? [
          zh
            ? `${robot.node}（${reasons[index]}）`
            : `${robot.node} (${reasons[index]})`,
        ]
      : [],
  );
  const several = robots.length > 1;
  const caution = homeCaution(zh);
  const press = async () => {
    const label = zh
      ? `回位：${able.length} 台`
      : `Home: ${able.length} robots`;
    const list = (title: string, names: string[]) =>
      names.length ? `${title}${names.join(zh ? "、" : ", ")}\n` : "";
    if (
      several &&
      !(await confirmInPage(
        `${label}\n\n${list(
          zh ? "会动：" : "Moving: ",
          able.map((robot) => robot.node),
        )}${list(zh ? "不能动：" : "Not moving: ", refused)}${caution}`,
        label,
        zh,
        true,
      ))
    )
      return;
    await askHome(able);
  };
  return (
    <button
      type="button"
      className="secondary-button robot-pose-button"
      disabled={!able.length}
      onClick={() => void press()}
      title={
        able.length
          ? caution
          : `${zh ? "回位不可用" : "Home unavailable"}${refused.length ? (zh ? "：" : ": ") + (several ? refused.join(zh ? "、" : ", ") : reasons[0]) : ""}`
      }
    >
      <House size={14} />
      {several
        ? zh
          ? `一起回位（${robots.length} 台）`
          : `Home (${robots.length})`
        : zh
          ? "回位"
          : "Home"}
    </button>
  );
}

// Stops the robots' home movement at once, without a question. Red while one of them moves or may; those whose
// emergency stop must be pressed are named beside it.
export function RobotStopButton({
  robots,
  zh,
  all = false,
  disabled = false,
}: {
  robots: ControlledRobot[];
  zh: boolean;
  all?: boolean;
  disabled?: boolean;
}) {
  const views = usePoseViews(robots, zh);
  const emergencies = all
    ? robots.flatMap((robot, index) =>
        views[index]?.tone === "emergency"
          ? [`${robot.node}: ${views[index].text}`]
          : [],
      )
    : [];
  return (
    <>
      <button
        type="button"
        className={`secondary-button robot-stop-button${views.some((view) => view?.moving) ? " is-moving" : ""}`}
        disabled={disabled || !robots.length}
        title={
          zh
            ? "立即停止回位；停止到不了机器人时按急停"
            : "Stops the home movement at once; press the emergency stop if it does not reach the robot"
        }
        onClick={() => void askStop(robots)}
      >
        <OctagonX size={14} />
        {all
          ? zh
            ? `全部停止（${robots.length} 台）`
            : `Stop all (${robots.length})`
          : zh
            ? "停止"
            : "Stop"}
      </button>
      {emergencies.length > 0 && (
        <small role="alert" className="robot-controls-error">
          {emergencies.join(zh ? "；" : "; ")}
        </small>
      )}
    </>
  );
}

// Where one robot's home movement stands.
export function RobotPoseStatus({
  robot,
  zh,
}: {
  robot: ControlledRobot;
  zh: boolean;
}) {
  const [view] = usePoseViews([robot], zh);
  return view ? (
    <small
      className={`robot-pose-status is-${view.tone}`}
      role={
        view.tone === "emergency" || view.tone === "alert" ? "alert" : "status"
      }
      title={view.text}
    >
      {view.text}
    </small>
  ) : null;
}

// The robot buttons of a page: power on and start the driver, stop the driver and power off, and home, for the chosen
// robots of those shown; stop is for all of them. single is a page of one robot: no count of chosen ones; showCount is
// off where the page's own count says the same, showStop where the page has its own stop, showHome where the page homes
// its robots by their desired pose instead.
export function RobotControls({
  robots,
  chosen,
  power,
  zh,
  single = false,
  showMessage = true,
  showCount = true,
  showStop = true,
  showHome = true,
}: {
  robots: ControlledRobot[];
  chosen: ControlledRobot[];
  power: RobotPower;
  zh: boolean;
  single?: boolean;
  showMessage?: boolean;
  showCount?: boolean;
  showStop?: boolean;
  showHome?: boolean;
}) {
  const views = usePoseViews(chosen, zh);
  const confirmHost = useConfirmHost();
  const stop = showStop && (
    <RobotStopButton robots={robots} zh={zh} all={!single} />
  );
  const alerts = single
    ? []
    : chosen.flatMap((robot, index) =>
        views[index]?.tone === "alert"
          ? [`${robot.node}: ${views[index].text}`]
          : [],
      );
  const press = (desired: RobotPowerDesired, label: string) =>
    void power.set(
      chosen.map(({ key, node, namespace }) => ({ key, node, namespace })),
      { desired, action: desired === "off" ? "power_off" : "power_on", label },
    );
  const up = zh ? "上电并启动驱动" : "Power on and start driver";
  const down = zh ? "关闭驱动并下电" : "Stop driver and power off";
  return (
    <div
      className="robot-controls"
      role="group"
      aria-label={zh ? "机器人控制" : "Robot controls"}
    >
      <Power size={14} />
      {showCount && (
        <span>
          {single
            ? zh
              ? "机器人"
              : "Robot"
            : zh
              ? `机器人：已选 ${chosen.length} / ${robots.length} 台`
              : `Robots: ${chosen.length} of ${robots.length} chosen`}
        </span>
      )}
      <button
        type="button"
        className="secondary-button"
        disabled={chosen.length === 0}
        onClick={() => press("ready", up)}
      >
        {up}
      </button>
      <button
        type="button"
        className="secondary-button"
        disabled={chosen.length === 0}
        onClick={() => press("off", down)}
      >
        {down}
      </button>
      {showHome && <RobotPoseButton robots={chosen} zh={zh} />}
      {confirmHost ? createPortal(stop, confirmHost) : stop}
      {single && <RobotPoseStatus robot={robots[0]} zh={zh} />}
      {alerts.length > 0 && (
        <small role="alert" className="robot-controls-error">
          {alerts.join(zh ? "；" : "; ")}
        </small>
      )}
      {showMessage && power.message && (
        <small role="status">{power.message}</small>
      )}
    </div>
  );
}

// The controls of one robot's node page; nothing for a node that is not a robot.
export function RobotNodeControls({
  node,
  zh,
}: {
  node: CRDNode;
  zh: boolean;
}) {
  const power = useRobotPower(zh);
  if (!hasNodeCategory(node, "robot") || heldByVendor(node)) return null;
  const robot = controlledRobot(node);
  return (
    <RobotControls
      robots={[robot]}
      chosen={[robot]}
      power={power}
      zh={zh}
      single
    />
  );
}
