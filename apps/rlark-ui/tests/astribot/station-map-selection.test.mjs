import assert from "node:assert/strict";
import test from "node:test";
import { loadModule, mountHook } from "../react-hooks.mjs";

const { stationMapIDs } = loadModule("pages/network-observability/stationMapIDs.ts", {});

test("closing what is open on the map gives the focus back to it, and a filtered-out link is no longer open", () => {
  const focused = [];
  let links = [{ edge: { id: "a-b" } }];
  const map = mountHook(
    "pages/network-observability/useStationMapSelection.ts",
    {},
    ({ useStationMapSelection }) => useStationMapSelection(stationMapIDs("map"), links, [{ id: "Office" }]),
    {
      window: { matchMedia: () => ({ matches: false }) },
      requestAnimationFrame: (run) => run(),
      document: { getElementById: (id) => ({ focus: () => focused.push(id) }) },
    },
  );
  const open = () => [map.current.link?.edge.id, map.current.site?.id, map.current.path];
  map.current.selectLink("a-b");
  map.render();
  map.current.selectPath("pair");
  map.render();
  assert.deepEqual(open(), ["a-b", undefined, "pair"]);
  map.current.close();
  map.render();
  map.current.selectSite("Office");
  map.render();
  assert.deepEqual(open(), [undefined, "Office", undefined]);
  map.current.close();
  map.render();
  assert.deepEqual([focused, open()], [["map-link-a-b", "map-site-Office"], [undefined, undefined, undefined]]);
  map.current.selectLink("a-b");
  links = [];
  map.render();
  assert.equal(map.current.link, undefined);
});
