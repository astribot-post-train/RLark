import { clearAuthSession } from "../../api.js";
import { bilingual } from "../i18n.js";
import { openAccountChannel } from "../iam/accountChannel.js";
import { withWebBase } from "../lib/webBase.js";
import { landingPath, readNext, servedBase } from "./address.js";

const zh = navigator.language.toLowerCase().startsWith("zh");
const t = bilingual(zh);
const base = servedBase(window.location.pathname);

function element<T extends HTMLElement>(id: string): T {
  return document.getElementById(id) as T;
}

const usernameInput = element<HTMLInputElement>("username");
const passwordInput = element<HTMLInputElement>("password");
const passwordToggle = element("toggle");
const error = element("error");
const submitButton = element<HTMLButtonElement>("submit-button");
const submitLabel = element("submit-label");

function writeLabels() {
  if (!zh) {
    document.documentElement.lang = "en";
    document.title = "Sign in · AstriGuard";
    element("hero-title").innerHTML = "Physical Fleet<br />Control Plane";
    element("hero-desc").textContent =
      "SN-bound identity, clock synchronization, declarative drivers, and stepped self-healing.";
  }
  element("title").textContent = t("登录 AstriGuard", "Sign in to AstriGuard");
  element("subtitle").textContent = t(
    "使用你的 AstriGuard 账号登录，与 AstriLoop 互通。",
    "Use your AstriGuard account (shared with AstriLoop).",
  );
  element("username-label").textContent = t("用户名", "Username");
  element("password-label").textContent = t("密码", "Password");
}

function updatePasswordToggle() {
  const visible = passwordInput.type === "text";
  passwordToggle.textContent = visible ? t("隐藏", "Hide") : t("显示", "Show");
  passwordToggle.setAttribute(
    "aria-label",
    visible ? t("隐藏密码", "Hide password") : t("显示密码", "Show password"),
  );
}

function showBusy(busy: boolean) {
  submitButton.disabled = busy;
  submitLabel.textContent = busy ? t("登录中…", "Signing in…") : t("登录", "Sign in");
}

function refusalText(status: number): string {
  if (status === 401) return t("账号或密码错误", "Invalid credentials");
  if (status === 403) return t("账号已停用", "Account disabled");
  if (status === 429) return t("尝试过于频繁，请稍后再试", "Too many attempts, try again shortly");
  return failureText();
}

function failureText(): string {
  return t(
    "暂时无法登录，请稍后重试",
    "Sign-in is temporarily unavailable. Try again shortly.",
  );
}

// Whether the browser's cookie is the session just made. Cookies know no port: one that another entry of this host set
// for /rlark/ is sent before the one for /, and would keep the page on the earlier account.
async function browserHolds(token: string): Promise<boolean> {
  const response = await fetch(withWebBase("/api/iam/session", base), {
    credentials: "same-origin",
    cache: "no-store",
  });
  return response.ok && (await response.json()).token === token;
}

// Signs in and returns the account's role, or undefined once the failure is shown.
async function signIn(username: string, password: string): Promise<string | undefined> {
  const response = await fetch(withWebBase("/api/iam/login", base), {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    credentials: "include",
    body: JSON.stringify({ username, password }),
  });
  if (!response.ok) {
    error.textContent = refusalText(response.status);
    return undefined;
  }
  const signedIn: { token: string; role: string } = await response.json();
  if (!(await browserHolds(signedIn.token))) {
    error.textContent = t(
      "浏览器未切换到刚登录的账号，请重试。",
      "The browser did not switch to the account you just signed in with. Try again.",
    );
    return undefined;
  }
  return signedIn.role;
}

// What the console kept in this tab for an earlier account: Fleet's pages and the robot operator's, where this sign-in
// may lead, do not clear it. The other tabs follow the new session (iam/portal.ts).
function forgetPreviousAccount() {
  clearAuthSession();
  const channel = openAccountChannel();
  channel.postMessage("login");
  channel.close();
}

async function submit(event: Event) {
  event.preventDefault();
  if (submitButton.disabled) return;
  error.textContent = "";
  showBusy(true);
  try {
    const role = await signIn(usernameInput.value.trim(), passwordInput.value);
    if (!role) return showBusy(false);
    forgetPreviousAccount();
    window.location.replace(landingPath(readNext(window.location, base), role, base));
  } catch {
    error.textContent = failureText();
    showBusy(false);
  }
}

// Keep the sign-in portal aligned with the console's stored appearance without importing React.
function applyStoredTheme() {
  const dataset = document.documentElement?.dataset;
  if (!dataset) return;
  try {
    const raw = (localStorage.getItem("astriguard-theme") ?? localStorage.getItem("rlark-theme") ?? "").replace(/"/g, "").trim();
    const dark = raw === "dark" || (raw === "system" && window.matchMedia?.("(prefers-color-scheme: dark)").matches);
    dataset.theme = dark ? "dark" : "light";
  } catch {
    dataset.theme = "light";
  }
}

applyStoredTheme();
writeLabels();
updatePasswordToggle();
showBusy(false);
passwordToggle.addEventListener("click", () => {
  passwordInput.type = passwordInput.type === "password" ? "text" : "password";
  updatePasswordToggle();
});
element("form").addEventListener("submit", submit);
