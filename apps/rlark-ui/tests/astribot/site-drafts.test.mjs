import assert from "node:assert/strict";
import test from "node:test";
import { ApiError } from "../../dist/test/api.js";
import * as i18n from "../../dist/test/astribot/i18n.js";
import * as siteNetwork from "../../dist/test/astribot/lib/siteNetwork.js";
import { mountHook, settled } from "../react-hooks.mjs";

const view = (version, ranges) => ({
  resourceVersion: version,
  sites: [{ name: "lab", discovery: { enabled: true, ranges, intervalSeconds: 30, from: { clusterID: "c", nodeName: "hub" } } }],
});

// A page open on version 1 with 10.0.1.0/24 typed over the saved range.
async function edited(update) {
  let load;
  let current = view("1", ["10.0.0.0/24"]);
  const server = { set: (next) => { current = next; }, sent: [] };
  const errors = [];
  const hook = mountHook("pages/useSiteDrafts.ts", {
    "../../api": { ApiError },
    "../../hooks": { useAutoRefresh: (fetcher) => { load = fetcher; } },
    "../siteNetworkApi": { siteNetworkApi: { get: async () => current, updateDiscovery: async (site, input) => { server.sent.push(input); return update(server); } } },
    "../components/useAction": { useAction: () => ({ pending: false, error: "", setError: (text) => errors.push(text), run: (work) => work().catch((reason) => errors.push(reason.message)) }) },
    "../i18n": i18n,
    "../lib/siteNetwork": siteNetwork,
  }, ({ useSiteDrafts }) => useSiteDrafts(false));
  await load(true);
  hook.render();
  const site = () => hook.current.data.sites[0];
  hook.current.updateDraft(site(), (draft) => ({ ...draft, ranges: [" 10.0.1.0/24 "] }));
  hook.render();
  return { hook, site, server, errors, reload: () => load(false) };
}

const ranges = (page) => [...page.hook.current.draftOf(page.site()).ranges];

test("a refresh keeps what is typed, and a save sends it for the latest version", async () => {
  const page = await edited((server) => { const saved = view("3", ["10.0.1.0/24"]); server.set(saved); return saved; });
  page.server.set(view("2", ["10.0.0.0/24"]));
  await page.reload();
  page.hook.render();
  assert.deepEqual([ranges(page), page.hook.current.isDirty("lab")], [[" 10.0.1.0/24 "], true]);
  page.hook.current.save(page.site());
  await settled();
  assert.deepEqual([page.server.sent[0].resourceVersion, [...page.server.sent[0].discovery.ranges]], ["2", ["10.0.1.0/24"]]);
  assert.deepEqual([ranges(page), page.hook.current.isDirty("lab")], [["10.0.1.0/24"], false]);
  assert.equal(page.hook.current.notices.lab.text, "Settings saved.");
});

test("a save goes through when only the controller's status was written since the page read", async () => {
  const page = await edited(() => view("3", ["10.0.1.0/24"]));
  page.server.set(view("2", ["10.0.0.0/24"]));
  page.hook.current.save(page.site());
  await settled();
  assert.equal(page.server.sent[0].resourceVersion, "2");
});

test("settings another administrator saved since the page read are not written over", async () => {
  const page = await edited((server) => { throw new ApiError(server.sent[0].resourceVersion === "2" ? 500 : 409, "conflict"); });
  page.server.set(view("2", ["10.0.9.0/24"]));
  page.hook.current.save(page.site());
  await settled();
  assert.deepEqual([ranges(page), page.hook.current.notices.lab.tone, page.errors], [["10.0.9.0/24"], "warning", []]);
});

test("settings another administrator saved are not written over after a refresh has read them under the draft", async () => {
  const page = await edited((server) => { throw new ApiError(server.sent[0].resourceVersion === "2" ? 500 : 409, "conflict"); });
  page.server.set(view("2", ["10.0.9.0/24"]));
  await page.reload();
  page.hook.render();
  page.hook.current.updateDraft(page.site(), (draft) => ({ ...draft, intervalSeconds: 60 }));
  page.hook.render();
  page.hook.current.save(page.site());
  await settled();
  assert.deepEqual([ranges(page), page.hook.current.notices.lab.tone, page.errors], [["10.0.9.0/24"], "warning", []]);
});

test("a save another administrator was ahead of shows their settings and says so", async () => {
  const page = await edited((server) => { server.set(view("2", ["10.0.9.0/24"])); throw new ApiError(409, "conflict"); });
  page.hook.current.save(page.site());
  await settled();
  assert.deepEqual([ranges(page), page.hook.current.isDirty("lab")], [["10.0.9.0/24"], false]);
  assert.equal(page.hook.current.notices.lab.tone, "warning");
  assert.deepEqual(page.errors, []);
});

test("a refused save keeps what is typed and tells why", async () => {
  const page = await edited(() => { throw new ApiError(502, "no hub"); });
  page.hook.current.save(page.site());
  await settled();
  assert.deepEqual([page.hook.current.isDirty("lab"), page.errors], [true, ["no hub"]]);
});
