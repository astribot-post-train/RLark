import assert from "node:assert/strict";
import test from "node:test";
import { ApiError } from "../dist/test/api.js";
import { returnsOffline, robotHolderConfirm, robotHolderRefusal, robotHolderState } from "../dist/test/astribot/lib/robotHolder.js";

const node = (holder) => ({ metadata: { name: "s1u-314", labels: holder ? { "rlark.io/robot-holder": holder } : {} } });

test("a robot says who holds it, what it is changing to and why that stopped", () => {
  assert.equal(robotHolderState(node(), undefined, true), undefined);
  assert.deepEqual(robotHolderState(node("vendor"), { holder: "vendor", phase: "Joined" }, true), { holder: "vendor", desired: "vendor", phase: "settled", text: "已归还厂商" });
  assert.equal(robotHolderState(node("rlark"), undefined, true).text, "AstriGuard 使用");
  // Asked, not begun yet; under way; stopped.
  assert.equal(robotHolderState(node("vendor"), { holder: "rlark", phase: "Joined" }, true).text, "接管中 · 结束遥操作");
  assert.equal(robotHolderState(node("rlark"), { holder: "rlark", phase: "Admitted", join: { stage: "Uplink" } }, true).text, "接管中 · 发送安装包");
  assert.equal(robotHolderState(node("rlark"), { holder: "vendor", phase: "Admitted", join: { stage: "Park" } }, true).text, "归还中 · 清理任务");
  // A kept robot's takeover declares its node; a return without the robot goes from the check to the drain.
  assert.equal(robotHolderState(node("rlark"), { holder: "rlark", phase: "Admitted", join: { stage: "Declare" } }, true).text, "接管中 · 等节点登记");
  const returning = { holder: "vendor", phase: "Admitted", join: { stage: "Preflight" } };
  assert.equal(robotHolderState(node("rlark"), returning, true).text, "归还中 · 停节点组件");
  assert.equal(robotHolderState(node("rlark"), { ...returning, offline: true }, true).text, "归还中 · 清理任务");
  const stopped = robotHolderState(node("vendor"), { holder: "rlark", phase: "Admitted", problem: "JoinBlocked", message: "厂商遥操作在跑" }, true);
  assert.equal(stopped.phase, "stopped");
  assert.match(stopped.text, /接管停住：厂商遥操作在跑/);
});

test("both ways are confirmed with what they do to the robot", () => {
  assert.match(robotHolderConfirm(["S1U-314"], "rlark", true), /不动电源和驱动，不重启；第一次/);
  assert.match(robotHolderConfirm(["S1U-314"], "vendor", true), /不动电源和驱动，不重启/);
  assert.match(robotHolderConfirm(["S1U-314"], "vendor", true), /有任务在用的机器人会停住/);
});

test("only a return stopped at a robot that does not answer goes on offline", () => {
  const stopped = (holder, problem) => ({ name: "lab-1", holder, phase: "Admitted", problem });
  assert.equal(returnsOffline(stopped("vendor", "NodeUnreachable")), true);
  assert.equal(returnsOffline(stopped("vendor", "EntryUnreachable")), true);
  assert.equal(returnsOffline(stopped("vendor", "JoinBlocked")), false);
  assert.equal(returnsOffline(stopped("rlark", "NodeUnreachable")), false);
  assert.equal(returnsOffline(undefined), false);
});

test("a refused change of hands is said by the Gateway's reason", () => {
  const refused = new ApiError(409, "the robot is changing hands already", { reason: "ChangingHands" });
  assert.equal(robotHolderRefusal(refused, true), "正在交接中，等它完成");
  assert.equal(robotHolderRefusal(refused, false), "the robot is changing hands already");
  assert.equal(robotHolderRefusal(new Error("network down"), true), "network down");
});
