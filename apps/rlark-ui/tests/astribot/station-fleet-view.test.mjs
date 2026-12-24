import assert from "node:assert/strict";
import test from "node:test";
import * as controlledRobot from "../../dist/test/astribot/lib/controlledRobot.js";
import * as robotHolder from "../../dist/test/astribot/lib/robotHolder.js";
import * as robotPower from "../../dist/test/astribot/lib/robotPower.js";
import * as stationCameras from "../../dist/test/astribot/lib/stationCameras.js";
import * as stationDisplay from "../../dist/test/astribot/lib/stationDisplay.js";
import * as stationFleet from "../../dist/test/astribot/lib/stationFleet.js";
import * as stationFleetView from "../../dist/test/astribot/lib/stationFleetView.js";
import { buildStationKpis } from "../../dist/test/astribot/lib/stationKpis.js";
import * as stationKeys from "../../dist/test/astribot/lib/stationKeys.js";
import * as stationSummary from "../../dist/test/astribot/lib/stationSummary.js";
import { hookRuntime, loadPage } from "./hooks.mjs";

const { extractStationMeta } = stationFleet;
const { stationCameraCells } = stationCameras;
const { filterFleet, groupFleet, heldRobotsOf, pageFleet } = stationFleetView;
const { keyOf } = stationKeys;

const robotLabels = { "rlark.io/robot-model": "s1u", "rlark.io/node-category": "robot" };
const station = (name, clusterID, state = "Bound", labels = robotLabels) => ({
  metadata: { name, namespace: `ns-${clusterID}` },
  spec: { nodeUID: `uid-${name}`, retired: state === "Retired" },
  status: { node: { state } },
  clusterID,
  labels,
});
const filters = {
  clusterID: "", phase: "", search: "", summaryFilter: "", alertOnly: false,
  model: "", zone: "", powerFilter: "all", occupancy: "all", sort: "name",
};
const fleet = [station("gpu-1", "a", "Bound", {}), station("s1u-2", "b"), station("s1u-1", "b", "Offline"), station("s1u-3", "b", "Retired")];
const metaByKey = new Map(fleet.map((item) => [keyOf(item), extractStationMeta(item)]));
const names = (items) => items.map((item) => item.metadata.name);

test("the page's stop reaches every robot that is not retired, by its Node or by the public list", () => {
  const node = (name) => ({ metadata: { name, namespace: "ns-b", labels: robotLabels } });
  const nodesByKey = { "ns-b/s1u-3": node("s1u-3"), "ns-b/s1u-9": node("s1u-9"), "ns-b/s1u-2": node("s1u-2") };
  const held = (publicInventory, nodes) => heldRobotsOf({ items: fleet, nodesByKey: nodes }, fleet, publicInventory).map((robot) => robot.node).sort();
  assert.deepEqual(held(false, nodesByKey), ["s1u-2", "s1u-9"]);
  assert.deepEqual(held(true, {}), ["s1u-1", "s1u-2"]);
});

test("the filters, the groups with robots first and the pages follow one another", () => {
  const seen = (patch) => filterFleet({
    fleet, clusters: [], nodesByKey: {}, metaByKey, robotPlaces: new Set(["ns-b/s1u-1", "ns-b/s1u-2"]), filters: { ...filters, ...patch },
  });
  assert.deepEqual(names(seen({ search: " S1U " })), ["s1u-1", "s1u-2", "s1u-3"]);
  assert.deepEqual(names(seen({ phase: "Offline" })), ["s1u-1"]);
  assert.deepEqual(names(seen({ summaryFilter: "robots" })), ["s1u-1", "s1u-2"]);
  const { groupedItems, groups } = groupFleet(seen({}), metaByKey, new Set(["b"]), "name");
  assert.deepEqual([...groups.keys()], ["b", "a"]);
  assert.deepEqual([groups.get("b").online, groups.get("b").alerts], [1, 1]);
  const pages = pageFleet({
    fleet, groupedItems, visibleRobots: [], isRobotItem: () => true, isRobotPlace: ({ metadata }) => metadata.name === "s1u-3",
    layout: { collapsed: new Set(["a"]), cardPage: 5, cardPageSize: 2, wallKeys: new Set(["ns-b/s1u-2/uid-s1u-2"]), wallPage: 1 },
  });
  assert.deepEqual([pages.cardPages, pages.currentCardPage, [...pages.cardKeys]], [2, 2, ["ns-b/s1u-3"]]);
  assert.equal(pages.cardRobots, 1);
  assert.deepEqual(names(pages.wallItems), ["s1u-2"]);
});

test("the search also finds a site node by its machine's UUID and its Node's display name", () => {
  const items = [station("s1u-1", "b"), station("s1u-2", "b"), station("s1u-3", "b")];
  items[0].status.observation = { systemUUID: "D49B0C21" };
  const nodesByKey = { "ns-b/s1u-2": { metadata: { name: "s1u-2", namespace: "ns-b" }, spec: { displayName: "Lab robot" } } };
  const metas = new Map(items.map((item) => [keyOf(item), extractStationMeta(item)]));
  const found = (search) => names(filterFleet({
    fleet: items, nodesByKey, metaByKey: metas, robotPlaces: new Set(), filters: { ...filters, search },
  }));
  assert.deepEqual(found("d49b0c"), ["s1u-1"]);
  assert.deepEqual(found("lab"), ["s1u-2"]);
  assert.deepEqual(found("absent"), []);
});

test("a server the site inventory names is no free robot", () => {
  const server = { ...station("gpu-2", "a", "Bound", {}), site: { declared_type: "Server" } };
  const items = [server, station("s1u-2", "b")];
  const metas = new Map(items.map((item) => [keyOf(item), extractStationMeta(item)]));
  const robotPlaces = new Set(["ns-b/s1u-2"]);
  const kpis = buildStationKpis(metas, robotPlaces, { byPhase: {} }, 1, true);
  assert.equal(kpis.find((kpi) => kpi.id === "free").count, 1);
  const free = filterFleet({ fleet: items, nodesByKey: {}, metaByKey: metas, robotPlaces, filters: { ...filters, summaryFilter: "free" } });
  assert.deepEqual(names(free), ["s1u-2"]);
});

test("a station's zone is the site its record names", () => {
  const item = station("s1u-2", "b");
  assert.equal(extractStationMeta({ ...item, status: { ...item.status, site: "dongguan" } }).zone, "dongguan");
});

test("the camera alert and the camera cells read the same report: the Node's, else the site view's", () => {
  const report = (state) => JSON.stringify({ state, updated_at: 0, cameras: { head: { state, fps: 30, age_seconds: 0 } } });
  const item = station("s1u-2", "b");
  const clusters = [{ id: "b", name: "b", agentNamespace: "ns-b" }];
  const siteNodes = { "b/s1u-2": { cameras: report("ok") } };
  const node = { metadata: { ...item.metadata, labels: robotLabels, annotations: { "rlark.io/cameras": report("absent") } } };
  const shown = (nodesByKey) => {
    const { react, render } = hookRuntime();
    const { useStationFleet } = loadPage("useStationFleet.ts", {
      react,
      "../lib/controlledRobot": controlledRobot, "../lib/nodeRestart": {}, "../lib/robotHolder": robotHolder,
      "../lib/robotPower.js": robotPower, "../lib/stationCameras": stationCameras, "../lib/stationDisplay": stationDisplay,
      "../lib/stationFleet": stationFleet, "../lib/stationFleetView": stationFleetView, "../lib/stationKeys": stationKeys,
      "../lib/stationSummary": stationSummary, "../lib/cameraWallLayout": { WALL_PAGE_SIZE: 9 },
    });
    const { fleetByKey, metaByKey } = render(() => useStationFleet({
      data: { items: [item], clusters, nodesByKey, siteNodes }, admissionsByKey: new Map(), holderMachines: {},
      publicInventory: false, filters, chosen: new Set(),
      layout: { collapsed: new Set(), cardPage: 1, cardPageSize: 9, wallKeys: new Set(), wallPage: 1 },
    }));
    const key = keyOf(item);
    return [metaByKey.get(key).cameraFault, stationCameraCells(fleetByKey.get(key), true)[0].tone];
  };
  assert.deepEqual(shown({ [keyOf(item)]: node }), [true, "failed"]);
  assert.deepEqual(shown({}), [false, "online"]);
});
