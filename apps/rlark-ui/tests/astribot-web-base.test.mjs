import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

import { landingPath, readNext as readNextAt, servedBase } from "../dist/test/astribot/sign-in/address.js";
import { publicEdition, stripWebBase, webBase, withWebBase } from "../dist/test/astribot/lib/webBase.js";

const sharedNginx = await readFile(new URL("../../../astribot/release/rlark-ui.shared.nginx.conf", import.meta.url), "utf8");
const vendorNginx = await readFile(new URL("../../../astribot/release/rlark-ui.vendor-pages.nginx.conf", import.meta.url), "utf8");
const rootNginx = await readFile(new URL("../../../astribot/release/rlark-ui.nginx.conf", import.meta.url), "utf8");
const publicNginx = await readFile(new URL("../../../astribot/release/rlark-ui.public-server.nginx.conf", import.meta.url), "utf8");
const caddyfile = await readFile(new URL("../../../astribot/release/rlark-fleet-public.Caddyfile", import.meta.url), "utf8");
const compose = await readFile(new URL("../../../astribot/release/control-plane/rlark.compose.yaml", import.meta.url), "utf8");
const iamSubrequest = await readFile(new URL("../../../astribot/release/snippets/iam-subrequest.conf", import.meta.url), "utf8");
const iamLocations = await readFile(new URL("../../../astribot/release/snippets/iam-locations.conf", import.meta.url), "utf8");
const pageGate = await readFile(new URL("../../../astribot/release/snippets/page-gate.conf", import.meta.url), "utf8");
const signInPage = await readFile(new URL("../../../astribot/release/snippets/sign-in-page.conf", import.meta.url), "utf8");
const streaming = await readFile(new URL("../../../astribot/release/snippets/streaming.conf", import.meta.url), "utf8");
const dockerfile = await readFile(new URL("../../../astribot/release/rlark-ui.Dockerfile", import.meta.url), "utf8");

test("only the server-rendered public entry prefixes a browser path", (t) => {
  assert.equal(webBase(), "");
  const meta = { content: "/" };
  globalThis.document = { querySelector: () => meta };
  t.after(() => delete globalThis.document);
  assert.equal(webBase(), "");
  meta.content = "/rlark";
  assert.equal(withWebBase("/api/iam/session"), "/rlark/api/iam/session");
  assert.equal(stripWebBase("/rlark/admin/stations"), "/admin/stations");
  meta.content = "/other";
  assert.equal(webBase(), "");

  assert.equal(withWebBase("/login?next=%2F", ""), "/login?next=%2F");
  assert.equal(withWebBase("/", ""), "/");
  assert.equal(withWebBase("/login?next=%2F", "/rlark"), "/rlark/login?next=%2F");
  assert.equal(withWebBase("/", "/rlark"), "/rlark/");
  assert.equal(withWebBase("/rlark/admin/stations", "/rlark"), "/rlark/admin/stations");
  assert.equal(withWebBase("/api/v1/station/stations?limit=100", "/rlark"), "/rlark/api/v1/station/stations?limit=100");
  assert.equal(stripWebBase("/rlark/admin/stations", "/rlark"), "/admin/stations");
  assert.equal(stripWebBase("/rlark", "/rlark"), "/");
  assert.equal(stripWebBase("/admin/stations", ""), "/admin/stations");
});

test("the page's own mark, not its prefix, makes a console the public edition", (t) => {
  const content = { "rlark-web-base": "/rlark", "rlark-edition": "full" };
  globalThis.document = { querySelector: (selector) => ({ content: content[selector.match(/name="([^"]+)"/)[1]] }) };
  t.after(() => delete globalThis.document);
  assert.equal(webBase(), "/rlark");
  assert.equal(publicEdition(), false);
  content["rlark-edition"] = "public";
  assert.equal(publicEdition(), true);
});

test("the internal server serves the console at / and answers its prefixed addresses", () => {
  assert.match(iamLocations, /return 302 \$rlark_login_path\?next=\$request_uri;/);
  assert.match(rootNginx, /^    set \$rlark_login_path \/login;$/m);
  assert.match(rootNginx, /^    set \$session_path \/;$/m);
  assert.match(vendorNginx, /listen 5141;/);
  assert.match(rootNginx, /location ~ \^\/rlark\(\/\|\$\)/);
  assert.match(rootNginx, /listen 80;/);
  assert.doesNotMatch(rootNginx, /listen 18081;/);
});

test("the public prefix keeps assets, API, WebSocket, login and the cookie under /rlark", () => {
  assert.match(publicNginx, /absolute_redirect off;/);
  assert.match(publicNginx, /^    set \$rlark_login_path \/rlark\/login;$/m);
  assert.match(publicNginx, /^    set \$session_path \/rlark\/;$/m);
  assert.match(publicNginx, /location \^~ \/rlark\/assets\//);
  assert.ok(publicNginx.includes("location ~ ^/rlark/api/iam/(?<iam_sign>login|logout)$ {"));
  assert.match(publicNginx, /location = \/rlark\/api\/iam\/session/);
  assert.ok(publicNginx.includes("location ~ ^/rlark/api/v1/station/stations(/[^/]+/(body-state|operations/[^/]+))?$ {"));
  const cameras = new RegExp(publicNginx.match(/location ~ (\S+\/cameras\S+) \{/)[1]);
  const node = "/rlark/api/v1/rlinf.io/v1alpha1/nodes/s1u-01/cameras";
  for (const path of [node, `${node}/head.jpg`, `${node}/wrist_right.jpg`, `${node}/head/video`, `${node}/wall/video`])
    assert.match(path, cameras);
  for (const path of [`${node}/other.jpg`, `${node}/other/video`]) assert.doesNotMatch(path, cameras);
  assert.match(publicNginx, /\/cameras\(.*\$ \{[\s\S]*?include snippets\/streaming\.conf;/);
  assert.match(streaming, /proxy_set_header Upgrade \$http_upgrade;/);
  assert.match(publicNginx, /location = \/rlark\/admin\/stations \{/);
  assert.ok(publicNginx.includes("location ~ ^/rlark/admin/(stations/network|jobs|iam)$ {"));
  assert.match(publicNginx, /GET:\/rlark\/api\/v1\/rlinf\\\.io\/v1alpha1\/job-summaries\$/);
  assert.match(publicNginx, /GET:\/rlark\/api\/v1\/rlinf\\\.io\/v1alpha1\/jobs\/tags\$/);
  assert.doesNotMatch(publicNginx, /GET:\/rlark\/api\/v1\/rlinf\\\.io\/v1alpha1\/jobs\$/);
  assert.doesNotMatch(publicNginx, /jobs\/public-summary/);
  assert.match(publicNginx, /^    include snippets\/iam-locations\.conf;$/m);
  for (const servers of [publicNginx, iamLocations])
    assert.equal(servers.match(/location = \/_iam_\w+ \{\s+internal;[^}]*include snippets\/iam-subrequest\.conf;/g)?.length, 2);
  assert.match(iamSubrequest, /proxy_set_header X-Original-URI \$rlark_upstream_uri;/);
  assert.match(publicNginx, /location \/rlark\/api\/ \{\s+if \(\$public_admin_access = ""\) \{ return 404; \}/);
  assert.match(publicNginx, /location \/ \{\s+return 404;/);
  assert.doesNotMatch(publicNginx, /location \/api\/ \{/);
  assert.doesNotMatch(publicNginx, /listen 5141/);
  for (const absent of ["upgrade-jobs", "system-config", "/terminal", "robot-ssh", "reset-password", "revoke-others"]) {
    assert.equal(publicNginx.includes(absent), false, absent);
  }
  assert.match(publicNginx, /GET:\/rlark\/api\/v1\/station\/site-network/);
  assert.match(publicNginx, /POST:\/rlark\/api\/v1\/station\/site-network\/sites/);
  assert.match(publicNginx, /PUT:\/rlark\/api\/v1\/rlinf\\\.io\/v1alpha1\/robots\/power/);
  assert.match(publicNginx, /^    default "";$/m);
});

test("the public login page ends the session the browser keeps under its __Host-Http- name", () => {
  const paths = caddyfile.match(/@session_change path (.*)/)[1].split(" ");
  assert.deepEqual(paths, ["/rlark/login", "/rlark/api/iam/login", "/rlark/api/iam/logout"]);
  const handler = caddyfile.match(/handle @session_change \{([\s\S]*?)\n\t\t\}/)[1];
  const [, pattern, replacement] = handler.match(/header_down Set-Cookie "\(\?i\)(.*?)" "(.*?)"/);
  assert.match(publicNginx, /location = \/rlark\/login \{\s+include snippets\/sign-in-page\.conf;/);
  const [, sessionPath] = publicNginx.match(/set \$session_path (.*);/);
  const sent = signInPage.match(/add_header Set-Cookie "(.*?)" always;/)[1].replace("$session_path", sessionPath);
  assert.equal(
    sent.replace(new RegExp(pattern, "i"), replacement),
    "__Host-Http-astribot_session=; Path=/; Max-Age=0; HttpOnly; SameSite=Lax; Secure",
  );
});

test("one image starts the internal and VPN-facing servers", () => {
  assert.match(dockerfile, /rlark-ui\.shared\.nginx\.conf \/etc\/nginx\/templates\/rlark-shared\.conf\.template/);
  assert.match(dockerfile, /rlark-ui\.vendor-pages\.nginx\.conf \/etc\/nginx\/templates\/rlark-vendor-pages\.conf\.template/);
  assert.match(dockerfile, /node src\/astribot\/sign-in\/build\.mjs dist/);
  assert.doesNotMatch(dockerfile, /RLARK_WEB_BASE|VITE_BASE/);
  assert.match(dockerfile, /rlark-ui\.nginx\.conf \/etc\/nginx\/templates\/default\.conf\.template/);
  assert.match(dockerfile, /rlark-ui\.public-server\.nginx\.conf \/etc\/nginx\/templates\/99-rlark-public-server\.conf\.template/);
  assert.match(dockerfile, /astribot\/release\/snippets\/ \/etc\/nginx\/snippets\//);
  assert.doesNotMatch(dockerfile, /^(ENTRYPOINT|CMD)/m, "the nginx image's own entrypoint renders both templates");
  assert.doesNotMatch(dockerfile, /VITE_IAM_PORTAL/);
  assert.match(publicNginx, /listen 18081;/);
  assert.match(publicNginx, /location ~ \^\/rlark\/\?\$ \{[\s\S]*?include snippets\/page-gate\.conf;[\s\S]*?try_files \$uri =404;/);
  assert.match(pageGate, /^auth_request \/_iam_page;$/m);
  assert.match(publicNginx, /location = \/rlark\/login/);
  assert.match(publicNginx, /location ~ \^\/rlark\/admin\/\?\$ \{\s+if \(\$request_method !~ \^\(GET\|HEAD\)\$\) \{ return 405; \}\s+return 302 \/rlark\/admin\/stations;/);
  assert.match(publicNginx, /location ~ \^\/rlark\/api\/iam\/\(\?<iam_read>me\|sessions\|users\|audit\)\$ \{[\s\S]*?auth_request \/_iam_admin_page;/);
  assert.match(publicNginx, /GET:.*v1alpha1\/jobs\/tags\$ read;/);
  assert.match(publicNginx, /GET:.*v1alpha1\/job-summaries\$ read;/);
  assert.doesNotMatch(publicNginx, /GET:.*v1alpha1\/jobs\$ read;/);
  assert.match(publicNginx, /auth_request \/_iam_admin_api;/);
  assert.match(publicNginx, /proxy_cookie_path \/ \/rlark\//);
  assert.doesNotMatch(publicNginx, /map \$iam_business_route/);
  assert.match(sharedNginx, /map \$iam_business_route/);
  assert.match(compose, /10\.254\.240\.1:18081:18081/);
});

test("a prefix login keeps Location targets and next under /rlark, and root login does not", () => {
  const readNext = (search, pathname) =>
    readNextAt({ search, href: `https://console.example${pathname}${search}` }, servedBase(pathname));
  const landingAt = (pathname) => ({ landingPath: (next, role) => landingPath(next, role, servedBase(pathname)) });
  const atRoot = landingAt("/login");
  const atPrefix = landingAt("/rlark/login");

  assert.equal(readNext("?next=/admin/stations", "/login"), "/admin/stations");
  assert.equal(readNext("", "/login"), "/");
  assert.equal(atRoot.landingPath("/admin/stations", "robot-operator"), "/admin/stations");
  assert.equal(atRoot.landingPath("/", "admin"), "/admin");

  assert.equal(readNext("?next=/rlark/", "/rlark/login"), "/rlark/");
  assert.equal(readNext("?next=/admin/stations", "/rlark/login"), "/rlark/admin/stations");
  assert.equal(readNext("?next=/rlark?lang=zh", "/rlark/login"), "/rlark?lang=zh");
  assert.equal(atPrefix.landingPath("/rlark?lang=zh", "admin"), "/rlark/admin");
  assert.equal(readNext("", "/rlark/login"), "/rlark/");
  assert.equal(readNext("?next=%2Ffleet%2Fdata%3Ftask%3Da", "/rlark/login"), "/fleet/data?task=a");
  assert.equal(readNext("?next=/fleet/../data_tools/", "/rlark/login"), "/rlark/");
  assert.equal(readNext("?next=/fleet/%2e%2e/data_tools/", "/rlark/login"), "/rlark/");
  assert.equal(atPrefix.landingPath("/admin/stations", "robot-operator"), "/rlark/admin/stations");
  assert.equal(atPrefix.landingPath("/", "admin"), "/rlark/admin");
  assert.equal(atPrefix.landingPath("/admin/iam", "operator"), "/rlark/");
  assert.equal(atPrefix.landingPath("/fleet/data?task=a", "robot-operator"), "/fleet/data?task=a");
});

test("51821 and the internal station registration are not rewritten", async () => {
  const files = [
    ["../../../astribot/station-gateway/wireguard/device_test.go", /d\.ListenPort = 51821/],
    ["../../../astribot/station/hack/e2e/e2e.sh", /listenPort: 51821/],
    ["../../../astribot/station/controller/testdata/site-network.three-sites.yaml", /listenPort: 51821/],
    ["../../../astribot/station-gateway/testdata/computed-s1u-01-x86.json", /36\.103\.180\.169:51821/],
  ];
  for (const [path, marker] of files) {
    const text = await readFile(new URL(path, import.meta.url), "utf8");
    assert.match(text, marker, path);
    // A Go import names the module, not a path of the console.
    assert.equal(text.replaceAll("github.com/rlinf/rlark/", "").includes("/rlark/"), false, path);
  }
  const live = await readFile(
    new URL("../../../astribot/station/controller/testdata/site-network.three-sites.yaml", import.meta.url),
    "utf8",
  );
  assert.match(live, /36\.103\.180\.169:51821/);
});
