import assert from "node:assert/strict";
import test from "node:test";
import * as controlledRobot from "../../dist/test/astribot/lib/controlledRobot.js";
import * as robotHolder from "../../dist/test/astribot/lib/robotHolder.js";
import { placeCells, robotPlace } from "../../dist/test/astribot/lib/robotPlace.js";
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

// The page's fleet hook over the libraries it uses.
const fleetPage = () => {
  const { react, render } = hookRuntime();
  const { useStationFleet } = loadPage("useStationFleet.ts", {
    react,
    "../lib/controlledRobot": controlledRobot, "../lib/nodeRestart": {}, "../lib/robotHolder": robotHolder,
    "../lib/robotPower.js": robotPower, "../lib/stationCameras": stationCameras, "../lib/stationDisplay": stationDisplay,
    "../lib/stationFleet": stationFleet, "../lib/stationFleetView": stationFleetView, "../lib/stationKeys": stationKeys,
    "../lib/stationSummary": stationSummary, "../lib/cameraWallLayout": { WALL_PAGE_SIZE: 9 },
  });
  return { render, useStationFleet };
};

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
  const server = { ...station("gpu-2", "a", "Bound", {}), site: { model: "Server" } };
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
    const { render, useStationFleet } = fleetPage();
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

test("a filter that hides servers alone leaves the empty places, one that hides a robot does not", () => {
  const { render, useStationFleet } = fleetPage();
  const items = [station("gpu-1", "b", "Bound", {}), station("s1u-1", "b"), station("s1u-2", "b", "Offline")];
  const layByPlace = (patch) => render(() => useStationFleet({
    data: { items, clusters: [{ id: "b", name: "b", agentNamespace: "ns-b" }], nodesByKey: {},
      siteNodes: { "b/s1u-1": { labels: robotLabels }, "b/s1u-2": { labels: robotLabels } } },
    admissionsByKey: new Map(), holderMachines: {}, publicInventory: false, chosen: new Set(),
    filters: { ...filters, sort: "place", ...patch },
    layout: { collapsed: new Set(), cardPage: 1, cardPageSize: 9, wallKeys: new Set(), wallPage: 1 },
  })).layByPlace;
  assert.deepEqual([layByPlace({}), layByPlace({ summaryFilter: "robots" })], [true, true]);
  assert.deepEqual([layByPlace({ phase: "Offline" }), layByPlace({ sort: "name" })], [false, false]);
});

test("robots are laid out as they stand, five to a row, and a place without a robot stays empty", () => {
  const at = (name, place) => station(name, "b", "Bound", place ? { ...robotLabels, "rlark.io/robot-place": place } : robotLabels);
  const robots = [at("s1u-1", ""), at("s1u-2", "10-1"), at("s1u-3", "2-3"), at("s1u-4", "1-2")];
  const meta = new Map(robots.map((item) => [keyOf(item), extractStationMeta(item)]));
  const sorted = filterFleet({ fleet: robots, nodesByKey: {}, metaByKey: meta, robotPlaces: new Set(), filters: { ...filters, sort: "place" } });
  assert.deepEqual(names(sorted), ["s1u-4", "s1u-3", "s1u-2", "s1u-1"]);

  const placeOf = (item) => item.labels["rlark.io/robot-place"] ?? "";
  const shown = ({ cells }) => cells.filter((cell) => cell.item || cell.elsewhere).map((cell) => [cell.place, Boolean(cell.item)]);
  const first = placeCells([sorted[0], sorted[1], sorted[3]], sorted, placeOf);
  assert.equal(first.cells.length, 10);
  assert.deepEqual(shown(first), [["1-2", true], ["2-3", true]]);
  assert.deepEqual(names(first.rest), ["s1u-1"]);
  // A later page begins at the row of its first robot and says of a robot on another page that it is there.
  const later = placeCells([sorted[2]], [...sorted, at("s1u-5", "10-4")], placeOf);
  assert.deepEqual([later.cells[0].place, later.cells.length], ["10-1", 5]);
  assert.deepEqual(shown(later), [["10-1", true], ["10-4", false]]);
  // Of two robots that say one place the second comes after the grid.
  const twice = [at("s1u-6", "1-1"), at("s1u-7", "1-1")];
  assert.deepEqual([shown(placeCells(twice, twice, placeOf)), names(placeCells(twice, twice, placeOf).rest)], [[["1-1", true]], ["s1u-7"]]);
  // What the robot read off its hands goes before what people set.
  assert.equal(robotPlace({ "rlark.io/place": "3-1", "rlark.io/robot-place": "1-1" }), "3-1");
});
