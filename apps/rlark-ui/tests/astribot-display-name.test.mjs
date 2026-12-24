import assert from "node:assert/strict";
import test from "node:test";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { ApiError } from "../dist/test/api.js";
import { displayNameApi } from "../dist/test/astribot/api.js";
import { putClusterField } from "../dist/test/astribot/clustersApi.js";
import { ClusterName } from "../dist/test/astribot/components/ClusterName.js";
import { NodeName } from "../dist/test/astribot/components/NodeName.js";
import { astribotMockRoute, withMockDisplayName } from "../dist/test/astribot/mockBackend.js";
import {
  clusterLabel,
  displayNameError,
  displayNameFailure,
  displayNameMessage,
  displayNameRefusal,
  nodeLabel,
} from "../dist/test/astribot/lib/displayName.js";

const node = (name, displayName, namespace = "rlark-baidu-gpu") => ({
  metadata: { name, namespace },
  spec: displayName === undefined ? {} : { displayName },
});

test("a node shows its display name, else its Kubernetes name", () => {
  assert.equal(nodeLabel(node("instance-gt4l6j5v-1", "百度GPU-1")), "百度GPU-1");
  assert.equal(nodeLabel(node("instance-gt4l6j5v-1", "")), "instance-gt4l6j5v-1");
  assert.equal(nodeLabel({ metadata: { name: "s1u-02-x86" } }), "s1u-02-x86");
});

test("NodeName shows the display name and a robot body serial, the Kubernetes name on hover", () => {
  const renamed = renderToStaticMarkup(React.createElement(NodeName, { node: node("instance-gt4l6j5v-1", "百度GPU-1") }));
  assert.equal(renamed, '<span class="node-name" title="instance-gt4l6j5v-1">百度GPU-1</span>');
  const robot = renderToStaticMarkup(React.createElement(NodeName, { node: { metadata: { name: "s1u-012", annotations: { "rlark.io/body-serial": "XCSU21TAA002000012" } }, spec: { displayName: "S1U-012" } } }));
  assert.equal(robot, '<span class="node-name" title="s1u-012">S1U-012<span class="real-name"> · XCSU21TAA002000012</span></span>');
  const plain = renderToStaticMarkup(React.createElement(NodeName, { node: node("s1u-02-x86") }));
  assert.equal(plain, '<span class="node-name">s1u-02-x86</span>');
  const same = renderToStaticMarkup(React.createElement(NodeName, { node: node("s1u-02-x86", "s1u-02-x86") }));
  assert.doesNotMatch(same, /real-name/);
});

test("a namespace shows as its cluster's name, and as itself when no single cluster owns it", () => {
  const baidu = { id: "rlark-baidu-gpu", agentNamespace: "rlark-baidu-gpu", name: "百度GPU", displayName: "百度GPU" };
  assert.equal(clusterLabel([baidu], "rlark-baidu-gpu"), "百度GPU");
  assert.equal(clusterLabel([baidu], "rlark-other"), "rlark-other");
  assert.equal(clusterLabel([baidu, { ...baidu, id: "twin", name: "twin" }], "rlark-baidu-gpu"), "rlark-baidu-gpu");
  assert.equal(clusterLabel([{ ...baidu, agentNamespaceConflict: true }], "rlark-baidu-gpu"), "rlark-baidu-gpu");
});

test("a new display name follows the Gateway's rule: format first, then uniqueness against names and display names", () => {
  const clusters = [
    { id: "rlark-baidu-gpu", name: "rlark-baidu-gpu", displayName: "百度GPU" },
    { id: "rlark-local-dev-gpu", name: "rlark-local-dev-gpu" },
  ];
  assert.equal(displayNameError("  ", "rlark-local-dev-gpu", clusters), undefined);
  assert.equal(displayNameError("办公室GPU", "rlark-local-dev-gpu", clusters), undefined);
  assert.equal(displayNameError(" 百度GPU ", "rlark-baidu-gpu", clusters), undefined);
  assert.equal(displayNameError("rlark-baidu-gpu", "rlark-baidu-gpu", clusters), undefined);
  assert.equal(displayNameError("bad name", "rlark-local-dev-gpu", clusters)?.status, 400);
  assert.equal(displayNameError("a".repeat(65), "rlark-local-dev-gpu", clusters)?.status, 400);
  assert.equal(displayNameError("a".repeat(64), "rlark-local-dev-gpu", clusters), undefined);
  assert.deepEqual(displayNameError("百度GPU", "rlark-local-dev-gpu", clusters), {
    status: 409,
    message: "display name already used by rlark-baidu-gpu",
    usedBy: "rlark-baidu-gpu",
  });
  assert.equal(displayNameError("rlark-baidu-gpu", "rlark-local-dev-gpu", clusters)?.usedBy, "rlark-baidu-gpu");
});

test("display names are set through their own endpoints, keyed by the real names", async () => {
  globalThis.sessionStorage = { getItem: () => null, setItem() {}, removeItem() {} };
  globalThis.window = { dispatchEvent() {} };
  const calls = [];
  globalThis.fetch = async (input, init) => {
    calls.push({ input: String(input), method: init.method, body: init.body });
    return new Response(JSON.stringify({ data: { id: "rlark-baidu-gpu" } }), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    });
  };
  assert.deepEqual(await putClusterField("rlark-baidu-gpu", "display-name", { displayName: "百度GPU" }), { id: "rlark-baidu-gpu" });
  await displayNameApi.node("instance-gt4l6j5v-1", "rlark-baidu-gpu", "");
  assert.deepEqual(calls, [
    { input: "/api/v1/clusters/rlark-baidu-gpu/display-name", method: "PUT", body: JSON.stringify({ displayName: "百度GPU" }) },
    {
      input: "/api/v1/rlinf.io/v1alpha1/nodes/instance-gt4l6j5v-1/display-name?namespace=rlark-baidu-gpu",
      method: "PUT",
      body: JSON.stringify({ displayName: "" }),
    },
  ]);
});

test("the mock refuses a display name as the Gateway does, and the console says why in its language", async () => {
  globalThis.sessionStorage = { getItem: () => null, setItem() {}, removeItem() {} };
  globalThis.window = { dispatchEvent() {} };
  const east = "云训练集群 East-A";
  const north = "云评测集群 North-B";
  // The mock's state as mockBackend.ts hands it over: its clusters by name, and two nodes.
  const state = {
    clusterPayload: () => [east, north].map((name) => withMockDisplayName({ id: name, name })),
    nodes: ["gpu-cloud-01", "gpu-cloud-03"].map((name) => ({ metadata: { name, namespace: east }, spec: {} })),
    imageRegistries: [],
  };
  // Node has no page to resolve the console's relative paths against.
  globalThis.fetch = async (input, init) => {
    const request = new Request(new URL(String(input), "http://console.test"), init);
    return astribotMockRoute(request.method, new URL(request.url).pathname, request, state);
  };
  const refused = async (save) => {
    const error = await save().then(() => assert.fail("saved"), (e) => e);
    return displayNameRefusal(error);
  };

  assert.equal((await putClusterField(east, "display-name", { displayName: "训练A" })).name, "训练A");
  const usedCluster = await refused(() => putClusterField(north, "display-name", { displayName: "训练A" }));
  assert.deepEqual(usedCluster, { status: 409, usedBy: east });
  assert.equal(displayNameMessage(usedCluster, "cluster", true), `该名称已被集群 ${east} 使用（作为显示名或 ID）`);
  const badCluster = await refused(() => putClusterField(north, "display-name", { displayName: "bad name" }));
  assert.equal(badCluster.status, 400);
  assert.equal(displayNameMessage(badCluster, "cluster", false), "Invalid name: at most 64 Chinese/English letters, digits, -, _ and .");
  assert.equal((await putClusterField(east, "display-name", { displayName: "" })).name, east);

  assert.equal((await displayNameApi.node("gpu-cloud-01", east, "GPU-1")).spec.displayName, "GPU-1");
  const usedNode = await refused(() => displayNameApi.node("gpu-cloud-03", east, "GPU-1"));
  assert.deepEqual(usedNode, { status: 409, usedBy: `${east}/gpu-cloud-01` });
  assert.equal(displayNameMessage(usedNode, "node", true), `该名称已被节点 ${east}/gpu-cloud-01 使用（作为显示名或 Kubernetes 名）`);
  assert.deepEqual(await refused(() => displayNameApi.node("gpu-cloud-03", east, "gpu-cloud-01")), {
    status: 409,
    usedBy: `${east}/gpu-cloud-01`,
  });
  assert.equal((await refused(() => displayNameApi.node("gpu-cloud-03", east, "bad name"))).status, 400);
  assert.equal((await displayNameApi.node("gpu-cloud-01", east, "")).spec.displayName, undefined);
});

test("only the Gateway's 400 and 409 are display-name refusals", () => {
  assert.equal(displayNameRefusal(new Error("network down")), undefined);
  assert.equal(displayNameRefusal(new ApiError(500, "HTTP 500: boom")), undefined);
  assert.deepEqual(displayNameRefusal(new ApiError(409, "display name already used by rlark-baidu-gpu", { details: { usedBy: "rlark-baidu-gpu" } })), {
    status: 409,
    usedBy: "rlark-baidu-gpu",
  });
});

test("ClusterName adds the cluster ID only when it differs from the label", () => {
  const baidu = { id: "rlark-baidu-gpu", agentNamespace: "rlark-baidu-gpu", name: "百度GPU", displayName: "百度GPU" };
  const renamed = renderToStaticMarkup(React.createElement(ClusterName, { clusters: [baidu], namespace: "rlark-baidu-gpu" }));
  assert.equal(renamed, '<span class="cluster-name">百度GPU<span class="real-name"> · rlark-baidu-gpu</span></span>');
  const plain = renderToStaticMarkup(
    React.createElement(ClusterName, { clusters: [{ ...baidu, name: baidu.id, displayName: undefined }], namespace: "rlark-baidu-gpu" }),
  );
  assert.equal(plain, '<span class="cluster-name">rlark-baidu-gpu</span>');
});

test("a failed save says why the name was refused, or the error itself", () => {
  const taken = new ApiError(409, "display name already used by rlark-baidu-gpu", { details: { usedBy: "rlark-baidu-gpu" } });
  assert.equal(displayNameFailure(taken, "cluster", false), "Already used by cluster rlark-baidu-gpu (as its display name or ID)");
  assert.equal(displayNameFailure(new Error("network down"), "node", true), "network down");
});
