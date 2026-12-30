import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer } from "vite";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");
const vite = await createServer({
  root,
  logLevel: "silent",
  server: { middlewareMode: true, hmr: false, ws: false },
  optimizeDeps: { noDiscovery: true },
  appType: "custom",
});
test.after(() => vite.close());

const job = (id, phase, gpus = ["0"], stopped = false) => ({
  id,
  name: id,
  displayName: id,
  phase,
  stopped,
  resources: gpus.map((gpu) => ({ gpu })),
});

const sampleJobs = [
  job("j-run-1", "Running", ["8"]),
  job("j-run-2", "Running", ["0"]),
  job("j-pend", "Pending", ["1"]),
  job("j-ok", "Succeeded", ["0"]),
  job("j-stop-1", "Stopped", ["0"], true),
  job("j-stop-2", "Stopped", ["8"], true),
  job("j-fail", "Failed", ["0"]),
  job("j-stopping", "Running", ["1"], true), // effectiveJobPhase -> "Stopping"
  job("j-deleting", "Deleting", ["0"]),
];

test("phase pills count jobs by effectiveJobPhase without misclassifying Stopping or Deleting", async () => {
  const { countJobsByPhasePill, JOB_PHASE_PILLS } = await vite.ssrLoadModule(
    "/src/astribot/components/JobQuickFilters.tsx",
  );
  assert.deepEqual(
    JOB_PHASE_PILLS.map((p) => p.labelZh),
    ["全部", "运行中", "等待中", "已完成", "已停止", "失败"],
  );
  assert.deepEqual(countJobsByPhasePill(sampleJobs), {
    all: 9,
    Running: 2,
    Pending: 1,
    Succeeded: 1,
    Stopped: 2,
    Failed: 1,
  });
});

test("phase pill selection toggles cleanly and stays synchronized with column filter", async () => {
  const { JOB_PHASE_PILLS, isPhasePillActive, nextPhaseSelection } = await vite.ssrLoadModule(
    "/src/astribot/components/JobQuickFilters.tsx",
  );
  const byKey = Object.fromEntries(JOB_PHASE_PILLS.map((p) => [p.key, p]));

  assert.equal(isPhasePillActive(byKey.all, []), true);
  assert.equal(isPhasePillActive(byKey.Running, []), false);
  assert.equal(isPhasePillActive(byKey.Running, ["Running"]), true);
  assert.equal(isPhasePillActive(byKey.Running, ["Running", "Pending"]), false);
  assert.equal(isPhasePillActive(byKey.all, ["Stopping"]), false);
  assert.equal(isPhasePillActive(byKey.Stopped, ["Stopping"]), false);

  assert.deepEqual(nextPhaseSelection(byKey.Running, []), ["Running"]);
  assert.deepEqual(nextPhaseSelection(byKey.Running, ["Running"]), []);
  assert.deepEqual(nextPhaseSelection(byKey.Failed, ["Running"]), ["Failed"]);
  assert.deepEqual(nextPhaseSelection(byKey.all, ["Failed"]), []);
});

test("JobQuickFilters renders all six phase pills with live counts and hides GPU pill in public edition", async (t) => {
  const { JobQuickFilters } = await vite.ssrLoadModule(
    "/src/astribot/components/JobQuickFilters.tsx",
  );
  const render = (props) =>
    renderToStaticMarkup(
      createElement(JobQuickFilters, {
        jobs: sampleJobs,
        phases: ["Running"],
        onPhases: () => {},
        gpuOnly: false,
        onGPUOnly: () => {},
        zh: true,
        ...props,
      }),
    );

  const zhHtml = render({});
  for (const label of ["全部", "运行中", "等待中", "已完成", "已停止", "失败", "GPU 任务"]) {
    assert.ok(zhHtml.includes(label), `expected ${label} in rendered toolbar`);
  }
  assert.match(zhHtml, /aria-pressed="true"[^>]*><span>运行中<\/span><strong>2<\/strong>/);
  assert.match(zhHtml, /aria-pressed="false"[^>]*><span>全部<\/span><strong>9<\/strong>/);
  assert.match(zhHtml, /GPU 任务<strong>3<\/strong>/);

  const before = globalThis.document;
  t.after(() => {
    globalThis.document = before;
  });
  globalThis.document = {
    querySelector: (selector) => (selector.includes("rlark-edition") ? { content: "public" } : null),
  };
  const publicHtml = render({ zh: false, phases: [] });
  assert.match(publicHtml, /All<\/span><strong>9<\/strong>/);
  assert.doesNotMatch(publicHtml, /GPU jobs/);
});

test("Jobs CSS wraps long names cleanly, orders pills left and search right, and keeps theme-surfaces hex-free", () => {
  const quickCss = fs.readFileSync(
    path.join(root, "src/astribot/components/jobQuickFilters.css"),
    "utf8",
  );
  assert.match(quickCss, /order:\s*1/);
  assert.match(quickCss, /order:\s*2/);
  assert.match(quickCss, /white-space:\s*normal/);
  assert.match(quickCss, /overflow-wrap:\s*anywhere/);
  assert.match(quickCss, /-webkit-line-clamp:\s*2/);
  assert.match(quickCss, /td:nth-child\(8\)/);
  assert.match(quickCss, /td:nth-child\(9\)/);

  const themeSurfacesCss = fs.readFileSync(
    path.join(root, "src/astribot/theme-surfaces.css"),
    "utf8",
  );
  assert.doesNotMatch(themeSurfacesCss, /#[0-9a-fA-F]{3,8}\b/, "theme-surfaces.css must use design tokens instead of hex colors");
});
