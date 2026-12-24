import assert from "node:assert/strict";
import test from "node:test";
import { ApiError } from "../../dist/test/api.js";
import { findAll, withParts } from "./hooks.mjs";
import { loadModule, mountHook, settled } from "../react-hooks.mjs";

const iamText = (_zh, key) => key;

test("Enter opens an account from its row, not from the actions menu inside it", () => {
  const opened = [];
  const { IAMUsers, noUserFilters } = loadModule("iam/IAMUsers.tsx", {
    react: { useState: (initial) => [initial, () => {}], useMemo: (make) => make() },
    "./i18n": { iamText },
    "./parts": { dateLabel: () => "", initials: () => "", userStatus: () => "active" },
  });
  const user = { id: "u1", username: "someone", displayName: "Someone", role: "viewer", disabled: false };
  const page = withParts(IAMUsers({
    zh: false, users: [user], currentUserId: "me", roleOrder: ["viewer"], filters: noUserFilters,
    setFilters() {}, onCreate() {}, onAction() {}, onSelect: (id) => opened.push(id),
  }));
  const [row] = findAll(page, (node) => node.props.className === "iam-clickable-row");
  row.props.onKeyDown({ key: "Enter", target: "menu button", currentTarget: "row" });
  assert.deepEqual(opened, []);
  row.props.onKeyDown({ key: "Enter", target: "row", currentTarget: "row" });
  assert.deepEqual(opened, ["u1"]);
});

test("an account list its filters leave empty offers to clear them", () => {
  const set = [];
  const { IAMUsers, noUserFilters } = loadModule("iam/IAMUsers.tsx", {
    react: { useState: (initial) => [initial, () => {}], useMemo: (make) => make() },
    "./i18n": { iamText },
    "./parts": { dateLabel: () => "", initials: () => "" },
  });
  const page = withParts(IAMUsers({
    zh: false, users: [], currentUserId: "me", roleOrder: ["viewer"], filters: { ...noUserFilters, query: "nobody" },
    setFilters: (filters) => set.push(filters), onCreate() {}, onAction() {}, onSelect() {},
  }));
  const [empty] = findAll(page, (node) => node.props.className === "iam-state");
  const [clear] = findAll(empty, (node) => node.type === "button");
  assert.equal(clear.props.children, "clearFilters");
  clear.props.onClick();
  assert.deepEqual(set, [noUserFilters]);
});

test("a wrong current password shows in the form alone; an ended session goes to the page", async () => {
  const change = async (error) => {
    let left = false;
    const page = mountHook("iam/useIamSession.ts", {
      "../../api": { ApiError },
      "./i18n": { iamText },
      "./client": { iamClient: { me: () => new Promise(() => {}) } },
      "./portal": { iamPortalEnabled: () => true, addressPath: () => "/admin/iam", returnToPortal: () => { left = true; } },
    }, (module) => module.useIamSession(false, {}), { window: {} });
    const { useIamMutations } = loadModule("iam/useIamMutations.ts", {
      "./i18n": { iamText },
      "./client": { iamClient: { changePassword: async () => { throw error; } } },
    });
    const { changePassword } = useIamMutations({ zh: false, session: { ...page.current, currentUser: {} } });
    const message = await changePassword({ current: "old-password", next: "new-password", confirm: "new-password" });
    await settled();
    return { message, pageError: page.current.apiError, loading: page.current.apiLoading, left };
  };
  assert.deepEqual(await change(new ApiError(403, "current password is incorrect")),
    { message: "current password is incorrect", pageError: "", loading: false, left: false });
  assert.deepEqual(await change(new ApiError(401, "session ended")),
    { message: "session ended", pageError: "", loading: false, left: true });
});

test("behind the portal a changed password signs out of the console", () => {
  const left = [];
  const page = mountHook("iam/useIamSession.ts", {
    "./client": { iamClient: { me: () => new Promise(() => {}) } },
    "./portal": { iamPortalEnabled: () => true, signOutOfConsole: async (path) => { left.push(path); } },
  }, (module) => module.useIamSession(false, {}));
  page.current.passwordChanged("ann");
  assert.deepEqual(left, ["/admin/iam"]);
});
