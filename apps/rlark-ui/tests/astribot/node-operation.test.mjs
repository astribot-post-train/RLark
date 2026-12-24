import assert from "node:assert/strict";
import test from "node:test";
import {
  operationStatusClass,
  pollNodeOperation,
  readNodeOperations,
  readOperationPages,
} from "../../dist/test/astribot/lib/nodeOperation.js";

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

test("list pages follow continue to the last page", async () => {
  const calls = [];
  const items = await readOperationPages(async (pageToken) => {
    calls.push(pageToken);
    if (!pageToken) return { items: [operation("join-rejoin-aaaa", "Running")], continue: "page-2" };
    return { items: [operation("join-rejoin-bbbb", "Failed")], continue: "" };
  });
  assert.deepEqual(calls, [undefined, "page-2"]);
  assert.deepEqual(items.map((item) => item.metadata.name), ["join-rejoin-aaaa", "join-rejoin-bbbb"]);
});

test("operations are read to the last page and listed newest first", async (t) => {
  const urls = serve(t, [
    { items: [operation("a", "Succeeded", "2026-12-01T00:00:00Z"), operation("b", "Succeeded", "2026-12-03T00:00:00Z")], continue: "next" },
    { items: [operation("c", "Running", "2026-12-02T00:00:00Z")] },
  ]);
  assert.deepEqual((await readNodeOperations("c1")).map((item) => item.metadata.name), ["b", "c", "a"]);
  assert.match(urls[1], /continue=next/);
});
