import assert from "node:assert/strict";
import test from "node:test";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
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
      AstriGuardHeader,
      resolveAdminGroup,
      resolveAdminSubTabId,
      resolveAstriLoopHref,
    } = await vite.ssrLoadModule("/src/astribot/components/AstriGuardShell.tsx");
    assert.equal(ADMIN_TOP_TABS.length, 9);
    const networkTab = ADMIN_TOP_TABS.find((tab) => tab.id === "network");
    assert.ok(networkTab);
    assert.equal(networkTab.zh, "网络");
    assert.deepEqual(networkTab.target, ["network-observability"]);
    assert.equal(resolveAdminGroup("stations"), "stations");
    assert.equal(resolveAdminSubTabId("stations", "join"), "stations-join");
    assert.equal(resolveAdminSubTabId("stations", "models"), "stations-models");
    assert.equal(resolveAdminSubTabId("stations", ""), "stations-list");
    assert.equal(resolveAdminGroup("network-observability"), "network");
    assert.equal(resolveAdminGroup("domains"), "network");
    assert.equal(resolveAdminGroup("addons"), "clusters");
    assert.equal(resolveAdminGroup("upgrades"), "clusters");
    assert.equal(resolveAdminGroup("api"), "system");
    assert.equal(resolveAdminGroup("ssh-keys"), "system");
    assert.equal(ADMIN_SUB_TABS.clusters.length, 5);
    assert.equal(ADMIN_SUB_TABS.clusters.some((tab) => tab.id === "network-observability"), false);
    assert.deepEqual(
      ADMIN_SUB_TABS.network.map((tab) => tab.id),
      ["network-observability", "domains"],
    );
    assert.equal(ADMIN_SUB_TABS.stations.length, 4);
    assert.equal(ADMIN_SUB_TABS.system.length, 3);

    assert.equal(
      resolveAstriLoopHref({ protocol: "http:", hostname: "192.168.60.173", port: "" }),
      "http://192.168.60.173:33334/fleet/",
    );
    assert.equal(
      resolveAstriLoopHref({ protocol: "http:", hostname: "192.168.60.173", port: "80" }),
      "http://192.168.60.173:33334/fleet/",
    );
    assert.equal(
      resolveAstriLoopHref({ protocol: "https:", hostname: "36.103.180.169", port: "51821" }),
      "/fleet/",
    );
    assert.equal(
      resolveAstriLoopHref({ protocol: "http:", hostname: "10.254.240.2", port: "20005" }),
      "/fleet/",
    );
    assert.equal(
      resolveAstriLoopHref({ protocol: "http:", hostname: "localhost", port: "4173" }),
      "/fleet/",
    );

    const html = renderToStaticMarkup(
      React.createElement(AstriGuardHeader, {
        tabs: ADMIN_TOP_TABS,
        activeId: "dashboard",
        lang: "zh",
        themePreference: "light",
        userName: "cailiang",
        roleLabel: "Admin",
        onHome: () => {},
        onSelect: () => {},
        onLangChange: () => {},
        onThemeChange: () => {},
        onLogout: () => {},
        crossLink: { href: "/fleet/", label: "AstriLoop", title: "Open AstriLoop" },
        statusPill: { label: "37/47 在线 · 9 需关注", tone: "warn", onClick: () => {} },
      }),
    );
    assert.match(html, /href="\/fleet\/"/);
    assert.match(html, /AstriLoop/);
    assert.match(html, /37\/47 在线 · 9 需关注/);
    assert.match(html, /ag-status-pill warn/);
  } finally {
    await vite.close();
  }
});
