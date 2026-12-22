import { withWebBase } from "../lib/webBase.js";

export type IAMRole = "admin" | "operator" | "viewer" | "robot-operator";
export type IAMStatus = "active" | "disabled";
export type AuditResult = "success" | "failure";

export interface IAMUser {
  id: string;
  username: string;
  displayName: string;
  role: IAMRole;
  status: IAMStatus;
  createdAt: string;
  lastLoginAt: string | null;
}

export interface IAMSession {
  id: string;
  userId: string;
  createdAt: string;
  revokedAt: string | null;
}

export interface AuditEvent {
  id: string;
  time: string;
  actor: string;
  action: string;
  target: string;
  result: AuditResult;
  ip: string;
  detail: string;
}

export interface DemoAccount {
  badge: string;
  username: string;
  password: string;
  role: IAMRole;
}

export interface IAMUserDto {
  id: string;
  username: string;
  displayName: string;
  role: IAMRole;
  disabled: boolean;
  createdAt: string;
  updatedAt: string;
  lastLoginAt: string | null;
}

export interface IAMSessionDto {
  id: string;
  createdAt: string;
  lastSeenAt: string;
  expiresAt: string;
  userAgent: string;
  ip: string;
  current: boolean;
  revokedAt: string | null;
}

export type IAMSessionView = IAMSession &
  Partial<
    Pick<
      IAMSessionDto,
      "lastSeenAt" | "expiresAt" | "userAgent" | "ip" | "current"
    >
  >;

export interface IAMAuditEventDto {
  id: number;
  time: string;
  actor: string;
  actorId?: string;
  action: string;
  target: string;
  result: "success" | "failure" | "denied";
  ip: string;
  detail?: Record<string, unknown>;
}

export interface IAMLoginResponse {
  ok: boolean;
  token: string;
  role: IAMRole;
  expiresAt: string;
  user: IAMUserDto;
}

export interface IAMMeResponse {
  user: IAMUserDto;
}

export interface IAMUsersResponse {
  users: IAMUserDto[];
  stationOperatorEnabled?: boolean;
}

export interface IAMSessionsResponse {
  sessions: IAMSessionDto[];
}

export interface IAMAuditResponse {
  events: IAMAuditEventDto[];
}

export class IAMApiError extends Error {
  constructor(
    public status: number,
    message: string,
  ) {
    super(message);
    this.name = "IAMApiError";
  }
}

export const tokenKey = "rlark-auth-token";

async function request<T>(
  path: string,
  init: { method?: string; body?: object } = {},
): Promise<T> {
  // Admin read endpoints also require a bearer token in the IAM server.
  const token = sessionStorage.getItem(tokenKey);
  const response = await fetch(withWebBase(path), {
    method: init.method ?? "GET",
    headers: {
      ...(token ? { Authorization: `Bearer ${token}` } : {}),
      ...(init.body ? { "Content-Type": "application/json" } : {}),
    },
    body: init.body && JSON.stringify(init.body),
    credentials: "include",
  });
  if (!response.ok) {
    let message = `HTTP ${response.status}`;
    try {
      const errorBody = (await response.json()) as {
        message?: unknown;
        error?: unknown;
      };
      if (typeof errorBody.message === "string") message = errorBody.message;
      else if (typeof errorBody.error === "string") message = errorBody.error;
    } catch {
      // Keep the status message when the error response has no JSON body.
    }
    throw new IAMApiError(response.status, message);
  }
  if (response.status === 204) return undefined as T;
  return response.json() as Promise<T>;
}

export function userFromDto(dto: IAMUserDto): IAMUser {
  return {
    id: dto.id,
    username: dto.username,
    displayName: dto.displayName,
    role: dto.role,
    status: dto.disabled ? "disabled" : "active",
    createdAt: dto.createdAt,
    lastLoginAt: dto.lastLoginAt,
  };
}

const auditActionMap: Record<string, string> = {
  "user-create": "create",
  "user-update": "edit",
  "user-disable": "disable",
  "user-enable": "enable",
  "user-delete": "delete",
  "password-reset": "reset",
  "password-change": "password",
  "revoke-sessions": "revokeSessions",
};

function eventFromDto(dto: IAMAuditEventDto): AuditEvent {
  return {
    id: String(dto.id),
    time: dto.time,
    actor: dto.actor,
    action: auditActionMap[dto.action] ?? dto.action,
    target: dto.target,
    result: dto.result === "success" ? "success" : "failure",
    ip: dto.ip,
    detail: dto.detail ? JSON.stringify(dto.detail) : "",
  };
}

export const iamApi = {
  login(username: string, password: string) {
    return request<IAMLoginResponse>("/api/iam/login", {
      method: "POST",
      body: { username, password },
    });
  },
  me() {
    return request<IAMMeResponse>("/api/iam/me");
  },
  logout() {
    return request<void>("/api/iam/logout", { method: "POST" });
  },
  async sessions(userId: string): Promise<IAMSessionView[]> {
    const response = await request<IAMSessionsResponse>("/api/iam/sessions");
    return response.sessions.map((dto) => ({ ...dto, userId }));
  },
  revokeOtherSessions() {
    return request<void>("/api/iam/sessions/revoke-others", { method: "POST" });
  },
  async userDirectory() {
    const response = await request<IAMUsersResponse>("/api/iam/users");
    return {
      users: response.users.map(userFromDto),
      stationOperatorEnabled: response.stationOperatorEnabled ?? false,
    };
  },
  createUser(input: {
    username: string;
    displayName: string;
    role: IAMRole;
    password: string;
  }) {
    return request<void>("/api/iam/users", { method: "POST", body: input });
  },
  updateUser(
    id: string,
    input: { displayName: string; role: IAMRole; disabled?: boolean },
  ) {
    return request<void>(`/api/iam/users/${encodeURIComponent(id)}`, {
      method: "PUT",
      body: input,
    });
  },
  removeUser(id: string) {
    return request<void>(`/api/iam/users/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  },
  resetPassword(id: string, newPassword: string) {
    return request<void>(
      `/api/iam/users/${encodeURIComponent(id)}/reset-password`,
      { method: "POST", body: { newPassword } },
    );
  },
  async audit() {
    // The most the server gives at once.
    const response = await request<IAMAuditResponse>("/api/iam/audit?limit=500");
    return response.events.map(eventFromDto);
  },
  changePassword(input: { currentPassword: string; newPassword: string }) {
    return request<void>("/api/iam/password", { method: "POST", body: input });
  },
};

export const iamMockMode =
  import.meta.env !== undefined && import.meta.env.VITE_DATA_MODE === "mock";

let mockClientPromise: Promise<typeof iamApi> | undefined;
const loadMockApi = () =>
  (mockClientPromise ??= import("./mockAdapter.js").then((m) =>
    m.createMockIamApi(),
  ));

export const iamClient: typeof iamApi = iamMockMode
  ? {
      login: (...args) => loadMockApi().then((c) => c.login(...args)),
      me: () => loadMockApi().then((c) => c.me()),
      logout: () => loadMockApi().then((c) => c.logout()),
      sessions: (...args) => loadMockApi().then((c) => c.sessions(...args)),
      revokeOtherSessions: () => loadMockApi().then((c) => c.revokeOtherSessions()),
      userDirectory: () => loadMockApi().then((c) => c.userDirectory()),
      createUser: (...args) => loadMockApi().then((c) => c.createUser(...args)),
      updateUser: (...args) => loadMockApi().then((c) => c.updateUser(...args)),
      removeUser: (...args) => loadMockApi().then((c) => c.removeUser(...args)),
      resetPassword: (...args) => loadMockApi().then((c) => c.resetPassword(...args)),
      audit: () => loadMockApi().then((c) => c.audit()),
      changePassword: (...args) => loadMockApi().then((c) => c.changePassword(...args)),
    }
  : iamApi;

export async function loadDemoAccounts(): Promise<DemoAccount[]> {
  if (!iamMockMode) return [];
  return (await import("./mockAdapter.js")).iamDemoAccounts;
}
