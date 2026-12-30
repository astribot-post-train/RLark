import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

import { assessRobotRejoin } from "../dist/test/astribot/lib/robotRejoin.js";
import { readStationCard } from "./read-station-card.mjs";

const page = (await Promise.all([
  readFile(new URL("../src/astribot/pages/Stations.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationsPage.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/stationView.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/StationOverlays.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/StationsSelectionBar.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/StationListParts.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/stationCardControls.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/StationsBodyParts.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationActions.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationRecordActions.ts", import.meta.url), "utf8"),
])).join("\n");
const rejoinHook = (await Promise.all([
  readFile(new URL("../src/astribot/lib/robotRejoinRequest.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/components/useRobotRejoin.ts", import.meta.url), "utf8"),
])).join("\n");
const card = await readStationCard();
const api = await readFile(new URL("../src/astribot/joiningApi.ts", import.meta.url), "utf8");
const joinNode = await readFile(new URL("../src/astribot/pages/JoinNode.tsx", import.meta.url), "utf8");

const assess = (admission, extra = {}) => assessRobotRejoin({
  zh: true, stationPhase: "Offline", siteDataState: "ready", admission, ...extra,
});
const admission = (state, fields = {}) => ({ state, ...fields });

test("an unreadable or still-loading site view is reported as unknown, not as a reconnect path", () => {
  const result = assess(undefined, { siteDataState: "unavailable" });
  assert.equal(result.kind, "no-data");
  assert.match(result.message, /没有可安全触发的远程重连命令/);
  const loading = assess(undefined, { siteDataState: "loading" });
  assert.equal(loading.kind, "no-data");
  assert.match(loading.message, /还在加载/);
  assert.doesNotMatch(loading.message, /没有这台机器人的入网记录/);
});

test("an identity conflict is never auto-applied under the old configuration", () => {
  assert.equal(assess(admission("Joined"), { identityVerified: "False" }).kind, "identity-conflict");
  assert.equal(assess(admission("Joined"), { stationPhase: "Conflict" }).kind, "identity-conflict");
  assert.match(assess(admission("Joined"), { stationPhase: "Conflict" }).message, /不能按旧配置自动重连/);
});

test("a robot carrying a Server SSH join record is told not to use that entry", () => {
  const result = assess(admission("Joined", { join_phase: "Failed", join_stage: "install" }));
  assert.equal(result.kind, "server-record");
  assert.match(result.message, /SSH 入网只支持 Server/);
  assert.match(result.message, /入网码兑换和安装/);
  assert.match(result.message, /扫描发现/);
});

test("a joined robot that is offline may submit one rejoin of its existing configuration", () => {
  assert.deepEqual(assess(admission("Joined")), { kind: "joined-offline", message: "" });
});

test("a stopped robot join names the Machine/NodeClass path and does not pretend it is idempotent", () => {
  const result = assess(admission("Redeemed", { reason: "3 分钟后节点还不是 Ready" }));
  assert.equal(result.kind, "join-stopped");
  assert.match(result.message, /Machine 与 NodeClass 入网/);
  assert.match(result.message, /机型凭据保存在 AstriGuard/);
  assert.match(result.message, /不能当成幂等重连盲目触发/);
  assert.match(result.message, /原因：3 分钟后节点还不是 Ready/);
  assert.equal(assess(admission("Redeemed", { stuck: true })).kind, "join-stopped");
  assert.match(assess(admission("Redeemed", { self_healed: "节点移除后又以同一个 Node 入网" })).message, /AstriGuard 已自动处理过：节点移除后又以同一个 Node 入网/);
});

test("a code still waiting or expired points at reissue, not at an automatic command", () => {
  const pending = assess(admission("Pending"));
  assert.equal(pending.kind, "pending");
  assert.match(pending.message, /重发入网码/);
  assert.match(pending.message, /不能代替机器执行入网命令/);
  const expired = assess(admission("Expired"));
  assert.equal(expired.kind, "expired");
  assert.match(expired.message, /已过期或作废/);
  assert.equal(assess(undefined).kind, "no-admission");
  assert.match(assess(undefined).message, /没有这台机器人的入网记录/);
});

test("the card's Rejoin submits a joined robot and never navigates; the manual entry is Add node's machine workspace", () => {
  assert.match(rejoinHook, /assessRobotRejoin\(\{/);
  assert.match(rejoinHook, /setRejoinNotice\(\(current\) => \(\{ \.\.\.current, \[key\]: `\$\{stationRecoveryHint\(item, now, zh\)\} \$\{message\}` \}\)\)/);
  assert.match(rejoinHook, /if \(assessment\.kind !== "joined-offline"\) \{\s*explain\(assessment\.message\);\s*return;/);
  assert.match(page, /const manualRobotRejoin = \(item: StationItem\) =>/);
  assert.match(page, /onJoin\(undefined, \{ \.\.\.\(cluster \? \{ clusterID: cluster\.id \} : \{\}\), method: "machines" \}\)/);
  assert.doesNotMatch(page, /nodeJoinsApi/);
  assert.doesNotMatch(rejoinHook, /nodeJoinsApi/);
  assert.doesNotMatch(api, /retryStored/);
  assert.match(api, /\/api\/v1\/station\/machines\/\$\{encodeURIComponent\(name\)\}\/rejoin/);
  assert.match(card, /onClick=\{rejoin\.press\}/);
  assert.match(card, /onClick=\{rejoin\.manual\}/);
  assert.match(card, /\(rejoin\.notice \|\| rejoin\.task\?\.alert\) && \(?\s*<button[\s\S]*?station-tile-rejoin-manual/);
  assert.match(card, /disabled=\{recheck\.pending \|\| rejoin\.pending\}/);
  assert.match(card, /station-tile-rejoin-status/);
  assert.match(rejoinHook, /machinesApi\.rejoin/);
  assert.match(rejoinHook, /stationsApi\.getNodeOperation/);
  const submit = rejoinHook.slice(rejoinHook.indexOf("const submitRobotRejoin"));
  assert.doesNotMatch(submit, /window\.confirm/);
  assert.match(submit, /signal/);
  assert.match(rejoinHook, /return pollSerially\(async \(signal\) => \{/);
  assert.match(rejoinHook, /return REJOIN_POLL_MS;/);
  assert.match(rejoinHook, /controller\.abort\(\)/);
});

test("the add-node page honours the machine-workspace target without pre-filling SSH", () => {
  // A target with method "machines" opens the scan/machine workspace and still selects its cluster.
  assert.match(joinNode, /if \(sshJoin\) return sshJoin\.method \?\? "ssh";\s*return "machines";/);
  assert.match(joinNode, /useJoinDestination\(reissued\?\.admission\.cluster_id \?\? sshJoin\?\.clusterID \?\? ""\)/);
});
