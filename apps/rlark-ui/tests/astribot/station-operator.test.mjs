import assert from "node:assert/strict";
import { after, before, test } from "node:test";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer } from "vite";

const questions = [];
let vite, cacheDir;

// The page's own modules, loaded as the browser gets them; only the question dialog, which needs a DOM, is answered here.
before(async () => {
  globalThis.confirmOperatorQuestion = async (text) => { questions.push(text); return true; };
  cacheDir = await mkdtemp(join(tmpdir(), "rlark-operator-"));
  vite = await createServer({
    cacheDir,
    root: fileURLToPath(new URL("../..", import.meta.url)),
    configFile: false,
    logLevel: "error",
    appType: "custom",
    optimizeDeps: { noDiscovery: true },
    server: { middlewareMode: true, hmr: false, ws: false, watch: null },
    plugins: [{
      name: "answer-questions",
      enforce: "pre",
      resolveId: (id) => (id.endsWith("/ConfirmDialog") ? "\0confirm" : undefined),
      load: (id) => (id === "\0confirm" ? "export const confirmInPage = globalThis.confirmOperatorQuestion;" : undefined),
    }],
  });
});
after(async () => {
  await vite.close();
  await rm(cacheDir, { recursive: true, force: true });
});

const station = (name) => ({
  metadata: { name, namespace: "robots", uid: `record-${name}` },
  spec: { clusterID: "site-a", nodeUID: `uid-${name}` },
  status: { node: { state: "Bound", powerState: "off", controlsReady: true, holdReady: false, restartReady: true } },
});

async function operatorCommands(answer) {
  const { useOperatorCommands } = await vite.ssrLoadModule("/src/astribot/station-operator/useOperatorCommands.ts");
  const messages = [];
  const sent = [];
  let commands;
  renderToStaticMarkup(createElement(() => {
    commands = useOperatorCommands({ role: "robot-operator", token: "t", user: { username: "guest" } }, (text) => messages.push(text));
    return null;
  }));
  globalThis.fetch = async (_path, options) => {
    const body = JSON.parse(options.body);
    const robots = body.robots ?? [body];
    sent.push(robots.map((robot) => robot.request_id));
    return answer(robots);
  };
  return { operate: commands.operate, messages, sent };
}

test("a power command names its robots in the question and the refused ones in the result", async (t) => {
  const realFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = realFetch; });
  const { operate, messages } = await operatorCommands((robots) => Response.json(robots.map((robot) =>
    robot.name === "s1u-2"
      ? { ...robot, status: 409, reason: "station target no longer matches the requested robot", code: "target-changed", created: false }
      : { ...robot, status: 202, created: true })));
  await operate("off", [station("s1u-1"), station("s1u-2")]);
  assert.match(questions.at(-1), /s1u-1、s1u-2/);
  assert.match(questions.at(-1), /急停/);
  assert.equal(messages.at(-1), "已接收 1 / 2 条指令；未接收：s1u-2（机器人已更换、未登记或归厂商使用）");
});

test("a lost answer is retried under the same request ID, a later press is a new command", async (t) => {
  const realFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = realFetch; });
  t.mock.timers.enable({ apis: ["Date"], now: 1_800_000_000_000 });
  const { operate, sent } = await operatorCommands(() => new Response(null, { status: 502 }));
  await operate("ready", [station("s1u-1")]);
  t.mock.timers.tick(10_000);
  await operate("ready", [station("s1u-1")]);
  t.mock.timers.tick(60_000);
  await operate("ready", [station("s1u-1")]);
  assert.equal(sent[1][0], sent[0][0]);
  assert.notEqual(sent[2][0], sent[0][0]);
});

test("a refused restart says why and the next press is a new request", async (t) => {
  const realFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = realFetch; });
  const { operate, messages, sent } = await operatorCommands(([robot]) => Response.json(
    { ...robot, status: 409, reason: "station target no longer matches the requested robot", code: "target-changed", created: false }, { status: 409 }));
  await operate("restart", [station("s1u-1")]);
  assert.equal(messages.at(-1), "已接收 0 / 1 条指令；未接收：s1u-1（机器人已更换、未登记或归厂商使用）");
  await operate("restart", [station("s1u-1")]);
  assert.notEqual(sent[1][0], sent[0][0]);
});

test("a restart no server answered keeps its request ID and its HTTP status", async (t) => {
  const realFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = realFetch; });
  const { operate, messages, sent } = await operatorCommands(() => new Response("<html>", { status: 502 }));
  await operate("restart", [station("s1u-1")]);
  await operate("restart", [station("s1u-1")]);
  assert.equal(messages.at(-1), "请求失败（502）");
  assert.equal(sent[1][0], sent[0][0]);
});

test("the guest page sends its own calls and refuses any other", async (t) => {
  const realFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = realFetch; });
  const { API_BASE, guestFetch } = await vite.ssrLoadModule("/src/astribot/station-operator/client.ts");
  const sent = [];
  globalThis.fetch = async (path) => { sent.push(path); return new Response(null); };
  const own = [
    ["GET", "/api/v1/station/stations?limit=100"],
    ["GET", "/api/v1/station/stations/s1u-1/operations/op-1?cluster_id=a"],
    ["GET", `${API_BASE}/nodes/s1u-1/cameras/head.jpg?namespace=robots`],
    ["POST", `${API_BASE}/nodes/s1u-1/machine-restart?namespace=robots`],
  ];
  for (const [method, path] of own) await guestFetch(path, { method });
  assert.deepEqual(sent, own.map(([, path]) => path));
  for (const [method, path] of [
    ["GET", "/api/v1/station/scan"],
    ["POST", "/api/v1/station/stations"],
    ["GET", "/api/v1/station/stations//body-state"],
    ["DELETE", `${API_BASE}/nodes/s1u-1`],
  ]) await assert.rejects(guestFetch(path, { method }), /白名单/, path);
  assert.equal(sent.length, own.length);
});

test("the guest page offers only the controls its station list can back", async (t) => {
  const { GuestStationsPage } = await vite.ssrLoadModule("/src/astribot/station-operator/GuestStationsPage.tsx");
  const { readFile } = await import("node:fs/promises");
  const filtersSource = await readFile(new URL("../../src/astribot/pages/StationsFleetFilters.tsx", import.meta.url), "utf8");
  const guestSource = await readFile(new URL("../../src/astribot/station-operator/GuestStationsPage.tsx", import.meta.url), "utf8");
  const nothing = () => {};
  globalThis.document = { hidden: true };
  t.after(() => { delete globalThis.document; });
  const page = renderToStaticMarkup(createElement(GuestStationsPage, {
    stations: [station("s1u-1")], onLogout: nothing, message: "", onRefresh: nothing, busy: false, holdKey: "",
    onHoldStart: nothing, onHoldEnd: nothing, onOperate: nothing, onOpenDetail: nothing, onCloseDetail: nothing,
    detailBody: null, operations: [],
  }));
  assert.match(page, /s1u-1/);
  // Secondary filters (including power & driver state) live inside the Filters popover.
  assert.match(page, /stations-filter-trigger/);
  assert.match(filtersSource, /所有电源与驱动态/);
  // Guest does not pass node-backed filters (model, zone, occupancy).
  assert.doesNotMatch(guestSource, /node:\s*\{/);
  for (const absent of ["实时流", "FPS", "所有型号", "所有区域", "所有占用态", "重启次数", "运行时间", "最近上报", "value=\"restarts\"", "已移除"])
    assert.ok(!page.includes(absent), absent);
});

test("a cluster's header counts all of its robots, not those of the page", async (t) => {
  const { GuestStationsPage } = await vite.ssrLoadModule("/src/astribot/station-operator/GuestStationsPage.tsx");
  const nothing = () => {};
  globalThis.document = { hidden: true };
  t.after(() => { delete globalThis.document; });
  const page = renderToStaticMarkup(createElement(GuestStationsPage, {
    stations: Array.from({ length: 14 }, (_, index) => station(`s1u-${index}`)), onLogout: nothing, message: "",
    onRefresh: nothing, busy: false, holdKey: "", onHoldStart: nothing, onHoldEnd: nothing, onOperate: nothing,
    onOpenDetail: nothing, onCloseDetail: nothing, detailBody: null, operations: [],
  }));
  assert.match(page, /<strong>site-a<\/strong><small>在线 14\/14<\/small>/);
});

// The guest fleet of two clusters, 14 robots in site-a and 2 in site-b, after the given change to it.
async function guestFleet(change) {
  const { useGuestFleet } = await vite.ssrLoadModule("/src/astribot/station-operator/useGuestFleet.ts");
  const inCluster = (clusterID, count) => Array.from({ length: count }, (_, index) => {
    const robot = station(`${clusterID}-${String(index).padStart(2, "0")}`);
    return { ...robot, spec: { ...robot.spec, clusterID } };
  });
  const stations = [...inCluster("site-a", 14), ...inCluster("site-b", 2)];
  let fleet;
  let changed = false;
  renderToStaticMarkup(createElement(() => {
    fleet = useGuestFleet(stations);
    if (!changed) {
      changed = true;
      change(fleet);
    }
    return null;
  }));
  return { pages: fleet.cards.pages, groups: fleet.groups.map(({ id, online, total, cards }) => [id, online, total, cards.length]) };
}

test("a cluster spread over two card pages keeps its totals on both", async () => {
  assert.deepEqual(await guestFleet(() => {}), { pages: 2, groups: [["site-a", 14, 14, 12]] });
  assert.deepEqual(await guestFleet((fleet) => fleet.cards.setPage(2)), { pages: 2, groups: [["site-a", 14, 14, 2], ["site-b", 2, 2, 2]] });
});

test("a folded cluster takes no room on the card pages", async () => {
  const folded = await guestFleet((fleet) => fleet.toggleGroup("site-a"));
  assert.deepEqual(folded, { pages: 1, groups: [["site-a", 14, 14, 0], ["site-b", 2, 2, 2]] });
});

test("a group row of the roles matrix spans every role column", async () => {
  const { IAMRoles } = await vite.ssrLoadModule("/src/astribot/iam/IAMRoles.tsx");
  const roleOrder = ["admin", "operator", "viewer", "robot-operator"];
  const page = renderToStaticMarkup(createElement(IAMRoles, { zh: true, roleOrder, role: "admin", setRole: () => {} }));
  assert.match(page, /colspan="5"/i);
});

// Runs check on a page the public server marked as its own.
function inPublicEdition(t, check) {
  const before = globalThis.document;
  t.after(() => { globalThis.document = before; });
  globalThis.document = { querySelector: (selector) => (selector.includes("rlark-edition") ? { content: "public" } : null) };
  check();
}

test("the GPU quick filter is shown only where the Jobs say their GPUs", async (t) => {
  const { JobQuickFilters } = await vite.ssrLoadModule("/src/astribot/components/JobQuickFilters.tsx");
  const nothing = () => {};
  const filters = () => renderToStaticMarkup(createElement(JobQuickFilters, {
    jobs: [], phases: [], onPhases: nothing, gpuOnly: false, onGPUOnly: nothing, zh: false,
  }));
  assert.match(filters(), /GPU jobs/);
  inPublicEdition(t, () => assert.doesNotMatch(filters(), /GPU jobs/));
});

test("the public Job list names itself a summary and has no action column", async (t) => {
  const { JobsPage } = await vite.ssrLoadModule("/src/pages/Jobs.tsx");
  const { copy } = await vite.ssrLoadModule("/src/i18n.ts");
  const list = () => renderToStaticMarkup(createElement(JobsPage, { copy: copy.en, selectedName: "", onSelect: () => {} }));
  const columns = (page) => page.match(/<th\b/g).length;
  const full = list();
  assert.match(full, /<th>Actions<\/th>/);
  assert.equal(columns(full), 10);
  inPublicEdition(t, () => {
    const summary = list();
    assert.match(summary, /Review job summaries\. Workload, detail, and actions are not shown\./);
    assert.doesNotMatch(summary, /<th>Actions<\/th>/);
    assert.equal(columns(summary), 9);
  });
});

test("a Job's name in the public list opens nothing", async () => {
  const { PublicJobName } = await vite.ssrLoadModule("/src/astribot/components/PublicJobList.tsx");
  const name = renderToStaticMarkup(createElement(PublicJobName, { job: { id: "job-1", displayName: "Demo" } }));
  assert.equal(name, '<strong class="job-id-cell" title="Demo">Demo</strong>');
});

test("a sub-page entry of the admin navigation is current on its own address only", async () => {
  const { isCurrentPage, navTarget } = await vite.ssrLoadModule("/src/astribot/lib/adminNav.ts");
  const join = { id: "join", subPageOf: "stations" }, addons = { id: "addons" };
  assert.deepEqual([navTarget(join), navTarget(addons)], [["stations", "join"], ["addons"]]);
  assert.equal(isCurrentPage(join, "stations", "join"), true);
  assert.equal(isCurrentPage(join, "stations", ""), false);
  assert.equal(isCurrentPage(addons, "addons", "any"), true);
});

test("the brand renders AstriGuard wordmark and attributes RLark Open Source in the footer", async () => {
  const { Logo, PlatformFooter } = await vite.ssrLoadModule("/src/components/shared.tsx");
  const markup = [Logo, PlatformFooter].map((part) => renderToStaticMarkup(createElement(part, { lang: "en" })));
  assert.match(markup[0], /src="\/astriguard-wordmark\.svg" alt="AstriGuard"/);
  assert.match(markup[1], /AstriGuard[\s\S]+Powered by RLark Open Source/);
});

test("a hidden diagnostic overlay blanks every column of its probe", async () => {
  const { PathTable } = await vite.ssrLoadModule("/src/astribot/network-observability/PathTable.tsx");
  const end = (name) => ({ name, clusterId: "a" });
  const table = (diagnostic) => renderToStaticMarkup(createElement(PathTable, {
    items: [{ pathId: "p", source: end("n1"), destination: end("n2"), transport: "direct_tcp", health: {}, probe: { state: "fresh", connectP95Ms: 41.5, rttP95Ms: 12.5 } }],
    state: { overlays: { diagnostic, business: true } }, lang: "en", clusterNameOf: (id) => id, onSort: () => {}, onSelect: () => {},
  }));
  assert.match(table(true), /41\.5/);
  assert.doesNotMatch(table(false), /41\.5|12\.5/);
});
