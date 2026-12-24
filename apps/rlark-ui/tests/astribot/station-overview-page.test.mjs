import assert from "node:assert/strict";
import test from "node:test";
import * as i18n from "../../dist/test/astribot/i18n.js";
import * as paging from "../../dist/test/astribot/lib/paging.js";
import * as stationOverview from "../../dist/test/astribot/lib/stationOverview.js";
import { findAll, hookRuntime, jsxRuntime, loadPage, withParts } from "./hooks.mjs";

const member = (node, cluster) => ({ id: `${cluster}/${node}`, node, cluster, site: cluster, robot: false, hub: false });
const nodes = [member("s1u", "robots"), ...Array.from({ length: 14 }, (_, index) => member(`gpu-${index}`, "cloud"))];
const data = { members: new Map(nodes.map((node) => [node.id, node])), nodes, scoped: nodes, sources: nodes, pathsBySource: new Map() };
const labels = { cluster: (id) => id, site: (id) => id };

function openOverview(entry) {
  const { react, render } = hookRuntime();
  const { StationOverview } = loadPage("network-observability/StationOverview.tsx", {
    react, "react/jsx-runtime": jsxRuntime, "../../i18n": i18n, "../../lib/paging": paging, "../../lib/stationOverview": stationOverview,
    "../../components/FleetPagination": loadPage("../components/FleetPagination.tsx", {
      "react/jsx-runtime": jsxRuntime,
      "./PageSteps": loadPage("../components/PageSteps.tsx", { "react/jsx-runtime": jsxRuntime, "../i18n": i18n }),
    }),
    "../../components/OptionSelect": loadPage("../components/OptionSelect.tsx", { "react/jsx-runtime": jsxRuntime }),
  });
  const page = () => render(() => withParts(StationOverview({ data, labels, entry, zh: false })));
  const all = (match) => findAll(page(), match).map(({ props }) => props);
  return {
    select: (index, value) => all(({ type }) => type === "select")[index].onChange({ target: { value } }),
    button: (label) => all(({ type, props }) => type === "button" && props.children === label)[0],
    peers: () => all(({ props }) => "aria-pressed" in props),
    detail: () => all(({ type }) => type === "RouteDirectionDetail")[0],
  };
}

test("a pair the map opens is shown on its page of the destinations, and turned round on request", () => {
  const page = openOverview({ source: "robots/s1u", target: "cloud/gpu-13" });
  assert.deepEqual([page.peers().length, page.peers()[1]["aria-pressed"]], [2, true]);
  page.detail().onToggleReverse();
  assert.deepEqual([page.detail().directionSource.node, page.detail().direction.target.node], ["gpu-13", "s1u"]);
});

test("another filter goes back to the first destination that fits, in the source's own direction", () => {
  const page = openOverview({ source: "robots/s1u", target: "cloud/gpu-13", reverse: true });
  page.select(0, "cloud");
  assert.deepEqual([page.detail().directionSource.node, page.detail().direction.target.node], ["gpu-0", "s1u"]);
  assert.equal(page.detail().reversed, false);
  assert.equal(page.button("Previous").disabled, true);
  page.select(2, "robots");
  assert.equal(page.peers().length, 1);
});
