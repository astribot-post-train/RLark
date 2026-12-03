import assert from "node:assert/strict";
import test from "node:test";
import { buildStationMap, stationCard } from "../../dist/test/astribot/pages/network-observability/stationMap.js";

const row = (source, destination, sourceSite, destinationSite, extras = {}) => ({
  source, destination, sourceSite, destinationSite, sourceCluster: source.split("/")[0], sourceNode: source.split("/")[1],
  scope: sourceSite === destinationSite ? "same" : "cross", stale: false, connected: true, ...extras,
});
const paths = [row("a/01", "a/02", "Office", "Office"), row("a/01", "b/01", "Office", "Cloud"),
  row("b/01", "a/01", "Cloud", "Office", { connected: false }), row("a/02", "c/01", "Office", "Lab", { stale: true })];

test("groups physical peers, preserves directed samples and filters alert edges", () => {
  const map = buildStationMap(paths, "", "all");
  assert.deepEqual(map.cards.map((card) => card.id), ["site:Cloud", "site:Lab", "site:Office"]);
  assert.equal(map.cards.find((card) => card.id === "site:Office").localPaths, 1);
  const shared = map.edges.find((edge) => edge.paths.length === 2);
  assert.equal(shared.tone, "down");
  assert.equal(shared.paths[0].source, "a/01");
  assert.equal(shared.paths[1].source, "b/01");
  assert.equal(buildStationMap(paths, "", "alerts").edges.length, 2);
  assert.equal(buildStationMap(paths, "", "same").edges.length, 0);
});

test("drills into node links and places labels clear of device cards", () => {
  const scene = buildStationMap(paths, "a/01", "all");
  assert.deepEqual(scene.cards.map((card) => card.id), ["a/01", "a/02", "b/01"]);
  assert.equal(scene.edges.length, 2);
  for (const edge of scene.edges) {
    assert.match(edge.d, /^M [\d.]+ [\d.]+ V [\d.]+ H [\d.]+ V [\d.]+$/);
    for (const card of scene.cards) {
      assert.ok(edge.label.x + 47 <= card.x || edge.label.x - 47 >= card.x + stationCard.width ||
        edge.label.y + 11.5 <= card.y || edge.label.y - 11.5 >= card.y + stationCard.height);
    }
  }
});

test("keeps enrolled sites visible and displays the dominant site with a wide link lane", () => {
  const member = (id, site) => ({ id, node: id.split("/")[1], cluster: id.split("/")[0], site });
  const inventory = [member("a/01", "Office"), member("a/02", "Office"), member("b/01", "Cloud"), member("c/01", "Lab"), member("d/01", "Isolated")];
  const map = buildStationMap(paths, "", "all", inventory);
  const office = map.cards.find(({ id }) => id === "site:Office");
  const east = map.cards.filter(({ id }) => id !== "site:Office");
  assert.ok(map.width >= 1000 && map.height >= 500);
  assert.ok(east.every((card) => card.x - (office.x + stationCard.width) > 200));
  assert.equal(east.find(({ id }) => id === "site:Isolated").members.length, 1);
  assert.ok(!map.edges.some(({ to, from }) => [to, from].includes("site:Isolated")));
  const filtered = buildStationMap(paths, "", "same", inventory);
  assert.equal(filtered.cards.length, 4);
  assert.equal(filtered.edges.length, 0);
  for (const edge of map.edges) {
    for (const card of map.cards) {
      assert.ok(edge.label.x + 56 <= card.x || edge.label.x - 56 >= card.x + stationCard.width ||
        edge.label.y + 12 <= card.y || edge.label.y - 12 >= card.y + stationCard.height);
    }
  }
});
