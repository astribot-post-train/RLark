import { bilingual, type ZhEn } from "../i18n.js";
import { vendorCodesLabel } from "./vendorCodes.js";

// The vendor's code of a self-collision its check foresees.
const SELF_COLLISION = "16200000";

const collisionAdvice: ZhEn = ["：会自碰，先把手臂拖开", ": it would collide with itself; drag its arms apart first"];

const reasons: Record<string, ZhEn> = {
  not_found: ["没有这个节点", "no such node"],
  no_power_service: ["没有电源服务", "no power service"],
  held_by_vendor: ["归厂商使用", "held by its vendor"],
  superseded: ["后来的请求已经写入", "a later request is written already"],
  not_started: ["机器人没有受理", "the robot did not take it"],
  vendor_monitor_down: [
    "厂商监控没有应答",
    "the vendor's monitor does not answer",
  ],
  desired: ["期望不是“驱动在跑”", "its desired state is not driver running"],
  estop: ["急停按下", "emergency stop pressed"],
  fault: ["硬件报错", "hardware error"],
  not_powered: ["未上电", "not powered"],
  driver_not_running: ["驱动没在跑", "driver not running"],
  teleoperation: ["在遥操作", "being teleoperated"],
  restarting: ["整机重启中", "restarting"],
  repairing: ["正在自动修复", "being repaired"],
  joints_not_read: ["读不到关节", "the joints are not read"],
  claimed: ["被 Run 占着", "held by a Run"],
  taken: ["RLark 正在接管，Run 暂不能上电", "RLark is taking it over; a Run brings nothing up"],
  in_use: ["正在被使用", "in use"],
  maintenance: ["在做维护", "under maintenance"],
  moving: ["正在移动", "moving"],
  just_stopped: [
    "刚停止，5 秒内不起动",
    "just stopped; nothing starts for 5 s",
  ],
  expired: [
    "起动到得太晚，没有执行",
    "the start came too late and was not done",
  ],
  control_unknown: [
    "厂商控制进程没有应答",
    "the vendor's control process does not answer",
  ],
  control_source: ["控制权在别处", "controlled from elsewhere"],
  control_not_ready: [
    "厂商控制进程没就绪",
    "the vendor's control process is not ready",
  ],
  control_not_taken: ["没取到控制权", "control was not obtained"],
  control_lost: ["控制权被拿走", "control was taken away"],
  joints_lost: ["读不到关节", "the joints are not read"],
  service_restarted: ["电源服务重启", "the power service restarted"],
  stop: ["按了停止", "stop pressed"],
  operator_hold_expired: ["按住移动已结束", "the operator's hold-to-move ended"],
  driver_off: ["关驱动", "driver stopped"],
  power_off: ["下电", "powered off"],
  shut_down: ["关机", "shut down"],
  restart: ["整机重启", "restarted"],
  bring_up: ["Run 接手", "a Run took over"],
  not_arrived: ["没到位", "did not arrive"],
  not_stopped: ["停不下来，按急停", "does not stop: press the emergency stop"],
  vendor_failed: ["厂商没有应答起动", "the vendor did not answer the start"],
  roll_call_busy: ["已有点名正在进行", "a roll call is already active"],
  roll_call_home_failed: ["未确认到达 Home", "Home was not confirmed"],
  roll_call_home_timeout: ["回位超时", "Home timed out"],
  roll_call_adapter_failed: [
    "点名硬件适配器故障",
    "the roll call hardware adapter failed",
  ],
  roll_call_storage_unavailable: [
    "无法保存点名状态",
    "roll call state could not be recorded",
  ],
  roll_call_stop_unconfirmed: [
    "点名停止未确认",
    "roll call stop is unconfirmed",
  ],
  robot_identity_changed: ["机器人身份已变化", "the robot identity changed"],
  missing_robot_id: ["缺少有效的机器人编号", "a valid robot number is missing"],
  locate_call_active: ["定位呼叫正在进行", "a locate call is active"],
  station_unavailable: [
    "机器人已停用或在维修",
    "the robot is disabled or under repair",
  ],
};

export const parenthesized = (why: string, zh: boolean) => (why ? bilingual(zh)(`（${why}）`, ` (${why})`) : "");

// A reason the Gateway or the power service gave, "<kind>" or "<kind>: <why>", in words.
export function robotReasonLabel(reason: string, zh: boolean): string {
  const [kind, ...rest] = reason.split(": ");
  const known = reasons[kind];
  if (!known) return reason;
  const t = bilingual(zh);
  const detail = rest.join(": ");
  // A fault's codes in words, but for a self-collision, which says below what to do about it.
  const collides = detail.includes(SELF_COLLISION);
  const why = kind === "fault" && !collides ? vendorCodesLabel(detail, zh) : detail;
  return t(...known) + parenthesized(why, zh) + (collides ? t(...collisionAdvice) : "");
}
