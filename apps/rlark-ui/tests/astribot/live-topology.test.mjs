import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import {
  DESKTOP_SCENE_WIDTH,
  LIVE_CLUSTER_FONT,
  LIVE_MIN_FONT,
  LIVE_NODE_FONT,
  MAX_CLUSTER_COLUMNS,
  NODE_LABEL_WIDTH,
  businessMotion,
  findReversePath,
  fitLabel,
  inventoryFromRegistry,
  layoutLiveTopology,
  layoutRegistry,
  linkKind,
  recordedTransportLabel,
  shouldShowRegistryFallback,
  textWidth,
} from "../../dist/test/astribot/pages/network-observability/model.js";

test("registry fallback follows disabled 404 and ignores 401 and 403", () => {
  assert.equal(
    shouldShowRegistryFallback({ disabled: true, errorStatus: null }),
    true,
  );
  assert.equal(
    shouldShowRegistryFallback({ disabled: true, errorStatus: 404 }),
    true,
  );
  assert.equal(
    shouldShowRegistryFallback({ disabled: false, errorStatus: null }),
    false,
  );
  assert.equal(
    shouldShowRegistryFallback({ disabled: false, errorStatus: 401 }),
    false,
  );
  assert.equal(
    shouldShowRegistryFallback({ disabled: false, errorStatus: 403 }),
    false,
  );
  assert.equal(
    shouldShowRegistryFallback({ disabled: true, errorStatus: 401 }),
    false,
  );
  assert.equal(
    shouldShowRegistryFallback({ disabled: true, errorStatus: 403 }),
    false,
  );
});

test("motion requires a fresh non-zero business sample and an enabled overlay", () => {
  const fresh = { state: "fresh", upBps: 10, downBps: 0 };
  assert.equal(businessMotion(fresh, true), true);
  assert.equal(
    businessMotion({ state: "fresh", upBps: 0, downBps: 5 }, true),
    true,
  );
  assert.equal(
    businessMotion({ state: "fresh", upBps: 0, downBps: 0 }, true),
    false,
  );
  assert.equal(
    businessMotion({ state: "fresh", upBps: null, downBps: null }, true),
    false,
  );
  assert.equal(
    businessMotion({ state: "stale", upBps: 10, downBps: 10 }, true),
    false,
  );
  assert.equal(
    businessMotion({ state: "missing", upBps: 10, downBps: 0 }, true),
    false,
  );
  assert.equal(businessMotion(fresh, false), false);
  assert.equal(businessMotion(null, true), false);
  assert.equal(businessMotion(undefined, true), false);
});

test("link kind follows cluster equality and reverse lookup does not invent a path", () => {
  assert.equal(linkKind("cluster-a", "cluster-a"), "tcp");
  assert.equal(linkKind("cluster-a", "cluster-b"), "ssh");
  assert.equal(recordedTransportLabel("ssh_relay", true), "SSH 中继");
  assert.equal(recordedTransportLabel("direct_tcp", false), "Direct TCP");
  const forward = {
    pathId: "forward",
    sourceUid: "node-1",
    destinationUid: "node-2",
  };
  const reverse = {
    pathId: "reverse",
    sourceUid: "node-2",
    destinationUid: "node-1",
  };
  assert.equal(findReversePath([forward, reverse], forward)?.pathId, "reverse");
  assert.equal(findReversePath([forward], forward), null);
  assert.equal(findReversePath([forward, reverse], reverse)?.pathId, "forward");
});

test("labels stay within the node box and keep a readable font size", () => {
  assert.ok(LIVE_NODE_FONT >= LIVE_MIN_FONT);
  assert.ok(LIVE_CLUSTER_FONT >= LIVE_MIN_FONT);
  const fitted = fitLabel("n".repeat(80), 40, LIVE_NODE_FONT);
  assert.match(fitted, /…$/);
  assert.ok(textWidth(fitted, LIVE_NODE_FONT) <= 40);
  assert.equal(fitLabel("node-1", NODE_LABEL_WIDTH, LIVE_NODE_FONT), "node-1");
});

test("layout draws tcp inside a cluster, ssh across clusters, and skips a missing endpoint", () => {
  const scene = layoutLiveTopology(
    {
      clusters: [
        { id: "cluster-a", name: "cluster-a" },
        { id: "cluster-b", name: "cluster-b" },
      ],
      nodes: [
        { uid: "node-1", name: "node-1", clusterId: "cluster-a" },
        { uid: "node-2", name: "node-2", clusterId: "cluster-a" },
        { uid: "node-3", name: "node-3", clusterId: "cluster-b" },
      ],
      paths: [
        path(
          "tcp-forward",
          "node-1",
          "node-2",
          "cluster-a",
          "cluster-a",
          "ssh_relay",
          {
            state: "fresh",
            upBps: 1,
            downBps: 0,
          },
        ),
        path(
          "tcp-reverse",
          "node-2",
          "node-1",
          "cluster-a",
          "cluster-a",
          "direct_tcp",
          {
            state: "stale",
            upBps: 1,
            downBps: 1,
          },
        ),
        path(
          "ssh-forward",
          "node-1",
          "node-3",
          "cluster-a",
          "cluster-b",
          "direct_tcp",
          {
            state: "fresh",
            upBps: 0,
            downBps: 0,
          },
        ),
        path(
          "ssh-reverse",
          "node-3",
          "node-1",
          "cluster-b",
          "cluster-a",
          "ssh_relay",
          null,
        ),
        path(
          "missing",
          "node-1",
          "node-missing",
          "cluster-a",
          "cluster-b",
          "ssh_relay",
          {
            state: "fresh",
            upBps: 9,
            downBps: 9,
          },
        ),
      ],
    },
    { showBusiness: true },
  );
  assert.deepEqual(
    scene.edges.map((edge) => [edge.pathId, edge.kind, edge.motion]),
    [
      ["tcp-forward", "tcp", true],
      ["tcp-reverse", "tcp", false],
      ["ssh-forward", "ssh", false],
      ["ssh-reverse", "ssh", false],
    ],
  );
  assert.ok(scene.relay);
  assert.equal(scene.labelFont, LIVE_NODE_FONT);
  assertNoOverlap(scene.clusters);
  assertNoOverlap(scene.clusters.flatMap((cluster) => cluster.nodes));
  assert.ok(scene.clusters.every((cluster) => !overlaps(cluster, scene.relay)));
});

test("about 50 and about 200 generic nodes stay selectable, separated, and labeled", () => {
  for (const count of [50, 200]) {
    const nodes = Array.from({ length: count }, (_, index) => ({
      uid: `node-${index}`,
      name: `node-${index}-label`,
      clusterId: index % 2 === 0 ? "cluster-a" : "cluster-b",
    }));
    const paths = nodes.map((node, index) =>
      path(
        `path-${index}`,
        node.uid,
        nodes[(index + 1) % count].uid,
        node.clusterId,
        nodes[(index + 1) % count].clusterId,
        "direct_tcp",
        index === 0
          ? { state: "fresh", upBps: 1_000_000, downBps: 0 }
          : { state: "stale", upBps: 1_000_000, downBps: 0 },
      ),
    );
    const scene = layoutLiveTopology(
      {
        clusters: [
          { id: "cluster-a", name: "cluster-a" },
          { id: "cluster-b", name: "cluster-b" },
        ],
        nodes,
        paths,
      },
      { showBusiness: true },
    );
    assert.equal(scene.edges.length, count);
    assert.deepEqual(
      scene.edges.filter((edge) => edge.motion).map((edge) => edge.pathId),
      ["path-0"],
    );
    assert.ok(scene.labelFont >= LIVE_MIN_FONT);
    assert.ok(scene.clusterFont >= LIVE_MIN_FONT);
    assertNoOverlap(scene.clusters);
    const placed = scene.clusters.flatMap((cluster) => cluster.nodes);
    assert.equal(placed.length, count);
    assertNoOverlap(placed);
    for (const node of placed) {
      assert.ok(node.label.length > 0);
      assert.ok(textWidth(node.label, scene.labelFont) <= NODE_LABEL_WIDTH);
      assert.ok(node.label === node.name || node.label.endsWith("…"));
    }
    assert.ok(scene.relay);
    assert.ok(scene.width > 0 && scene.height > 0);
    assert.ok(scene.width <= DESKTOP_SCENE_WIDTH);
  }
});

test("registry keeps long cluster and common-prefix node names whole", () => {
  const clusters = [
    {
      id: "cluster-a",
      name: "示例数据标注中心S1U集群",
      agentNamespace: "ns-a",
    },
    {
      id: "cluster-b",
      name: "示例数据标注中心本地开发集群",
      agentNamespace: "ns-b",
    },
    { id: "cluster-c", name: "示例公司本地集群", agentNamespace: "ns-c" },
    { id: "cluster-d", name: "示例云GPU集群", agentNamespace: "ns-d" },
    {
      id: "cluster-e",
      name: "示例云西北宁夏裸金属集群",
      agentNamespace: "ns-e",
    },
  ];
  const nodeNames = [
    [
      "s1u-001",
      "s1u-002",
      "s1u-003",
      "s1u-004",
      "s1u-005",
      "s1u-006",
      "s1u-007",
    ],
    ["alexfu", "cailiang"],
    ["shenzhen-01"],
    ["instance-i16v5abc", "instance-i16v5def"],
    ["10-0-2-196", "10-0-2-057"],
  ];
  const nodes = nodeNames.flatMap((names, index) =>
    names.map((name) => ({
      name,
      namespace: clusters[index].agentNamespace,
      agentConnected: "True",
    })),
  );
  const scene = layoutRegistry(inventoryFromRegistry(clusters, nodes));

  assert.equal(scene.groups.length, 5);
  assert.deepEqual(
    scene.groups.map((group) => group.nodes.length),
    [7, 2, 1, 2, 2],
  );
  assert.equal(
    scene.groups.reduce((sum, group) => sum + group.nodes.length, 0),
    14,
  );
  for (const group of scene.groups) {
    assert.equal(group.label, group.name);
    for (const node of group.nodes) {
      assert.equal(node.label, node.name);
      assert.ok(textWidth(node.label, LIVE_NODE_FONT) <= node.width - 24);
    }
  }
  const columns = Math.max(
    ...scene.groups.map(
      (group) => scene.groups.filter((other) => other.y === group.y).length,
    ),
  );
  assert.ok(columns <= MAX_CLUSTER_COLUMNS);
  assert.ok(columns >= 2);
  assert.ok(scene.width <= DESKTOP_SCENE_WIDTH);
});

test("registry fixture shows five clusters, fourteen nodes, three columns, and a centered hub", () => {
  const counts = [2, 2, 2, 7, 1];
  const clusters = counts.map((_, index) => ({
    id: `cluster-${index + 1}`,
    name: `cluster-${index + 1}`,
    agentNamespace: `ns-${index + 1}`,
  }));
  const nodes = counts.flatMap((count, index) =>
    Array.from({ length: count }, (_, nodeIndex) => ({
      name: `node-${index + 1}-${nodeIndex + 1}`,
      namespace: `ns-${index + 1}`,
      agentConnected: "True",
    })),
  );
  const scene = layoutRegistry(inventoryFromRegistry(clusters, nodes));
  assert.equal(scene.groups.length, 5);
  assert.deepEqual(
    scene.groups.map((group) => group.nodes.length),
    counts,
  );
  assert.equal(
    scene.groups.reduce((sum, group) => sum + group.nodes.length, 0),
    14,
  );
  assert.equal(scene.wires.length, 5);
  const columns = Math.max(
    ...scene.groups.map(
      (group) => scene.groups.filter((other) => other.y === group.y).length,
    ),
  );
  assert.ok(columns <= MAX_CLUSTER_COLUMNS);
  assert.ok(columns >= 2);
  assert.ok(scene.width <= DESKTOP_SCENE_WIDTH);
  assert.ok(Math.abs(scene.hub.x + scene.hub.width / 2 - scene.width / 2) < 1);
  for (const wire of scene.wires) {
    const group = scene.groups.find((item) => item.id === wire.groupId);
    const points = polyline(wire.d);
    const end = points[points.length - 1];
    assert.equal(end.x, Math.round(group.x + group.width / 2));
    assert.equal(end.y, Math.round(group.y));
    for (const card of [group, ...group.nodes, scene.hub]) {
      assert.equal(polylineHitsInterior(points, card), false, wire.groupId);
    }
  }
});

test("ssh forward and reverse use separate tracks and ports on the relay edge", () => {
  const scene = layoutLiveTopology(
    {
      clusters: [
        { id: "cluster-a", name: "cluster-a" },
        { id: "cluster-b", name: "cluster-b" },
      ],
      nodes: [
        { uid: "node-1", name: "node-1", clusterId: "cluster-a" },
        { uid: "node-2", name: "node-2", clusterId: "cluster-a" },
        { uid: "node-3", name: "node-3", clusterId: "cluster-b" },
      ],
      paths: [
        path(
          "tcp-forward",
          "node-1",
          "node-2",
          "cluster-a",
          "cluster-a",
          "direct_tcp",
          null,
        ),
        path(
          "tcp-reverse",
          "node-2",
          "node-1",
          "cluster-a",
          "cluster-a",
          "direct_tcp",
          null,
        ),
        path(
          "ssh-forward",
          "node-1",
          "node-3",
          "cluster-a",
          "cluster-b",
          "ssh_relay",
          null,
        ),
        path(
          "ssh-reverse",
          "node-3",
          "node-1",
          "cluster-b",
          "cluster-a",
          "ssh_relay",
          null,
        ),
      ],
    },
    { showBusiness: false },
  );
  const byId = Object.fromEntries(
    scene.edges.map((edge) => [edge.pathId, edge]),
  );
  assert.notEqual(byId["ssh-forward"].d, byId["ssh-reverse"].d);
  assert.notEqual(byId["tcp-forward"].d, byId["tcp-reverse"].d);
  const relay = scene.relay;
  const textBox = {
    x: relay.x + 16,
    y: relay.y + 10,
    width: relay.width - 32,
    height: relay.height - 20,
  };
  for (const id of ["ssh-forward", "ssh-reverse"]) {
    const edge = byId[id];
    assert.equal(edge.ports.length, 2);
    for (const port of edge.ports) {
      assert.equal(port.y, relay.y + relay.height);
      assert.ok(port.x >= relay.x && port.x <= relay.x + relay.width);
    }
    assert.equal(polylineHitsInterior(polyline(edge.d), textBox), false, id);
    assert.equal(polylineHitsInterior(polyline(edge.d), relay), false, id);
  }
  const forwardLane = polyline(byId["ssh-forward"].d)[1].y;
  const reverseLane = polyline(byId["ssh-reverse"].d)[1].y;
  assert.notEqual(forwardLane, reverseLane);
  assert.ok(forwardLane > relay.y + relay.height);
  assert.ok(reverseLane > relay.y + relay.height);
});

test("registry inventory joins namespaces without inventing business paths", () => {
  const inventory = inventoryFromRegistry(
    [
      { id: "cluster-a", name: "Cluster A", agentNamespace: "ns-a" },
      { id: "shared", name: "Other", agentNamespace: "else" },
      { id: "cluster-b", name: "Cluster B", agentNamespace: "shared" },
      { id: "same", name: "same", agentNamespace: "other-ns" },
    ],
    [
      { name: "node-1", namespace: "ns-a", agentConnected: "True" },
      { name: "node-2", namespace: "shared", agentConnected: "False" },
      { name: "node-3", namespace: "Cluster A", agentConnected: "Unknown" },
      { name: "node-4", namespace: "same", agentConnected: "" },
      { name: "node-5", namespace: "ns-z", agentConnected: "True" },
      { name: "", namespace: "ns-a", agentConnected: "True" },
    ],
  );
  const byId = Object.fromEntries(
    inventory.groups.map((group) => [group.id, group]),
  );
  assert.deepEqual(
    byId["cluster-a"].nodes.map((node) => [node.name, node.agent]),
    [["node-1", "connected"]],
  );
  assert.deepEqual(
    byId["cluster-b"].nodes.map((node) => node.name),
    ["node-2"],
  );
  assert.equal(byId["cluster-b"].nodes[0].agent, "disconnected");
  assert.equal(byId.same.nodes.length, 0);
  assert.deepEqual(
    byId["unmatched:same"].nodes.map((node) => node.name),
    ["node-4"],
  );
  assert.equal(byId["shared"].nodes.length, 0);
  assert.deepEqual(
    byId["unmatched:Cluster A"].nodes.map((node) => node.name),
    ["node-3"],
  );
  assert.equal(byId["unmatched:ns-z"].registered, false);
  assert.deepEqual(
    byId["unmatched:ns-z"].nodes.map((node) => node.name),
    ["node-5"],
  );
  const scene = layoutRegistry(inventory);
  assert.equal(scene.wires.length, inventory.groups.length);
  assert.equal(JSON.stringify(scene).includes("bps"), false);
  assert.equal(JSON.stringify(scene).includes("rtt"), false);
  assert.ok(scene.labelFont >= LIVE_MIN_FONT);
});

test("registry inventory only assigns uniquely owned, active namespaces", () => {
  const inventory = inventoryFromRegistry(
    [
      { id: "active", name: "Active", agentNamespace: "ns-active" },
      { id: "conflict-a", name: "Conflict A", agentNamespace: "ns-conflict" },
      { id: "conflict-b", name: "Conflict B", agentNamespace: "ns-conflict" },
      {
        id: "flagged",
        name: "Flagged",
        agentNamespace: "ns-flagged",
        agentNamespaceConflict: true,
      },
      {
        id: "retired-claim",
        name: "Retired Claim",
        agentNamespace: "ns-retired",
      },
      {
        id: "retired",
        name: "Retired",
        agentNamespace: "ns-retired",
        phase: "Delisted",
      },
    ],
    [
      {
        uid: "uid-active",
        name: "worker",
        namespace: "ns-active",
        agentConnected: "True",
      },
      {
        uid: "uid-conflict",
        name: "worker",
        namespace: "ns-conflict",
        agentConnected: "True",
      },
      {
        uid: "uid-flagged",
        name: "worker",
        namespace: "ns-flagged",
        agentConnected: "True",
      },
      {
        uid: "uid-retired",
        name: "worker",
        namespace: "ns-retired",
        agentConnected: "True",
      },
    ],
  );
  const byId = Object.fromEntries(
    inventory.groups.map((group) => [group.id, group]),
  );

  assert.deepEqual(
    byId.active.nodes.map((node) => node.uid),
    ["uid-active"],
  );
  assert.equal(byId["conflict-a"].nodes.length, 0);
  assert.equal(byId["conflict-b"].nodes.length, 0);
  assert.equal(byId.flagged.nodes.length, 0);
  assert.equal(byId["retired-claim"].nodes.length, 0);
  assert.equal(byId.retired, undefined);
  for (const namespace of ["ns-conflict", "ns-flagged", "ns-retired"]) {
    assert.deepEqual(
      byId[`unmatched:${namespace}`].nodes.map((node) => node.uid),
      [`uid-${namespace.replace("ns-", "")}`],
    );
  }
});

test("registry nodes keep UID identity when names repeat across namespaces", () => {
  const inventory = inventoryFromRegistry(
    [
      { id: "cluster-a", name: "A", agentNamespace: "ns-a" },
      { id: "cluster-b", name: "B", agentNamespace: "ns-b" },
    ],
    [
      {
        uid: "uid-a",
        name: "same-name",
        namespace: "ns-a",
        agentConnected: "True",
      },
      {
        uid: "uid-b",
        name: "same-name",
        namespace: "ns-b",
        agentConnected: "False",
      },
      { name: "no-uid", namespace: "ns-a", agentConnected: "Unknown" },
    ],
  );
  const byId = Object.fromEntries(
    inventory.groups.map((group) => [group.id, group]),
  );
  assert.deepEqual(
    byId["cluster-a"].nodes.map((node) => [node.uid, node.name]),
    [
      ["", "no-uid"],
      ["uid-a", "same-name"],
    ],
  );
  assert.notEqual(
    byId["cluster-a"].nodes[1].uid,
    byId["cluster-a"].nodes[1].name,
  );
  assert.deepEqual(
    byId["cluster-b"].nodes.map((node) => [node.uid, node.name]),
    [["uid-b", "same-name"]],
  );
  const scene = layoutRegistry(inventory);
  assert.equal(
    scene.groups
      .flatMap((group) => group.nodes)
      .filter((node) => node.name === "same-name").length,
    2,
  );
});

test("sixteen agent cards keep labels and status baselines inside each card", () => {
  const inventory = inventoryFromRegistry(
    [{ id: "large", name: "Large", agentNamespace: "ns-large" }],
    Array.from({ length: 16 }, (_, index) => ({
      uid: `uid-${index}`,
      name: `agent-${index}-with-a-long-name`,
      namespace: "ns-large",
      agentConnected: index % 2 === 0 ? "True" : "False",
    })),
  );
  const scene = layoutRegistry(inventory);
  const cards = scene.groups[0].nodes;
  assert.equal(cards.length, 16);
  for (const card of cards) {
    assert.ok(textWidth(card.label, scene.labelFont) <= card.width - 24);
    const labelBaseline = card.y + 12;
    const statusBaseline = card.y + card.height - 5;
    assert.ok(labelBaseline > card.y && labelBaseline < card.y + card.height);
    assert.ok(statusBaseline > card.y && statusBaseline < card.y + card.height);
  }
});

test("nodes without UID remain visible but cannot become deep-link targets", async () => {
  const source = await readFile(
    new URL(
      "../../src/astribot/pages/network-observability/RegistryTopology.tsx",
      import.meta.url,
    ),
    "utf8",
  );
  assert.match(source, /role=\{node\.uid \? "button" : undefined\}/);
  assert.match(source, /tabIndex=\{node\.uid \? 0 : undefined\}/);
  assert.match(
    source,
    /if \(node\.uid\) onScope\(\{ cluster, node: node\.uid \}\)/,
  );
});

test("Station is the only page topology and stays reachable when Pod metrics are disabled", async () => {
  const [page, admin, css, theme] = await Promise.all([
    readFile(
      new URL("../../src/astribot/network-observability/NetworkObservabilityPage.tsx", import.meta.url),
      "utf8",
    ),
    readFile(new URL("../../src/admin/AdminApp.tsx", import.meta.url), "utf8"),
    readFile(
      new URL(
        "../../src/astribot/pages/network-observability/station-map.css",
        import.meta.url,
      ),
      "utf8",
    ),
    readFile(
      new URL("../../src/astribot/theme-overlay.css", import.meta.url),
      "utf8",
    ),
  ]);
  assert.equal((page.match(/<StationTelemetry\b/g) ?? []).length, 2);
  assert.doesNotMatch(page, /<LiveTopology|<RegistryTopologyView|<Topology|netobs-topology-heading/);
  assert.match(page, /<PathDetail/);
  assert.match(page, /retryAfterDisabled/);
  assert.match(css, /station-map-port/);
  assert.match(page, /shouldShowRegistryFallback/);
  assert.match(page, /page-content resource-page network-observability-page/);
  assert.doesNotMatch(page, /mockBackend|NETWORK_OBS_V1ALPHA1/);
  assert.doesNotMatch(admin, /setNetworkObsDisabled|networkObservabilityApi/);
  assert.match(css, /prefers-reduced-motion:\s*reduce/);
  assert.match(css, /animation-play-state:\s*paused/);
  assert.match(theme, /--canvas:\s*#f7f7f5/);
  assert.match(theme, /#root \.theme-dark \{[\s\S]*--canvas:\s*#0b1320/);
  assert.match(theme, /#root \.theme-dark \{[\s\S]*--panel:\s*#152233/);
  assert.match(theme, /#root \.theme-dark \{[\s\S]*--blue:\s*#7ee8d4/);
  assert.match(theme, /#root \.theme-dark \{[\s\S]*--blue-bg:\s*#143840/);
  assert.match(theme, /--red:\s*#ff8d9c/);
  assert.match(theme, /--orange:\s*#f0c27a/);
});

test("Station link labels paint above the hit areas of crossing wires", async () => {
  const source = await readFile(
    new URL("../../src/astribot/pages/network-observability/StationMap.tsx", import.meta.url),
    "utf8",
  );
  const wire = source.lastIndexOf('className="station-map-hit"');
  const label = source.indexOf('className="station-map-link"');
  assert.ok(wire >= 0 && label > wire);
  assert.match(source.slice(label), /role="button"/);
});

test("site drill-down expands after the global topology with independent traffic directions", async () => {
  const directory = "../../src/astribot/pages/network-observability/";
  const [map, site, styles] = await Promise.all(
    ["StationMap.tsx", "StationSiteNetwork.tsx", "station-site-network.css"].map(
      (file) => readFile(new URL(directory + file, import.meta.url), "utf8"),
    ),
  );
  const topology = map.indexOf('className="station-map-canvas"');
  const drillDown = map.indexOf("<StationSiteNetwork");
  assert.ok(topology >= 0 && drillDown > topology);
  assert.doesNotMatch(map, /data-site-open/);
  assert.doesNotMatch(styles, /data-site-open/);
  assert.match(site, /\["inbound", "outbound"\]/);
  assert.match(site, /reverse: !outgoing/);
});

function polyline(d) {
  const nums = d.match(/-?\d+(?:\.\d+)?/g).map(Number);
  const points = [];
  for (let index = 0; index < nums.length; index += 2) {
    points.push({ x: nums[index], y: nums[index + 1] });
  }
  return points;
}

function polylineHitsInterior(points, rect) {
  const left = rect.x + 0.5;
  const right = rect.x + rect.width - 0.5;
  const top = rect.y + 0.5;
  const bottom = rect.y + rect.height - 0.5;
  for (let index = 1; index < points.length; index += 1) {
    const start = points[index - 1];
    const end = points[index];
    for (let step = 0; step <= 8; step += 1) {
      const t = step / 8;
      const x = start.x + (end.x - start.x) * t;
      const y = start.y + (end.y - start.y) * t;
      if (x > left && x < right && y > top && y < bottom) return true;
    }
  }
  return false;
}

function path(
  pathId,
  sourceUid,
  destinationUid,
  sourceClusterId,
  destinationClusterId,
  transport,
  business,
) {
  return {
    pathId,
    sourceUid,
    destinationUid,
    sourceClusterId,
    destinationClusterId,
    transport,
    business,
  };
}

function overlaps(left, right) {
  return (
    left.x < right.x + right.width &&
    left.x + left.width > right.x &&
    left.y < right.y + right.height &&
    left.y + left.height > right.y
  );
}

function assertNoOverlap(rects) {
  for (let index = 0; index < rects.length; index += 1) {
    for (let other = index + 1; other < rects.length; other += 1) {
      assert.equal(overlaps(rects[index], rects[other]), false);
    }
  }
}
