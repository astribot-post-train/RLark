import assert from "node:assert/strict";
import test from "node:test";
import {
  recordStationLinkHistory,
  stationLinkPlotStart,
  stationLinkTrace,
  stationLinkTrafficPending,
  stationLinkTrendMetrics,
} from "../../dist/test/astribot/pages/network-observability/linkHistory.js";
import {
  stationSiteFlowPage,
  stationSiteNetwork,
} from "../../dist/test/astribot/pages/network-observability/siteFlows.js";
import {
  stationDisplayDirection,
  stationLinkDistribution,
  stationLinkMetrics,
  stationLinkPriority,
  stationLinkTone,
} from "../../dist/test/astribot/pages/network-observability/linkMetrics.js";
import {
  buildStationMap,
  stationLinkRows,
} from "../../dist/test/astribot/pages/network-observability/stationMap.js";
import {
  stationCard,
  stationLinkLabel,
} from "../../dist/test/astribot/pages/network-observability/stationMapLayout.js";

const row = (
  source,
  destination,
  sourceSite,
  destinationSite,
  extras = {},
) => ({
  source,
  destination,
  sourceSite,
  destinationSite,
  sourceCluster: source.split("/")[0],
  sourceNode: source.split("/")[1],
  scope: sourceSite === destinationSite ? "same" : "cross",
  stale: false,
  connected: true,
  ...extras,
});
const paths = [
  row("a/01", "a/02", "Office", "Office"),
  row("a/01", "b/01", "Office", "Cloud"),
  row("b/01", "a/01", "Cloud", "Office", { connected: false }),
  row("a/02", "c/01", "Office", "Lab", { stale: true }),
];

test("groups physical peers and preserves directed samples", () => {
  const map = buildStationMap(paths, []);
  assert.deepEqual(
    map.cards.map((card) => card.id),
    ["Cloud", "Lab", "Office"],
  );
  assert.equal(
    map.cards.find((card) => card.id === "Office").localPaths,
    1,
  );
  const shared = map.edges.find((edge) => edge.paths.length === 2);
  assert.equal(shared.tone, "partial");
  assert.equal(shared.paths[0].source, "a/01");
  assert.equal(shared.paths[1].source, "b/01");
});

test("uses the two-row layout for more than six sites and places labels clear of cards", () => {
  const sites = ["A", "B", "C", "D", "E", "F", "G"];
  const wide = sites.slice(1).map((site, i) => row("a/01", `s${i}/01`, "A", site));
  const scene = buildStationMap(wide, []);
  assert.equal(scene.cards.length, 7);
  assert.equal(scene.edges.length, 6);
  for (const edge of scene.edges) {
    assert.match(edge.d, /^M [\d.]+ [\d.]+ V [\d.]+ H [\d.]+ V [\d.]+$/);
    for (const card of scene.cards) {
      assert.ok(
        edge.label.x + 47 <= card.x ||
          edge.label.x - 47 >= card.x + stationCard.width ||
          edge.label.y + 11.5 <= card.y ||
          edge.label.y - 11.5 >= card.y + stationCard.height,
      );
    }
  }
});

test("keeps enrolled sites visible and displays the dominant site with a wide link lane", () => {
  const member = (id, site) => ({
    id,
    node: id.split("/")[1],
    cluster: id.split("/")[0],
    site,
  });
  const inventory = [
    member("a/01", "Office"),
    member("a/02", "Office"),
    member("b/01", "Cloud"),
    member("c/01", "Lab"),
    member("d/01", "Isolated"),
  ];
  const map = buildStationMap(paths, inventory);
  const office = map.cards.find(({ id }) => id === "Office");
  const east = map.cards.filter(({ id }) => id !== "Office");
  assert.ok(map.width >= 1000 && map.height >= 500);
  assert.ok(
    east.every((card) => card.x - (office.x + stationCard.width) > 200),
  );
  assert.equal(east.find(({ id }) => id === "Isolated").members.length, 1);
  assert.ok(
    !map.edges.some(({ to, from }) => [to, from].includes("Isolated")),
  );
  for (const edge of map.edges) {
    for (const card of map.cards) {
      assert.ok(
        edge.label.x + stationLinkLabel.width / 2 <= card.x ||
          edge.label.x - stationLinkLabel.width / 2 >=
            card.x + stationCard.width ||
          edge.label.y + stationLinkLabel.height / 2 <= card.y ||
          edge.label.y - stationLinkLabel.height / 2 >=
            card.y + stationCard.height,
      );
    }
  }
});

test("summarizes fresh directional traffic without counting both sides of a peer twice", () => {
  const samples = [
    row("a/01", "b/01", "Office", "Cloud", {
      wireguardPeer: true,
      sentDelta: 100,
      receivedDelta: 300,
      sampleSeconds: 10,
      responseUs: 9500,
    }),
    row("b/01", "a/01", "Cloud", "Office", {
      wireguardPeer: true,
      sentDelta: 200,
      receivedDelta: 90,
      sampleSeconds: 10,
      responseUs: 14000,
    }),
    row("a/02", "b/02", "Office", "Cloud", {
      wireguardPeer: true,
      receivedDelta: 60,
      sampleSeconds: 10,
      connected: false,
      responseUs: 90000,
    }),
    row("a/03", "b/03", "Office", "Cloud", {
      wireguardPeer: true,
      sentDelta: 600,
      sampleSeconds: 10,
      responseUs: 100000,
      stale: true,
    }),
  ];
  assert.deepEqual(stationLinkMetrics(samples, "Office"), {
    traffic: 36,
    outbound: 10,
    inbound: 26,
    maxRttMs: 14,
  });
  assert.deepEqual(stationLinkMetrics([...samples].reverse(), "Cloud"), {
    traffic: 36,
    outbound: 26,
    inbound: 10,
    maxRttMs: 14,
  });
});

test("distinguishes zero traffic from missing or stale rate samples", () => {
  const base = row("a/01", "b/01", "Office", "Cloud", {
    wireguardPeer: true,
    sentDelta: 0,
    responseUs: 0,
  });
  assert.deepEqual(stationLinkMetrics([base], "Office"), {
    traffic: undefined,
    outbound: undefined,
    inbound: undefined,
    maxRttMs: 0,
  });
  assert.deepEqual(
    stationLinkMetrics([{ ...base, sampleSeconds: 10 }], "Office"),
    {
      traffic: 0,
      outbound: 0,
      inbound: undefined,
      maxRttMs: 0,
    },
  );
  assert.deepEqual(
    stationLinkMetrics(
      [{ ...base, sampleSeconds: 10, stale: true }],
      "Office",
    ),
    {
      traffic: undefined,
      outbound: undefined,
      inbound: undefined,
      maxRttMs: undefined,
    },
  );
});

test("site trends preserve sampled values, skip repeated reports, and leave a gap on failed polling", () => {
  const now = 1_000_000;
  const report = row("a/01", "b/01", "Office", "Cloud", {
    observedAt: new Date(now).toISOString(),
    connected: true,
    responseUs: 2400,
    wireguardPeer: true,
    sentDelta: 600,
    sampleSeconds: 30,
  });
  const [edge] = buildStationMap([report], []).edges;
  const first = recordStationLinkHistory(undefined, [report], now);
  assert.deepEqual(first.get(edge.id).points, [
    { time: now, traffic: 20, outbound: undefined, inbound: 20, maxRttMs: 2.4 },
  ]);
  const duplicate = recordStationLinkHistory(first, [report], now + 10_000);
  assert.deepEqual(duplicate, first);
  const failed = recordStationLinkHistory(duplicate, [], now + 30_000);
  assert.deepEqual(failed.get(edge.id).points.at(-1), {
    time: now + 30_000,
    traffic: undefined,
    outbound: undefined,
    inbound: undefined,
    maxRttMs: undefined,
  });
  const update = {
    ...report,
    observedAt: new Date(now + 60_000).toISOString(),
    sentDelta: 0,
    responseUs: 3000,
  };
  const recovered = recordStationLinkHistory(
    failed,
    [update],
    now + 60_000,
  );
  assert.deepEqual(
    recovered.get(edge.id).points.map(({ traffic }) => traffic),
    [20, undefined, 0],
  );
  assert.equal(
    recordStationLinkHistory(recovered, [], now + 361_000).size,
    0,
  );
});

test("uses a one-minute minimum and a five-minute maximum for the trend axis", () => {
  const now = 1_000_000;
  const sample = (time) => ({ time, traffic: undefined, maxRttMs: 10 });
  assert.equal(stationLinkPlotStart([], now), now - 60_000);
  assert.equal(stationLinkPlotStart([sample(now - 30_000)], now), now - 60_000);
  assert.equal(
    stationLinkPlotStart([sample(now - 120_000)], now),
    now - 120_000,
  );
  assert.equal(
    stationLinkPlotStart([sample(now - 360_000)], now),
    now - 300_000,
  );
});

test("prioritizes failed and stale links in the topology sidebar", () => {
  assert.deepEqual(
    ["good", "unknown", "stale", "partial", "down"].sort(
      (a, b) => stationLinkPriority(a) - stationLinkPriority(b),
    ),
    ["down", "partial", "stale", "unknown", "good"],
  );
});

test("reserves full failure for fresh failed probes on every reported direction", () => {
  const failed = { stale: false, connected: false };
  const reachable = { stale: false, connected: true };
  const stale = { stale: true, connected: false };
  const countersOnly = { stale: false };
  assert.equal(stationLinkTone([failed, failed]), "down");
  assert.equal(stationLinkTone([failed, reachable]), "partial");
  assert.equal(stationLinkTone([failed, stale]), "partial");
  assert.equal(stationLinkTone([failed, countersOnly]), "partial");
  assert.equal(stationLinkTone([stale, stale]), "stale");
  assert.equal(stationLinkTone([stale, reachable]), "stale");
  assert.equal(stationLinkTone([reachable, countersOnly]), "good");
  assert.equal(stationLinkTone([countersOnly]), "unknown");
  assert.equal(stationLinkTone([]), "unknown");
});

test("lists all enrolled nodes on the selected sites and mirrors each measured rate", () => {
  const a = row("a/01", "b/01", "Office", "Cloud", {
    wireguardPeer: true,
    sentDelta: 20,
    receivedDelta: 10,
    sampleSeconds: 10,
  });
  const b = row("b/01", "a/01", "Cloud", "Office", {
    wireguardPeer: true,
    sentDelta: 0,
    receivedDelta: 30,
    sampleSeconds: 10,
  });
  const c = row("a/01", "b/03", "Office", "Cloud", {
    wireguardPeer: true,
    sentDelta: 10,
    sampleSeconds: 10,
    stale: true,
  });
  const inventory = [
    { id: "b/02", site: "Cloud", node: "idle" },
    { id: "a/09", site: "Other", node: "elsewhere" },
  ];
  const [edge] = buildStationMap([a, b, c], inventory).edges;
  const [cloud, office] = stationLinkDistribution(edge, inventory);
  assert.deepEqual(
    cloud.nodes.map(({ id, outbound, inbound }) => [id, outbound, inbound]),
    [
      ["b/01", 0, 2],
      ["b/02", undefined, undefined],
      ["b/03", undefined, undefined],
    ],
  );
  assert.deepEqual(
    office.nodes.map(({ id, outbound, inbound }) => [id, outbound, inbound]),
    [["a/01", 2, 0]],
  );
  assert.equal(stationLinkMetrics(edge.paths, edge.from).traffic, 2);
});

test("animates only while a fresh counter is awaiting a comparable sample", () => {
  const now = 1_000_000;
  const key = JSON.stringify(["Cloud", "Office"]);
  const path = row("a/01", "b/01", "Office", "Cloud", {
    wireguardPeer: true,
    sentBytes: 42,
  });
  const update = (report, start, time = now) =>
    recordStationLinkHistory(start, [report], time);
  const first = update(path);
  assert.ok(stationLinkTrafficPending(first.get(key), now));
  const repeated = update(path, first, now + 90_000);
  assert.equal(
    stationLinkTrafficPending(repeated.get(key), now + 90_000),
    false,
  );
  const noCounter = update({ ...path, sentBytes: undefined });
  assert.equal(stationLinkTrafficPending(noCounter.get(key), now), false);
  const staleCounter = update({ ...path, stale: true });
  assert.equal(stationLinkTrafficPending(staleCounter.get(key), now), false);
  const zero = update(
    { ...path, sampleSeconds: 30, sentDelta: 0 },
    first,
    now + 30_000,
  );
  assert.equal(stationLinkTrafficPending(zero.get(key), now + 30_000), false);
});

test("flips display directions while preserving sample time and missing values", () => {
  const sample = { time: 1000, outbound: undefined, inbound: 0, maxRttMs: 12 };
  assert.deepEqual(stationDisplayDirection(sample, true), {
    time: 1000,
    outbound: 0,
    inbound: undefined,
    maxRttMs: 12,
  });
  assert.equal(stationDisplayDirection(sample, false), sample);
});

test("gates trends on two readings of the same metric and accepts a measured zero", () => {
  const first = { time: 0, outbound: 0, maxRttMs: 12 };
  const second = { time: 1000, inbound: 42, maxRttMs: 14 };
  assert.deepEqual(stationLinkTrendMetrics([]), []);
  assert.deepEqual(stationLinkTrendMetrics([first, second]), ["maxRttMs"]);
  assert.deepEqual(
    stationLinkTrendMetrics([first, second, { time: 2000, outbound: 15 }]),
    ["outbound", "maxRttMs"],
  );
});

test("site network counts distinct peers and keeps inbound and outbound readings independent", () => {
  const inventory = [
    { id: "a/hub", node: "hub", site: "Office", cluster: "a" },
    { id: "a/01", node: "01", site: "Office", cluster: "a", relay: "a/hub" },
    { id: "a/02", node: "02", site: "Office", cluster: "a" },
    { id: "b/01", node: "01", site: "Cloud", cluster: "b" },
  ];
  const paths = [
    row("a/hub", "a/01", "Office", "Office", {
      wireguardPeer: true, receivedDelta: 0, sentDelta: 20, sampleSeconds: 2, responseUs: 3200,
    }),
    row("a/hub", "b/01", "Office", "Cloud", { stale: true, responseUs: 50000 }),
    row("b/01", "a/hub", "Cloud", "Office", {
      wireguardPeer: true, sentDelta: 100, receivedDelta: 40, sampleSeconds: 2, responseUs: 40000,
    }),
    row("b/01", "unknown", "Cloud", undefined),
  ];
  const [hub, robot, silent] = stationSiteNetwork("Office", inventory, paths, inventory);
  assert.equal(hub.id, "a/hub");
  assert.equal(hub.isRelay, true);
  assert.deepEqual([hub.localPeers, hub.externalPeers], [1, 1]);
  assert.deepEqual(hub.outbound.map(({ destination, rate, rttMs, tone }) => [destination, rate, rttMs, tone]), [
    ["b/01", 20, undefined, "stale"],
    ["a/01", 10, 3.2, "good"],
  ]);
  assert.deepEqual(hub.inbound.map(({ source, rate, rttMs }) => [source, rate, rttMs]), [
    ["b/01", 50, 40],
    ["a/01", 0, undefined],
  ]);
  const scoped = stationSiteNetwork("Office", inventory, paths, [inventory[0]]);
  assert.deepEqual(scoped.map(({ id, localPeers, externalPeers }) => [id, localPeers, externalPeers]), [
    ["a/hub", 1, 1],
  ]);
  assert.equal(robot.outbound[0].rate, 0);
  assert.equal(silent.id, "a/02");
  assert.deepEqual(silent.outbound, []);
  assert.deepEqual(silent.inbound, []);
  assert.deepEqual(stationSiteNetwork("Missing", inventory, paths, inventory), []);
});


test("fleet flow pages keep directional matching and clamp after reports disappear", () => {
  const hub = "robots/office-hub";
  const robots = Array.from({ length: 48 }, (_, i) =>
    `robots/s1u-${String(i + 1).padStart(2, "0")}`,
  );
  const outbound = robots.map((destination) => ({ source: hub, destination }));
  const inbound = robots.map((source) => ({ source, destination: hub }));
  const first = stationSiteFlowPage(outbound, "outbound", "", 0);
  assert.equal(first.total, 48);
  assert.equal(first.lastPage, 7);
  assert.deepEqual(first.visible.map(({ destination }) => destination), robots.slice(0, 6));
  const last = stationSiteFlowPage(outbound, "outbound", "", 7);
  assert.deepEqual(last.visible.map(({ destination }) => destination), robots.slice(42));
  const filtered = stationSiteFlowPage(inbound, "inbound", " S1U-48 ", 7);
  assert.equal(filtered.page, 0);
  assert.equal(filtered.total, 1);
  assert.equal(filtered.visible[0].source, robots[47]);
  assert.equal(stationSiteFlowPage(inbound, "inbound", "office-hub", 0).total, 0);
  assert.equal(stationSiteFlowPage(outbound.slice(0, 2), "outbound", "", 7).page, 0);
});

test("a link's line breaks at a missing reading and after a missed poll", () => {
  const at = (time, outbound) => ({ time, outbound });
  const samples = [at(0, 0), at(30_000, 10), at(60_000), at(90_000, 5), at(160_000, 10)];
  const { line, points } = stationLinkTrace(samples, "outbound", 10, (time) => time / 1000);
  assert.equal(line, "M 0 100 L 30 0 M 90 50 M 160 0 ");
  assert.deepEqual(points.map(({ time, value }) => [time, value]), [[0, 0], [30_000, 10], [90_000, 5], [160_000, 10]]);
  assert.equal(stationLinkTrace([at(0, 0)], "outbound", 0, () => 0).line, "M 0 100 ");
});

test("a link reads from its left site, whichever end its paths start at", () => {
  const report = row("a/01", "b/01", "Office", "Cloud", {
    wireguardPeer: true, sentDelta: 100, sampleSeconds: 10,
  });
  const edge = { ...buildStationMap([report], []).edges[0], from: "Cloud", to: "Office" };
  const card = (id, x, y) => ({ id, x, y });
  const read = (cards) => stationLinkRows({ cards, edges: [edge] }, (site) => site.toUpperCase())[0];
  const right = read([card("Cloud", 600, 0), card("Office", 0, 0)]);
  assert.deepEqual([right.label, right.outbound, right.inbound], ["OFFICE ↔ CLOUD", 10, undefined]);
  const above = read([card("Cloud", 0, 0), card("Office", 0, 90)]);
  assert.deepEqual([above.label, above.outbound, above.inbound], ["CLOUD ↔ OFFICE", undefined, 10]);
});
