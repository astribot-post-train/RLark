import assert from "node:assert/strict";
import test from "node:test";
import { extractStationMeta } from "../../dist/test/astribot/lib/stationFleet.js";
import { filterFleet, groupFleet, heldRobotsOf, pageFleet } from "../../dist/test/astribot/lib/stationFleetView.js";
import { keyOf } from "../../dist/test/astribot/lib/stationKeys.js";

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
    fleet, groupedItems, visibleRobots: [], isRobotItem: () => true, wallPageSize: 9,
    layout: { collapsed: new Set(["a"]), cardPage: 5, cardPageSize: 2, wallKeys: new Set(["ns-b/s1u-2/uid-s1u-2"]), wallPage: 1 },
  });
  assert.deepEqual([pages.cardPages, pages.currentCardPage, [...pages.cardKeys]], [2, 2, ["ns-b/s1u-3"]]);
  assert.deepEqual(names(pages.wallItems), ["s1u-2"]);
});
