import assert from "node:assert/strict";
import test from "node:test";
import { createCameraMediaScheduler } from "../dist/test/astribot/lib/cameraMediaScheduler.js";
import { liveStreamLimit } from "../dist/test/astribot/lib/cameraLiveSettings.js";

test("all is every robot on the page up to what the Gateway lets one viewer, and takes effect on open cards", () => {
  assert.deepEqual([[4, 2], ["all", 0], ["all", 7], ["all", 48], ["all", 120]].map(([choice, robots]) => liveStreamLimit(choice, robots)), [4, 1, 7, 48, 96]);
  const scheduler = createCameraMediaScheduler({ maxLiveStreams: 3 });
  const live = new Set();
  for (let card = 0; card < 7; card++) scheduler.acquire(`card:${card}`, "card", (granted) => granted ? live.add(card) : live.delete(card));
  assert.equal(live.size, 3);
  scheduler.setMaxLiveStreams(liveStreamLimit("all", 7));
  assert.equal(live.size, 7);
  scheduler.setMaxLiveStreams(liveStreamLimit(1, 7));
  assert.deepEqual([...live], [0]);
});
