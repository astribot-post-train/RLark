import assert from "node:assert/strict";
import test from "node:test";
import { submitRejoin } from "../dist/test/astribot/lib/robotRejoinRequest.js";

const robot = { clusterID: "rlark-robot", nodeName: "s1u-02-x86" };
const machine = { name: "m1", phase: "Joined", node_name: robot.nodeName, machine_type: "Robot", cluster_id: robot.clusterID };
const running = {
  metadata: { name: "join-rejoin-running", creationTimestamp: "2026-12-01T00:00:00Z" },
  spec: { action: "Join", nodeName: robot.nodeName, clusterID: robot.clusterID, requestID: "rejoin-card-1" },
  status: { phase: "Running", stage: "Preflight" },
};
const english = (_zh, en) => en;

// A Gateway with these machines and operations, which answers a rejoin with the reply; the calls it got.
function gateway(t, { machines, operations = [], reply }) {
  const saved = { fetch: globalThis.fetch, sessionStorage: globalThis.sessionStorage };
  t.after(() => Object.assign(globalThis, saved));
  globalThis.sessionStorage = { getItem: () => null };
  const posts = [];
  globalThis.fetch = async (path, init) => {
    if (init.method === "POST") {
      posts.push({ path, body: JSON.parse(init.body) });
      return Response.json(reply.body, { status: reply.status });
    }
    if (path.includes("/node-operations")) {
      return operations ? Response.json({ items: operations }) : Response.json({ error: "operations unreadable" }, { status: 502 });
    }
    return Response.json({ items: machines, classes: {} });
  };
  return posts;
}

const submit = () => submitRejoin(robot, "s1u", english, new AbortController().signal);
const refused = (code) => ({ status: 409, body: { code, error: "the Gateway refused" } });

test("one joined machine is asked for once, and the accepted operation is followed", async (t) => {
  const posts = gateway(t, { machines: [machine], reply: { status: 202, body: { data: { metadata: { name: "join-rejoin-new" } } } } });
  assert.deepEqual(await submit(), { track: { ...robot, operationName: "join-rejoin-new" } });
  assert.equal(posts.length, 1);
  assert.match(posts[0].path, /\/machines\/m1\/rejoin$/);
  assert.equal(posts[0].body.cluster_id, robot.clusterID);
  assert.equal(posts[0].body.robot_model, "s1u");
});

test("no machine or several submit nothing; without one the rejoin under way is taken up", async (t) => {
  let posts = gateway(t, { machines: [machine, { ...machine, name: "m2" }], operations: [running] });
  assert.match((await submit()).error, /More than one Machine/);
  assert.equal(posts.length, 0);
  posts = gateway(t, { machines: [] });
  assert.match((await submit()).error, /No joined Machine/);
  posts = gateway(t, { machines: [], operations: null });
  assert.match((await submit()).error, /operations unreadable/);
  posts = gateway(t, { machines: [], operations: [running] });
  assert.deepEqual(await submit(), { track: { ...robot, operationName: "join-rejoin-running" }, operation: running });
  assert.equal(posts.length, 0);
});

test("a refusal takes up a running rejoin only when it says one may be under way", async (t) => {
  gateway(t, { machines: [machine], operations: [running], reply: refused("REJOIN_IN_PROGRESS") });
  assert.equal((await submit()).track.operationName, "join-rejoin-running");
  gateway(t, { machines: [machine], operations: [running], reply: refused("ROBOT_IDENTITY_MISMATCH") });
  assert.match((await submit()).error, /the Gateway refused/);
  for (const operations of [[], null]) {
    gateway(t, { machines: [machine], operations, reply: refused("JOIN_IN_PROGRESS") });
    assert.match((await submit()).error, /the Gateway refused/);
  }
});
