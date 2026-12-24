import {
  AUTH_TOKEN_KEY,
  clearAuthSession,
  currentLanguage,
  storeAuthSession,
  UNAUTHORIZED_EVENT,
} from "../../api.js";
import { stripWebBase, withWebBase } from "../lib/webBase.js";
import { bilingual } from "../i18n.js";
import { openAccountChannel, type AccountMessage } from "./accountChannel.js";

const sessionPath = "/api/iam/session";
const logoutPath = "/api/iam/logout";
const requestTimeoutMs = 5000;

interface PortalSession {
  token?: string;
  role?: string;
  user?: { username?: string };
}

export interface PortalHost {
  location: {
    pathname: string;
    search: string;
    hash?: string;
    replace(url: string): void;
    reload(): void;
  };
  fetch(input: string, init: RequestInit): Promise<Response>;
  onUnauthorized(
    listener: (event: { stopImmediatePropagation(): void }) => void,
  ): void;
  cover(message: string): void;
  onPageShow(callback: (persisted: boolean) => void): void;
  onBroadcast(callback: (message: AccountMessage) => void): void;
  broadcastLogout(): void;
}

// What the console renders from. The server session alone decides: a timeout,
// a 5xx or a truncated body is reported as an error the page can retry, never
// as a reason to trust a token left over in sessionStorage.
export type PortalAuthState =
  | { status: "loading" }
  | { status: "authenticated"; role: "admin" | "user"; userName: string }
  | { status: "unauthenticated" }
  | { status: "error"; reason: string };

export type PortalView =
  | { kind: "pending" }
  | { kind: "error"; reason: string }
  | { kind: "console" }
  | { kind: "admin" }
  | { kind: "home" };

export function addressPath(location: {
  pathname: string;
  search: string;
  hash?: string;
}): string {
  return `${location.pathname}${location.search}${location.hash ?? ""}`;
}

export function portalPath(path: string): string {
  return withWebBase(`/login?next=${encodeURIComponent(path)}`);
}

function isAdminPathname(pathname: string): boolean {
  const path = stripWebBase(pathname);
  return path === "/admin" || path.startsWith("/admin/");
}

export function resolvePortalView(
  state: PortalAuthState,
  pathname: string,
): PortalView {
  if (state.status === "error") return { kind: "error", reason: state.reason };
  if (state.status !== "authenticated") return { kind: "pending" };
  if (!isAdminPathname(pathname)) return { kind: "console" };
  return state.role === "admin" ? { kind: "admin" } : { kind: "home" };
}

export function portalHomeRedirect(view: PortalView): string | undefined {
  return view.kind === "home" ? withWebBase("/") : undefined;
}

export function persistNativeSession(
  token: string,
  role: string | undefined,
  username: string,
): void {
  const admin = role === "admin";
  clearAuthSession();
  storeAuthSession(token, admin ? "admin" : "user");
  sessionStorage.setItem(admin ? "rlark-admin-auth" : "rlark-user-auth", "1");
  sessionStorage.setItem(
    admin ? "rlark-admin-user-name" : "rlark-user-name",
    username,
  );
}

function leaveMessage(destination: "portal" | "console" | "sign-out"): string {
  const t = bilingual(currentLanguage() === "zh");
  if (destination === "sign-out") return t("正在退出登录…", "Signing out…");
  if (destination === "console") return t("正在前往控制台…", "Opening the console…");
  return t("正在前往登录页…", "Redirecting to sign in…");
}

async function fetchPortalSession(host: PortalHost): Promise<PortalAuthState> {
  let response: Response;
  try {
    response = await host.fetch(withWebBase(sessionPath), {
      credentials: "same-origin",
      cache: "no-store",
      headers: { Accept: "application/json" },
      signal: AbortSignal.timeout(requestTimeoutMs),
    });
  } catch {
    return { status: "error", reason: "unreachable" };
  }

  if (response.status === 401) {
    clearAuthSession();
    return { status: "unauthenticated" };
  }
  if (!response.ok) return { status: "error", reason: `http_${response.status}` };

  let session: PortalSession;
  try {
    session = (await response.json()) as PortalSession;
  } catch {
    return { status: "error", reason: "incomplete" };
  }
  const { token, role, user } = session;
  if (!token || !user?.username) return { status: "error", reason: "incomplete" };
  persistNativeSession(token, role, user.username);
  return {
    status: "authenticated",
    role: role === "admin" ? "admin" : "user",
    userName: user.username,
  };
}

async function requestLogout(host: PortalHost): Promise<void> {
  const token = sessionStorage.getItem(AUTH_TOKEN_KEY);
  await host.fetch(withWebBase(logoutPath), {
    method: "POST",
    credentials: "same-origin",
    cache: "no-store",
    headers: token ? { Authorization: `Bearer ${token}` } : {},
    signal: AbortSignal.timeout(requestTimeoutMs),
  });
}

const platformEntries = ["/", "/overview", "/overview/"];

export function createIamPortal(host: PortalHost) {
  let leaving = false;

  function beginDeparture(message: string): boolean {
    if (leaving) return false;
    leaving = true;
    host.cover(message);
    return true;
  }

  function leave(path: string): void {
    if (!beginDeparture(leaveMessage("portal"))) return;
    clearAuthSession();
    host.location.replace(portalPath(path));
  }

  async function refresh(): Promise<PortalAuthState> {
    if (leaving) return { status: "unauthenticated" };
    const state = await fetchPortalSession(host);
    if (leaving) return state;
    if (state.status === "unauthenticated") {
      leave(addressPath(host.location));
      return state;
    }
    const atPlatformEntry = platformEntries.includes(
      stripWebBase(host.location.pathname),
    );
    if (state.status === "authenticated" && state.role === "admin" && atPlatformEntry) {
      beginDeparture(leaveMessage("console"));
      host.location.replace(withWebBase("/admin"));
      return { status: "loading" };
    }
    return state;
  }

  async function signOut(path: string): Promise<void> {
    if (!beginDeparture(leaveMessage("sign-out"))) return;
    // The browser's session ends here even when IAM cannot confirm the logout.
    await requestLogout(host).catch(() => undefined);
    clearAuthSession();
    host.broadcastLogout();
    host.location.replace(portalPath(path));
  }

  function enter(): Promise<PortalAuthState> {
    host.onUnauthorized((event) => {
      event.stopImmediatePropagation();
      leave(addressPath(host.location));
    });
    host.onPageShow((persisted) => {
      if (persisted) void refresh();
    });
    host.onBroadcast((message) => {
      if (message === "logout") leave(addressPath(host.location));
      // Another account may have signed in: a reload drops the token and the data this page holds of the one before.
      else if (beginDeparture(leaveMessage("console"))) host.location.reload();
    });
    return refresh();
  }

  return { signOut, returnToPortal: leave, enter, retry: refresh };
}

function coverPage(message: string): void {
  let cover = document.getElementById("iam-portal-leaving");
  if (!cover) {
    cover = document.createElement("div");
    cover.id = "iam-portal-leaving";
    cover.setAttribute("role", "status");
    Object.assign(cover.style, {
      position: "fixed",
      inset: "0",
      zIndex: "2147483647",
      display: "grid",
      placeItems: "center",
      background: "#f6f4fc",
      color: "#403773",
      font: "500 15px/1.5 system-ui, sans-serif",
      pointerEvents: "auto",
    });
    document.body.append(cover);
  }
  cover.textContent = message;
}

function browserHost(): PortalHost {
  const channel = openAccountChannel();
  return {
    location: window.location,
    fetch: (input, init) => fetch(input, init),
    onUnauthorized: (listener) =>
      window.addEventListener(UNAUTHORIZED_EVENT, listener, true),
    cover: coverPage,
    onPageShow: (callback) =>
      window.addEventListener("pageshow", (event) => callback(event.persisted)),
    onBroadcast: (callback) => {
      channel.onmessage = (event) => callback(event.data);
    },
    broadcastLogout: () => channel.postMessage("logout"),
  };
}

// A built console that talks to a backend is only ever served behind Astribot IAM
// (astribot/release/rlark-ui.nginx.conf gates every page and refuses native login), so
// it never offers RLark's own sign-in; only the dev server and the mock backend keep it.
// Decided from the build itself, not a flag that could be forgotten. Node (the tests)
// has no import.meta.env; Vite inlines PROD.
const portalBuild =
  import.meta.env !== undefined &&
  import.meta.env.PROD &&
  import.meta.env.VITE_DATA_MODE !== "mock";
const portal = portalBuild ? createIamPortal(browserHost()) : undefined;

export function iamPortalEnabled(): boolean {
  return portalBuild;
}

export async function enterIamPortal(): Promise<PortalAuthState | undefined> {
  return portal?.enter();
}

export async function retryIamSession(): Promise<PortalAuthState | undefined> {
  return portal?.retry();
}

export async function signOutOfConsole(path: string): Promise<void> {
  await portal?.signOut(path);
}

export async function returnToPortal(path: string): Promise<void> {
  portal?.returnToPortal(path);
}
