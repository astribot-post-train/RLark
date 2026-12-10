import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

import { stripWebBase, webBase, withWebBase } from "../dist/test/astribot/lib/webBase.js";

const rootNginx = await readFile(new URL("../../../astribot/release/rlark-ui.nginx.conf", import.meta.url), "utf8");
const prefixNginx = await readFile(new URL("../../../astribot/release/rlark-ui.web-base.nginx.conf", import.meta.url), "utf8");
const publicNginx = await readFile(new URL("../../../astribot/release/rlark-ui.public-server.nginx.conf", import.meta.url), "utf8");
const compose = await readFile(new URL("../../../astribot/release/control-plane/rlark.compose.yaml", import.meta.url), "utf8");
const entrypoint = await readFile(new URL("../../../astribot/release/rlark-ui-entrypoint.sh", import.meta.url), "utf8");
const dockerfile = await readFile(new URL("../../../astribot/release/rlark-ui.Dockerfile", import.meta.url), "utf8");
const draft = await readFile(new URL("../../../astribot/release/rlark-public-prefix.nginx.conf.draft", import.meta.url), "utf8");
const login = await readFile(new URL("../../../astribot/release/login.html", import.meta.url), "utf8");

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

test("the internal server preserves root and legacy prefix paths", () => {
  assert.match(rootNginx, /return 302 \$rlark_login_path\?next=\$request_uri;/);
  assert.match(rootNginx, /Path=\/; Max-Age=0; HttpOnly; SameSite=Lax/);
  assert.match(rootNginx, /listen 5141;/);
  assert.match(rootNginx, /location \^~ \/rlark\//);
  assert.match(rootNginx, /listen 80;/);
  assert.doesNotMatch(rootNginx, /listen 18081;/);
});

test("the public prefix keeps assets, API, WebSocket, login and the cookie under /rlark", () => {
  assert.match(prefixNginx, /absolute_redirect off;/);
  assert.match(prefixNginx, /return 302 \/rlark\/login\?next=\$request_uri;/);
  assert.match(prefixNginx, /Path=\/rlark\//);
  assert.match(prefixNginx, /proxy_cookie_path \/ \/rlark\//);
  assert.match(prefixNginx, /location \^~ \/rlark\/assets\//);
  assert.match(prefixNginx, /location = \/rlark\/api\/iam\/login/);
  assert.match(prefixNginx, /location = \/rlark\/api\/iam\/logout/);
  assert.match(prefixNginx, /location = \/rlark\/api\/iam\/session/);
  assert.match(prefixNginx, /location = \/rlark\/api\/v1\/station\/stations/);
  assert.match(prefixNginx, /map \$iam_business_route \$console_gateway \{\s+default http:\/\/127\.0\.0\.1:9;\s+station-operator \$\{STATION_OPERATOR_URL\};/);
  assert.match(prefixNginx, /body-state\|operations/);
  assert.ok(prefixNginx.includes(String.raw`cameras(/(head|torso|wrist_left|wrist_right)(\.jpg|/stream))?$`));
  assert.match(prefixNginx, /proxy_set_header Upgrade \$http_upgrade;/);
  assert.match(prefixNginx, /location = \/rlark\/admin\/stations/);
  assert.match(prefixNginx, /location = \/rlark\/admin\/jobs/);
  assert.match(prefixNginx, /GET:\/rlark\/api\/v1\/rlinf\\\.io\/v1alpha1\/job-summaries\$/);
  assert.match(prefixNginx, /GET:\/rlark\/api\/v1\/rlinf\\\.io\/v1alpha1\/jobs\/tags\$/);
  assert.doesNotMatch(prefixNginx, /GET:\/rlark\/api\/v1\/rlinf\\\.io\/v1alpha1\/jobs\$/);
  assert.doesNotMatch(prefixNginx, /jobs\/public-summary/);
  assert.match(prefixNginx, /location = \/rlark\/admin\/iam/);
  assert.match(prefixNginx, /location = \/rlark\/api\/iam\/me/);
  assert.match(prefixNginx, /location = \/rlark\/api\/iam\/sessions/);
  assert.match(prefixNginx, /location = \/rlark\/api\/iam\/users/);
  assert.match(prefixNginx, /location = \/rlark\/api\/iam\/audit/);
  assert.match(prefixNginx, /proxy_set_header X-Original-URI \$rlark_upstream;/);
  assert.match(prefixNginx, /location \/rlark\/api\/ \{\s+if \(\$public_admin_access = ""\) \{ return 404; \}/);
  assert.match(prefixNginx, /location \/rlark\/admin \{\s+return 404;/);
  assert.match(prefixNginx, /location \/rlark\/ \{\s+return 404;/);
  assert.doesNotMatch(prefixNginx, /location \/api\/ \{/);
  assert.doesNotMatch(prefixNginx, /listen 5141/);
  for (const absent of ["upgrade-jobs", "system-config", "/terminal", "robot-ssh", "reset-password", "revoke-others"]) {
    assert.equal(prefixNginx.includes(absent), false, absent);
  }
  assert.match(prefixNginx, /GET:\/rlark\/api\/v1\/station\/site-network/);
  assert.match(prefixNginx, /POST:\/rlark\/api\/v1\/station\/site-network\/sites/);
  assert.match(prefixNginx, /PUT:\/rlark\/api\/v1\/rlinf\\\.io\/v1alpha1\/robots\/power/);
  assert.match(prefixNginx, /auth_request \/_iam_admin_api;/);
});

test("the outer prefix draft lists public locations and is not applied", () => {
  assert.match(draft, /UNAPPLIED/);
  assert.match(draft, /C2 serves the internal console on 80 and 5141/);
  assert.match(draft, /server 10\.254\.240\.1:18081/);
  assert.doesNotMatch(draft, /^location \/rlark\/ \{/m);
  assert.doesNotMatch(draft, /10\.254\.240\.1:33334/);
  assert.match(draft, /proxy_set_header Upgrade \$http_upgrade;/);
  assert.match(draft, /location = \/rlark\/admin\/stations/);
  assert.match(draft, /location = \/rlark\/admin\/jobs/);
  assert.match(draft, /GET:\/rlark\/api\/v1\/rlinf\\\.io\/v1alpha1\/job-summaries\$/);
  assert.doesNotMatch(draft, /GET:\/rlark\/api\/v1\/rlinf\\\.io\/v1alpha1\/jobs\$/);
  assert.doesNotMatch(draft, /jobs\/public-summary/);
  assert.match(draft, /location = \/rlark\/admin\/iam/);
  assert.match(draft, /location = \/rlark\/api\/iam\/users/);
  assert.doesNotMatch(draft, /^location \/rlark\/admin[^\s]/m);
  for (const absent of ["upgrade-jobs", "listen 5141", "robot-ssh", "reset-password", "revoke-others"]) {
    assert.equal(draft.includes(absent), false, absent);
  }
});

test("both proxies use the same default-deny administrator API allowlist", () => {
  const adminMap = /map "\$request_method:\$uri" \$public_admin_access \{\n([\s\S]*?)\n\}/;
  const inner = rootNginx.match(adminMap)?.[1];
  assert.ok(inner);
  assert.match(inner, /^    default "";$/m);
  assert.equal(draft.match(adminMap)?.[1], inner);
});

test("one image starts the internal and VPN-facing servers", () => {
  assert.match(entrypoint, /cp \/etc\/nginx\/rlark-public-server\.conf\.template \/etc\/nginx\/templates\/99-rlark-public-server\.conf\.template/);
  assert.doesNotMatch(entrypoint, /RLARK_WEB_BASE/);
  assert.doesNotMatch(dockerfile, /RLARK_WEB_BASE|VITE_BASE/);
  assert.match(dockerfile, /\/etc\/nginx\/rlark-public-server\.conf\.template/);
  assert.match(dockerfile, /ENTRYPOINT \["\/rlark-ui-entrypoint\.sh"\]/);
  assert.doesNotMatch(dockerfile, /VITE_IAM_PORTAL/);
  assert.match(publicNginx, /listen 18081;/);
  assert.match(publicNginx, /location = \/rlark\/ \{[\s\S]*?auth_request \/_iam_page;[\s\S]*?try_files \/public-prefix-does-not-serve-the-console =404;/);
  assert.match(publicNginx, /location = \/rlark\/login/);
  assert.match(publicNginx, /location = \/rlark\/admin \{\s+if \(\$request_method !~ \^\(GET\|HEAD\)\$\) \{ return 405; \}\s+return 302 \/rlark\/admin\/stations;/);
  assert.match(publicNginx, /location = \/rlark\/admin\/ \{\s+if \(\$request_method !~ \^\(GET\|HEAD\)\$\) \{ return 405; \}\s+return 302 \/rlark\/admin\/stations;/);
  assert.match(publicNginx, /location = \/rlark\/admin\/jobs/);
  assert.match(publicNginx, /location = \/rlark\/admin\/iam/);
  for (const path of ["me", "sessions", "users", "audit"]) {
    assert.match(publicNginx, new RegExp(`location = /rlark/api/iam/${path} \\{[\\s\\S]*?auth_request /_iam_admin_page;`));
  }
  assert.match(rootNginx, /GET:.*v1alpha1\/jobs\/tags\$ read;/);
  assert.match(rootNginx, /GET:.*v1alpha1\/job-summaries\$ read;/);
  assert.doesNotMatch(rootNginx, /GET:.*v1alpha1\/jobs\$ read;/);
  assert.match(publicNginx, /auth_request \/_iam_admin_api;/);
  assert.match(publicNginx, /proxy_cookie_path \/ \/rlark\//);
  assert.doesNotMatch(publicNginx, /map \$iam_business_route/);
  assert.match(compose, /10\.254\.240\.1:18081:18081/);
});

test("a prefix login keeps Location targets and next under /rlark, and root login does not", () => {
  const readNextSource = login.match(/function readNext\(\) \{[\s\S]*?\n  \}/)?.[0];
  const landingSource = login.match(/function landingPath\(next, role\) \{[\s\S]*?\n  \}/)?.[0];
  assert.ok(readNextSource);
  assert.ok(landingSource);
  const readNext = (search, pathname) =>
    new Function("window", `"use strict"; ${readNextSource}; return readNext();`)({
      location: { search, pathname },
    });
  const landingPath = new Function(`"use strict"; ${landingSource}; return landingPath;`)();

  assert.equal(readNext("?next=/admin/stations", "/login"), "/admin/stations");
  assert.equal(readNext("", "/login"), "/");
  assert.equal(landingPath("/admin/stations", "robot-operator"), "/admin/stations");
  assert.equal(landingPath("/", "admin"), "/admin");

  assert.equal(readNext("?next=/rlark/", "/rlark/login"), "/rlark/");
  assert.equal(readNext("?next=/admin/stations", "/rlark/login"), "/rlark/admin/stations");
  assert.equal(readNext("", "/rlark/login"), "/rlark/");
  assert.equal(readNext("?next=%2Ffleet%2Fdata%3Ftask%3Da", "/rlark/login"), "/fleet/data?task=a");
  assert.equal(readNext("?next=/fleet/../data_tools/", "/rlark/login"), "/rlark/");
  assert.equal(readNext("?next=/fleet/%2e%2e/data_tools/", "/rlark/login"), "/rlark/");
  globalThis.window = { location: { pathname: "/rlark/login", search: "" } };
  try {
    assert.equal(landingPath("/admin/stations", "robot-operator"), "/rlark/admin/stations");
    assert.equal(landingPath("/", "admin"), "/rlark/admin");
    assert.equal(landingPath("/admin/iam", "operator"), "/rlark/");
    assert.equal(landingPath("/fleet/data?task=a", "robot-operator"), "/fleet/data?task=a");
  } finally {
    delete globalThis.window;
  }
  assert.match(login, /pagePath\("\/api\/iam\/login"\)/);
  assert.match(login, /pagePath\("\/api\/iam\/session"\)/);
  assert.match(login, /url\("login-hero\.jpg"\)/);
});

test("51821 and the internal station registration are not rewritten", async () => {
  const files = [
    ["../../../astribot/station-gateway/main_test.go", /d\.ListenPort = 51821/],
    ["../../../astribot/station/hack/e2e/e2e.sh", /listenPort: 51821/],
    ["../../../astribot/station/controller/testdata/site-network.live-20261112.yaml", /listenPort: 51821/],
    ["../../../astribot/station-gateway/testdata/computed-s1u-01-x86.json", /36\.103\.180\.169:51821/],
  ];
  for (const [path, marker] of files) {
    const text = await readFile(new URL(path, import.meta.url), "utf8");
    assert.match(text, marker, path);
    assert.equal(text.includes("/rlark/"), false, path);
  }
  const live = await readFile(
    new URL("../../../astribot/station/controller/testdata/site-network.live-20261112.yaml", import.meta.url),
    "utf8",
  );
  assert.match(live, /36\.103\.180\.169:51821/);
});
