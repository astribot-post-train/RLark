import { useEffect, useMemo, useState } from "react";
import { Check } from "lucide-react";
import type { Job } from "./data";
import { copy, type Lang } from "./i18n";
import type { Page } from "./types";
import { hasTerminalSession, parseRoute, useIsAdminPath } from "./utils/route";
import { withWebBase } from "./astribot/lib/webBase";
import { formatPageTitle } from "./astribot/consoleBrand";
import { useAstriGuardTheme } from "./astribot/lib/theme";
import { AstriGuardHeader, USER_TOP_TABS } from "./astribot/components/AstriGuardShell";
import { PlatformFooter } from "./components/shared";
import { TerminalPage } from "./components/terminal";
import { Overview } from "./pages/Overview";
import { ClustersPage } from "./pages/Clusters";
import { ClusterManagementPage } from "./astribot/pages/ClusterManagement";
import { JobsPage } from "./pages/Jobs";
import { WorkflowsPage } from "./pages/Workflows";
import {
  StorageClassesPage,
  StorageClassCreatePage,
  StorageClassFilesPage,
} from "./astribot/pages/Storage";
import { CreateJobModal } from "./pages/CreateJob";
import { UserLogin } from "./pages/Login";
import { SSHKeysPage } from "./pages/SSHKeys";
import { AdminApp } from "./admin/AdminApp";
import { useBackendMode, usePersistentState } from "./hooks";
import { clearAuthSession, hasAuthSession, UNAUTHORIZED_EVENT } from "./api";
import type { PortalAuthState } from "./astribot/iam/portal";
import { usePortalGate } from "./astribot/iam/usePortalGate";

type NavigateOptions = {
  replace?: boolean;
  query?: Record<string, string | undefined>;
};

type AppProps = { iamState?: PortalAuthState };

export default function App({ iamState }: AppProps = {}) {
  const isAdmin = useIsAdminPath();
  const isTerminal = window.location.pathname === "/terminal";
  const [{ page, sub }, setRoute] = useState(parseRoute);
  const [createOpen, setCreateOpen] = useState(false);
  const [storageCreateOpen, setStorageCreateOpen] = useState(() => {
    const route = parseRoute();
    return route.page === "storageClass" && route.sub === "create";
  });
  const [storageRefreshKey, setStorageRefreshKey] = useState(0);
  const [cloneJob, setCloneJob] = useState<Job | null>(null);
  const [editJob, setEditJob] = useState<Job | null>(null);
  const [restartAfterEdit, setRestartAfterEdit] = useState(false);
  const [jobSubmitNotice, setJobSubmitNotice] = useState("");
  const [lang, setLang] = usePersistentState<Lang>("rlark-language", "zh");
  const {
    preference: themePreference,
    resolved: theme,
    setPreference: setThemePreference,
  } = useAstriGuardTheme();
  const [userLoggedIn, setUserLoggedIn] = useState(
    () =>
      import.meta.env.DEV ||
      (typeof sessionStorage !== "undefined" && hasAuthSession()),
  );
  const terminalLoggedIn =
    import.meta.env.DEV ||
    (typeof sessionStorage !== "undefined" &&
      hasTerminalSession(sessionStorage));
  const [standaloneUserName, setUserName] = useState(
    () => sessionStorage.getItem("rlark-user-name") || "user",
  );
  const portal = usePortalGate(iamState, lang === "zh");
  const userName = portal?.userName ?? standaloneUserName;
  const { isMockMode } = useBackendMode();
  const c = copy[lang];
  const pageTitle = useMemo(() => c.nav[page], [c, page]);

  useEffect(() => {
    document.title = formatPageTitle(pageTitle, { isAdmin, isTerminal, lang });
    const favicon = document.querySelector<HTMLLinkElement>("#app-favicon");
    if (favicon) {
      favicon.href = withWebBase("/astriguard-favicon.svg");
    }
  }, [isAdmin, isTerminal, lang, pageTitle]);

  const navigate = (
    next: Page,
    name?: string,
    options: NavigateOptions = {},
  ) => {
    const sub = name ?? "";
    const encodedSub = name ? encodeURIComponent(name) : "";
    setRoute({ page: next, sub });
    let path: string;
    if (next === "overview" && !sub) {
      path = "/";
    } else if (next === "clusters-management") {
      path = encodedSub ? `/clusters/${encodedSub}` : "/clusters";
    } else if (next === "clusters-nodes") {
      path = encodedSub ? `/nodes/${encodedSub}` : "/nodes";
    } else {
      path = `/${next}${encodedSub ? "/" + encodedSub : ""}`;
    }
    const params = new URLSearchParams();
    Object.entries(options.query ?? {}).forEach(([key, value]) => {
      if (value) params.set(key, value);
    });
    if (params.size) path += `?${params.toString()}`;
    window.history[options.replace ? "replaceState" : "pushState"](
      {},
      "",
      withWebBase(path),
    );
  };

  useEffect(() => {
    const onPop = () => setRoute(parseRoute());
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);

  useEffect(() => {
    const onUnauthorized = () => setUserLoggedIn(false);
    window.addEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
    return () => window.removeEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
  }, []);

  useEffect(() => {
    if (!jobSubmitNotice) return;
    const timer = window.setTimeout(() => setJobSubmitNotice(""), 4000);
    return () => window.clearTimeout(timer);
  }, [jobSubmitNotice]);

  if (portal?.screen) return portal.screen;
  if (isAdmin) return <AdminApp portal={portal} />;
  if (!portal && !userLoggedIn && !(isTerminal && terminalLoggedIn)) {
    return (
      <UserLogin
        lang={lang}
        onLogin={(name) => {
          setUserName(name);
          setUserLoggedIn(true);
        }}
      />
    );
  }

  if (isTerminal) {
    const params = new URLSearchParams(window.location.search);
    const workerCRName = params.get("worker") ?? "";
    const jobName = params.get("job") ?? "";
    const workerStatus = params.get("status") ?? "";
    if (!workerCRName) {
      return (
        <div className="terminal-page-error">
          {lang === "zh"
            ? "缺少 Worker 参数，无法连接终端。"
            : "Missing worker parameter, cannot open the terminal."}
        </div>
      );
    }
    return (
      <TerminalPage
        workerCRName={workerCRName}
        workerName={workerCRName}
        jobName={jobName}
        workerStatus={workerStatus}
        lang={lang}
      />
    );
  }

  return (
    <div className={"app-shell theme-" + theme}>
      <AstriGuardHeader
        tabs={USER_TOP_TABS}
        activeId={page === "files" ? "storageClass" : page}
        lang={lang}
        themePreference={themePreference}
        userName={userName}
        roleLabel={lang === "zh" ? "普通用户 · AstriGuard" : "User · AstriGuard"}
        isMockMode={isMockMode}
        createLabel={c.common.createJob}
        onCreate={() => setCreateOpen(true)}
        onHome={() => navigate("overview")}
        onSelect={(tab) => navigate(tab.id as Page)}
        onLangChange={setLang}
        onThemeChange={setThemePreference}
        onLogout={() => {
          if (portal) return portal.signOut();
          clearAuthSession();
          setUserLoggedIn(false);
        }}
        switchHref={portal?.admin ? withWebBase("/admin") : undefined}
        switchLabel={portal?.admin ? (lang === "zh" ? "进入管理后台" : "Admin Console") : undefined}
      />
      <main className="main-area">
        {jobSubmitNotice && (
          <div
            className="job-action-notice app-job-submit-notice"
            role="status"
          >
            <Check size={16} />
            <span>{jobSubmitNotice}</span>
            <button
              type="button"
              onClick={() => setJobSubmitNotice("")}
              aria-label={lang === "zh" ? "关闭提示" : "Dismiss notification"}
            >
              ×
            </button>
          </div>
        )}
        {page === "overview" && (
          <Overview navigate={navigate} copy={c} isMockMode={isMockMode} />
        )}{" "}
        {page === "clusters-management" && (
          <ClusterManagementPage
            copy={c}
            workerOnly
            selectedClusterID={sub}
            onSelectCluster={(id?: string) =>
              navigate("clusters-management", id, { replace: !id })
            }
            onSelectNode={(name: string) => navigate("clusters-nodes", name)}
          />
        )}{" "}
        {page === "clusters-nodes" && (
          <ClustersPage
            copy={c}
            initialView="nodes"
            selectedNodeName={sub}
            onNavigate={(name?: string) =>
              navigate("clusters-nodes", name, { replace: !name })
            }
            onTaskNavigate={(name: string) => navigate("jobs", name)}
          />
        )}{" "}
        {page === "jobs" && (
          <JobsPage
            copy={c}
            isMockMode={isMockMode}
            selectedName={sub}
            onSelect={(name?: string) =>
              navigate("jobs", name, { replace: !name })
            }
            onSelectNode={(name: string) => navigate("clusters-nodes", name)}
            onSelectCluster={(id: string) =>
              navigate("clusters-management", id)
            }
            onCreate={() => {
              setCloneJob(null);
              setEditJob(null);
              setRestartAfterEdit(false);
              setCreateOpen(true);
            }}
            onClone={(job) => {
              setCloneJob(job);
              setEditJob(null);
              setRestartAfterEdit(false);
              setCreateOpen(true);
            }}
            onEditAndRestart={(job) => {
              setEditJob(job);
              setCloneJob(null);
              setRestartAfterEdit(true);
              setCreateOpen(true);
            }}
          />
        )}{" "}
        {page === "storageClass" && (
          <StorageClassesPage
            copy={c}
            selectedName={sub === "create" ? undefined : sub}
            onSelect={(name?: string) =>
              navigate("storageClass", name, { replace: !name })
            }
            onCreate={() => setStorageCreateOpen(true)}
            onBrowseFiles={(storageClass) => navigate("files", storageClass)}
            refreshKey={storageRefreshKey}
          />
        )}
        {page === "files" && (
          <StorageClassFilesPage
            copy={c}
            sub={sub}
            onBack={() =>
              navigate("storageClass", undefined, { replace: true })
            }
          />
        )}
        {page === "workflows" && (
          <WorkflowsPage
            copy={c}
            selectedName={sub}
            onSelect={(name?: string) =>
              navigate("workflows", name, { replace: !name })
            }
            onJobClick={(name) => navigate("jobs", name)}
          />
        )}
        {page === "ssh-keys" && <SSHKeysPage copy={c} userName={userName} />}
        <PlatformFooter lang={lang} />
      </main>
      {createOpen && (
        <CreateJobModal
          onClose={() => {
            setCreateOpen(false);
            setCloneJob(null);
            setEditJob(null);
            setRestartAfterEdit(false);
          }}
          onSuccess={(message, jobName) => {
            setCreateOpen(false);
            setCloneJob(null);
            setEditJob(null);
            setRestartAfterEdit(false);
            setJobSubmitNotice(message);
            navigate("jobs", jobName, { replace: true });
          }}
          copy={c}
          cloneJob={cloneJob}
          editJob={editJob}
          restartAfterSave={restartAfterEdit}
        />
      )}
      {storageCreateOpen && (
        <StorageClassCreatePage
          copy={c}
          onCreated={() => setStorageRefreshKey((key) => key + 1)}
          onBack={() => {
            setStorageCreateOpen(false);
            if (sub === "create") navigate("storageClass");
          }}
        />
      )}
    </div>
  );
}
