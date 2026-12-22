import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { after, before, test } from "node:test";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { chromium } from "playwright";

const docker = promisify(execFile);
const stationPath = "/api/v1/station/stations";
const nodeEventsPath = "/api/v1/station/node-events";
const dist = fileURLToPath(new URL("../../dist/", import.meta.url));
const sessionPath = "/api/iam/session";
const pagePath = "/rlark/admin/stations";
const cursor = "page+/=2";
const roles = { admin: "admin", guest: "robot-operator" };
const upstreamRequests = [];
const revisions = { admin: "initial", guest: "initial" };
const servers = [];
let browser, container, directory, origin;

async function listen(handler) {
  const server = createServer(handler);
  await new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(0, "127.0.0.1", resolve);
  });
  servers.push(server);
  return server;
}

before(async () => {
  const iam = await listen((request, response) => {
    if (
      request.url === "/internal/authorize" &&
      request.headers.cookie === "astribot_session=no-upstream"
    ) {
      return response.writeHead(204).end();
    }
    const role = request.headers.cookie?.match(
      /^astribot_session=(admin|guest)$/,
    )?.[1];
    if (!role) return response.writeHead(401).end();
    if (request.url === sessionPath) {
      return response
        .writeHead(200, { "Content-Type": "application/json" })
        .end(
          JSON.stringify({
            role: roles[role],
            token: `browser-${role}`,
            user: { username: `fixture-${role}` },
          }),
        );
    }
    if (request.url === "/internal/admin/authorize" && role === "admin") {
      return response.writeHead(204, { "X-IAM-Upstream": "upstream-admin", "X-IAM-User": "fixture-admin" }).end();
    }
    if (request.url === "/internal/admit") {
      const headers =
        role === "guest" ? { "X-IAM-Route": "station-operator" } : {};
      return response.writeHead(204, headers).end();
    }
    if (
      request.url === "/internal/authorize" &&
      new URL(request.headers["x-original-uri"], "http://fixture").pathname ===
        stationPath
    ) {
      const headers = {
        "X-IAM-Upstream": `upstream-${role}`,
        "X-IAM-User": `fixture-${role}`,
      };
      if (role === "guest") headers["X-IAM-Route"] = "station-operator";
      return response.writeHead(204, headers).end();
    }
    response.writeHead(403).end();
  });

  const upstreams = {};
  for (const role of Object.keys(roles)) {
    upstreams[role] = await listen((request, response) => {
      const url = new URL(request.url, "http://fixture");
      if (role === "admin" && request.headers.authorization === "Bearer upstream-admin" &&
          url.pathname.includes("/hardware-") && url.searchParams.get("namespace") === "fixture-nodes") {
        const node = url.pathname.split("/").at(-2);
        const sample = { member_uid: node, observed_at: Date.now()/1000, cpu: 18, temperature: 75, memory: 21, systemDisk: 40,
          cores: Object.fromEntries(Array.from({ length: 20 }, (_, i) => [i, i*4])) };
        const history = { member_uid: node, start: 1735689600, step: 300, values: [15,24,null,36,17] };
        return response.writeHead(200, { "Content-Type": "application/json" }).end(JSON.stringify(
          url.pathname.endsWith("/hardware-summary") ? { nodes: { [node]: sample } } : history,
        ));
      }
      const continuation = url.searchParams.get("continue");
      upstreamRequests.push({
        role,
        revision: revisions[role],
        method: request.method,
        path: url.pathname,
        credential: request.headers.authorization,
        limit: url.searchParams.get("limit"),
        continuation,
      });
      if (
        url.pathname !== stationPath ||
        request.headers.authorization !== `Bearer upstream-${role}`
      ) {
        return response.writeHead(403).end();
      }
      const name = `${role}-${revisions[role]}-${continuation ? "second" : "first"}`;
      const item = {
        metadata: { name, namespace: "fixture-nodes", labels: role === "admin" ? { "rlark.io/robot-model": "s1u" } : {} },
        spec: { clusterID: "fixture-cluster", nodeUID: name },
        status: {
          phase: "Enrolled",
          node: { state: "Bound" },
          observation: { identity: { category: "Robot" } },
        },
      };
      response.writeHead(200, { "Content-Type": "application/json" }).end(
        JSON.stringify({
          items: [item],
          continue: continuation ? undefined : cursor,
        }),
      );
    });
  }

  const reserved = await listen();
  const port = reserved.address().port;
  await new Promise((resolve) => reserved.close(resolve));
  origin = `http://127.0.0.1:${port}`;
  directory = await mkdtemp(join(tmpdir(), "rlark-public-stations-"));
  const release = new URL("../../../../astribot/release/", import.meta.url);
  // The public server with the maps it shares with the internal one, without the internal servers.
  const internal = await readFile(new URL("rlark-ui.nginx.conf", release), "utf8");
  const template =
    internal.slice(0, internal.indexOf("server {")) +
    (await readFile(new URL("rlark-ui.public-server.nginx.conf", release), "utf8"));
  const config = template
    .replace("listen 18081;", `listen 127.0.0.1:${port};`)
    .replaceAll("${NGINX_LOCAL_RESOLVERS}", "127.0.0.1")
    .replaceAll("${ASTRIBOT_IAM_URL}", `http://127.0.0.1:${iam.address().port}`)
    .replaceAll(
      "${RLARK_GATEWAY_URL}",
      `http://127.0.0.1:${upstreams.admin.address().port}`,
    )
    .replaceAll(
      "${STATION_OPERATOR_URL}",
      `http://127.0.0.1:${upstreams.guest.address().port}`,
    );
  const configPath = join(directory, "default.conf");
  await writeFile(configPath, config);
  const { stdout } = await docker("docker", [
    "run",
    "--rm",
    "--detach",
    "--network",
    "host",
    "--volume",
    `${configPath}:/etc/nginx/conf.d/default.conf:ro`,
    "--volume",
    `${fileURLToPath(new URL("snippets", release))}:/etc/nginx/snippets:ro`,
    "--volume",
    `${dist}:/usr/share/nginx/html:ro`,
    "nginx:1.29.1",
  ]);
  container = stdout.trim();
  try {
    for (let attempts = 0; attempts < 50; attempts++) {
      const response = await fetch(origin + pagePath, {
        redirect: "manual",
      }).catch(() => undefined);
      if (response?.status === 302) break;
      if (attempts === 49)
        throw new Error(
          "Public Nginx did not redirect an anonymous station page",
        );
      await delay(100);
    }
  } catch (error) {
    const logs = await docker("docker", ["logs", container]);
    throw new Error(logs.stderr, { cause: error });
  }
  browser = await chromium.launch();
});

after(async () => {
  await Promise.all([
    browser?.close(),
    container && docker("docker", ["rm", "-f", container]),
    ...servers
      .filter((server) => server.listening)
      .map((server) => new Promise((resolve) => server.close(resolve))),
  ]);
  if (directory) await rm(directory, { recursive: true, force: true });
});

for (const role of Object.keys(roles)) {
  test(`public ${role} station inventory follows cursors and refreshes through Nginx`, async (t) => {
    const context = await browser.newContext();
    t.after(() => context.close());
    await context.addCookies([
      { name: "astribot_session", value: role, url: origin },
    ]);
    await context.route("**/*", (route) =>
      new URL(route.request().url()).origin === origin
        ? route.continue()
        : route.abort(),
    );
    const page = await context.newPage();
    const otherRequests = new Set();
    page.on("request", (request) => {
      const url = new URL(request.url());
      if (
        url.pathname.includes("/api/") &&
        ![sessionPath, stationPath].some(
          (path) => url.pathname === "/rlark" + path,
        ) &&
        !/^\/rlark\/api\/v1\/rlinf\.io\/v1alpha1\/nodes\/[^/]+\/cameras\/(head|torso|wrist_left|wrist_right)\.jpg$/.test(
          url.pathname,
        )
      ) {
        otherRequests.add(`${request.method()} ${url.pathname}${url.search}`);
      }
    });

    const start = upstreamRequests.length;
    const wrist = role === "guest" && page.waitForRequest(request =>
      new URL(request.url()).pathname.endsWith("/cameras/wrist_left.jpg"),
      { timeout: 5000 },
    );
    const entry = await page.goto(origin + pagePath);
    assert.equal(entry.status(), 200);
    await page
      .getByText(`${role}-initial-first`, { exact: true })
      .first()
      .waitFor();
    await page
      .getByText(`${role}-initial-second`, { exact: true })
      .first()
      .waitFor();

    if (wrist) {
      const url = new URL((await wrist).url());
      assert.equal(url.searchParams.get("namespace"), "fixture-nodes");
      assert.equal(url.searchParams.get("node_uid"), url.pathname.split("/").at(-3));
    }
    revisions[role] = "refresh";
    await page.getByRole("button", { name: /^(刷新|Refresh)$/ }).click();
    await page
      .getByText(`${role}-refresh-first`, { exact: true })
      .first()
      .waitFor();
    await page
      .getByText(`${role}-refresh-second`, { exact: true })
      .first()
      .waitFor();
    assert.equal(
      await page.getByText(`${role}-initial-first`, { exact: true }).count(),
      0,
    );

    revisions[role] = "reload";
    await page.reload();
    await page
      .getByText(`${role}-reload-second`, { exact: true })
      .first()
      .waitFor();
    assert.deepEqual([...otherRequests], [], "additional public API requests");
    t.diagnostic(
      "Additional public API requests during inventory load and refresh: none",
    );
    const requests = upstreamRequests.slice(start);
    for (const revision of ["initial", "refresh", "reload"]) {
      const pages = requests.filter((request) => request.revision === revision);
      // An aborted load can reach the upstream before the current load starts from page one.
      assert.ok(pages.length >= 2);
      assert.deepEqual(
        pages,
        pages.map((_, index) => ({
          role,
          revision,
          method: "GET",
          path: stationPath,
          credential: `Bearer upstream-${role}`,
          limit: role === "admin" ? "200" : "100",
          continuation: index === pages.length - 1 ? cursor : null,
        })),
      );
    }
  });
}

test("the guest page follows a robot's power by itself and says why its body state is missing", async (t) => {
  const context = await browser.newContext();
  t.after(() => context.close());
  await context.addCookies([{ name: "astribot_session", value: "guest", url: origin }]);
  let powerState = "off";
  await context.route("**/api/v1/station/stations**", (route) =>
    route.request().url().includes("/body-state")
      ? route.fulfill({ status: 503 })
      : route.fulfill({ json: { items: [{
          metadata: { name: "guest-power", namespace: "fixture-nodes" },
          spec: { clusterID: "fixture-cluster", nodeUID: "guest-power" },
          status: { node: { state: "Bound", powerState, controlsReady: true, holdReady: powerState === "ready" } },
        }] } }));
  const page = await context.newPage();
  page.setDefaultTimeout(8000);
  await page.goto(origin + pagePath);
  const hold = page.getByRole("button", { name: "按住回位" });
  await hold.waitFor();
  assert.equal(await hold.isDisabled(), true);
  powerState = "ready";
  await page.locator(".station-operator-hold:enabled").waitFor();
  await page.getByRole("button", { name: "展开详情" }).first().click();
  await page.locator("dialog[open] pre").getByText("请求失败（503）").waitFor();
});

test("public Nginx refuses unknown routes and inventory reads without an IAM credential", async () => {
  const start = upstreamRequests.length;
  for (const role of Object.keys(roles)) {
    for (const path of [
      "/rlark/admin/unknown",
      `/rlark${stationPath}/unknown`,
      "/rlark/api/v1/unknown",
    ]) {
      const response = await fetch(origin + path, {
        headers: { Cookie: `astribot_session=${role}` },
        redirect: "manual",
      });
      assert.equal(response.status, 404, path);
    }
  }
  const response = await fetch(origin + "/rlark" + stationPath);
  assert.equal(response.status, 401);
  const noUpstream = await fetch(origin + "/rlark" + stationPath, {
    headers: {
      Cookie: "astribot_session=no-upstream",
      Authorization: "Bearer browser-admin",
      "X-IAM-Upstream": "upstream-admin",
    },
  });
  assert.equal(noUpstream.status, 502);
  assert.equal(upstreamRequests.length, start);
});

test("internal admin stations still consume Node events", async (t) => {
  const context = await browser.newContext();
  t.after(() => context.close());
  const node = {
    metadata: { name: "internal-station", namespace: "fixture-nodes" },
    spec: { displayName: "Name from the Node event" },
  };
  await context.route("**/*", async (route) => {
    const url = new URL(route.request().url());
    if (url.origin !== origin) return route.abort();
    switch (url.pathname) {
      case "/admin/stations":
        return route.fulfill({ path: join(dist, "index.html") });
      case sessionPath:
        return route.fulfill({
          json: {
            role: "admin",
            token: "internal-admin",
            user: { username: "fixture-admin" },
          },
        });
      case nodeEventsPath:
        return route.fulfill({
          contentType: "application/x-ndjson",
          body: JSON.stringify({ type: "ADDED", node }) + "\n",
        });
      case stationPath:
        return route.fulfill({
          json: {
            items: [
              {
                metadata: node.metadata,
                spec: {
                  nodeUID: "internal-node",
                  clusterID: "fixture-cluster",
                },
                status: { phase: "Enrolled", node: { state: "Bound" } },
              },
            ],
          },
        });
      case "/api/v1/clusters":
        return route.fulfill({ json: { data: [] } });
      default:
        if (url.pathname.startsWith("/assets/"))
          return route.fulfill({ path: join(dist, url.pathname) });
        return route.fulfill({ json: { items: [] } });
    }
  });
  const page = await context.newPage();
  await page.goto(origin + "/admin/stations");
  await page
    .getByText(node.spec.displayName, { exact: true })
    .first()
    .waitFor();
});

test("Fleet hardware link opens the matching admin dialog and switches metrics", async (t) => {
  const context = await browser.newContext();
  t.after(() => context.close());
  await context.addCookies([{ name: "astribot_session", value: "admin", url: origin }]);
  const page = await context.newPage();
  page.setDefaultTimeout(6500);
  const node = `admin-${revisions.admin}-first`;
  await page.goto(origin + pagePath + "?hardware=fixture-nodes%2F" + node);
  const dialog = page.locator("dialog[open] .station-host");
  await dialog.getByText("75.0°C").waitFor();
  assert.equal(await dialog.locator("progress").count(), 20);
  const request = page.waitForRequest(r => r.url().includes("/hardware-history?") &&
    new URL(r.url()).searchParams.get("metric") === "temperature");
  await dialog.getByText("75.0°C").click();
  assert.equal(new URL((await request).url()).searchParams.get("hours"), "24");
  await dialog.locator("output").filter({ hasText: "17.0°C" }).waitFor();
  const next = page.waitForRequest(r => r.url().includes("/hardware-history?") &&
    new URL(r.url()).searchParams.get("hours") === "6");
  await dialog.getByRole("button", { name: /^6 / }).click();
  await next;
  await page.keyboard.press("Escape");
  await page.waitForURL(origin + pagePath);
  assert.equal(new URL(page.url()).searchParams.has("hardware"), false);
});
