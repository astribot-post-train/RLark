import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer } from "vite";

test("the image field points at the error of a refused reference, and at nothing without one", async (t) => {
  const vite = await createServer({
    root: fileURLToPath(new URL("..", import.meta.url)),
    cacheDir: "dist/test/.vite",
    logLevel: "error",
    server: { middlewareMode: true, hmr: false, ws: false, watch: null },
    optimizeDeps: { noDiscovery: true },
    appType: "custom",
  });
  t.after(() => vite.close());
  const { RegistryImagePicker } = await vite.ssrLoadModule("/src/astribot/components/RegistryImagePicker.tsx");
  const input = (errorId) => renderToStaticMarkup(createElement(RegistryImagePicker, {
    zh: false, value: "ubuntu 22.04", onChange() {}, recentImages: [], errorId,
  })).match(/<input[^>]*>/)[0];
  assert.match(input("image-error-head"), /class="input-invalid" aria-invalid="true" aria-describedby="image-error-head"/);
  assert.match(input(undefined), /aria-invalid="false"/);
  assert.doesNotMatch(input(undefined), /input-invalid|aria-describedby/);
});
