import assert from "node:assert/strict";
import test from "node:test";
import { namespaceCounts, repositoryRows } from "../dist/test/astribot/lib/registryRows.js";

const names = ["rlark/agent", "busybox", "rlark/server"];
const page = (tag, created, next = "") => ({ page: { items: [{ tag, created, digest: `sha256:${tag}` }], next } });
const previews = {
  "rlark/agent": page("v1", "2026-11-01T00:00:00Z"),
  busybox: { error: new Error("502") },
  "rlark/server": page("v2", "2026-11-05T00:00:00Z"),
};
const shown = (options, from = previews) =>
  repositoryRows(names, from, { query: "", namespace: null, sort: "time", ...options }).map((row) => row.name);

test("repositories sort by newest build with unknown ones last, or by name", () => {
  assert.deepEqual(shown({}), ["rlark/server", "rlark/agent", "busybox"]);
  assert.deepEqual(shown({ sort: "name" }), ["busybox", "rlark/agent", "rlark/server"]);
});

test("the search matches names and tags, within the chosen namespace", () => {
  assert.deepEqual(shown({ query: " V2 " }), ["rlark/server"]);
  assert.deepEqual(shown({ query: "BUSY" }), ["busybox"]);
  assert.deepEqual(shown({ namespace: "" }), ["busybox"], "the root is a namespace of its own");
  assert.deepEqual(shown({ query: "busy", namespace: "rlark" }), []);
});

test("one of several tag pages does not name the latest version", () => {
  const [row] = repositoryRows(["busybox"], { busybox: page("v1", "2026-11-01T00:00:00Z", "v1") }, { query: "", namespace: null, sort: "time" });
  assert.equal(row.versions.length, 1);
  assert.equal(row.latest, undefined);
});

test("namespaces are counted over the page", () => {
  assert.deepEqual(namespaceCounts(names), [["", 1], ["rlark", 2]]);
});
