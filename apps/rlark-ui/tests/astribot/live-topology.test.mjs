import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import {
  LIVE_CLUSTER_FONT,
  LIVE_MIN_FONT,
  LIVE_NODE_FONT,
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
  }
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
    [
      ["node-1", "connected"],
      ["node-3", "unknown"],
    ],
  );
  assert.deepEqual(
    byId["cluster-b"].nodes.map((node) => node.name),
    ["node-2"],
  );
  assert.equal(byId["cluster-b"].nodes[0].agent, "disconnected");
  assert.deepEqual(
    byId.same.nodes.map((node) => node.name),
    ["node-4"],
  );
  assert.equal(byId["shared"].nodes.length, 0);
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

test("page wiring keeps the registry reachable and the motion rules in css", async () => {
  const [page, admin, css, theme] = await Promise.all([
    readFile(
      new URL("../../src/admin/NetworkObservabilityPage.tsx", import.meta.url),
      "utf8",
    ),
    readFile(new URL("../../src/admin/AdminApp.tsx", import.meta.url), "utf8"),
    readFile(
      new URL(
        "../../src/astribot/pages/network-observability/live-topology.css",
        import.meta.url,
      ),
      "utf8",
    ),
    readFile(
      new URL("../../src/astribot/theme-overlay.css", import.meta.url),
      "utf8",
    ),
  ]);
  assert.match(page, /LiveTopology/);
  assert.match(page, /RegistryTopologyView/);
  assert.match(page, /shouldShowRegistryFallback/);
  assert.match(page, /data-collection="none"/);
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
