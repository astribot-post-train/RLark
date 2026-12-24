import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { readFile } from "node:fs/promises";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { runInNewContext } from "node:vm";
import { clearAuthSession } from "../dist/test/api.js";
import { landingPath as landingPathAt, readNext as readNextAt } from "../dist/test/astribot/sign-in/address.js";

// The page as the image serves it.
await promisify(execFile)(process.execPath, [
  fileURLToPath(new URL("../src/astribot/sign-in/build.mjs", import.meta.url)),
  fileURLToPath(new URL("../dist/test", import.meta.url)),
]);
const login = await readFile(new URL("../dist/test/login.html", import.meta.url), "utf8");
const nginx = await readFile(new URL("../../../astribot/release/rlark-ui.nginx.conf", import.meta.url), "utf8");
const compose = await readFile(new URL("../../../astribot/release/control-plane/rlark.compose.yaml", import.meta.url), "utf8");
const snippet = (name) => readFile(new URL(`../../../astribot/release/snippets/${name}.conf`, import.meta.url), "utf8");
const iamSubrequest = await snippet("iam-subrequest");
const iamLocations = await snippet("iam-locations");
const pageGate = await snippet("page-gate");
const pageBase = await snippet("page-base");
const signInPage = await snippet("sign-in-page");
const gatewayCall = await snippet("gateway-call");
const appSource = await readFile(new URL("../src/App.tsx", import.meta.url), "utf8");
const portalGateSource = await readFile(new URL("../src/astribot/iam/usePortalGate.tsx", import.meta.url), "utf8");
const mainSource = await readFile(new URL("../src/main.tsx", import.meta.url), "utf8");
const portalScreensSource = await readFile(new URL("../src/astribot/iam/PortalScreens.tsx", import.meta.url), "utf8");
const adminAppSource = await readFile(new URL("../src/admin/AdminApp.tsx", import.meta.url), "utf8");
const iamPageSource = await readFile(new URL("../src/astribot/iam/IAMPage.tsx", import.meta.url), "utf8");
const iamStandaloneLoginSource = await readFile(new URL("../src/astribot/iam/IAMStandaloneLogin.tsx", import.meta.url), "utf8");
const iamLoginSource = await readFile(new URL("../src/astribot/iam/IAMLogin.tsx", import.meta.url), "utf8");

function startLoginPage(fetch, language = "zh-CN", globals = {}, address = { pathname: "/login", search: "" }) {
  const elements = new Map();
  function getElementById(id) {
    if (!elements.has(id)) {
      elements.set(id, {
        type: id === "password" ? "password" : "",
        value: "",
        disabled: false,
        attributes: {},
        setAttribute(name, value) { this.attributes[name] = value; },
        addEventListener(event, listener) { this[event] = listener; },
      });
    }
    return elements.get(id);
  }
  const document = { documentElement: { lang: "zh-CN" }, getElementById };
  const script = login.match(/<script>([\s\S]*?)<\/script>/)?.[1];
  assert.ok(script);
  const location = { ...address, replace(path) { this.landed = path; } };
  runInNewContext(script, { document, navigator: { language }, fetch, window: { location }, ...globals });
  return { document, getElementById, location };
}

test("failed sign-in restores the submit button and shows localized feedback", async () => {
  const failures = [
    [async () => ({ ok: false, status: 401 }), "账号或密码错误"],
    [async () => { throw new TypeError("Failed to fetch"); }, "暂时无法登录，请稍后重试"],
  ];
  for (const [fetch, message] of failures) {
    const { getElementById: get } = startLoginPage(fetch);
    const submitted = get("form").submit({ preventDefault() {} });
    assert.equal(get("submit-button").disabled, true);
    assert.equal(get("submit-label").textContent, "登录中…");
    await submitted;
    assert.equal(get("submit-button").disabled, false);
    assert.equal(get("submit-label").textContent, "登录");
    assert.equal(get("error").textContent, message);
  }
});

test("a sign-in clears every key the console stores for an account and tells the other tabs", async () => {
  const removals = () => {
    const keys = new Set();
    return { keys, removeItem: (key) => keys.add(key) };
  };
  const stored = removals();
  globalThis.sessionStorage = stored;
  try {
    clearAuthSession();
  } finally {
    delete globalThis.sessionStorage;
  }
  const page = removals();
  const messages = [];
  class BroadcastChannel {
    constructor(name) { this.name = name; }
    postMessage(message) { messages.push([this.name, message]); }
    close() {}
  }
  const session = { token: "fresh", role: "operator" };
  const { getElementById: get, location } = startLoginPage(
    async () => ({ ok: true, json: async () => session }), "zh-CN", { sessionStorage: page, BroadcastChannel });
  await get("form").submit({ preventDefault() {} });
  assert.deepEqual([...page.keys].sort(), [...stored.keys].sort());
  assert.deepEqual(messages, [["astribot-iam", "login"]]);
  assert.equal(location.landed, "/");
});

test("under the public prefix the page signs in and lands under it", async () => {
  const session = { token: "fresh", role: "admin" };
  const asked = [];
  const globals = {
    sessionStorage: { removeItem() {} },
    BroadcastChannel: class { postMessage() {} close() {} },
  };
  const { getElementById: get, location } = startLoginPage(async (path) => {
    asked.push(path);
    return { ok: true, json: async () => session };
  }, "zh-CN", globals, { pathname: "/rlark/login", search: "?next=/rlark/admin/iam" });
  await get("form").submit({ preventDefault() {} });
  assert.deepEqual(asked, ["/rlark/api/iam/login", "/rlark/api/iam/session"]);
  assert.equal(location.landed, "/rlark/admin/iam");
  assert.match(login, /url\("login-hero\.jpg"\)/);
});

test("the password toggle updates its visual and accessible labels", () => {
  const { document, getElementById: get } = startLoginPage(undefined, "en");
  assert.equal(document.documentElement.lang, "en");
  const toggle = get("toggle");
  assert.equal(toggle.attributes["aria-label"], "Show password");
  toggle.click();
  assert.equal(get("password").type, "text");
  assert.equal(toggle.textContent, "Hide");
  assert.equal(toggle.attributes["aria-label"], "Hide password");
  toggle.click();
  assert.equal(get("password").type, "password");
  assert.equal(toggle.textContent, "Show");
});

test("the sign-in heading uses the short label in both languages", () => {
  for (const [language, label] of [["zh-CN", "登陆"], ["en", "Sign in"]]) {
    const { getElementById: get } = startLoginPage(undefined, language);
    assert.equal(get("title").textContent, label);
  }
});

const readNext = (search) => readNextAt({ search, href: `https://console.example/login${search}` }, "");

test("the address a redirect carries is read back whole", () => {
  // nginx: next=$request_uri, as the browser wrote it.
  assert.equal(readNext("?next=/admin/iam"), "/admin/iam");
  assert.equal(readNext("?next=/terminal?worker=w&job=j"), "/terminal?worker=w&job=j");
  assert.equal(readNext("?next=/jobs/%E6%9C%BA%E5%99%A8%E4%BA%BA"), "/jobs/%E6%9C%BA%E5%99%A8%E4%BA%BA");
  assert.equal(readNext("?next=/jobs/a%2Bb"), "/jobs/a%2Bb");
  assert.equal(readNext("?lang=zh&next=/admin"), "/admin");
  assert.equal(readNext("?next=/jobs?tab=a&next=/admin"), "/jobs?tab=a&next=/admin");
  // The console: encodeURIComponent.
  assert.equal(readNext("?next=%2Fjobs%2Fa%20b%3Fx%3D1%26y%3D2"), "/jobs/a b?x=1&y=2");
});

test("without a usable address the way back is the console's entrance", () => {
  for (const search of ["", "?", "?next=", "?x=1", "?xnext=/admin", "?next=%E0%A4%A", "?next=%zz"]) {
    assert.equal(readNext(search), "/", search);
  }
});

test("the way back is a path of this origin only", () => {
  for (const value of [
    "//evil.example/",
    "/\\evil.example/",
    "https://evil.example/",
    "javascript:alert(1)",
    "%2F%2Fevil.example%2F",
    "%2F%5Cevil.example%2F",
    "%2F%2f%2Fevil.example",
  ]) {
    assert.equal(readNext(`?next=${value}`), "/", value);
  }
});

const landingPath = (next, role) => landingPathAt(next, role, "");

test("the successful sign-in uses the IAM role to choose the default console", () => {
  for (const search of ["", "?next=/", "?next=%2F", "?next=/?lang=zh", "?next=/overview", "?next=/overview?lang=zh"]) {
    assert.equal(landingPath(readNext(search), "admin"), "/admin", search);
    assert.equal(landingPath(readNext(search), "operator"), readNext(search), search);
  }
});

test("sign-in preserves deep links allowed for the role", () => {
  for (const path of ["/admin", "/admin/iam", "/admin/iam?tab=users", "/admin#section"]) {
    assert.equal(landingPath(path, "admin"), path);
    assert.equal(landingPath(path, "operator"), "/");
  }
  for (const path of ["/administrator", "/jobs/admin", "/terminal?worker=w&job=j"]) {
    assert.equal(landingPath(path, "admin"), path);
    assert.equal(landingPath(path, "operator"), path);
  }
});

test("a request without a session is redirected to the portal, carrying its address", () => {
  assert.match(nginx, /location \/ \{\s+include snippets\/page-gate\.conf;/);
  assert.match(pageGate, /^auth_request \/_iam_page;$/m);
  assert.match(pageGate, /^error_page 401 = @iam_login;$/m);
  assert.match(pageGate, /^error_page 403 = @iam_home;$/m);
  assert.match(iamLocations, /location @iam_login \{\s+return 302 \$rlark_login_path\?next=\$request_uri;\s+\}/);
  assert.match(nginx, /^\s+absolute_redirect off;$/m);
  // A redirect in the body of a 302 without Location keeps the address bar on the page that was refused.
  assert.doesNotMatch(nginx, /error_page \d+ =302 \/login/);
});

test("the console shell is always confirmed with the server", () => {
  for (const page of [/location = \/index\.html \{[^}]*\}/, /location = \/admin\/stations \{[^}]*\}/])
    assert.match(nginx.match(page)[0], /include snippets\/page-gate\.conf;\s+add_header Cache-Control "private, no-store" always;/);
  assert.match(pageBase, /^add_header Cache-Control "private, no-store" always;$/m);
});

test("page and API authorization use separate internal IAM endpoints", () => {
  assert.match(nginx, /^    set \$session_path \/;$/m);
  assert.match(nginx, /location = \/login \{\s+include snippets\/sign-in-page\.conf;/);
  assert.match(signInPage, /^add_header Set-Cookie "astribot_session=; Path=\$session_path; Max-Age=0; HttpOnly; SameSite=Lax" always;$/m);
  assert.match(signInPage, /^try_files \/login\.html =404;$/m);
  assert.match(gatewayCall, /^auth_request \/_iam_api;$/m);
  assert.match(nginx, /^    include snippets\/iam-locations\.conf;$/m);
  assert.match(iamLocations, /location = \/_iam_page \{\s+internal;\s+proxy_pass \$iam\/internal\/admit;\s+include snippets\/iam-subrequest\.conf;/);
  assert.match(iamLocations, /location = \/_iam_api \{\s+internal;\s+proxy_pass \$iam\/internal\/authorize;\s+include snippets\/iam-subrequest\.conf;/);
  assert.match(iamSubrequest, /proxy_set_header X-Original-URI \$rlark_upstream_uri;/);
});

test("the proxy takes the workload submitter assertion from IAM", () => {
  assert.match(nginx, /location \/api\/ \{\s+include snippets\/gateway-call\.conf;/);
  assert.match(gatewayCall, /auth_request_set \$iam_submitter \$upstream_http_x_rlark_submitter;/);
  assert.match(gatewayCall, /proxy_set_header X-RLark-Submitter \$iam_submitter;/);
});

test("the portal page is always fetched, so that it can end the browser's session", () => {
  // A copy replayed from the browser's cache carries no Set-Cookie.
  assert.match(signInPage, /^add_header Set-Cookie "astribot_session=;[^"]*" always;\s+(?:#[^\n]*\n\s*)?add_header Cache-Control "no-store" always;/m);
});

test("every startup state is answered before a native form can be rendered", () => {
  assert.match(portalGateSource, /import \{\s+addressPath,\s+portalHomeRedirect,\s+resolvePortalView,[\s\S]*?\} from "\.\/portal";/);
  assert.match(portalGateSource, /const view = state && resolvePortalView\(state, window\.location\.pathname\);/);
  // The three states that must not reach a form each have their own screen, and the App shows it before anything else.
  assert.match(portalGateSource, /case "error":\s+return <PortalError/);
  assert.match(portalGateSource, /case "pending":\s+return <PortalStatus/);
  assert.match(portalGateSource, /case "home":\s+return \(\s*<PortalStatus/);
  assert.match(portalGateSource, /return \{ [^}]*screen: portalScreen\(view, zh, retry\) \};/);
  assert.match(appSource, /if \(portal\?\.screen\) return portal\.screen;\s+if \(isAdmin\)/);
  // A role without admin access is sent home once, never to AdminLogin.
  assert.match(portalGateSource, /const target = view && portalHomeRedirect\(view\);/);
  assert.match(portalGateSource, /window\.location\.replace\(target\)/);
  assert.match(portalGateSource, /admin: view\.kind === "admin"/);
  assert.match(appSource, /<AdminApp portal=\{portal\} \/>/);
});

test("the native user form is mounted only outside portal mode", () => {
  assert.equal(appSource.match(/<UserLogin/g)?.length, 1);
  assert.match(appSource, /if \(!portal && !userLoggedIn && [^{]*\{\s+return \(\s+<UserLogin/);
});

test("the admin console never mounts its native form behind the portal", () => {
  assert.equal(adminAppSource.match(/<AdminLogin/g)?.length, 1);
  assert.match(adminAppSource, /portal\?\.admin \?\?/);
  assert.match(adminAppSource, /if \(!loggedIn\) \{\s+if \(portal\) return <PortalDeparture/);
  assert.match(portalScreensSource, /export function PortalDeparture[^]*?void returnToPortal\(addressPath\(window\.location\)\);[^]*?return <PortalStatus/);
});

test("the account menu of both consoles signs out through the portal", () => {
  for (const source of [appSource, adminAppSource])
    assert.match(source, /onLogout=\{\(\) => \{\s+if \(portal\) return portal\.signOut\(\);/);
  assert.match(portalGateSource, /const signOut = \(\) => void signOutOfConsole\(addressPath\(window\.location\)\);/);
});

test("the portal build decides before the first render, so neither native form is ever reached", () => {
  // The App has a portal state from its first render, and the gate never gives one up.
  assert.match(mainSource, /if \(iamPortalEnabled\(\)\) \{[^}]*render\(\{ status: "loading" \}\);/);
  assert.match(portalGateSource, /useState\(iamState\)/);
  assert.match(portalGateSource, /if \(iamState\) setState\(iamState\);/);
  assert.match(portalGateSource, /if \(next\) setState\(next\);/);
  assert.match(portalGateSource, /if \(!state \|\| !view\) return undefined;/);
});

test("the IAM page never mounts its own credentials form behind the portal", () => {
  // A 403, a 5xx or an unreachable IAM renders the retry screen instead of the form.
  assert.match(iamLoginSource, /if \(iamPortalEnabled\(\)\) return <IAMPortalSession zh=\{zh\} onRetry=\{onRetry\} \/>;/);
  assert.match(iamPageSource, /<IAMLogin /);
  assert.doesNotMatch(iamPageSource, /IAMStandaloneLogin/);
  assert.equal(iamLoginSource.match(/<IAMStandaloneLogin /g)?.length, 1);
  assert.doesNotMatch(iamLoginSource, /iam-login-screen/);
  assert.equal(iamStandaloneLoginSource.match(/<section className="iam-login-screen"/g)?.length, 1);
});

test("the release's Gateway refuses the native credentials endpoint", () => {
  assert.match(compose, /^      - --disable-native-login$/m);
});
