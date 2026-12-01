import assert from "node:assert/strict";
import test from "node:test";
import { robotHolderConfirm, robotHolderState } from "../dist/test/astribot/lib/robotHolder.js";

const node = (holder) => ({ metadata: { name: "s1u-314", labels: holder ? { "rlark.io/robot-holder": holder } : {} } });

test("a robot says who holds it, what it is changing to and why that stopped", () => {
  assert.equal(robotHolderState(node(), undefined, true), undefined);
  assert.deepEqual(robotHolderState(node("vendor"), { holder: "vendor", phase: "Joined" }, true), { holder: "vendor", desired: "vendor", phase: "settled", text: "已归还厂商" });
  assert.equal(robotHolderState(node("rlark"), undefined, true).text, "RLark 使用");
  // Asked, not begun yet; under way; stopped.
  assert.equal(robotHolderState(node("vendor"), { holder: "rlark", phase: "Joined" }, true).text, "接管中 · 检查遥操作，关驱动、下电");
  assert.equal(robotHolderState(node("rlark"), { holder: "rlark", phase: "Admitted", join: { stage: "Uplink" } }, true).text, "接管中 · 发送安装包");
  assert.equal(robotHolderState(node("rlark"), { holder: "vendor", phase: "Admitted", join: { stage: "Install" } }, true).text, "归还中 · 重启机器人");
  const stopped = robotHolderState(node("vendor"), { holder: "rlark", phase: "Admitted", problem: "JoinBlocked", message: "the vendor's software has the robot: 厂商遥操作在跑" }, true);
  assert.equal(stopped.phase, "stopped");
  assert.match(stopped.text, /接管停住：厂商遥操作在跑/);
});

test("both ways are confirmed with what they do to the robot", () => {
  assert.match(robotHolderConfirm(["S1U-314"], "rlark", true), /先关驱动.*自动重启，之后保持下电/s);
  assert.match(robotHolderConfirm(["S1U-314"], "vendor", true), /关驱动、下电/);
});
