import assert from "node:assert/strict";
import test from "node:test";
import { ApiError } from "../../dist/test/api.js";
import { stationsApi } from "../../dist/test/astribot/api.js";
import * as i18n from "../../dist/test/astribot/i18n.js";
import * as parseJSON from "../../dist/test/astribot/lib/parseJSON.js";
import * as robotCalibration from "../../dist/test/astribot/lib/robotCalibration.js";
import * as stationFormat from "../../dist/test/astribot/lib/stationFormat.js";
import { astribotMockRoute } from "../../dist/test/astribot/mockBackend.js";
import { mockCalibrationPoses, mockCalibrations } from "../../dist/test/astribot/mockStations.js";
import { findAll, hookRuntime, jsxRuntime, loadPage, settle } from "./hooks.mjs";

const { correctionSize, whyNotCalibrated } = robotCalibration;
const passed = mockCalibrations["s1u-01-x86"][0];
const [unfinished, failed] = mockCalibrations["s1u-04-x86"];

test("a correction's size is its shift in mm and its turn in degrees", () => {
  const turn = 0.01, c = Math.cos(turn), s = Math.sin(turn);
  const size = correctionSize([[c, 0, s, 0.003], [0, 1, 0, 0], [-s, 0, c, -0.004], [0, 0, 0, 1]]);
  assert.ok(Math.abs(size.mm - 5) < 1e-9);
  assert.ok(Math.abs(size.degrees - 0.572958) < 1e-6);
  assert.deepEqual(correctionSize([[1, 0, 0, 0], [0, 1, 0, 0], [0, 0, 1, 0], [0, 0, 0, 1]]), { mm: 0, degrees: 0 });
});

test("a robot without the label is told why: the failed and the missing cameras, or no poses", () => {
  assert.equal(whyNotCalibrated(failed.record, true), "右腕相机不合格");
  const { head } = passed.record.cameras;
  assert.equal(whyNotCalibrated({ date: "2026-12-28", cameras: { head }, rejected: { left_wrist: "x" } }, false), "failed cameras: Left wrist, Right wrist");
  assert.equal(whyNotCalibrated({ ...passed.record, rejected: null }, false), "the round has no poses to check it by");
});

// The panel with the given requests. Each part of it keeps a state of its own; page() renders them all once more.
function calibrationPanel(view, api = {}, answer = true) {
  const questions = [], cleanups = [], parts = new Map();
  let runtime;
  const react = new Proxy({}, {
    get: (_, name) => (...args) => (name === "useEffect"
      ? runtime.react.useEffect(() => { cleanups.push(args[0]() ?? (() => {})); }, args[1])
      : runtime.react[name](...args)),
  });
  const load = (file, modules = {}) => loadPage(file, { react, "react/jsx-runtime": jsxRuntime, "../i18n": i18n, ...modules });
  const urls = { made: 0, revoked: [] };
  const { RobotCalibrationPanel } = loadPage("RobotCalibrationPanel.tsx", {
    react, "react/jsx-runtime": jsxRuntime, "../i18n": i18n, "../api": { stationsApi: api },
    "../lib/parseJSON": parseJSON, "../lib/robotCalibration": robotCalibration, "../lib/stationFormat": stationFormat,
    "../components/useAbortableRead": load("../components/useAbortableRead.ts"),
    "../components/useAction": load("../components/useAction.ts"),
    "../components/ErrorNotice": load("../components/ErrorNotice.tsx"),
    "../components/ConfirmDialog": { confirmInPage: async (text) => { questions.push(text); return answer; } },
  }, { URL: { createObjectURL: () => `blob:${++urls.made}`, revokeObjectURL: (url) => url && urls.revoked.push(url) } });
  const rendered = (tree, path) => {
    if (Array.isArray(tree)) return tree.map((child, index) => rendered(child, `${path}/${child?.props?.picture ?? index}`));
    if (!tree?.props) return tree;
    if (typeof tree.type !== "function") return { ...tree, props: { ...tree.props, children: rendered(tree.props.children, `${path}>`) } };
    const part = parts.get(path) ?? parts.set(path, hookRuntime()).get(path);
    runtime = part;
    return rendered(part.render(() => tree.type(tree.props)), `${path}:${tree.type.name}`);
  };
  let saved = 0;
  const page = () => rendered({
    type: RobotCalibrationPanel,
    props: {
      onSaved: () => { saved++; },
      view: { item: { metadata: { name: "s1u-1", namespace: "ns" } }, labels: {}, hasNode: true, zh: false, ...view },
    },
  }, "");
  const open = async (index) => {
    findAll(page(), ({ type }) => type === "details")[index].props.onToggle({ currentTarget: { open: true } });
    page();
    await settle();
  };
  const button = (label) => findAll(page(), ({ type, props }) => type === "button" && props.children === label)[0];
  return { page, open, button, questions, cleanups, urls, saved: () => saved, text: () => textOf(page()) };
}

function textOf(tree) {
  if (Array.isArray(tree)) return tree.map(textOf).join(" ");
  if (tree?.props) return textOf(tree.props.children);
  return tree === undefined || tree === null || typeof tree === "boolean" ? "" : String(tree);
}

const inForce = (round, labels = {}) => ({ labels, calibrationNote: JSON.stringify({ ...round.record, id: round.id }) });

test("the panel tells the calibration in force, its cameras and the label", () => {
  const good = calibrationPanel(inForce(passed, { "rlark.io/calibrated": "2026-12-28" })).text();
  assert.match(good, /Calibrated on 2026-12-28; the robot carries the label/);
  assert.match(good, /Head\s+4\.1 mm · 1\.60°\s+0\.7 mm\s+Passed/);
  const bad = calibrationPanel(inForce(failed)).text();
  assert.match(bad, /without the label Calibrated: failed cameras: Right wrist/);
  assert.match(bad, /Failed: off by 8\.4 mm where it was tested, over 5 mm \(an earlier correction is kept\)/);
});

test("a robot that was never calibrated has nothing to clear, and one whose Node is away is not called uncalibrated", () => {
  const never = calibrationPanel({});
  assert.match(never.text(), /Not calibrated/);
  assert.equal(never.button("Clear calibration"), undefined);
  assert.match(calibrationPanel({ hasNode: false }).text(), /Node is away/);
});

test("clearing asks first, and a refused clear is told", async () => {
  const cleared = [];
  const setCalibration = async (...args) => { cleared.push(args); };
  const no = calibrationPanel(inForce(passed), { setCalibration }, false);
  no.button("Clear calibration").props.onClick();
  await settle();
  assert.match(no.questions[0], /^Clear the camera calibration of s1u-1\?\n\n/);
  assert.deepEqual(cleared, []);

  const yes = calibrationPanel(inForce(passed), { setCalibration });
  yes.button("Clear calibration").props.onClick();
  await settle();
  assert.deepEqual(cleared, [["s1u-1", "ns", ""]]);
  assert.equal(yes.saved(), 1);

  const refused = calibrationPanel(inForce(passed), { setCalibration: async () => { throw new ApiError(403, "operator role required"); } });
  refused.button("Clear calibration").props.onClick();
  await settle();
  assert.match(refused.text(), /operator role required/);
  assert.equal(refused.saved(), 0);
});

test("the rounds are read when opened; a failed read is told and can be retried", async () => {
  let reads = 0;
  const answers = [new ApiError(502, "database is away"), new ApiError(409, "serial"), new ApiError(404, "x", { code: "NOT_CONFIGURED" }), []];
  const panel = calibrationPanel({}, {
    calibrations: async () => {
      const answer = answers[reads++];
      if (answer instanceof Error) throw answer;
      return { items: answer };
    },
  });
  panel.page();
  assert.equal(reads, 0);
  await panel.open(0);
  for (const told of [/database is away/, /serial of the robot's body is not known yet/, /Gateway has no database/]) {
    assert.match(panel.text(), told);
    panel.button("Retry").props.onClick();
    panel.page();
    await settle();
  }
  assert.match(panel.text(), /never been calibrated/);
  assert.equal(reads, 4);
});

test("only an opened pose loads its pictures, and they are revoked when it goes", async () => {
  const pictures = [];
  const panel = calibrationPanel(inForce(failed), {
    calibrations: async () => ({ items: [unfinished, failed] }),
    calibration: async () => ({ round: unfinished, poses: mockCalibrationPoses }),
    calibrationPicture: async (...args) => { pictures.push(args.slice(0, 5)); return {}; },
  });
  await panel.open(0);
  assert.match(panel.text(), /Unfinished[\s\S]*Not passed\s+In force/);
  await panel.open(1);
  assert.match(panel.text(), /No result/);
  assert.match(panel.text(), /Pose 1 · tries: 1[\s\S]*Pose 2 · tries: 1 · not reached/);
  assert.deepEqual(pictures, []);
  await panel.open(2);
  assert.deepEqual(pictures, ["head_1", "left_wrist_1", "right_wrist_1"].map((name) => ["s1u-1", "ns", unfinished.id, 1, name]));
  const shown = panel.text();
  assert.equal(findAll(panel.page(), ({ type }) => type === "img").length, 3);
  assert.match(shown, /Read:\s+head read the left tag/);
  assert.match(shown, /Left hand's target 0\.420, 0\.180, 0\.950 m/);
  assert.match(shown, /Action sent \(40 steps\)/);
  assert.match(shown, /Head read tags 20/);
  assert.deepEqual(panel.urls.revoked, []);
  panel.cleanups.forEach((clean) => clean());
  assert.equal(new Set(panel.urls.revoked).size, 3);
});

test("a round that finished after the list was read shows its result, and the list is read again", async () => {
  let done = false;
  const view = inForce(failed);
  const round = () => (done ? { ...unfinished, finished_at: passed.finished_at, passed: true, record: passed.record } : unfinished);
  const panel = calibrationPanel(view, {
    calibrations: async () => ({ items: [round(), failed] }),
    calibration: async () => ({ round: round(), poses: [] }),
  });
  await panel.open(0);
  done = true;
  await panel.open(1);
  assert.match(panel.text(), /Unfinished/);
  assert.doesNotMatch(panel.text(), /No result/);
  assert.match(panel.text(), /0\.7 mm\s+Passed/);
  Object.assign(view, inForce(round()));
  panel.page();
  await settle();
  assert.doesNotMatch(panel.text(), /Unfinished/);
});

test("the mock answers the panel's requests and takes a cleared calibration off the robot's Node", async (t) => {
  const { fetch: realFetch, sessionStorage: realStorage } = globalThis;
  t.after(() => Object.assign(globalThis, { fetch: realFetch, sessionStorage: realStorage }));
  globalThis.sessionStorage = { getItem: () => null };
  globalThis.fetch = async (input, init) => {
    const request = new Request(new URL(String(input), "http://console.test"), init);
    return astribotMockRoute(request.method, new URL(request.url).pathname, request, { nodes: [] });
  };
  const robot = async () => {
    const { items } = await (await fetch("/api/v1/rlinf.io/v1alpha1/nodes")).json();
    return items.find(({ metadata }) => metadata.name === "s1u-01-x86").metadata;
  };
  const { signal } = new AbortController();
  const { items } = await stationsApi.calibrations("s1u-01-x86", "ns", signal);
  assert.equal((await stationsApi.calibration("s1u-01-x86", "ns", items[0].id, signal)).poses.length, 2);
  assert.match((await stationsApi.calibrationPicture("s1u-01-x86", "ns", items[0].id, 1, "head_1", signal)).type, /svg/);
  assert.equal((await robot()).labels["rlark.io/calibrated"], "2026-12-28");
  await stationsApi.setCalibration("s1u-01-x86", "ns", "");
  const { labels, annotations } = await robot();
  assert.equal(labels["rlark.io/calibrated"] ?? annotations["rlark.io/robot-calibration"], undefined);
});
