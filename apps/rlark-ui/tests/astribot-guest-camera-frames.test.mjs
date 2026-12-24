import assert from "node:assert/strict";
import { createServer } from "node:http";
import { readFile } from "node:fs/promises";
import test from "node:test";
import { cameraFramePath } from "../dist/test/astribot/lib/cameraRequests.js";
import { cameraCells, guestSnapshotCells } from "../dist/test/astribot/lib/cameras.js";
import { stationTileState } from "../dist/test/astribot/lib/stationTile.js";
import { readStationCard } from "./read-station-card.mjs";

const jpeg = await readFile(new URL("./astribot/fixtures/guest-frame-320x240.jpg", import.meta.url));
const card = await readStationCard();
const operator = (await Promise.all([
  readFile(new URL("../src/astribot/station-operator/client.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/station-operator/GuestStationsPage.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/station-operator/GuestStationCards.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/station-operator/main.tsx", import.meta.url), "utf8"),
])).join("\n");
const wall = await readFile(new URL("../src/astribot/pages/CameraWallView.tsx", import.meta.url), "utf8");
const cardMedia = await readFile(new URL("../src/astribot/components/useCardMedia.ts", import.meta.url), "utf8");

const camera = (fields) => ({
  state: "ok", fps: 30, age_seconds: 0.03, step: 0, attempts: 0, next_attempt_at: null, last_action: null, last_result: null,
  diagnosis: null, usb: null, usb_advice: null, ...fields,
});

function jpegSize(bytes) {
  if (bytes.length < 4 || bytes[0] !== 0xff || bytes[1] !== 0xd8) throw new Error("not a jpeg");
  let offset = 2;
  while (offset + 9 < bytes.length) {
    if (bytes[offset] !== 0xff) throw new Error("bad marker");
    const marker = bytes[offset + 1];
    if (marker === 0xd9) break;
    if (marker === 0x01 || (marker >= 0xd0 && marker <= 0xd7)) {
      offset += 2;
      continue;
    }
    const length = (bytes[offset + 2] << 8) | bytes[offset + 3];
    if (length < 2 || offset + 2 + length > bytes.length) throw new Error("truncated");
    if (marker >= 0xc0 && marker <= 0xcf && marker !== 0xc4 && marker !== 0xc8 && marker !== 0xcc) {
      return { width: (bytes[offset + 7] << 8) | bytes[offset + 8], height: (bytes[offset + 5] << 8) | bytes[offset + 6] };
    }
    offset += 2 + length;
  }
  throw new Error("no sof");
}

function frameURLs(cells, nodeUID) {
  return cells.filter((cell) => cell.frames && cell.present !== false).map((cell) => cameraFramePath("s1u-014", "rlark-robot-s1u-01", cell.view, nodeUID));
}

const cameraFile = /^\/api\/v1\/rlinf\.io\/v1alpha1\/nodes\/[^/]+\/cameras\/([^/]+)$/;
const namedJpeg = /^(head|torso|wrist_left|wrist_right)\.jpg$/;

function start() {
  const seen = [];
  const server = createServer((req, res) => {
    const url = new URL(req.url, "http://127.0.0.1");
    const role = req.headers["x-test-role"];
    const record = (status, body) => {
      seen.push({ role: role || "anonymous", url: url.pathname + url.search, status, bytes: body.length });
      res.writeHead(status, { "Content-Type": status === 200 ? "image/jpeg" : "text/plain", "Content-Length": body.length });
      res.end(body);
    };
    const file = cameraFile.exec(url.pathname);
    if (file && !namedJpeg.test(file[1])) {
      record(404, Buffer.from("404 Not Found"));
      return;
    }
    if (role !== "guest" && role !== "admin") {
      record(401, Buffer.from("401 Authorization Required"));
      return;
    }
    if (!file) {
      record(403, Buffer.from("403 Forbidden"));
      return;
    }
    record(200, jpeg);
  });
  return new Promise((resolve) => {
    server.listen(0, "127.0.0.1", () => resolve({ server, seen, port: server.address().port }));
  });
}

async function fetchFrame(port, path, role) {
  const response = await fetch(`http://127.0.0.1:${port}${path}`, { headers: role ? { "x-test-role": role } : {} });
  const body = Buffer.from(await response.arrayBuffer());
  return { status: response.status, body, text: body.toString("utf8") };
}

test("the guest card is wired to snapshots and the administrator card is not narrowed", () => {
  assert.equal(operator.match(/liveEnabled=\{false\}/g).length, 2);
  assert.match(operator, /allowWhep=\{false\}/);
  assert.match(card, /cells=\{guestSnapshotCells\(undefined, zh, tile\.online\)\}/);
  const online = (state, labels) => stationTileState({ spec: {}, status: { node: { state } } }, labels).online;
  assert.deepEqual([online("Bound"), online("Offline"), online("Bound", { "rlark.io/robot-holder": "vendor" })], [true, false, false]);
  // Neither page switches the wall's pictures off: they are on unless a caller says otherwise.
  assert.doesNotMatch(card, /mediaActive=/);
  assert.match(cardMedia, /mediaActive = true/);
  assert.match(card, /media=\{\{ allowWhep: true \}\}/);
  assert.match(card, /media=\{\{ allowWhep: false, mediaClient, nodeUID \}\}/);
  assert.match(wall, /liveEnabled=\{liveEnabled\}/);
  assert.match(operator, /return fetch\(withWebBase\(path\)/);
});

test("without a camera report the old guest card stays black and the same JPEG decodes for admin and the fixed guest", async () => {
  const { server, seen, port } = await start();
  try {
    const namespace = "rlark-robot-s1u-01";
    const nodeUID = "uid-s1u-014";
    const dark = frameURLs(guestSnapshotCells(undefined, true, false), nodeUID);
    assert.deepEqual(dark, []);
    const anonymous = await fetchFrame(port, cameraFramePath("s1u-014", namespace, "head", nodeUID));
    assert.equal(anonymous.status, 401);
    assert.match(anonymous.text, /401 Authorization Required/);
    const illegal = await fetchFrame(port, `/api/v1/rlinf.io/v1alpha1/nodes/s1u-014/cameras/not-a-camera.jpg?namespace=${namespace}`, "guest");
    assert.equal(illegal.status, 404);
    assert.match(illegal.text, /404 Not Found/);
    const scan = await fetchFrame(port, "/api/v1/station/scan", "guest");
    assert.equal(scan.status, 403);

    const adminReport = { state: "ok", updated_at: 0, cameras: { head: camera(), torso: camera(), wrist_left: camera(), wrist_right: camera() } };
    const adminURLs = frameURLs(cameraCells(adminReport, true), undefined);
    assert.equal(adminURLs.length, 4);
    assert.ok(adminURLs.every((url) => !url.includes("node_uid") && !url.includes("/rlark/")));
    const adminFrames = [];
    for (const url of adminURLs) {
      const response = await fetchFrame(port, url, "admin");
      assert.equal(response.status, 200);
      adminFrames.push(jpegSize(response.body));
    }
    assert.deepEqual(adminFrames, [
      { width: 320, height: 240 },
      { width: 320, height: 240 },
      { width: 320, height: 240 },
      { width: 320, height: 240 },
    ]);

    const guestURLs = frameURLs(guestSnapshotCells(undefined, true, true), nodeUID);
    assert.deepEqual(guestURLs, [
      cameraFramePath("s1u-014", namespace, "head", nodeUID),
      cameraFramePath("s1u-014", namespace, "torso", nodeUID),
      cameraFramePath("s1u-014", namespace, "wrist_left", nodeUID),
      cameraFramePath("s1u-014", namespace, "wrist_right", nodeUID),
    ]);
    assert.ok(guestURLs.every((url) => url.includes("node_uid=uid-s1u-014") && !url.includes("/rlark/")));
    const guestFrames = [];
    for (const url of guestURLs) {
      const response = await fetchFrame(port, url, "guest");
      assert.equal(response.status, 200);
      assert.equal(response.body[0], 0xff);
      assert.equal(response.body[1], 0xd8);
      assert.equal(response.body[2], 0xff);
      guestFrames.push(jpegSize(response.body));
    }
    assert.deepEqual(guestFrames, adminFrames);

    const partial = guestSnapshotCells({
      state: "degraded", updated_at: 0, cameras: { head: camera(), torso: camera({ state: "absent", age_seconds: null }) },
    }, true, true);
    assert.deepEqual(partial.filter((cell) => cell.frames).map((cell) => cell.view), ["head"]);

    const guestHits = seen.filter((line) => line.role === "guest" && line.status === 200);
    assert.equal(guestHits.length, 4);
    assert.equal(seen.filter((line) => line.role === "anonymous").every((line) => line.status === 401), true);
    assert.equal(seen.filter((line) => line.role === "admin" && line.status === 200).length, 4);
  } finally {
    await new Promise((resolve, reject) => server.close((error) => error ? reject(error) : resolve()));
  }
});
