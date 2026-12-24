import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { createServer } from "vite";

test("a dev server that names no data mode mocks the IAM server with the rest of the backend", async () => {
  delete process.env.VITE_DATA_MODE;
  const cacheDir = await mkdtemp(join(tmpdir(), "rlark-iam-mock-"));
  const vite = await createServer({
    cacheDir,
    root: fileURLToPath(new URL("../..", import.meta.url)),
    configFile: false,
    logLevel: "error",
    appType: "custom",
    optimizeDeps: { noDiscovery: true },
    server: { middlewareMode: true, hmr: false, ws: false, watch: null },
  });
  try {
    globalThis.window = { fetch: async () => new Response("no backend", { status: 502 }) };
    const { installMockBackend } = await vite.ssrLoadModule("/src/mockBackend.ts");
    installMockBackend();
    const { loadDemoAccounts } = await vite.ssrLoadModule("/src/astribot/iam/demoAccounts.ts");
    const { iamApi } = await vite.ssrLoadModule("/src/astribot/iam/api.ts");
    assert.deepEqual((await loadDemoAccounts()).map(({ username }) => username), ["admin", "user"]);
    const { user } = await iamApi.login("admin", "astribot");
    assert.equal(user.displayName, "Administrator");
  } finally {
    delete globalThis.window;
    await vite.close();
    await rm(cacheDir, { recursive: true, force: true });
  }
});
