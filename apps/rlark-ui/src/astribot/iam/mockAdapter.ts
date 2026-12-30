import { ApiError } from "../../api.js";
import { iamApi, type AuditEvent, type IAMLoginResponse, type IAMUser } from "./api.js";
import type { DemoAccount } from "./demoAccounts.js";
import {
  initialAuditEvents,
  initialSessions,
  initialUsers,
  type MockIAMSession,
  type MockIAMUser,
} from "./mockData.js";

const mockIP = "192.0.2.20";

const createId = (prefix: string) =>
  `${prefix}-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;

const withoutPassword = ({ password: _, ...user }: MockIAMUser): IAMUser => user;

const store = {
  users: initialUsers,
  sessions: initialSessions,
  events: initialAuditEvents,
  currentUserId: "u_admin" as string | null,
  currentSessionId: "session-admin-1" as string | null,
};

const now = () => new Date().toISOString();
const findUser = (id: string | null) => store.users.find((user) => user.id === id);
const currentUsername = () => findUser(store.currentUserId)?.username ?? "anonymous";

function record(
  action: string,
  target: string,
  result: AuditEvent["result"] = "success",
  detail = `${action} ${target}`,
) {
  const event = { id: createId("evt"), time: now(), actor: currentUsername(), action, target, result, ip: mockIP, detail };
  store.events = [event, ...store.events];
}

function patchUser(id: string, patch: Partial<MockIAMUser>) {
  store.users = store.users.map((user) => (user.id === id ? { ...user, ...patch } : user));
}

function revokeSessions(match: (session: MockIAMSession) => boolean) {
  const revokedAt = now();
  store.sessions = store.sessions.map((session) =>
    match(session) && !session.revokedAt ? { ...session, revokedAt } : session,
  );
}

const revokeSessionsOf = (userId: string) => revokeSessions((session) => session.userId === userId);

const accounts: Pick<typeof iamApi, "userDirectory" | "createUser" | "updateUser" | "removeUser" | "resetPassword"> = {
  async userDirectory() {
    return { users: store.users.map(withoutPassword), stationOperatorEnabled: false };
  },
  async createUser(input) {
    const createdAt = now();
    const user = { ...input, id: createId("u"), disabled: false, createdAt, updatedAt: createdAt, lastLoginAt: null };
    store.users = [user, ...store.users];
    record("user-create", input.username);
  },
  async updateUser(id, { displayName, role, disabled }) {
    const { username } = findUser(id)!;
    if (disabled === undefined) {
      patchUser(id, { displayName, role });
      record("user-update", username);
      return;
    }
    patchUser(id, { displayName, role, disabled });
    if (disabled) revokeSessionsOf(id);
    record(disabled ? "user-disable" : "user-enable", username);
  },
  async removeUser(id) {
    const { username } = findUser(id)!;
    store.users = store.users.filter((user) => user.id !== id);
    revokeSessionsOf(id);
    record("user-delete", username);
  },
  async resetPassword(id, password) {
    patchUser(id, { password });
    revokeSessionsOf(id);
    record("password-reset", findUser(id)!.username, "success", "Administrator reset password and revoked sessions.");
  },
};

const ownSession: Omit<typeof iamApi, keyof typeof accounts> = {
  async login(username, password): Promise<IAMLoginResponse> {
    const user = store.users.find(
      (entry) => entry.username === username && entry.password === password && !entry.disabled,
    );
    if (!user) {
      record("login", username, "failure", "Invalid credentials or disabled account.");
      throw new ApiError(401, "invalid credentials");
    }
    const lastLoginAt = now();
    patchUser(user.id, { lastLoginAt });
    const session: MockIAMSession = {
      id: createId("session"),
      userId: user.id,
      createdAt: lastLoginAt,
      revokedAt: null,
      ip: mockIP,
    };
    store.sessions = [...store.sessions, session];
    store.currentUserId = user.id;
    store.currentSessionId = session.id;
    record("login", user.username, "success", "Sign-in completed.");
    return {
      ok: true,
      token: `mock-token-${session.id}`,
      role: user.role,
      expiresAt: lastLoginAt,
      user: withoutPassword({ ...user, lastLoginAt }),
    };
  },
  async me() {
    const user = findUser(store.currentUserId);
    if (!user) throw new ApiError(401, "not signed in");
    return { user: withoutPassword(user) };
  },
  async logout() {
    if (store.currentUserId) record("logout", currentUsername());
    store.currentUserId = null;
    store.currentSessionId = null;
  },
  async sessions() {
    return store.sessions
      .filter((session) => session.userId === store.currentUserId)
      .map((session) => ({
        ...session,
        lastSeenAt: session.createdAt,
        expiresAt: session.createdAt,
        userAgent: "",
        current: session.id === store.currentSessionId,
      }));
  },
  async revokeOtherSessions() {
    revokeSessions(({ id, userId }) => userId === store.currentUserId && id !== store.currentSessionId);
  },
  async audit() {
    return store.events;
  },
  async changePassword({ currentPassword, newPassword }) {
    const user = findUser(store.currentUserId);
    if (user?.password !== currentPassword) throw new ApiError(400, "wrong current password");
    patchUser(user.id, { password: newPassword });
    record("password-change", user.username);
  },
};

// The mock console answers the IAM requests itself.
export function installMockIam() {
  Object.assign(iamApi, { ...ownSession, ...accounts });
}

export const iamDemoAccounts: DemoAccount[] = [
  { badge: "ADMIN", username: "admin", password: "astribot", role: "admin" },
  { badge: "USER", username: "user", password: "123", role: "viewer" },
];
