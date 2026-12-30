import assert from "node:assert/strict";
import test from "node:test";
import { createServer } from "vite";
import { readThemePreference, resolveTheme } from "../../dist/test/astribot/lib/theme.js";

test("theme preference reads astriguard-theme first and falls back to legacy rlark-theme", () => {
  const makeStorage = (entries) => ({ getItem: (k) => entries[k] ?? null });
  assert.equal(readThemePreference(makeStorage({})), "light");
  assert.equal(readThemePreference(makeStorage({ "rlark-theme": '"dark"' })), "dark");
  assert.equal(readThemePreference(makeStorage({ "astriguard-theme": "system", "rlark-theme": '"light"' })), "system");
  assert.equal(readThemePreference(makeStorage({ "astriguard-theme": "invalid", "rlark-theme": "dark" })), "dark");
  assert.equal(resolveTheme("system", true), "dark");
  assert.equal(resolveTheme("system", false), "light");
  assert.equal(resolveTheme("dark", false), "dark");
  assert.equal(resolveTheme("light", true), "light");
});

test("admin top tabs group every sub-page cleanly without dropping routes", async () => {
  const vite = await createServer({
    root: new URL("../..", import.meta.url).pathname,
    server: { middlewareMode: true },
    appType: "custom",
    logLevel: "silent",
  });
  try {
    const {
      ADMIN_SUB_TABS,
      ADMIN_TOP_TABS,
      resolveAdminGroup,
      resolveAdminSubTabId,
    } = await vite.ssrLoadModule("/src/astribot/components/AstriGuardShell.tsx");
    assert.equal(ADMIN_TOP_TABS.length, 9);
    assert.equal(resolveAdminGroup("stations"), "stations");
    assert.equal(resolveAdminSubTabId("stations", "join"), "stations-join");
    assert.equal(resolveAdminSubTabId("stations", "models"), "stations-models");
    assert.equal(resolveAdminSubTabId("stations", ""), "stations-list");
    assert.equal(resolveAdminGroup("network-observability"), "clusters");
    assert.equal(resolveAdminGroup("addons"), "clusters");
    assert.equal(resolveAdminGroup("upgrades"), "clusters");
    assert.equal(resolveAdminGroup("api"), "system");
    assert.equal(resolveAdminGroup("ssh-keys"), "system");
    assert.equal(ADMIN_SUB_TABS.clusters.length, 6);
    assert.equal(ADMIN_SUB_TABS.stations.length, 4);
    assert.equal(ADMIN_SUB_TABS.system.length, 3);
  } finally {
    await vite.close();
  }
});
