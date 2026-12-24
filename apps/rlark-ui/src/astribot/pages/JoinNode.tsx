import { useEffect, useState, type ReactNode } from "react";
import { ChevronLeft, KeyRound, ListChecks, Terminal } from "lucide-react";
import { clustersApi } from "../../backend";
import { siteNetworkApi, type SiteNetworkView } from "../api";
import type { ClusterSummary } from "../../types";
import { onTabKeyDown } from "../components/tabKeyboard";
import { bilingual } from "../i18n";
import { siteOfCluster } from "../lib/siteNetwork";
import type { NodeJoinTarget } from "../lib/nodeJoin";
import type { IssuedNodeAdmission } from "../lib/siteNodeDisplay";
import { JoinCode } from "./JoinCode";
import type { JoinMethod } from "./JoinMethodShared";
import { JoinOperationRail } from "./JoinOperationRail";
import { SSHJoin } from "./SSHJoin";
import { UnjoinedMachines } from "./UnjoinedMachines";
import "../styles/forms.css";
import "./JoinNode.css";
import "./UnjoinedMachines.css";
import "./UnjoinedMachineRows.css";
import "./ClassCredentialsPanel.css";
import "./JoinOperationRail.css";
import "./JoinMethods.css";
import "./IssuedJoinCode.css";

// The clusters a node can join, the one it is to join, and the sites that say where a cluster can scan.
function useJoinDestination(initialClusterID: string) {
  const [clusters, setClusters] = useState<ClusterSummary[]>([]);
  const [siteNetwork, setSiteNetwork] = useState<SiteNetworkView>();
  const [clusterID, setClusterID] = useState(initialClusterID);
  const [error, setError] = useState("");
  useEffect(() => {
    clustersApi.list<ClusterSummary>().then(
      (list) => {
        const usable = list.filter((cluster) => !cluster.agentNamespaceConflict);
        setClusters(usable);
        setClusterID((current) => current || usable[0]?.id || "");
      },
      (reason) => setError((reason as Error).message),
    );
  }, []);
  useEffect(() => {
    siteNetworkApi.get().then(setSiteNetwork, (reason) => setError((reason as Error).message));
  }, []);

  const site = siteOfCluster(siteNetwork, clusterID);
  return {
    clusters,
    clusterID,
    setClusterID,
    clusterName: clusters.find((cluster) => cluster.id === clusterID)?.name ?? clusterID,
    siteNetwork,
    site,
    scanEnabled: Boolean(siteNetwork?.sites.find((item) => item.name === site)?.discovery?.enabled),
    error,
  };
}

function JoinToolbar({ destination, zh, onSelectCluster, onScanSettings }: {
  destination: ReturnType<typeof useJoinDestination>;
  zh: boolean;
  onSelectCluster: (id: string) => void;
  onScanSettings: () => void;
}) {
  const { clusters, clusterID, siteNetwork, site, scanEnabled } = destination;
  const t = bilingual(zh);
  const linkedSite = scanEnabled
    ? { tone: " is-ok", text: t(`站点 ${site} · 手动扫描`, `Site ${site} · Manual scan`) }
    : { tone: " is-warn", text: t(`站点 ${site} · 扫描待配置`, `Site ${site} · Scan setup needed`) };
  const hint = site ? linkedSite : { tone: "", text: t("未关联站点", "No linked site") };
  return (
    <div className="join-toolbar">
      <label className="join-toolbar-field astribot-input-group">
        <span>{t("目标集群", "Target cluster")}</span>
        <select value={clusterID} onChange={(event) => onSelectCluster(event.target.value)}>
          {!clusters.length && <option value="">{t("暂无可用集群", "No available clusters")}</option>}
          {clusters.map((cluster) => (
            <option key={cluster.id} value={cluster.id}>
              {cluster.name} ({cluster.agentNamespace})
            </option>
          ))}
        </select>
      </label>
      <div className="join-toolbar-context">
        {siteNetwork && <span className={`astribot-status-pill join-site-hint${hint.tone}`}>{hint.text}</span>}
        {site && !scanEnabled && (
          <button type="button" className="join-inline-link" onClick={onScanSettings}>
            {t("前往配置", "Configure")}
          </button>
        )}
      </div>
    </div>
  );
}

const joinMethods: { id: JoinMethod; icon: ReactNode; title: [zh: string, en: string]; note: [zh: string, en: string] }[] = [
  {
    id: "machines",
    icon: <ListChecks size={15} />,
    title: ["扫描发现", "Scan for machines"],
    note: ["手动扫描并选择机器", "Scan on demand and select machines"],
  },
  {
    id: "ssh",
    icon: <Terminal size={15} />,
    title: ["SSH 入网", "SSH join"],
    note: ["已知机器地址和 SSH 凭据", "Use a known address and SSH credentials"],
  },
  {
    id: "code",
    icon: <KeyRound size={15} />,
    title: ["入网码", "Join code"],
    note: ["在目标机器上运行入网命令", "Run a command on the target machine"],
  },
];

function JoinMethodTabs({ method, zh, onSelect }: { method: JoinMethod; zh: boolean; onSelect: (method: JoinMethod) => void }) {
  const t = bilingual(zh);
  return (
    <div className="join-method-tabs" role="tablist" aria-label={t("加入方式", "Join method")}>
      {joinMethods.map(({ id, icon, title, note }) => (
        <button
          key={id}
          type="button"
          role="tab"
          id={`join-method-${id}`}
          aria-controls={`join-panel-${id}`}
          aria-selected={method === id}
          tabIndex={method === id ? 0 : -1}
          className={`astribot-select-card${method === id ? " is-active" : ""}`}
          onKeyDown={onTabKeyDown}
          onClick={() => onSelect(id)}
        >
          <span className="astribot-select-card-icon join-method-icon">{icon}</span>
          <span className="astribot-select-card-copy join-method-copy">
            <strong>{t(...title)}</strong>
            <small>{t(...note)}</small>
          </span>
        </button>
      ))}
    </div>
  );
}

function JoinHeader({ zh, onBack, onScanSettings }: { zh: boolean; onBack: () => void; onScanSettings: () => void }) {
  const t = bilingual(zh);
  return (
    <header className="astribot-page-head join-page-head">
      <div>
        <h2>{t("加入节点", "Add a node")}</h2>
        <p>
          {t(
            "先确认目标集群，再通过扫描发现、SSH 或入网码将机器加入。",
            "Confirm the destination cluster, then add machines via scan discovery, SSH, or a join code.",
          )}
        </p>
      </div>
      <div className="astribot-page-actions join-page-actions">
        <button type="button" className="secondary-button" onClick={onScanSettings}>
          {t("扫描设置", "Scan settings")}
        </button>
        <button type="button" className="secondary-button" onClick={onBack}>
          <ChevronLeft size={16} />
          {t("返回场站节点", "Back to site nodes")}
        </button>
      </div>
    </header>
  );
}

function showJoinOperations() {
  document.querySelector(".join-rail")?.scrollIntoView({ behavior: "smooth", block: "start" });
}

// The chosen method's panel. Each is keyed by the cluster: choosing another one starts it afresh.
function JoinPanel({ destination, choices, initialSSH, reissued, zh }: {
  destination: ReturnType<typeof useJoinDestination>;
  choices: ReturnType<typeof useJoinChoices>;
  // The SSH join the page was opened for; choices has the one opened from the lists since.
  initialSSH?: string;
  reissued?: IssuedNodeAdmission;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const { clusterID, clusterName, siteNetwork, site, scanEnabled } = destination;
  const { method } = choices;
  if (method === "ssh") {
    return <SSHJoin key={clusterID} zh={zh} clusterID={clusterID} initial={initialSSH} selectedOperation={choices.selectedSSH} />;
  }
  if (method === "code") {
    return <JoinCode key={`${clusterID}:${reissued?.code ?? ""}`} zh={zh} clusterID={clusterID} reissued={reissued} />;
  }
  const scanSetupNeeded = scanEnabled ? undefined : t("请先配置站点扫描", "Configure site discovery first");
  return (
    <UnjoinedMachines
      key={`${clusterID}:${site}`}
      zh={zh}
      clusterID={clusterID}
      clusterName={clusterName}
      site={site}
      scanDisabledReason={siteNetwork ? scanSetupNeeded : t("还没读到站点网络", "Site network not read yet")}
      ticked={choices.ticked}
      setTicked={choices.setTicked}
      onViewProgress={showJoinOperations}
      onUseMethod={choices.setMethod}
      onOpenSSHJoin={choices.openSSHRecord}
    />
  );
}

function initialMethod(reissued?: IssuedNodeAdmission, sshJoin?: NodeJoinTarget): JoinMethod {
  if (reissued) return "code";
  if (sshJoin) return sshJoin.method ?? "ssh";
  return "machines";
}

// How the machine joins, and what was opened or ticked for it on this page since; another cluster starts it afresh.
function useJoinChoices(
  destination: ReturnType<typeof useJoinDestination>,
  reissued?: IssuedNodeAdmission,
  sshJoin?: NodeJoinTarget,
) {
  const [method, setMethod] = useState(() => initialMethod(reissued, sshJoin));
  const [selectedSSH, setSelectedSSH] = useState<{ record: string }>();
  const [railReissued, setRailReissued] = useState<IssuedNodeAdmission>();
  const [ticked, setTicked] = useState<string[]>([]);
  return {
    method,
    setMethod,
    selectedSSH,
    railReissued,
    ticked,
    setTicked,
    // In one update with the cluster: the panels remount for it and must not start from another cluster's record.
    selectCluster: (id: string) => {
      destination.setClusterID(id);
      setTicked([]);
      setSelectedSSH(undefined);
      setRailReissued(undefined);
    },
    openSSHRecord: (record: string) => {
      setSelectedSSH({ record });
      setMethod("ssh");
    },
    openReissued: (issued: IssuedNodeAdmission) => {
      setRailReissued(issued);
      setMethod("code");
    },
  };
}

export function JoinNodePage({ zh, reissued, sshJoin, onBack, onScanSettings }: {
  zh: boolean;
  reissued?: IssuedNodeAdmission;
  sshJoin?: NodeJoinTarget;
  onBack: () => void;
  onScanSettings: () => void;
}) {
  const destination = useJoinDestination(reissued?.admission.cluster_id ?? sshJoin?.clusterID ?? "");
  const { clusterID, error } = destination;
  const choices = useJoinChoices(destination, reissued, sshJoin);
  const { method, setMethod } = choices;
  return (
    <div className="page-content resource-page create-cluster-page astribot-form-page join-node-page">
      <JoinHeader zh={zh} onBack={onBack} onScanSettings={onScanSettings} />
      <JoinToolbar destination={destination} zh={zh} onSelectCluster={choices.selectCluster} onScanSettings={onScanSettings} />
      <JoinMethodTabs method={method} zh={zh} onSelect={setMethod} />
      {error && <div className="cert-error" role="alert">{error}</div>}

      <div className="join-body">
        <main className="join-main">
          <section
            className="join-workspace"
            role="tabpanel"
            id={`join-panel-${method}`}
            aria-labelledby={`join-method-${method}`}
          >
            <JoinPanel
              destination={destination}
              choices={choices}
              initialSSH={sshJoin?.clusterID === clusterID ? sshJoin.name : undefined}
              reissued={choices.railReissued ?? (reissued?.admission.cluster_id === clusterID ? reissued : undefined)}
              zh={zh}
            />
          </section>
        </main>
        <aside className="join-rail-wrap">
          <JoinOperationRail
            key={clusterID}
            zh={zh}
            clusterID={clusterID}
            onOpenSSH={choices.openSSHRecord}
            onOpenMachines={() => setMethod("machines")}
            onReissue={choices.openReissued}
          />
        </aside>
      </div>
    </div>
  );
}
