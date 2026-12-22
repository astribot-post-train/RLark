import assert from "node:assert/strict";
import { after, before, test } from "node:test";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer } from "vite";

const questions = [];
let vite, cacheDir;

// The page's own modules, loaded as the browser gets them; only the question dialog, which needs a DOM, is answered here.
before(async () => {
  globalThis.confirmOperatorQuestion = async (text) => { questions.push(text); return true; };
  cacheDir = await mkdtemp(join(tmpdir(), "rlark-operator-"));
  vite = await createServer({
    cacheDir,
    root: fileURLToPath(new URL("../..", import.meta.url)),
    configFile: false,
    logLevel: "error",
    appType: "custom",
    optimizeDeps: { noDiscovery: true },
    server: { middlewareMode: true, hmr: false, ws: false, watch: null },
    plugins: [{
      name: "answer-questions",
      enforce: "pre",
      resolveId: (id) => (id.endsWith("/ConfirmDialog") ? "\0confirm" : undefined),
      load: (id) => (id === "\0confirm" ? "export const confirmInPage = globalThis.confirmOperatorQuestion;" : undefined),
    }],
  });
});
after(async () => {
  await vite.close();
  await rm(cacheDir, { recursive: true, force: true });
});

const station = (name) => ({
  metadata: { name, namespace: "robots", uid: `record-${name}` },
  spec: { clusterID: "site-a", nodeUID: `uid-${name}` },
  status: { node: { state: "Bound", powerState: "off", controlsReady: true, holdReady: false, restartReady: true } },
});

test("the guest page offers only the controls its station list can back", async (t) => {
  const { GuestStationsPage } = await vite.ssrLoadModule("/src/astribot/station-operator/GuestStationsPage.tsx");
  const nothing = () => {};
  globalThis.document = { hidden: true };
  t.after(() => { delete globalThis.document; });
  const page = renderToStaticMarkup(createElement(GuestStationsPage, {
    stations: [station("s1u-1")], onLogout: nothing, message: "", onRefresh: nothing, busy: false, holdKey: "",
    onHoldStart: nothing, onHoldEnd: nothing, onOperate: nothing, onOpenDetail: nothing, onCloseDetail: nothing,
    detailBody: null, operations: [],
  }));
  assert.match(page, /s1u-1/);
  assert.match(page, /所有电源与驱动态/);
  for (const absent of ["实时流", "FPS", "所有型号", "所有区域", "所有占用态", "value=\"restarts\"", "已移除"])
    assert.ok(!page.includes(absent), absent);
});
