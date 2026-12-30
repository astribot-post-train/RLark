import assert from "node:assert/strict";
import test from "node:test";
import { ApiError } from "../../dist/test/api.js";
import * as i18n from "../../dist/test/astribot/i18n.js";
import * as cameras from "../../dist/test/astribot/lib/cameras.js";
import * as clusterProvision from "../../dist/test/astribot/lib/clusterProvision.js";
import * as clusterType from "../../dist/test/astribot/lib/clusterType.js";
import * as clusterReads from "../../dist/test/astribot/lib/clusterReads.js";
import * as controlledRobot from "../../dist/test/astribot/lib/controlledRobot.js";
import * as format from "../../dist/test/astribot/lib/format.js";
import * as machine from "../../dist/test/astribot/lib/machine.js";
import * as machineReach from "../../dist/test/astribot/lib/machineReach.js";
import * as machineSelection from "../../dist/test/astribot/lib/machineSelection.js";
import * as nodeClass from "../../dist/test/astribot/lib/nodeClass.js";
import * as nodeRemoval from "../../dist/test/astribot/lib/nodeRemoval.js";
import * as paging from "../../dist/test/astribot/lib/paging.js";
import * as readAllPages from "../../dist/test/astribot/lib/readAllPages.js";
import * as robotCalibration from "../../dist/test/astribot/lib/robotCalibration.js";
import * as robotHealth from "../../dist/test/astribot/lib/robotHealth.js";
import * as robotPlace from "../../dist/test/astribot/lib/robotPlace.js";
import * as robotHolder from "../../dist/test/astribot/lib/robotHolder.js";
import * as robotPose from "../../dist/test/astribot/lib/robotPose.js";
import * as robotPower from "../../dist/test/astribot/lib/robotPower.js";
import * as robotRepair from "../../dist/test/astribot/lib/robotRepair.js";
import * as displayName from "../../dist/test/astribot/lib/displayName.js";
import * as siteNetwork from "../../dist/test/astribot/lib/siteNetwork.js";
import * as nodeRestart from "../../dist/test/astribot/lib/nodeRestart.js";
import * as siteNodeDisplay from "../../dist/test/astribot/lib/siteNodeDisplay.js";
import * as stationCameras from "../../dist/test/astribot/lib/stationCameras.js";
import * as stationDisplay from "../../dist/test/astribot/lib/stationDisplay.js";
import * as stationElementIDs from "../../dist/test/astribot/lib/stationElementIDs.js";
import * as stationFleet from "../../dist/test/astribot/lib/stationFleet.js";
import * as stationFleetView from "../../dist/test/astribot/lib/stationFleetView.js";
import * as stationKeys from "../../dist/test/astribot/lib/stationKeys.js";
import * as stationSummary from "../../dist/test/astribot/lib/stationSummary.js";
import * as storageClass from "../../dist/test/astribot/lib/storageClass.js";
import { copy } from "../../dist/test/i18n.js";
import { findAll, hookRuntime, jsxRuntime, loadPage, settle, withParts } from "./hooks.mjs";

const refused = (message) => Promise.reject(new Error(message));
const plain = (value) => JSON.parse(JSON.stringify(value));
const alerts = (tree) => findAll(tree, ({ props }) => props.role === "alert").map(({ props }) => props.children);

// useAction as the pages use it, kept in the page's own state.
const useActionOf = (react) => (errorText = (reason) => reason.message) => {
  const [error, setError] = react.useState("");
  return {
    pending: false, error, setError,
    run: (work) => {
      setError("");
      return work().catch((reason) => setError(errorText(reason)));
    },
  };
};

const usePolledReadOf = (react, hooks) => loadPage("../components/usePolledRead.ts", { react, "../../hooks": hooks });
const useAbortableReadOf = (react) => loadPage("../components/useAbortableRead.ts", { react });
const useKeptReadsOf = (react) => loadPage("../components/useKeptReads.ts", { react });
const useActionModule = (react) => ({ useAction: useActionOf(react) });
const errorNotice = loadPage("../components/ErrorNotice.tsx", { "react/jsx-runtime": jsxRuntime });

test("a record opened from the lists stays collapsed through the polls", async () => {
  const { react, render } = hookRuntime();
  let poll;
  const joins = ["a", "b"].map((name) => ({ metadata: { name }, spec: { machine: {} } }));
  const shared = loadPage("JoinMethodShared.tsx", { react, "react/jsx-runtime": jsxRuntime, "../i18n": i18n });
  const { SSHJoinRecords } = loadPage("SSHJoinRecords.tsx", {
    "react/jsx-runtime": jsxRuntime, "../i18n": i18n, "./JoinMethodShared": shared,
    "../lib/nodeJoin": { joinStageLabel: () => "", nodeJoinView: () => ({ stages: [] }) },
  });
  const { SSHJoin } = loadPage("SSHJoin.tsx", {
    react, "react/jsx-runtime": jsxRuntime, "../i18n": i18n, "./JoinMethodShared": shared, "./SSHJoinRecords": { SSHJoinRecords },
    "../joiningApi": { nodeJoinsApi: { list: async () => [...joins] } },
    "../components/useAction": { useAction: useActionOf(react) },
    "../components/usePolledRead": usePolledReadOf(react, { useAutoRefresh: (fetcher) => { poll = fetcher; return { refresh: fetcher }; } }),
  });
  let selectedOperation = { record: "a" };
  const rows = () => {
    const page = withParts(render(() => SSHJoin({ zh: false, clusterID: "c", selectedOperation })));
    return findAll(page, ({ props }) => props.className?.startsWith("cert-list-row"));
  };
  const expanded = () => rows().map(({ props }) => props.className.endsWith("expanded"));
  rows();
  await poll();
  assert.deepEqual(expanded(), [true, false]);
  rows()[1].props.onClick();
  await poll();
  assert.deepEqual(expanded(), [false, true]);
  selectedOperation = { record: "a" };
  assert.deepEqual(expanded(), [true, false], "opening the same record again shows it");
});

test("a polled read keeps its failure until a later read succeeds, and reads for the deps chosen now", async () => {
  const { react, render } = hookRuntime();
  const { useAutoRefresh } = loadPage("../../hooks.ts", { react }, {
    window: { setInterval() {}, clearInterval() {} }, console: { warn() {} },
    document: { hidden: false, addEventListener() {}, removeEventListener() {} },
  });
  const { usePolledRead } = usePolledReadOf(react, { useAutoRefresh });
  let down = true;
  const asked = [];
  const poll = (cluster) => render(() => usePolledRead(async () => {
    asked.push(cluster);
    if (down) throw new Error("502");
  }, 1000, [cluster]));
  const { refresh } = poll("a");
  await settle();
  assert.equal(poll("a").error, "502");
  down = false;
  poll("b");
  await settle();
  assert.equal(poll("b").error, "");
  await refresh();
  assert.deepEqual(asked, ["a", "b", "b"]);
});

test("reads shown together keep the value of one that fails, and drop an answer older than the one shown", async () => {
  const { react, render } = hookRuntime();
  const { useKeptReads } = useKeptReadsOf(react);
  const reads = () => render(() => useKeptReads({ machines: [], joins: [] }));
  let answerFirst;
  const first = reads().load({ machines: new Promise((resolve) => { answerFirst = resolve; }), joins: Promise.resolve(["old"]) });
  await reads().load({ machines: Promise.resolve(["a"]), joins: Promise.resolve(["new"]) });
  answerFirst(["late"]);
  await first;
  assert.deepEqual(plain(reads().values), { machines: ["a"], joins: ["new"] });
  await reads().load({ machines: refused("502"), joins: Promise.resolve(["newer"]) });
  assert.deepEqual(plain(reads().values), { machines: ["a"], joins: ["newer"] });
  assert.deepEqual(plain(reads().failures), [{ name: "machines", message: "502" }]);
  await reads().load({ machines: Promise.resolve([]), joins: Promise.resolve([]) });
  assert.deepEqual([plain(reads().values), plain(reads().failures)], [{ machines: [], joins: [] }, []]);
});

test("a NodeClass select offers the robot classes alone, worded by the form", () => {
  const classes = { s1u: { kind: "Robot", labels: { "rlark.io/robot-model": "s1u" } }, gpu: { kind: "Server", model: "h20" } };
  const offered = nodeClass.nodeClassChoices(nodeClass.robotClasses(classes), false, nodeClass.nodeClassLabel);
  assert.deepEqual(offered, [["", "Select NodeClass"], ["s1u", "S1U"]]);
  assert.deepEqual(nodeClass.nodeClassChoices([["s1u", { model: "s1u" }]], false)[1], ["s1u", "s1u · s1u"]);
});

test("each SSH advanced setting is tied to its label, its help and its problem", () => {
  const { react, render } = hookRuntime();
  let id = 0;
  const { SSHJoinForm } = loadPage("SSHJoinForm.tsx", {
    react: { ...react, useId: () => `id${++id}` }, "react/jsx-runtime": jsxRuntime, "../i18n": i18n, "../lib/clusterProvision": clusterProvision,
    "./AdvancedField": loadPage("AdvancedField.tsx", { "react/jsx-runtime": jsxRuntime }),
  });
  const advanced = () => findAll(render(() => withParts(SSHJoinForm({ zh: false, clusterID: "c" }))), ({ type }) => type === "details")[0];
  const typed = findAll(advanced(), ({ props }) => props.placeholder === "Public IP:UDP port")[0];
  typed.props.onChange({ target: { value: "nowhere" } });
  const form = advanced();
  const byID = (wanted) => findAll(form, ({ props }) => props.id === wanted)[0];
  const labels = findAll(form, ({ type }) => type === "label");
  assert.deepEqual(labels.map(({ props }) => props.children), ["Node name", "SSH port", "Public tunnel endpoint (UDP)"]);
  const described = labels.map(({ props }) => {
    const input = byID(props.htmlFor);
    assert.equal(input.type, "input");
    return input.props["aria-describedby"].split(" ").map((part) => byID(part).props);
  });
  assert.deepEqual(described.map((parts) => parts.length), [1, 1, 2]);
  for (const [help] of described) assert.ok(help.children);
  const problem = described[2][1];
  assert.equal(problem.role, "alert");
  assert.equal(problem.children, clusterProvision.tunnelEndpointProblem("nowhere", "en"));
  assert.equal(byID(labels[2].props.htmlFor).props["aria-invalid"], true);
});

test("a record opened in one cluster is never handed to another cluster's SSH panel", async () => {
  const { react, render } = hookRuntime();
  const { JoinNodePage } = loadPage("JoinNode.tsx", {
    react, "react/jsx-runtime": jsxRuntime,
    "../../backend": { clustersApi: { list: async () => [{ id: "a" }, { id: "b" }] } },
    "../siteNetworkApi": { siteNetworkApi: { get: async () => ({ sites: [] }) } },
    "../components/useAbortableRead": useAbortableReadOf(react),
    "../lib/displayName": displayName, "../lib/siteNetwork": siteNetwork, "../i18n": i18n,
    "../components/tabKeyboard": loadPage("../components/tabKeyboard.ts", {}),
  });
  const handed = [];
  const page = () => render(() => {
    const tree = JoinNodePage({ zh: false });
    for (const { props } of findAll(withParts(tree), ({ type }) => type === "SSHJoin")) handed.push([props.clusterID, props.selectedOperation?.record]);
    return tree;
  });
  const only = (name) => findAll(page(), ({ type }) => type === name || type.name === name)[0].props;
  page();
  await settle();
  only("JoinOperationRail").onOpenSSH("join-a");
  page();
  assert.deepEqual(handed.at(-1), ["a", "join-a"]);
  const toolbar = only("JoinToolbar");
  assert.equal(toolbar.destination.clusterID, "a");
  toolbar.onSelectCluster("b");
  page();
  assert.deepEqual(handed.filter(([cluster]) => cluster === "b"), [["b", undefined]]);
});

test("only the active tab of a list is reached by Tab, and an arrow chooses the next one", () => {
  const { tabProps } = loadPage("../components/tabKeyboard.ts", {});
  const chosen = [];
  const tab = (id, active) => tabProps({ id, panelID: active ? "panel" : undefined, active, onSelect: () => chosen.push(id) });
  const tabs = [tab("a", true), tab("b", false)];
  assert.deepEqual(tabs.map((props) => [props.role, props["aria-selected"], props["aria-controls"], props.tabIndex]),
    [["tab", true, "panel", 0], ["tab", false, undefined, -1]]);
  const buttons = tabs.map((props) => ({ focus() {}, click: props.onClick }));
  buttons[0].parentElement = { querySelectorAll: () => buttons };
  tabs[0].onKeyDown({ key: "ArrowRight", currentTarget: buttons[0], preventDefault() {} });
  assert.deepEqual(chosen, ["b"]);
});

test("the SSH ports are typed as text and the draft gets the numbers", () => {
  const { react, render } = hookRuntime();
  const { UnclassifiedCandidates } = loadPage("SiteScanScope.tsx", { react, "react/jsx-runtime": jsxRuntime, "../i18n": i18n, "../lib/siteNetwork": siteNetwork });
  let draft = { ranges: [""], from: {}, includeUnclassified: true, sshPorts: [22, 2222] };
  const field = () => findAll(withParts(render(() => UnclassifiedCandidates({
    draft,
    onUpdateDraft: (update) => { draft = update(draft); },
  }))), ({ props }) => props.placeholder === "22, 2222")[0].props;
  assert.equal(field().value, "22, 2222");
  for (const [text, ports] of [["22, ", [22]], ["22", [22]], ["22,x", [22, 0]], ["", []]]) {
    field().onChange({ target: { value: text } });
    assert.equal(field().value, text);
    assert.deepEqual(plain(draft.sshPorts), ports);
  }
  draft = { ...draft, sshPorts: [2200] };
  assert.equal(field().value, "2200", "a discard shows the draft's ports");
});

async function openMachines() {
  const { react, render } = hookRuntime();
  let poll, ticked = ["a", "c"];
  const items = ["a", "b", "c"].map((name) => ({ name, node_class: "s1u", machine_type: "Robot", phase: "Discovered", admissible: true, discovery_scan_id: "scan", last_seen: new Date().toISOString() }));
  const modules = {
    react, "react/jsx-runtime": jsxRuntime, "../i18n": i18n,
    "../joiningApi": { machinesApi: { list: async () => ({ items, classes: { s1u: { labels: { zone: "x" } } } }) }, nodeJoinsApi: { list: async () => [] } },
    "../components/DiscoveryScan": { DiscoveryScanControl: "DiscoveryScanControl", useDiscoveryScan: () => ({ scan: { id: "scan", phase: "Succeeded" } }) },
    "../../hooks": { useAutoRefresh: (fetcher) => { poll = fetcher; } },
    "../components/useKeptReads": useKeptReadsOf(react),
    "../lib/machineJoin": { machineJoinProgress: () => ({ running: 0 }) },
    "../lib/machine.js": machine,
    "../lib/machineSelection": machineSelection,
    "../lib/nodeClass": nodeClass,
    "./UnjoinedMachineRows": { ScannedMachineCard: "Card", ManualSSHRow: "Row" },
    "./JoinMachinesDialog": { JoinMachinesDialog: "Dialog" },
  };
  const selection = loadPage("UnjoinedMachineSelection.tsx", modules);
  const { UnjoinedMachines } = loadPage("UnjoinedMachines.tsx", {
    ...modules,
    "./useUnjoinedMachines": loadPage("useUnjoinedMachines.ts", modules),
    "./useTickedMachines": loadPage("useTickedMachines.ts", modules),
    "./UnjoinedMachineSelection": selection,
    "./UnjoinedMachinesPanel": loadPage("UnjoinedMachinesPanel.tsx", { ...modules, "./UnjoinedMachineSelection": selection }),
  });
  const page = () => render(() => withParts(UnjoinedMachines({
    zh: false, clusterID: "c1", site: "lab", scanEnabled: true, ticked,
    setTicked: (update) => { ticked = typeof update === "function" ? update(ticked) : update; },
  })));
  page();
  await poll();
  const one = (match) => findAll(page(), match)[0]?.props;
  one(({ props }) => props.value === "x").onChange({ target: { value: "y" } });
  return {
    joinRow: (name) => one(({ type, props }) => type === "Card" && props.machine.name === name).onJoin(),
    joinTicked: () => one(({ props }) => props.className === "primary-button").onClick(),
    dialog: () => one(({ type }) => type === "Dialog"),
    ticked: () => plain(ticked),
    tick: (name) => one(({ type, props }) => type === "Card" && props.machine.name === name).onToggle(),
  };
}

test("a row's own Join takes none of the labels typed for the ticked machines", async () => {
  const page = await openMachines();
  page.joinRow("b");
  assert.deepEqual(plain(page.dialog().labels), {});
  page.joinTicked();
  assert.deepEqual(plain(page.dialog().labels), { zone: "y" });
});

test("a refused machine stays in the dialog with its labels, and Cancel keeps the ticks", async () => {
  const page = await openMachines();
  page.joinTicked();
  await page.dialog().onJoined(["a"]);
  assert.deepEqual(plain(page.dialog().machines.map(({ name }) => name)), ["c"]);
  assert.deepEqual(plain(page.dialog().labels), { zone: "y" });
  assert.equal(Boolean(page.dialog().canSubmitMachines()), true);
  page.dialog().onClose();
  assert.equal(page.dialog(), undefined);
  assert.deepEqual(page.ticked(), ["c"]);
});

test("labels typed for one batch are not the next batch's", async () => {
  const page = await openMachines();
  page.joinTicked();
  await page.dialog().onJoined(["a", "c"]);
  page.dialog();
  page.tick("b");
  page.joinTicked();
  assert.deepEqual(plain(page.dialog().labels), {});
});

test("only a machine that can join here is told to click Join", () => {
  const { ScannedMachineCard } = loadPage("UnjoinedMachineRows.tsx", {
    "react/jsx-runtime": jsxRuntime, "../i18n": i18n, "../lib/machine.js": machine, "../lib/machineReach.js": machineReach,
    "../lib/machineSelection": machineSelection, "../lib/format": format,
  });
  const stopped = (extra) => JSON.stringify(withParts(ScannedMachineCard({
    zh: false, clusterID: "c1", now: Date.now(), classes: { s1u: {} },
    machine: { name: "m", node_class: "s1u", machine_type: "Robot", phase: "Admitted", ...extra },
  }))).includes("click Join to retry");
  assert.equal(stopped({ admissible: true, problem: "JoinStopped" }), true);
  assert.equal(stopped({ admissible: false, joining: true, admit_cluster_id: "c2" }), false);
});

test("a cluster whose site nodes cannot be read keeps them and leaves the others live", async () => {
  const { react, render } = hookRuntime();
  let broken = "", poll;
  const station = (name, namespace) => ({ metadata: { name, namespace }, spec: {} });
  const clusters = [{ id: "one", agentNamespace: "ns-one" }, { id: "two", agentNamespace: "ns-two" }];
  const modules = {
    react, "../../api": { ApiError },
    "../../backend": { clustersApi: { list: async () => clusters }, nodesApi: { list: async () => [] } },
    "../../hooks": { useAutoRefresh: (fetcher) => { poll = fetcher; return { refresh: fetcher }; } },
    "../siteNetworkApi": {
      siteNodesApi: { list: (id) => id === broken ? refused("502") : Promise.resolve({ items: [{ cluster_id: id, node_name: "robot", online: true }] }) },
    },
    "../api": {
      stationsApi: { list: async () => ({ items: [station("robot", "ns-one"), station("robot", "ns-two")] }) },
    },
    "../components/useAbortableRead": useAbortableReadOf(react),
    "../components/useNodeEvents": { useNodeEvents: () => {} },
    "../i18n": i18n,
    "../lib/clusterReads": clusterReads,
    "../lib/stationDisplay": { clusterForStation: (list, namespace) => list.find((cluster) => cluster.agentNamespace === namespace) },
    "../lib/stationKeys": stationKeys,
  };
  const { useStationsData } = loadPage("useStationsData.ts", {
    ...modules, "../lib/listAllStations": loadPage("../lib/listAllStations.ts", { "../api.js": modules["../api"], "./readAllPages.js": readAllPages }), "./useSiteNodes": loadPage("useSiteNodes.ts", modules),
  });
  const data = () => render(() => useStationsData({ clusterID: "", publicInventory: false, zh: false }));
  data();
  await poll();
  await settle();
  broken = "two";
  await data().load();
  await settle();
  const { items, siteDataStateOf, siteNodeOf } = data();
  assert.deepEqual(plain(items.map(siteDataStateOf)), ["ready", "unavailable"]);
  assert.deepEqual(plain(items.map((item) => siteNodeOf(item)?.online)), [true, true]);
});

test("a reload asked for before the cluster filter changed reads the cluster chosen now", async () => {
  const { react, render } = hookRuntime();
  const read = [];
  let repeated;
  const { useAutoRefresh } = loadPage("../../hooks.ts", { react }, {
    window: { setInterval() {}, clearInterval() {}, addEventListener() {}, removeEventListener() {} },
    document: { hidden: true, addEventListener() {}, removeEventListener() {} },
  });
  const { useStationsData } = loadPage("useStationsData.ts", {
    react, "../../hooks": { useAutoRefresh }, "../../api": { ApiError }, "../i18n": i18n, "../lib/stationKeys": stationKeys,
    "../components/useAbortableRead": useAbortableReadOf(react),
    "../lib/listAllStations": loadPage("../lib/listAllStations.ts", {
      "../api.js": { stationsApi: { list: async ({ cluster_id }) => { read.push(cluster_id); return { items: [], continue: repeated }; } } },
      "./readAllPages.js": readAllPages,
    }),
    "../lib/readAllPages": readAllPages,
    "../components/useNodeEvents": { useNodeEvents: () => {} },
    "./useSiteNodes": { useSiteNodes: () => ({ setSiteDataState() {} }) },
  });
  const data = (clusterID) => render(() => useStationsData({ clusterID, publicInventory: true, zh: false }));
  const { load } = data("a");
  data("b");
  read.length = 0;
  await load();
  assert.deepEqual(read, ["b"]);
  repeated = "same";
  await load();
  assert.deepEqual([read, data("b").error], [["b", "b", "b"], "Repeated station page cursor"]);
});

test("a robot that keeps its place without a record opens its details, in its own cluster", () => {
  const { react, render } = hookRuntime();
  let scope;
  const kept = { metadata: { namespace: "ns-one", name: "s1u-001" }, spec: {} };
  const { useStationsPage } = loadPage("useStationsPage.ts", {
    react,
    "../components/useRobotMachines": { useRobotMachines: () => ({ machines: {} }) }, "../i18n": i18n,
    "../lib/stationDisplay": stationDisplay, "../lib/webBase": { publicEdition: () => false },
    "./stationView": loadPage("stationView.ts", { "../lib/stationDisplay": stationDisplay, "../lib/stationKeys": stationKeys }),
    "./useRobotFleetToggles": { useRobotFleetToggles: () => ({}) },
    "./useStationActions": { useStationActions: () => ({}) },
    "./useStationAdmissions": { useStationAdmissions: ({ admissionsScope }) => { scope = admissionsScope; return { admissionsByKey: new Map() }; } },
    "./useStationFleet": { useStationFleet: () => ({
      fleetByKey: new Map([["ns-one/s1u-001", kept]]), metrics: { robots: 1 }, labelsOf() {}, isHolderItem: () => true,
      cameraReportOf() {}, powerNoteOf() {}, restartObservationOf() {},
    }) },
    "./useStationsData": { useStationsData: () => ({
      items: [], clusters: [{ id: "one", agentNamespace: "ns-one" }], nodesByKey: {}, siteNodeOf() {}, siteDataStateOf() {}, nodeOf() {},
    }) },
    "./useStationsViewState": {
      useStationsViewState: () => ({ filters: {}, viewState: {}, selection: { chosen: new Set() }, overlays: { openKey: "ns-one/s1u-001" } }),
      useStationsViewSync: () => ({}),
    },
  });
  const { detail } = render(() => useStationsPage(copy.en, () => {}));
  assert.equal(detail.item, kept);
  assert.deepEqual([detail.cluster.id, detail.zh, detail.expanded, detail.hasNode], ["one", false, true, false]);
  // Its holder is switched on the Node under the station's own name while the Node itself is away.
  assert.deepEqual(plain(detail.holder.node.metadata), { name: "s1u-001", namespace: "ns-one" });
  assert.equal(scope, "one");
});

test("a robot's power note is its Node's, or the station's own in the public list", () => {
  const annotated = (note) => ({ namespace: "ns", name: "robot", annotations: { "rlark.io/power": note } });
  const noteShown = (publicInventory, nodesByKey) => {
    const { react, render } = hookRuntime();
    const { useStationFleet } = loadPage("useStationFleet.ts", {
      react, "../lib/controlledRobot": controlledRobot, "../lib/nodeRestart": nodeRestart, "../lib/robotHolder": robotHolder,
      "../lib/robotPower.js": robotPower, "../lib/stationCameras": stationCameras, "../lib/stationDisplay": stationDisplay,
      "../lib/stationFleet": stationFleet, "../lib/stationFleetView": stationFleetView, "../lib/stationKeys": stationKeys,
      "../lib/stationSummary": stationSummary,
    }, { Map, Set });
    const items = [{ metadata: annotated("station"), spec: { nodeUID: "uid" } }];
    const fleet = render(() => useStationFleet({
      data: { items, clusters: [], nodesByKey, siteNodes: {} }, admissionsByKey: new Map(), holderMachines: {}, publicInventory,
      filters: { clusterID: "", phase: "", search: "", summaryFilter: "", alertOnly: false, model: "", zone: "", powerFilter: "all", occupancy: "all", sort: "name" },
      layout: { collapsed: new Set(), cardPage: 1, cardPageSize: 48, wallKeys: new Set(), wallPage: 1 }, chosen: new Set(),
    }));
    return fleet.powerNoteOf("ns/robot");
  };
  assert.equal(noteShown(false, { "ns/robot": { metadata: annotated("node") } }), "node");
  assert.equal(noteShown(false, {}), undefined);
  assert.equal(noteShown(true, {}), "station");
});

test("a failed trend read is tried again soon, a good one at the period's own pace", async () => {
  for (const [answer, delay] of [[() => refused("503"), 15_000], [async () => ({ member_uid: "uid" }), 300_000]]) {
    const { react, render } = hookRuntime();
    const delays = [];
    const window = { setTimeout: (_, ms) => delays.push(ms), clearTimeout() {} };
    const repeatedRead = loadPage("../components/useRepeatedRead.ts", { react, "../../api": { ApiError } }, { window });
    const { StationHardware } = loadPage("StationHardware.tsx", {
      react, "react/jsx-runtime": jsxRuntime, "../components/useRepeatedRead": repeatedRead, "../i18n": i18n,
      "../api": { readHost: () => new Promise(() => {}), readTrend: answer },
      "./StationHardwareTrend": { formatMetric: () => "", StationHardwareTrend: "Trend" },
    });
    render(() => withParts(StationHardware({ zh: false, station: { metadata: { name: "robot", namespace: "ns" }, spec: { nodeUID: "uid" } } })));
    await settle();
    assert.deepEqual(delays, [delay]);
  }
});

test("a read that pauses with the tab reads nothing while it is hidden and at once when it is shown", async () => {
  const { react, render } = hookRuntime();
  let reads = 0, scheduled = 0, visibilityChanged;
  const document = { hidden: true, addEventListener: (_, listener) => { visibilityChanged = listener; } };
  const window = { setTimeout: () => ++scheduled, clearTimeout() {} };
  const { useRepeatedRead } = loadPage("../components/useRepeatedRead.ts", { react, "../../api": { ApiError } }, { document, window });
  const read = async () => ++reads;
  const reading = () => render(() => useRepeatedRead(read, { refreshMs: 1000, retryMs: 1000, pauseWhenHidden: true }));
  reading();
  assert.equal(reads, 0);
  document.hidden = false;
  visibilityChanged();
  visibilityChanged();
  document.hidden = true;
  await settle();
  assert.deepEqual([reads, scheduled, reading().data], [1, 0, 1], "one read at a time, none planned while hidden");
});

test("a repair that waits for its first step shows its cause and what it waits for", () => {
  const { StationRobotSection } = loadPage("StationRobotSection.tsx", {
    "react/jsx-runtime": jsxRuntime, "../i18n": i18n, "../lib/robotHealth": robotHealth, "../lib/robotPower.js": robotPower, "../lib/robotRepair": robotRepair,
  });
  const text = (repair) => JSON.stringify(withParts(StationRobotSection({
    view: {
      zh: false, item: { metadata: { name: "robot", namespace: "ns" } },
      repairNote: JSON.stringify({ steps: [], history: [], waiting: "", cause: "", ...repair }),
    },
  })));
  assert.match(text({ phase: "waiting", cause: "camera stuck", waiting: "emergency stop" }), /camera stuck.*emergency stop/);
  const repaired = text({ phase: "repaired", cause: "camera stuck", waiting: "emergency stop" });
  assert.match(repaired, /camera stuck/);
  assert.doesNotMatch(repaired, /waiting: /);
  assert.doesNotMatch(text({ phase: "idle" }), /Automatic repair/);
});

test("the cluster name can be emptied: the default is a hint, not its value", () => {
  const { NewClusterFormPanel } = loadPage("NewClusterFormPanel.tsx", {
    "react/jsx-runtime": jsxRuntime, "../i18n": i18n, "../lib/clusterType": clusterType, "../lib/clusterProvision": clusterProvision,
  });
  const form = withParts(NewClusterFormPanel({
    form: { clusterType: "gpu", site: "baidu", cluster: "", joinBy: "ssh", address: "" }, problems: {}, cleared: [], zh: false,
  }));
  const { value, placeholder } = findAll(form, ({ props }) => props.id === "new-cluster-cluster")[0].props;
  assert.deepEqual([value, placeholder], ["", "rlark-baidu-gpu"]);
});

test("the failed self-check items are listed in the console's language", () => {
  const { StationTileOverlay } = loadPage("StationTileOverlay.tsx", {
    "react/jsx-runtime": jsxRuntime, "../i18n": i18n, "../lib/robotCalibration": robotCalibration, "../lib/robotHealth": robotHealth, "../lib/robotPlace": robotPlace, "../lib/robotRepair": robotRepair,
    "../lib/nodeNetwork": { vendorPageURL: () => "" }, "../lib/siteNodeDisplay": siteNodeDisplay,
    "../lib/stationDisplay": stationDisplay, "../lib/stationElementIDs": stationElementIDs,
  });
  const selfCheck = JSON.stringify({ failed: [{ name: "camera head", detail: "no frame" }, { name: "driver", detail: "down" }] });
  const text = (zh) => JSON.stringify(withParts(StationTileOverlay({
    card: {
      zh, station: { metadata: { name: "robot", namespace: "ns" }, spec: {} },
      labels: { "rlark.io/self-check-state": "failed" },
      node: { metadata: { name: "robot", annotations: { "rlark.io/self-check": selfCheck } } },
    },
    tile: { phase: "Bound" }, facts: {}, versions: {}, camera: {},
  })));
  assert.ok(text(false).includes("camera head no frame, driver down"));
  assert.ok(text(true).includes("camera head no frame、driver down"));
});

test("a list's page buttons stop at its ends and are named by their words or their label", () => {
  const { PageSteps } = loadPage("../components/PageSteps.tsx", { "react/jsx-runtime": jsxRuntime, "../i18n": i18n });
  const asked = [];
  const buttons = (props) =>
    findAll(withParts(PageSteps({ lastPage: 2, zh: false, onPage: (page) => asked.push(page), ...props })), ({ type }) => type === "button")
      .map(({ props: button }) => button);
  assert.deepEqual([0, 1, 2].map((page) => buttons({ page }).map(({ disabled }) => disabled)), [[true, false], [false, false], [false, true]]);
  for (const button of buttons({ page: 1 })) button.onClick();
  assert.deepEqual(asked, [0, 2]);
  assert.deepEqual(buttons({ page: 1 }).map((button) => button["aria-label"]), ["Previous page", "Next page"]);
  assert.deepEqual(buttons({ page: 1, inWords: true }).map(({ children }) => children), ["Previous", "Next"]);
});

test("a refused delete is told in the station's own dialog", async () => {
  const { react, render } = hookRuntime();
  const modules = {
    react,
    "../../backend": { nodesApi: {} },
    "../api": { stationsApi: { deleteStation: () => refused("still reports") } },
    "../components/ConfirmDialog": { confirmInPage: async () => true },
    "../components/useNodeRestart": { useNodeRestart: () => ({}) },
    "../components/useRobotPower": { useRobotPower: () => ({}) },
    "../components/useRobotRejoin": { useRobotRejoin: () => ({}) },
    "../i18n": i18n,
    "../lib/stationRecord": { stationDeletable: () => true, stationHasNodeUIDConflict: () => false },
    "../lib/stationDisplay": { clusterForStation: () => ({ id: "one" }) },
    "../lib/stationKeys": { keyOf: ({ metadata }) => metadata.name },
  };
  const { useStationActions } = loadPage("useStationActions.ts", {
    ...modules, "./useStationRecordActions": loadPage("useStationRecordActions.ts", modules),
  });
  const actions = () => render(() => useStationActions({ nodesByKey: {}, zh: false, load: async () => {} }));
  await actions().removeRecord({ metadata: { name: "robot" }, spec: { nodeUID: "uid" } });
  assert.deepEqual(plain(actions().actionError), { key: "robot", message: "still reports" });
});

test("the site insights keep what was read and name what cannot be", async () => {
  const { react, render } = hookRuntime();
  let down = true;
  const { useSiteInsights } = loadPage("useSiteInsights.ts", {
    react,
    "../../backend": { clustersApi: { list: async () => [] } },
    "../joiningApi": {
      machinesApi: { list: () => down ? refused("403") : Promise.resolve({ items: [{ name: "m" }] }) },
    },
    "../siteNetworkApi": {
      siteNodesApi: { list: () => down ? refused("502") : Promise.resolve({ items: [{ cluster_id: "one", online: true, cameras: "not JSON" }] }) },
    },
    "../i18n": i18n,
    "../lib/cameras": cameras,
    "../components/useKeptReads": useKeptReadsOf(react),
    "../lib/siteNetwork": siteNetwork,
    "../lib/format": format,
    "../lib/machine.js": machine,
    "../lib/robotPower.js": { ...robotPower, isRobotNode: () => true },
  });
  let view = { sites: [{ name: "lab", clusters: ["one"] }] };
  const insights = () => render(() => useSiteInsights(view, new Map(), [], false));
  await insights().loadInsights(view);
  assert.deepEqual([insights().machinesRead, insights().nodesRead], [false, false]);
  assert.equal(insights().error, "machines: 403; site nodes of one: 502");
  down = false;
  await insights().loadInsights(view);
  assert.equal(insights().error, "");
  down = true;
  await insights().loadInsights(view);
  assert.deepEqual([insights().machinesRead, insights().robotsOnline], [true, 1]);
  assert.match(insights().error, /502/);
  assert.deepEqual(plain(insights().cameraStats), { ok: 0, total: 0 });
  view = { sites: [{ name: "lab", clusters: ["two"] }] };
  await insights().loadInsights(view);
  assert.equal(insights().nodesRead, false, "a cluster that left the sites does not count as read");
  assert.match(insights().error, /site nodes of two: 502/);
});

test("the storage list keeps its rows and tells a failed refresh or delete", async () => {
  const { react, render } = hookRuntime();
  let list = async () => ({ ks3: { name: "ks3" } });
  const asked = [];
  const { StorageClassesPage } = loadPage("Storage.tsx", {
    react, "react/jsx-runtime": jsxRuntime,
    "../../backend": { storageClassesApi: { list: () => list(), remove: () => refused("in use") } },
    "../../components/shared": { PageToolbar: "Toolbar", useColumnFilter: () => ({ openFor() {} }) },
    "../../i18n": { copy }, "../i18n": i18n,
    "../components/ConfirmDialog": { confirmInPage: async (text) => asked.push(text) },
    "../components/ErrorNotice": errorNotice,
    "../components/useAbortableRead": useAbortableReadOf(react), "../components/useAction": useActionModule(react),
    "../lib/paging": paging,
    "../lib/storageClass": storageClass,
  });
  let refreshKey = 0;
  const page = () => withParts(render(() => StorageClassesPage({ copy: copy.en, refreshKey })));
  const find = (match) => findAll(page(), match)[0]?.props;
  const rows = () => findAll(page(), ({ props }) => props.className === "storage-name-cell").length;
  page();
  await settle();
  list = () => refused("502");
  find(({ type }) => type === "Toolbar").onRefresh();
  page();
  await settle();
  assert.deepEqual([rows(), plain(alerts(page()))], [1, ["502"]]);
  find(({ props }) => props.className === "icon-button danger").onClick({ stopPropagation() {} });
  await settle();
  assert.equal(asked.length, 1);
  assert.deepEqual(plain(alerts(page())), ["in use"]);
  list = async () => ({ ks3: { name: "ks3" }, created: { name: "created" } });
  refreshKey += 1;
  page();
  await settle();
  assert.deepEqual([rows(), plain(alerts(page()))], [2, []], "a storage created after a refused delete");
});

const loadStorageForm = (modules) =>
  loadPage("StorageClassCreatePage.tsx", { ...modules, "./useStorageForm": loadPage("useStorageForm.ts", modules) });

test("a storage edit that does not go through says the save failed", async () => {
  const { react, render } = hookRuntime();
  const { StorageClassCreatePage } = loadStorageForm({
    react, "react/jsx-runtime": jsxRuntime,
    "../../api": { ApiError },
    "../../backend": { clustersApi: { list: async () => [] }, storageClassesApi: { providers: async () => [], update: () => refused("Failed to fetch") } },
    "../../i18n": { copy }, "../i18n": i18n,
    "../components/dialogKeyboard": { useEscape: () => {} },
    "../components/useAbortableRead": useAbortableReadOf(react), "../components/useAction": useActionModule(react),
    "../lib/storageClass": storageClass,
  });
  const initialStorageClass = storageClass.normalizeStorageClass({ name: "ks3" });
  const page = () => render(() => StorageClassCreatePage({ copy: copy.en, initialStorageClass }));
  await findAll(page(), ({ type }) => type === "form")[0].props.onSubmit({ preventDefault() {} });
  assert.match(JSON.stringify(alerts(withParts(page()))), /Failed to save storage class/);
});

test("a storage form whose providers cannot be read says so and still offers the clusters", async () => {
  const { react, render } = hookRuntime();
  const { useStorageFormOptions } = loadPage("useStorageForm.ts", {
    react,
    "../../backend": {
      clustersApi: { list: async () => [{ id: "one" }] },
      storageClassesApi: { providers: () => refused("502") },
    },
    "../components/useAbortableRead": useAbortableReadOf(react),
  });
  const options = () => plain(render(useStorageFormOptions));
  options();
  await settle();
  assert.deepEqual(options(), { providers: [], clusters: [{ id: "one" }], errors: ["502", ""] });
});

test("a robot model catalog that cannot be read is not called empty", async () => {
  const { react, render } = hookRuntime();
  const { RobotModelsPage } = loadPage("RobotModels.tsx", {
    react, "react/jsx-runtime": jsxRuntime, "../i18n": i18n,
    "../joiningApi": { robotModelsApi: { list: () => refused("502") } },
    "../components/useAbortableRead": useAbortableReadOf(react), "../components/useAction": useActionModule(react),
  }, { Error });
  const page = () => render(() => RobotModelsPage({ zh: false }));
  page();
  await settle();
  assert.deepEqual(plain(alerts(page())), ["502"]);
  assert.doesNotMatch(JSON.stringify(page()), /catalog is empty/);
});

test("the last page of a repository's tags never passes for its only one on the way back to the first", async () => {
  const { react, render } = hookRuntime();
  const pages = { "": { items: [], next: "m" }, m: { items: [], next: "" } };
  let fail = false;
  const { useRepositoryTags } = loadPage("useRepositoryTags.ts", {
    react, "../components/useAbortableRead": loadPage("../components/useAbortableRead.ts", { react }),
    "../registryApi": {
      registryBrowseApi: { tagDetails: async (_registry, _repository, cursor) => fail ? refused("down") : pages[cursor] },
      registryError: (reason) => reason.message,
    },
  });
  const args = { registryID: "r", repository: "busybox", zh: false, onFirstPage() {} };
  const tags = () => render(() => useRepositoryTags(args));
  tags();
  await settle();
  tags().setCursor("m");
  tags();
  await settle();
  assert.deepEqual([tags().page.next, tags().onlyPage], ["", false]);
  fail = true;
  tags().setCursor("");
  assert.equal(tags().onlyPage, false, "while the first page is read");
  await settle();
  assert.deepEqual([tags().error, tags().onlyPage], ["down", false]);
  pages[""].next = "";
  fail = false;
  tags().reload();
  tags();
  await settle();
  assert.equal(tags().onlyPage, true);
});

test("a node removal has no target while its preflight runs or after it failed", async () => {
  const { react, render } = hookRuntime();
  let clusters = () => refused("502");
  const { useRemovalPreflight } = loadPage("useRemovalPreflight.ts", {
    react, "../i18n": i18n, "../lib/machine": machine, "../lib/nodeRemoval": nodeRemoval,
    "../components/useAbortableRead": loadPage("../components/useAbortableRead.ts", { react }),
    "../../backend": { clustersApi: { list: () => clusters() }, podsApi: { list: async () => [] } },
    "../api": {
      stationsApi: { list: async () => ({ items: [{ metadata: { namespace: "ns", name: "n1" }, spec: { nodeUID: "uid-1" } }] }) },
    },
    "../joiningApi": { machinesApi: { list: async () => ({ items: [] }) } },
  });
  const preflight = () => render(() => useRemovalPreflight({ metadata: { name: "n1", namespace: "ns" } }, false));
  assert.deepEqual([preflight().loading, preflight().target], [true, null]);
  await settle();
  assert.deepEqual([preflight().loading, preflight().target, preflight().error], [false, null, "502"]);
  clusters = async () => [{ id: "c1", agentNamespace: "ns" }];
  preflight().retry();
  assert.deepEqual([preflight().loading, preflight().target, preflight().error], [true, null, ""]);
  await settle();
  assert.deepEqual([preflight().target.cluster.id, preflight().target.nodeUID], ["c1", "uid-1"]);
});

test("a repository's tags start from the page the list read, and the first page is read anew after a later one", async () => {
  const { react, render } = hookRuntime();
  const read = [];
  const { useRepositoryTags } = loadPage("useRepositoryTags.ts", {
    react, "../components/useAbortableRead": loadPage("../components/useAbortableRead.ts", { react }),
    "../registryApi": { registryBrowseApi: { tagDetails: async (_, repository, cursor) => { read.push(cursor); return { items: [cursor || "fresh"] }; } } },
  });
  const seen = [];
  const onFirstPage = (repository, { page }) => seen.push([repository, page.items[0]]);
  const initial = { items: ["listed"] };
  const tags = () => render(() => useRepositoryTags({ registryID: "r", repository: "app", initial, zh: false, onFirstPage }));
  assert.deepEqual([tags().loading, tags().page.items[0], read], [false, "listed", []]);
  tags().setCursor("next");
  assert.equal(tags().loading, true);
  await settle();
  assert.deepEqual([tags().loading, tags().page.items[0]], [false, "next"]);
  tags().openFirstPage();
  tags();
  await settle();
  assert.deepEqual([tags().page.items[0], read, seen], ["fresh", ["next", ""], [["app", "fresh"]]]);
});

test("switching the edited storage in an open dialog saves the new storage's own fields", async () => {
  const { react, render } = hookRuntime();
  const updates = [];
  const { StorageClassCreatePage } = loadStorageForm({
    react, "react/jsx-runtime": jsxRuntime,
    "../../api": { ApiError },
    "../../backend": {
      clustersApi: { list: async () => [] },
      storageClassesApi: { providers: async () => [], update: async (name, { bucket, ...payload }) => { updates.push([name, payload.name, bucket]); } },
    },
    "../components/dialogKeyboard": { useEscape: () => {} },
    "../components/useAbortableRead": useAbortableReadOf(react), "../components/useAction": useActionModule(react),
    "../i18n": i18n,
    "../lib/storageClass": storageClass,
  });
  const storage = (name) => storageClass.normalizeStorageClass({ name, bucket: `bucket-${name}` });
  let initialStorageClass = storage("a");
  const page = () => render(() => StorageClassCreatePage({ copy: copy.en, onBack: () => {}, initialStorageClass }));
  page();
  await settle();
  initialStorageClass = storage("b");
  page();
  const [form] = findAll(page(), ({ type }) => type === "form");
  await form.props.onSubmit({ preventDefault: () => {} });
  assert.deepEqual(updates, [["b", "b", "bucket-b"]]);
});

test("the pose asked of one robot is never shown for the next one chosen", async () => {
  const { react, render } = hookRuntime();
  const sent = [];
  const { useRobotFleetToggles } = loadPage("useRobotFleetToggles.ts", {
    react, "../i18n": i18n, "../lib/robotPose": robotPose,
    "../api": { stationsApi: { setRobotPose: async (node, _, pose) => { sent.push([node, pose]); } } },
    "../components/ConfirmDialog": { confirmInPage: async () => true },
    "../components/RobotControls": { homeCaution: () => "" },
  });
  let chosenEntries = [{ key: "ns/a", node: "a", namespace: "ns" }];
  const toggles = () => render(() => useRobotFleetToggles({ heldRobots: [], chosenEntries, nodesByKey: {}, zh: false, load: async () => {} }));
  await toggles().toggleDesiredPose();
  assert.equal(toggles().poseDesiredHome, true, "lit before the robot's label is read back");
  chosenEntries = [{ key: "ns/b", node: "b", namespace: "ns" }];
  assert.equal(toggles().poseDesiredHome, false);
  await toggles().toggleDesiredPose();
  assert.deepEqual(sent, [["a", "home"], ["b", "home"]]);
});

test("a robot that is not home yet is named in the console's own punctuation", () => {
  for (const [zh, separator] of [[true, "："], [false, ": "]]) {
    const { react, render } = hookRuntime();
    const { useRobotFleetToggles } = loadPage("useRobotFleetToggles.ts", {
      react, "../i18n": i18n, "../lib/robotPose": { ...robotPose, desiredPoseView: () => ({ home: false, text: "moving" }) },
    });
    const chosenEntries = [{ key: "ns/a", node: "a", namespace: "ns" }];
    const { notHome } = render(() => useRobotFleetToggles({ heldRobots: [], chosenEntries, nodesByKey: {}, zh, load: async () => {} }));
    assert.deepEqual(plain(notHome), [`a${separator}moving`]);
  }
});

test("a refused cluster action stays told in its dialog through the polls", async () => {
  const { react, render } = hookRuntime();
  let poll;
  const { ClusterManagementPage } = loadPage("ClusterManagement.tsx", {
    react, "react/jsx-runtime": jsxRuntime, "../i18n": i18n,
    "../lib/clusterType": { clusterTypes: [] },
    "../../components/shared": { useColumnFilter: () => ({}), PageToolbar: "PageToolbar", Pagination: "Pagination" },
    "../components/useRobotPower": { useRobotPower: () => ({}) },
    "./useClusterFilters": { useClusterFilters: () => ({ types: [], phases: [] }) },
    "./useClusterLifecycle": loadPage("useClusterLifecycle.ts", {
      react, "../../backend": { clustersApi: { lifecycle: () => refused("jobs are running") } },
      "../components/useAction": { useAction: useActionOf(react) },
    }),
    "./useManagedClusters": loadPage("useManagedClusters.ts", {
      react,
      "../../backend": { clustersApi: { list: async () => [] }, nodesApi: { list: async () => [] } },
      "../../hooks": { useAutoRefresh: (fetcher) => { poll = fetcher; } },
    }),
  });
  const page = () => withParts(render(() => ClusterManagementPage({ copy: copy.en, onSelectCluster: () => {} })));
  const only = (name) => findAll(page(), ({ type }) => type === name)[0].props;
  only("ClusterInfraTable").onClusterAction({ id: "c1" }, "cordon");
  await only("ClusterActionConfirmDialog").onConfirm();
  assert.equal(only("ClusterActionConfirmDialog").error, "jobs are running");
  await poll();
  assert.equal(only("ClusterActionConfirmDialog").error, "jobs are running");
});

test("a relay is switched on the site network as it is now, whatever was written since the page opened", async () => {
  const { react, render } = hookRuntime();
  const hub = (nodeName, relay) => ({ clusterID: "c", nodeName, relay, endpoints: [{ scope: "Public", address: nodeName }] });
  let version = 1, nodes = [hub("a", true), hub("b", false)];
  const spec = () => ({ resourceVersion: String(version), nodes });
  const { PublicRelays } = loadPage("../components/PublicRelays.tsx", {
    react, "react/jsx-runtime": jsxRuntime, "../i18n": i18n, "../lib/stationKeys": stationKeys,
    "./useAction": { useAction: useActionOf(react) },
    "../siteNetworkApi": { siteNetworkApi: {
      spec: async () => spec(),
      updateSpec: async (sent) => {
        if (sent.resourceVersion !== String(version)) return refused("the SiteNetwork changed meanwhile");
        nodes = sent.nodes;
        version += 1;
        const saved = spec();
        version += 1; // the station controller's status
        return saved;
      },
    } },
  });
  const page = () => render(() => PublicRelays({ zh: false, disabled: false }));
  const switches = () => findAll(page(), ({ type }) => type === "input").map(({ props }) => props);
  page();
  await settle();
  for (const [index, checked] of [[1, true], [0, false]]) {
    switches()[index].onChange({ target: { checked } });
    await settle();
  }
  assert.deepEqual(alerts(page()), []);
  assert.deepEqual(nodes.map((node) => node.relay), [false, true]);
});
