import type { AuditEvent, IAMUser } from "./api.js";

export interface MockIAMUser extends IAMUser {
  password: string;
}

export interface MockIAMSession {
  id: string;
  userId: string;
  createdAt: string;
  revokedAt: string | null;
  ip: string;
}

const hoursAgo = (hours: number) =>
  new Date(Date.now() - hours * 60 * 60 * 1000).toISOString();

export const initialUsers: MockIAMUser[] = [
  {
    id: "u_admin",
    username: "admin",
    displayName: "Administrator",
    role: "admin",
    disabled: false,
    createdAt: hoursAgo(24 * 60),
    updatedAt: hoursAgo(24 * 60),
    lastLoginAt: hoursAgo(2),
    password: "astribot",
  },
  {
    id: "u_user",
    username: "user",
    displayName: "Operator",
    role: "operator",
    disabled: false,
    createdAt: hoursAgo(24 * 60),
    updatedAt: hoursAgo(24 * 60),
    lastLoginAt: hoursAgo(3),
    password: "123",
  },
  {
    id: "u_lin",
    username: "lin.ops",
    displayName: "Lin",
    role: "operator",
    disabled: false,
    createdAt: hoursAgo(24 * 20),
    updatedAt: hoursAgo(24 * 20),
    lastLoginAt: hoursAgo(26),
    password: "mock-only-ops",
  },
  {
    id: "u_mira",
    username: "mira.view",
    displayName: "Mira",
    role: "viewer",
    disabled: false,
    createdAt: hoursAgo(24 * 10),
    updatedAt: hoursAgo(24 * 10),
    lastLoginAt: null,
    password: "mock-only-view",
  },
  {
    id: "u_old",
    username: "old.ops",
    displayName: "Former operator",
    role: "operator",
    disabled: true,
    createdAt: hoursAgo(24 * 30),
    updatedAt: hoursAgo(24 * 30),
    lastLoginAt: null,
    password: "mock-only-old",
  },
];

export const initialSessions: MockIAMSession[] = [
  {
    id: "session-admin-1",
    userId: "u_admin",
    createdAt: hoursAgo(2),
    revokedAt: null,
    ip: "192.0.2.10",
  },
  {
    id: "session-user-1",
    userId: "u_user",
    createdAt: hoursAgo(3),
    revokedAt: null,
    ip: "192.0.2.32",
  },
  {
    id: "session-lin-1",
    userId: "u_lin",
    createdAt: hoursAgo(26),
    revokedAt: null,
    ip: "192.0.2.51",
  },
];

export const initialAuditEvents: AuditEvent[] = [
  {
    id: "evt-1",
    time: hoursAgo(1),
    actor: "user",
    action: "login",
    target: "user",
    result: "failure",
    ip: "192.0.2.32",
    detail: "Invalid credentials or disabled account.",
  },
  {
    id: "evt-2",
    time: hoursAgo(2),
    actor: "admin",
    action: "login",
    target: "admin",
    result: "success",
    ip: "192.0.2.10",
    detail: "Sign-in completed.",
  },
  {
    id: "evt-3",
    time: hoursAgo(3),
    actor: "user",
    action: "login",
    target: "user",
    result: "success",
    ip: "192.0.2.32",
    detail: "Sign-in completed.",
  },
  {
    id: "evt-4",
    time: hoursAgo(20),
    actor: "admin",
    action: "user-disable",
    target: "old.ops",
    result: "success",
    ip: "192.0.2.10",
    detail: "User account disabled.",
  },
  {
    id: "evt-5",
    time: hoursAgo(24 * 10),
    actor: "admin",
    action: "user-create",
    target: "mira.view",
    result: "success",
    ip: "192.0.2.10",
    detail: "Viewer account created.",
  },
];
