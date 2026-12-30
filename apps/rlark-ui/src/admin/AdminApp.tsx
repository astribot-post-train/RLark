import { useEffect, useMemo, useState, type FormEvent } from "react";
import {
  AlertCircle,
  ArrowRight,
  Eye,
  EyeOff,
} from "lucide-react";
import { type Copy, type Lang, type Theme, copy } from "../i18n";
import { adminNavItems } from "../constants";
import { ApiPage } from "../pages/Api";
import { DomainsPage } from "../pages/Domains";
import { ClusterManagementPage } from "../astribot/pages/ClusterManagement";
import {
  StorageClassesPage,
  StorageClassCreatePage,
  StorageClassFilesPage,
} from "../astribot/pages/Storage";
import { AddonsPage } from "./Addons";
import { UpgradeJobsPage } from "./UpgradeJobs";
import { AdminPage } from "./AdminPage";
import { AstriGuardOverview } from "../astribot/pages/AstriGuardOverview";
import {
  computeFleetHealthPill,
  stationAlertPath,
  type FleetHealthPillData,
} from "../astribot/lib/fleetOverview";
import { PlatformFooter } from "../components/shared";
import {
  ADMIN_SUB_TABS,
  ADMIN_TOP_TABS,
  AstriGuardHeader,
  AstriGuardSubTabs,
  resolveAdminGroup,
  resolveAdminSubTabId,
  resolveAstriLoopHref,
} from "../astribot/components/AstriGuardShell";
import { useAstriGuardTheme } from "../astribot/lib/theme";
import { formatPageTitle } from "../astribot/consoleBrand";
import { useBackendMode, usePersistentState } from "../hooks";
import { SSHKeysPage } from "../pages/SSHKeys";
import { ImageRegistriesPage } from "../pages/ImageRegistries";
import { AstribotAdminPages } from "../astribot/AdminPages";
import { SystemConfigPage } from "../pages/SystemConfig";
import { JobsPage } from "../pages/Jobs";
import { parseAdminRoute } from "../utils/route";
import astribotLoginHero from "../astribot/iam/assets/astribot-login-hero.jpg";
import { publicEdition, withWebBase } from "../astribot/lib/webBase";
import {
  clearAuthSession,
  hasAuthSession,
  storeAuthSession,
  UNAUTHORIZED_EVENT,
} from "../api";
import { authApi, nodesApi } from "../backend";
import { PortalDeparture } from "../astribot/iam/PortalScreens";
import type { PortalGate } from "../astribot/iam/usePortalGate";
import { signOutOfOpenIamPage } from "../astribot/iam/useStandaloneSignIn";
import { RemovalProgressShell } from "../astribot/components/RemovalProgress";

export function AdminLogin({
  lang,
  theme,
  onLogin,
}: {
  copy: Copy;
  lang: Lang;
  onLangChange: (l: Lang) => void;
  theme: Theme;
  onThemeChange: (t: Theme) => void;
  onLogin: (username: string) => void;
}) {
  const zh = lang === "zh";
  const [username, setUsername] = useState("admin");
  const [password, setPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);

  useEffect(() => {
    if (!error) return;
    const timer = window.setTimeout(() => setError(""), 4000);
    return () => window.clearTimeout(timer);
  }, [error]);

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!username.trim() || !password.trim()) {
      setError(zh ? "请输入账号和密码" : "Please enter username and password");
      return;
    }
    setLoading(true);
    setError("");
    authApi
      .login(username.trim(), password)
      .then((result) => {
        if (!result.token || result.role !== "admin") {
          throw new Error(
            zh ? "该账号没有管理员权限" : "Administrator access required",
          );
        }
        storeAuthSession(result.token, result.role);
        sessionStorage.setItem("rlark-admin-auth", "1");
        sessionStorage.setItem("rlark-admin-user-name", username.trim());
        onLogin(username.trim());
      })
      .catch((err) => {
        setError(
          err.status === 401
            ? zh
              ? "账号或密码错误"
              : "Invalid credentials"
            : err.message,
        );
        setLoading(false);
      });
  };

  return (
    <div className={"admin-login-page theme-" + theme}>
      <div className="admin-login-body">
        <div className="admin-login-panel">
          <div className="admin-login-shell">
            <div
              className="admin-login-hero"
              style={{ backgroundImage: `url(${astribotLoginHero})` }}
            >
              <div className="admin-login-hero-copy">
                <img
                  src="/astriguard-wordmark.svg"
                  alt="AstriGuard"
                  className="admin-login-hero-logo brand-logo-light"
                />
                <img
                  src="/astriguard-wordmark-dark.svg"
                  alt="AstriGuard"
                  className="admin-login-hero-logo brand-logo-dark"
                />
                <h1>
                  {zh ? (
                    <>
                      物理机器人
                      <br />
                      集群控制面
                    </>
                  ) : (
                    <>
                      Physical Fleet
                      <br />
                      Control Plane
                    </>
                  )}
                </h1>
                <p>
                  {zh
                    ? "SN 绑定、集群时钟同步、声明式驱动与阶梯式自愈。"
                    : "SN-bound identity, clock synchronization, declarative drivers, and stepped self-healing."}
                </p>
              </div>
              <div className="admin-login-hero-tags">
                <span>AstriGuard</span>
                <span>{zh ? "AstriLoop 互通" : "AstriLoop Linked"}</span>
              </div>
            </div>
            <form
              className="admin-login-card admin-login-card-management"
              onSubmit={handleSubmit}
            >
              <div className="user-login-heading">
                <div className="admin-login-heading-row">
                  <h2>{zh ? "管理后台登录" : "Admin Login"}</h2>
                  <span className="admin-login-badge">ADMIN</span>
                </div>
                <p className="muted">
                  {zh
                    ? "请输入管理员账号和密码"
                    : "Enter your admin credentials"}
                </p>
              </div>
              <div className="admin-login-field">
                <label>{zh ? "账号" : "Username"}</label>
                <input
                  type="text"
                  value={username}
                  onChange={(e) => {
                    setUsername(e.target.value);
                    setError("");
                  }}
                  placeholder="admin"
                  autoComplete="username"
                />
              </div>
              <div className="admin-login-field">
                <label>{zh ? "密码" : "Password"}</label>
                <div className="admin-login-password">
                  <input
                    type={showPassword ? "text" : "password"}
                    value={password}
                    onChange={(e) => {
                      setPassword(e.target.value);
                      setError("");
                    }}
                    placeholder={zh ? "请输入密码" : "Enter password"}
                    autoComplete="current-password"
                  />
                  <button
                    type="button"
                    className="admin-login-password-toggle"
                    aria-label={
                      showPassword
                        ? zh
                          ? "隐藏密码"
                          : "Hide password"
                        : zh
                          ? "显示密码"
                          : "Show password"
                    }
                    aria-pressed={showPassword}
                    onClick={() => setShowPassword((visible) => !visible)}
                  >
                    {showPassword ? <EyeOff size={18} /> : <Eye size={18} />}
                  </button>
                </div>
              </div>
              {error && (
                <div
                  className="login-inline-error"
                  role="alert"
                  aria-live="assertive"
                >
                  <AlertCircle size={14} />
                  <span>{error}</span>
                </div>
              )}
              <button
                type="submit"
                className="primary-button admin-login-btn"
                disabled={loading}
              >
                <span>
                  {loading
                    ? zh
                      ? "登录中…"
                      : "Signing in…"
                    : zh
                      ? "登录"
                      : "Sign In"}
                </span>
                {!loading && <ArrowRight size={16} />}
              </button>
              <a className="admin-login-back" href={withWebBase("/")}>
                <ArrowRight size={13} />
                {zh ? "返回前台" : "Back to Console"}
              </a>
              <div className="admin-login-foot">
                <span>Astribot</span>
                <span>Powered by RLark Open Source</span>
              </div>
            </form>
          </div>
        </div>
      </div>
    </div>
  );
}

export function AdminApp({ portal }: { portal?: PortalGate }) {
  const [lang, setLang] = usePersistentState<Lang>("rlark-language", "zh");
  const {
    preference: themePreference,
    resolved: theme,
    setPreference: setThemePreference,
  } = useAstriGuardTheme();
  // Behind the portal the server session has already decided the role, and a
  // native admin form is never an option: no session means leave for /login.
  const [loggedIn, setLoggedIn] = useState(
    () =>
      portal?.admin ??
      (import.meta.env.DEV ||
        (typeof sessionStorage !== "undefined" && hasAuthSession("admin"))),
  );
  const [standaloneUserName, setUserName] = useState(
    () => sessionStorage.getItem("rlark-admin-user-name") || "admin",
  );
  const userName = portal?.userName ?? standaloneUserName;
  const { isMockMode } = useBackendMode();
  const [storageRefreshKey, setStorageRefreshKey] = useState(0);
  const initialRoute = parseAdminRoute();
  const [adminPage, setAdminPage] = useState(initialRoute.page);
  const [adminSub, setAdminSub] = useState(initialRoute.sub);
  const [fleetHealth, setFleetHealth] = useState<FleetHealthPillData | null>(null);
  const c = copy[lang];
  const zh = lang === "zh";

  const adminPageTitle = useMemo(() => {
    const item = adminNavItems
      .flatMap((navItem) => [navItem, ...(navItem.children ?? [])])
      .find((navItem) => navItem.id === adminPage);
    return item ? (zh ? item.zh : item.en) : "";
  }, [adminPage, zh]);

  useEffect(() => {
    document.title = formatPageTitle(adminPageTitle, { isAdmin: true, lang });
    const favicon = document.querySelector<HTMLLinkElement>("#app-favicon");
    if (favicon) favicon.href = withWebBase("/astriguard-favicon.svg");
  }, [adminPageTitle, lang]);

  const navigate = (id: string, sub?: string) => {
    setAdminPage(id);
    setAdminSub(sub ?? "");
    let path = id === "dashboard" && !sub ? "/admin" : `/admin/${id}`;
    if (sub) path += "/" + encodeURIComponent(sub);
    window.history.pushState({}, "", withWebBase(path));
  };

  const navigatePath = (path: string) => {
    const pathname = path.split("?")[0] || "/admin";
    const route = parseAdminRoute(pathname);
    window.history.pushState({}, "", withWebBase(path));
    window.dispatchEvent(new PopStateEvent("popstate"));
    setAdminPage(route.page);
    setAdminSub(route.sub);
  };

  useEffect(() => {
    if (!loggedIn || publicEdition()) return;
    let active = true;
    const poll = () => {
      nodesApi
        .list()
        .then((nodes) => {
          if (active) setFleetHealth(computeFleetHealthPill(nodes, zh));
        })
        .catch(() => {
          // Keep last known pill state on transient errors.
        });
    };
    if (adminPage !== "dashboard") poll();
    const timer = window.setInterval(poll, 30000);
    return () => {
      active = false;
      window.clearInterval(timer);
    };
  }, [adminPage, loggedIn, zh]);

  useEffect(() => {
    const onPop = () => {
      const route = parseAdminRoute();
      setAdminPage(route.page);
      setAdminSub(route.sub);
    };
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);
  useEffect(() => {
    const onUnauthorized = () => setLoggedIn(false);
    window.addEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
    return () => window.removeEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
  }, []);
  if (!loggedIn) {
    if (portal) return <PortalDeparture zh={zh} />;
    return (
      <AdminLogin
        copy={c}
        lang={lang}
        onLangChange={setLang}
        theme={theme}
        onThemeChange={(next) => setThemePreference(next)}
        onLogin={(name) => {
          setUserName(name);
          setLoggedIn(true);
        }}
      />
    );
  }

  const activeGroup = resolveAdminGroup(adminPage);
  const subTabs = ADMIN_SUB_TABS[activeGroup];

  return (
    <RemovalProgressShell
      className={"app-shell theme-" + theme}
      zh={zh}
      compact={adminPage !== "clusters-nodes"}
    >
      <AstriGuardHeader
        tabs={ADMIN_TOP_TABS}
        activeId={activeGroup}
        lang={lang}
        themePreference={themePreference}
        userName={userName}
        roleLabel={zh ? "平台管理员 · AstriGuard IAM" : "Admin · AstriGuard IAM"}
        isMockMode={isMockMode}
        onHome={() => navigate("dashboard")}
        onSelect={(tab) => navigate(...(tab.target ?? [tab.id]))}
        onLangChange={setLang}
        onThemeChange={setThemePreference}
        onLogout={() => {
          if (portal) return portal.signOut();
          if (signOutOfOpenIamPage()) return;
          clearAuthSession();
          setLoggedIn(false);
        }}
        switchHref={withWebBase("/")}
        switchLabel={zh ? "切换到用户工作台" : "User Console"}
        crossLink={{
          href: resolveAstriLoopHref(),
          label: "AstriLoop",
          title: zh ? "跨平面跳转至 AstriLoop 管理面" : "Open AstriLoop",
        }}
        statusPill={
          !publicEdition() && fleetHealth && fleetHealth.totalRobots > 0
            ? {
                label: fleetHealth.label,
                tone: fleetHealth.tone,
                title: zh
                  ? "查看需关注的场站机器人"
                  : "View robots needing attention",
                onClick: () => navigatePath(stationAlertPath()),
              }
            : undefined
        }
      />
      {subTabs && (
        <AstriGuardSubTabs
          tabs={subTabs}
          activeId={resolveAdminSubTabId(adminPage, adminSub)}
          lang={lang}
          onSelect={(tab) => navigate(...(tab.target ?? [tab.id]))}
        />
      )}
      <main className="main-area">
        {adminPage === "dashboard" && (
          <AstriGuardOverview
            copy={c}
            onNavigate={navigate}
            onNavigatePath={navigatePath}
            onHealthUpdate={setFleetHealth}
          />
        )}
        {adminPage === "clusters-nodes" && (
          <AdminPage
            copy={c}
            selectedNode={adminSub}
            onNavigate={(sub?: string) => navigate("clusters-nodes", sub)}
          />
        )}
        {adminPage === "clusters-list" && (
          <ClusterManagementPage
            copy={c}
            selectedClusterID={adminSub}
            onSelectCluster={(id?: string) => navigate("clusters-list", id)}
            onSelectNode={(name: string) => navigate("clusters-nodes", name)}
            adminMode
          />
        )}
        {adminPage === "jobs" && (
          <JobsPage
            copy={c}
            isMockMode={isMockMode}
            selectedName={adminSub}
            onSelect={(name?: string) => navigate("jobs", name)}
            adminMode
          />
        )}
        {adminPage === "domains" && (
          <DomainsPage
            copy={c}
            selectedName={adminSub}
            onSelect={(name?: string) => navigate("domains", name)}
          />
        )}
        {adminPage === "api" && <ApiPage copy={c} />}
        {adminPage === "addons" && <AddonsPage lang={lang} />}
        {adminPage === "upgrades" && (
          <UpgradeJobsPage
            lang={lang}
            copy={c}
            selectedJob={adminSub || undefined}
            onSelectJob={(name?: string) => navigate("upgrades", name)}
          />
        )}
        {adminPage === "config" && <SystemConfigPage copy={c} />}
        {adminPage === "storageClass" && adminSub === "create" && (
          <StorageClassCreatePage
            copy={c}
            onCreated={() => setStorageRefreshKey((key) => key + 1)}
            onBack={() => navigate("storageClass")}
          />
        )}
        {adminPage === "storageClass" && adminSub !== "create" && (
          <StorageClassesPage
            copy={c}
            selectedName={adminSub}
            onSelect={(name?: string) => navigate("storageClass", name)}
            onCreate={() => navigate("storageClass", "create")}
            onBrowseFiles={(storageClass) => navigate("files", storageClass)}
            refreshKey={storageRefreshKey}
          />
        )}
        {adminPage === "files" && (
          <StorageClassFilesPage
            copy={c}
            sub={adminSub}
            onBack={() => navigate("storageClass")}
          />
        )}
        {adminPage === "image-registries" && (
          <ImageRegistriesPage
            copy={c}
            selectedID={adminSub || undefined}
            onSelect={(id?: string) => navigate("image-registries", id ?? "")}
          />
        )}
        <AstribotAdminPages page={adminPage} sub={adminSub} copy={c} lang={lang} navigate={navigate} />
        {adminPage === "ssh-keys" && (
          <SSHKeysPage copy={c} userName={userName} />
        )}
        <PlatformFooter lang={lang} />
      </main>
    </RemovalProgressShell>
  );
}
