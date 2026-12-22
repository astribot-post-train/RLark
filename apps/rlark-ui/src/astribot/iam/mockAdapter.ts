import { ApiError } from "../../api.js";
import type { DemoAccount } from "./client.js";
import {
  initialAuditEvents,
  initialSessions,
  initialUsers,
  type MockIAMSession,
  type MockIAMUser,
} from "./mockData.js";
import type { AuditEvent, iamApi, IAMLoginResponse, IAMUser, IAMUserDto } from "./api.js";

type StoredSession = MockIAMSession & { ip: string };

const mockSessionIPs: Record<string, string> = {
  "session-admin-1": "192.0.2.10",
  "session-user-1": "192.0.2.32",
  "session-lin-1": "192.0.2.51",
};

const createId = (prefix: string) =>
  `${prefix}-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;

function toDto(user: IAMUser): IAMUserDto {
  return {
    id: user.id,
    username: user.username,
    displayName: user.displayName,
    role: user.role,
    disabled: user.status === "disabled",
    createdAt: user.createdAt,
    updatedAt: user.createdAt,
    lastLoginAt: user.lastLoginAt,
  };
}

function createMockStore() {
  let users = initialUsers.map((u) => ({ ...u }));
  let sessions: StoredSession[] = initialSessions.map((s) => ({
    ...s,
    ip: mockSessionIPs[s.id] ?? "192.0.2.20",
  }));
  let events: AuditEvent[] = initialAuditEvents.map((e) => ({ ...e }));
  let currentUserId: string | null = null;
  let currentSessionId: string | null = null;

  const actor = () => users.find((u) => u.id === currentUserId)?.username ?? "anonymous";
  const record = (action: string, target: string, result: AuditEvent["result"] = "success", detail?: string) => {
    events = [{ id: createId("evt"), time: new Date().toISOString(), actor: actor(), action, target, result, ip: "192.0.2.20", detail: detail ?? `${action} ${target}` }, ...events];
  };
  const revokeFor = (userId: string) => {
    const now = new Date().toISOString();
    sessions = sessions.map((s) => (s.userId === userId && !s.revokedAt ? { ...s, revokedAt: now } : s));
  };

  return {
    get users() { return users; },
    set users(v) { users = v; },
    get sessions() { return sessions; },
    set sessions(v) { sessions = v; },
    get events() { return events; },
    get currentUserId() { return currentUserId; },
    set currentUserId(v) { currentUserId = v; },
    get currentSessionId() { return currentSessionId; },
    set currentSessionId(v) { currentSessionId = v; },
    actor, record, revokeFor,
  };
}

export function createMockIamApi(): typeof iamApi {
  const store = createMockStore();
  return {
    async login(username, password): Promise<IAMLoginResponse> {
      const user = store.users.find((u) => u.username === username && u.password === password && u.status === "active");
      const now = new Date().toISOString();
      if (!user) {
        store.record("login", username, "failure", "Invalid credentials or disabled account.");
        throw new ApiError(401, "invalid credentials");
      }
      store.users = store.users.map((u) => (u.id === user.id ? { ...u, lastLoginAt: now } : u));
      const session: StoredSession = { id: createId("session"), userId: user.id, createdAt: now, revokedAt: null, ip: "192.0.2.20" };
      store.sessions = [...store.sessions, session];
      store.currentUserId = user.id;
      store.currentSessionId = session.id;
      store.record("login", user.username, "success", "Sign-in completed.");
      return { ok: true, token: `mock-token-${session.id}`, role: user.role, expiresAt: now, user: toDto({ ...user, lastLoginAt: now }) };
    },
    async me() {
      const user = store.users.find((u) => u.id === store.currentUserId);
      if (!user) throw new ApiError(401, "not signed in");
      return { user: toDto(user) };
    },
    async logout() {
      if (store.currentUserId) store.record("logout", store.actor());
      store.currentUserId = null;
      store.currentSessionId = null;
    },
    async sessions(userId) {
      return store.sessions.filter((s) => s.userId === userId).map((s) => ({
        ...s, lastSeenAt: s.createdAt, expiresAt: s.createdAt, userAgent: "", current: s.id === store.currentSessionId,
      }));
    },
    async revokeOtherSessions() {
      const now = new Date().toISOString();
      store.sessions = store.sessions.map((s) => (s.userId === store.currentUserId && !s.revokedAt && s.id !== store.currentSessionId ? { ...s, revokedAt: now } : s));
    },
    async userDirectory() {
      return { users: store.users.map(({ password: _, ...u }) => u), stationOperatorEnabled: false };
    },
    async createUser({ username, displayName, role, password }) {
      const user: MockIAMUser = { id: createId("u"), username, displayName, role, status: "active", createdAt: new Date().toISOString(), lastLoginAt: null, password };
      store.users = [user, ...store.users];
      store.record("create", username);
    },
    async updateUser(id, { displayName, role, disabled }) {
      const target = store.users.find((u) => u.id === id);
      if (!target) return;
      const status = disabled === undefined ? target.status : disabled ? "disabled" : "active";
      store.users = store.users.map((u) => (u.id === id ? { ...u, displayName, role, status } : u));
      if (disabled) store.revokeFor(id);
      store.record(disabled === undefined ? "edit" : disabled ? "disable" : "enable", target.username);
    },
    async removeUser(id) {
      const target = store.users.find((u) => u.id === id);
      store.users = store.users.filter((u) => u.id !== id);
      store.revokeFor(id);
      if (target) store.record("delete", target.username);
    },
    async resetPassword(id, newPassword) {
      const target = store.users.find((u) => u.id === id);
      store.users = store.users.map((u) => (u.id === id ? { ...u, password: newPassword } : u));
      store.revokeFor(id);
      if (target) store.record("reset", target.username, "success", "Administrator reset password and revoked sessions.");
    },
    async audit() { return [...store.events]; },
    async changePassword({ currentPassword, newPassword }) {
      const user = store.users.find((u) => u.id === store.currentUserId);
      if (!user || user.password !== currentPassword) throw new ApiError(400, "wrong current password");
      store.users = store.users.map((u) => (u.id === user.id ? { ...u, password: newPassword } : u));
      store.record("password", user.username);
    },
  };
}

export const iamDemoAccounts: DemoAccount[] = [
  { badge: "ADMIN", username: "admin", password: "astribot", role: "admin" },
  { badge: "USER", username: "user", password: "123", role: "viewer" },
];
