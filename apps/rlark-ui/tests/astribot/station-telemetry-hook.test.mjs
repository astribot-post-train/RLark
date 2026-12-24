import assert from "node:assert/strict";
import test from "node:test";
import * as readAllPages from "../../dist/test/astribot/lib/readAllPages.js";
import * as stationOverview from "../../dist/test/astribot/lib/stationOverview.js";
import * as stationTelemetry from "../../dist/test/astribot/lib/stationTelemetry.js";
import * as stationTrends from "../../dist/test/astribot/lib/stationTrends.js";
import * as linkHistory from "../../dist/test/astribot/pages/network-observability/linkHistory.js";
import { loadModule, mountHook, pollingOn, settled } from "../react-hooks.mjs";

test("a page token that comes back ends the read and is retried at the next poll", async () => {
  const asked = [];
  const timers = [];
  const list = async ({ continue: token }) => {
    asked.push(token);
    if (asked.length > 10) throw new Error("the read never ended");
    return { items: [], continue: "same" };
  };
  const hook = mountHook("pages/network-observability/useStationTelemetry.ts", {
    "../../lib/listAllStations": loadModule("lib/listAllStations.ts", { "../api.js": { stationsApi: { list } }, "./readAllPages.js": readAllPages }),
    "../../lib/pollSerially": pollingOn({ window: { setTimeout: (_, ms) => timers.push(ms), clearTimeout() {} } }),
    "../../lib/stationOverview": stationOverview,
    "../../lib/stationTelemetry": stationTelemetry,
    "../../lib/stationTrends": stationTrends,
    "./linkHistory": linkHistory,
  }, ({ useStationTelemetry }) => useStationTelemetry(false, "", ""));
  await settled();
  assert.deepEqual(asked, [undefined, "same"]);
  assert.deepEqual([hook.current.failed, hook.current.loading, timers], [true, true, [30_000]]);
});
