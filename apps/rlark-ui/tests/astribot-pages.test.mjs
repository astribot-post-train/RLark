// Our pages under src/astribot/ that take the place of official ones pass the
// official tests of the pages they replace: each official test file below
// runs once more with the official paths pointed at our files.
import assert from "node:assert/strict";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import test from "node:test";

const ours = {
  "pages/ClusterManagement.tsx": "astribot/pages/ClusterManagement.tsx",
  "pages/Storage.tsx": "astribot/pages/Storage.tsx",
  "components/NodeResourceBrowser.tsx": "../dist/astribot-pages/NodeResourceBrowser.tsx",
};

const officialTests = [
  "form-modal-dismiss",
  "job-actions",
  "node-batch-metadata",
  "node-worker-localization",
  "refresh-feedback",
];

// The copies sit beside the official tests' own directory, so every relative
// path in them still resolves.
const copies = new URL("../dist/astribot-pages/", import.meta.url);
await mkdir(copies, { recursive: true });
// Our node table is split into its browser, table, row and row actions: the official tests read them as one.
const nodeTable = await Promise.all(["NodeResourceBrowser", "NodeResourceTable", "NodeResourceRow", "NodeAdminActions"].map((name) =>
  readFile(new URL(`../src/astribot/components/${name}.tsx`, import.meta.url), "utf8")));
await writeFile(new URL("NodeResourceBrowser.tsx", copies), nodeTable.join("\n"));
for (const name of officialTests) {
  let source = await readFile(new URL(`${name}.test.mjs`, import.meta.url), "utf8");
  for (const [official, own] of Object.entries(ours)) {
    if (name === "refresh-feedback" && official === "pages/Storage.tsx") continue;
    if (name === "form-modal-dismiss" && official === "pages/Storage.tsx") {
      source = source.replaceAll(official, "astribot/pages/StorageClassCreatePage.tsx");
      continue;
    }
    if (name === "form-modal-dismiss" && official === "pages/ClusterManagement.tsx") {
      source = source.replaceAll(official, "astribot/pages/ClusterActionConfirmDialog.tsx");
      continue;
    }
    if (name === "refresh-feedback" && official === "pages/ClusterManagement.tsx") {
      source = source.replace(
        'readSource("pages/ClusterManagement.tsx")',
        'Promise.all([readSource("astribot/pages/ClusterManagement.tsx"), readSource("astribot/pages/ClusterTable.tsx")]).then((parts) => parts.join("\\n"))',
      );
      continue;
    }
    source = source.replaceAll(official, own);
  }
  const copy = new URL(`${name}.mjs`, copies);
  await writeFile(copy, source.replaceAll('"../', '"../../').replaceAll("`../", "`../../").replaceAll('"./', '"../../tests/'));
  await import(copy.href);
}

test("our Clusters page delegates to the official page rather than forking it", async () => {
  const source = await readFile(new URL("../src/astribot/pages/Clusters.tsx", import.meta.url), "utf8");
  assert.match(source, /from "\.\.\/\.\.\/pages\/Clusters"/);
  assert.doesNotMatch(source, /navigator\.clipboard/);
});

test("our Storage page masks its table on refresh and re-exports the official files browser", async () => {
  const source = await readFile(new URL("../src/astribot/pages/Storage.tsx", import.meta.url), "utf8");
  assert.match(source, /storage-class-table-panel refreshable-region/);
  assert.match(source, /label=\{s\.refreshingList\}/);
  assert.match(source, /export \{ StorageClassFilesPage \} from "\.\.\/\.\.\/pages\/Storage"/);
});

test("the consoles mount our pages in place of the official ones", async () => {
  const read = (path) => readFile(new URL(`../src/${path}`, import.meta.url), "utf8");
  const [app, adminApp, adminPage] = await Promise.all([read("App.tsx"), read("admin/AdminApp.tsx"), read("admin/AdminPage.tsx")]);
  for (const page of ["Clusters", "ClusterManagement", "Storage"]) assert.match(app, new RegExp(`from "\\./astribot/pages/${page}"`));
  for (const page of ["ClusterManagement", "Storage"]) assert.match(adminApp, new RegExp(`from "\\.\\./astribot/pages/${page}"`));
  assert.match(adminPage, /from "\.\.\/astribot\/pages\/Clusters"/);
  assert.match(adminPage, /from "\.\.\/astribot\/components\/NodeResourceBrowser"/);
  for (const source of [app, adminApp, adminPage]) assert.doesNotMatch(source, /from "\.\.?\/(pages\/(Clusters|ClusterManagement|Storage)|components\/NodeResourceBrowser)"/);
});
