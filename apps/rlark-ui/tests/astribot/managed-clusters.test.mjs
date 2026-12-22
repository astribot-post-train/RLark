import assert from "node:assert/strict";
import test from "node:test";
import * as controlPlanes from "../../dist/test/astribot/lib/controlPlanes.js";
import * as kubernetesVersion from "../../dist/test/astribot/lib/kubernetesVersion.js";
import * as nodes from "../../dist/test/utils/nodeVisibility.js";
import { mountHook } from "../react-hooks.mjs";

const node = (name, namespace, phase) => ({
  metadata: { name, namespace, annotations: { "rlark.io/node-category": "cloud" } }, status: { phase },
});

async function managed(clusters, props) {
  let load;
  const hook = mountHook("pages/useManagedClusters.ts", {
    "../../backend": {
      clustersApi: { list: async () => clusters },
      nodesApi: { list: async () => [node("a", "one", "Online"), node("b", "one", "Offline"), node("c", "two", "Online")] },
    },
    "../../hooks": { useAutoRefresh: (fetcher) => { load = fetcher; } },
    "../../utils/nodes": nodes,
    "../lib/controlPlanes": controlPlanes,
    "../lib/kubernetesVersion": kubernetesVersion,
  }, ({ useManagedClusters }) => useManagedClusters({ workerOnly: false, adminMode: false, ...props }));
  await load(true);
  hook.render();
  return hook.current;
}

const cluster = (id, phase, extra) => ({ id, name: id, phase, agentNamespace: id, ...extra });

test("a cluster counts its own Nodes, and none of a namespace two clusters claim", async () => {
  const { clusters } = await managed([cluster("one", "Online"), cluster("two", "Online", { agentNamespaceConflict: true })]);
  assert.deepEqual(clusters.map((item) => [item.totalNodes, item.onlineNodes, item.offlineNodes, item.cloudNodes]), [[2, 1, 1, 2], [0, 0, 0, 0]]);
});

test("a delisted cluster is listed for an administrator, and otherwise only when it is the one open", async () => {
  const read = [cluster("one", "Delisted"), cluster("two", "Online")];
  const ids = async (props) => (await managed(read, props)).clusters.map((item) => item.id);
  assert.deepEqual(await ids({}), ["two"]);
  assert.deepEqual(await ids({ adminMode: true }), ["one", "two"]);
  const open = await managed(read, { selectedClusterID: "one" });
  assert.equal(open.selectedCluster.id, "one");
  assert.deepEqual(open.selectedNodes.map((item) => item.metadata.name), ["a", "b"]);
});
