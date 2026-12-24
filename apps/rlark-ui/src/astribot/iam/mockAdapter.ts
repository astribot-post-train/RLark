import { ApiError } from "../../api.js";
import { setIamClient, type DemoAccount } from "./client.js";
import {
  initialAuditEvents,
  initialSessions,
  initialUsers,
  type MockIAMSession,
  type MockIAMUser,
} from "./mockData.js";
import type { AuditEvent, iamApi, IAMLoginResponse, IAMUser, IAMUserDto } from "./api.js";

const mockIP = "192.0.2.20";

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

const store = {
  users: initialUsers,
  sessions: initialSessions,
  events: initialAuditEvents,
  currentUserId: null as string | null,
  currentSessionId: null as string | null,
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
    return { users: store.users.map(({ password: _, ...user }) => user), stationOperatorEnabled: false };
  },
  async createUser(input) {
    const user: MockIAMUser = { ...input, id: createId("u"), status: "active", createdAt: now(), lastLoginAt: null };
    store.users = [user, ...store.users];
    record("create", input.username);
  },
  async updateUser(id, { displayName, role, disabled }) {
    const { username } = findUser(id)!;
    if (disabled === undefined) {
      patchUser(id, { displayName, role });
      record("edit", username);
      return;
    }
    patchUser(id, { displayName, role, status: disabled ? "disabled" : "active" });
    if (disabled) revokeSessionsOf(id);
    record(disabled ? "disable" : "enable", username);
  },
  async removeUser(id) {
    const { username } = findUser(id)!;
    store.users = store.users.filter((user) => user.id !== id);
    revokeSessionsOf(id);
    record("delete", username);
  },
  async resetPassword(id, password) {
    patchUser(id, { password });
    revokeSessionsOf(id);
    record("reset", findUser(id)!.username, "success", "Administrator reset password and revoked sessions.");
  },
};

const ownSession: Omit<typeof iamApi, keyof typeof accounts> = {
  async login(username, password): Promise<IAMLoginResponse> {
    const user = store.users.find(
      (entry) => entry.username === username && entry.password === password && entry.status === "active",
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
      user: toDto({ ...user, lastLoginAt }),
    };
  },
  async me() {
    const user = findUser(store.currentUserId);
    if (!user) throw new ApiError(401, "not signed in");
    return { user: toDto(user) };
  },
  async logout() {
    if (store.currentUserId) record("logout", currentUsername());
    store.currentUserId = null;
    store.currentSessionId = null;
  },
  async sessions(userId) {
    return store.sessions
      .filter((session) => session.userId === userId)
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
    record("password", user.username);
  },
};

export function installMockIam() {
  setIamClient({ ...ownSession, ...accounts });
}

export const iamDemoAccounts: DemoAccount[] = [
  { badge: "ADMIN", username: "admin", password: "astribot", role: "admin" },
  { badge: "USER", username: "user", password: "123", role: "viewer" },
];
