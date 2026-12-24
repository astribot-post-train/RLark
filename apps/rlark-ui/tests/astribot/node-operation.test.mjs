import assert from "node:assert/strict";
import test from "node:test";
import { operationStatusClass } from "../../dist/test/astribot/lib/nodeOperation.js";
import { listNodeOperations, pollNodeOperation, readNodeOperations } from "../../dist/test/astribot/lib/nodeOperationReads.js";

globalThis.sessionStorage = { getItem: () => null };

const operation = (name, phase, creationTimestamp) => ({ metadata: { name, creationTimestamp }, status: { phase } });

// Answers each request with the next reply; an Error stands for a request that failed.
function serve(t, replies) {
  const urls = [];
  t.mock.method(globalThis, "fetch", async (url) => {
    urls.push(String(url));
    const reply = replies.shift();
    if (reply instanceof Error) throw reply;
    return Response.json(reply);
  });
  return urls;
}

test("a Blocked operation shows as failed", () => {
  assert.equal(operationStatusClass("Blocked"), operationStatusClass("Failed"));
  assert.notEqual(operationStatusClass("Blocked"), operationStatusClass("Running"));
});

test("polling outlives a failed read and stops at Blocked", async (t) => {
  const urls = serve(t, [operation("op", "Running"), new Error("offline"), operation("op", "Blocked"), operation("op", "Blocked")]);
  const seen = [];
  const last = await pollNodeOperation("op", "c1", {
    intervalMs: 0,
    maxAttempts: 10,
    onUpdate: (item) => seen.push(item.status.phase),
    onError: () => seen.push("error"),
  });
  assert.deepEqual(seen, ["Running", "error", "Blocked"]);
  assert.equal(last.status.phase, "Blocked");
  assert.equal(urls.length, 3);
});

test("polling ends after the attempts it may make, or at once when its caller leaves", async (t) => {
  const running = () => [1, 2, 3, 4].map(() => operation("op", "Running"));
  const follow = (options) => pollNodeOperation("op", "c1", { intervalMs: 0, maxAttempts: Infinity, onUpdate() {}, onError: assert.fail, ...options });
  const urls = serve(t, running());
  assert.equal((await follow({ maxAttempts: 2 })).status.phase, "Running");
  assert.equal(urls.length, 2);
  const leaving = new AbortController();
  const last = await follow({ intervalMs: 60_000, signal: leaving.signal, onUpdate: () => setImmediate(() => leaving.abort()) });
  assert.equal(last.status.phase, "Running");
  assert.equal(urls.length, 3);
});

test("operations are read to the last page and listed newest first", async (t) => {
  const urls = serve(t, [
    { items: [operation("a", "Succeeded", "2026-12-01T00:00:00Z"), operation("b", "Succeeded", "2026-12-03T00:00:00Z")], continue: "next" },
    { items: [operation("c", "Running", "2026-12-02T00:00:00Z")] },
  ]);
  assert.deepEqual((await readNodeOperations("c1")).map((item) => item.metadata.name), ["b", "c", "a"]);
  assert.match(urls[1], /continue=next/);
});

test("list pages follow continue to the last page", async (t) => {
  const urls = serve(t, [
    { items: [operation("join-rejoin-aaaa", "Running")], continue: "page-2" },
    { items: [operation("join-rejoin-bbbb", "Failed")], continue: "" },
  ]);
  const items = await listNodeOperations("c1");
  assert.deepEqual(urls.map((url) => new URL(url, "http://console.test").searchParams.get("continue")), [null, "page-2"]);
  assert.deepEqual(items.map((item) => item.metadata.name), ["join-rejoin-aaaa", "join-rejoin-bbbb"]);
});
