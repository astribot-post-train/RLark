import assert from "node:assert/strict";
import test from "node:test";

import { createIamPortal } from "../../dist/test/astribot/iam/portal.js";

async function openPortal(pathname, role) {
  // Treat a leftover admin flag as stale until IAM confirms the current role.
  const storage = new Map([["rlark-admin-auth", "1"]]);
  globalThis.sessionStorage = {
    getItem: (key) => storage.get(key) ?? null,
    setItem: (key, value) => storage.set(key, value),
    removeItem: (key) => storage.delete(key),
  };

  const destinations = [];
  const portal = createIamPortal({
    location: {
      pathname,
      search: "",
      replace: (destination) => destinations.push(destination),
    },
    fetch: async (path) => {
      assert.equal(path, "/api/iam/session");
      if (!role) return new Response(null, { status: 401 });
      return Response.json({
        role,
        token: "fixture-token",
        user: { username: "fixture-user" },
      });
    },
    cover() {},
    intercept() {},
    onNativeSignIn() {},
    onPageShow() {},
    onLogoutBroadcast() {},
    broadcastLogout() {},
  });

  return { state: await portal.enter(), destinations };
}

test("signed-in administrators open the admin sidebar from the platform entry", async () => {
  for (const pathname of ["/", "/overview", "/overview/"]) {
    const result = await openPortal(pathname, "admin");
    assert.deepEqual(result, {
      state: { status: "loading" },
      destinations: ["/admin"],
    });
  }
});

test("workspace roles retain their entry and admin deep links stay in place", async () => {
  for (const role of ["operator", "viewer"]) {
    const { state, destinations } = await openPortal("/", role);
    assert.equal(state.status, "authenticated");
    assert.deepEqual(destinations, []);
  }
  for (const pathname of ["/admin", "/admin/iam", "/admin/stations", "/jobs"]) {
    const { state, destinations } = await openPortal(pathname, "admin");
    assert.equal(state.role, "admin");
    assert.deepEqual(destinations, []);
  }
  const anonymous = await openPortal("/", undefined);
  assert.deepEqual(anonymous.destinations, ["/login?next=%2F"]);
});
