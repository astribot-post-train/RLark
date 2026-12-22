import { useEffect, useState, type KeyboardEvent, type ReactNode } from "react";
import { ChevronLeft, KeyRound, ListChecks, Terminal } from "lucide-react";
import { clustersApi } from "../../backend";
import { siteNetworkApi, type SiteNetworkView } from "../api";
import type { ClusterSummary } from "../../types";
import { siteOfCluster } from "../lib/siteNetwork";
import type { NodeJoinTarget } from "../lib/nodeJoin";
import type { IssuedNodeAdmission } from "../lib/siteNodeDisplay";
import { JoinCode } from "./JoinCode";
import { IssuedJoinCode, ttlOptions, type JoinMethod } from "./JoinMethodShared";
import { JoinOperationRail } from "./JoinOperationRail";
import { SSHJoin } from "./SSHJoin";
import { UnjoinedMachines } from "./UnjoinedMachines";
import "../styles/forms.css";
import "./JoinNode.css";

export { IssuedJoinCode, ttlOptions };

function onTabKeyDown(event: KeyboardEvent<HTMLButtonElement>) {
  const tabs = [...event.currentTarget.parentElement!.querySelectorAll<HTMLButtonElement>("[role=tab]")];
  const index = tabs.indexOf(event.currentTarget);
  const next =
    event.key === "ArrowRight"
      ? tabs[(index + 1) % tabs.length]
      : event.key === "ArrowLeft"
        ? tabs[(index + tabs.length - 1) % tabs.length]
        : event.key === "Home"
          ? tabs[0]
          : event.key === "End"
            ? tabs[tabs.length - 1]
            : undefined;
  if (next) {
    event.preventDefault();
    next.focus();
    next.click();
  }
}

export function JoinNodePage({
  zh,
  reissued,
  sshJoin,
  onBack,
  onScanSettings,
}: {
  zh: boolean;
  reissued?: IssuedNodeAdmission;
  sshJoin?: NodeJoinTarget;
  onBack: () => void;
  onScanSettings: () => void;
}) {
  const [clusters, setClusters] = useState<ClusterSummary[]>([]);
  const [siteNetwork, setSiteNetwork] = useState<SiteNetworkView>();
  const [clusterID, setClusterID] = useState(reissued?.admission.cluster_id ?? sshJoin?.clusterID ?? "");
  const [method, setMethod] = useState<JoinMethod>(
    reissued ? "code" : sshJoin?.method ?? (sshJoin ? "ssh" : "machines"),
  );
  const [error, setError] = useState("");
  const [selectedSSH, setSelectedSSH] = useState<{ record: string }>();
  const [railReissued, setRailReissued] = useState<IssuedNodeAdmission>();
  const [machineSelection, setMachineSelection] = useState<string[]>([]);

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

  // In one update with the cluster: the panels remount for it and must not start from another cluster's record.
  const selectCluster = (id: string) => {
    setClusterID(id);
    setMachineSelection([]);
    setSelectedSSH(undefined);
    setRailReissued(undefined);
  };

  const clusterSite = siteOfCluster(siteNetwork, clusterID);
  const methods: { id: JoinMethod; icon: ReactNode; title: string; note: string }[] = [
    { id: "machines", icon: <ListChecks size={15} />, title: zh ? "扫描发现" : "Scan for machines", note: zh ? "手动扫描并选择机器" : "Scan on demand and select machines" },
    { id: "ssh", icon: <Terminal size={15} />, title: zh ? "SSH 入网" : "SSH join", note: zh ? "已知机器地址和 SSH 凭据" : "Use a known address and SSH credentials" },
    { id: "code", icon: <KeyRound size={15} />, title: zh ? "入网码" : "Join code", note: zh ? "在目标机器上运行入网命令" : "Run a command on the target machine" },
  ];

  const siteDiscovery = siteNetwork?.sites.find((site) => site.name === clusterSite)?.discovery;
  const siteHint = clusterSite
    ? zh
      ? `站点 ${clusterSite}${siteDiscovery?.enabled ? " · 手动扫描" : " · 扫描待配置"}`
      : `Site ${clusterSite}${siteDiscovery?.enabled ? " · Manual scan" : " · Scan setup needed"}`
    : zh
      ? "未关联站点"
      : "No linked site";
  const scanDisabledReason = !siteNetwork
    ? zh ? "还没读到站点网络" : "Site network not read yet"
    : siteDiscovery?.enabled
      ? undefined
      : zh ? "请先配置站点扫描" : "Configure site discovery first";
  const clusterName = clusters.find((cluster) => cluster.id === clusterID)?.name ?? clusterID;
  const sshJoinOnCluster = sshJoin?.clusterID !== undefined && clusterID === sshJoin.clusterID;
  const sshInitial = sshJoinOnCluster ? sshJoin?.name : undefined;
  const sshPrefill =
    sshJoin && !sshJoin.name && (!sshJoin.clusterID || sshJoinOnCluster)
      ? { nodeName: sshJoin.nodeName, address: sshJoin.address, user: sshJoin.user, port: sshJoin.port }
      : undefined;

  return (
    <div className="page-content resource-page create-cluster-page astribot-form-page join-node-page">
      <header className="astribot-page-head join-page-head">
        <div>
          <h2>{zh ? "加入节点" : "Add a node"}</h2>
          <p>
            {zh
              ? "先确认目标集群，再通过扫描发现、SSH 或入网码将机器加入。"
              : "Confirm the destination cluster, then add machines via scan discovery, SSH, or a join code."}
          </p>
        </div>
        <div className="astribot-page-actions join-page-actions">
          <button type="button" className="secondary-button" onClick={onScanSettings}>
            {zh ? "扫描设置" : "Scan settings"}
          </button>
          <button type="button" className="secondary-button" onClick={onBack}>
            <ChevronLeft size={16} />
            {zh ? "返回场站节点" : "Back to site nodes"}
          </button>
        </div>
      </header>

      <div className="join-toolbar">
        <label className="join-toolbar-field astribot-input-group">
          <span>{zh ? "目标集群" : "Target cluster"}</span>
          <select value={clusterID} onChange={(event) => selectCluster(event.target.value)}>
            {!clusters.length && <option value="">{zh ? "暂无可用集群" : "No available clusters"}</option>}
            {clusters.map((cluster) => (
              <option key={cluster.id} value={cluster.id}>
                {cluster.name} ({cluster.agentNamespace})
              </option>
            ))}
          </select>
        </label>
        <div className="join-toolbar-context">
          {siteNetwork && (
            <span className={`astribot-status-pill join-site-hint${siteDiscovery?.enabled ? " is-ok" : clusterSite ? " is-warn" : ""}`}>
              {siteHint}
            </span>
          )}
          {clusterSite && !siteDiscovery?.enabled && (
            <button type="button" className="join-inline-link" onClick={onScanSettings}>
              {zh ? "前往配置" : "Configure"}
            </button>
          )}
        </div>
      </div>

      <div className="join-method-tabs" role="tablist" aria-label={zh ? "加入方式" : "Join method"}>
        {methods.map((entry) => (
          <button
            key={entry.id}
            type="button"
            role="tab"
            id={`join-method-${entry.id}`}
            aria-controls={`join-panel-${entry.id}`}
            aria-selected={method === entry.id}
            tabIndex={method === entry.id ? 0 : -1}
            className={`astribot-select-card${method === entry.id ? " is-active" : ""}`}
            onKeyDown={onTabKeyDown}
            onClick={() => setMethod(entry.id)}
          >
            <span className="astribot-select-card-icon join-method-icon">{entry.icon}</span>
            <span className="astribot-select-card-copy join-method-copy">
              <strong>{entry.title}</strong>
              <small>{entry.note}</small>
            </span>
          </button>
        ))}
      </div>
      {error && <div className="cert-error" role="alert">{error}</div>}

      <div className="join-body">
        <main className="join-main">
          <section
            className="join-workspace"
            role="tabpanel"
            id={`join-panel-${method}`}
            aria-labelledby={`join-method-${method}`}
          >
            {method === "machines" ? (
              <UnjoinedMachines
                key={`${clusterID}:${clusterSite}`}
                zh={zh}
                clusterID={clusterID}
                clusterName={clusterName}
                site={clusterSite}
                scanDisabledReason={scanDisabledReason}
                ticked={machineSelection}
                setTicked={setMachineSelection}
                onViewProgress={() =>
                  document.querySelector<HTMLElement>(".join-rail")?.scrollIntoView({ behavior: "smooth", block: "start" })
                }
                onUseMethod={setMethod}
                onOpenSSHJoin={(record) => {
                  setSelectedSSH({ record });
                  setMethod("ssh");
                }}
              />
            ) : method === "ssh" ? (
              <SSHJoin
                key={clusterID}
                zh={zh}
                clusterID={clusterID}
                initial={sshInitial}
                prefill={sshPrefill}
                selectedOperation={selectedSSH}
              />
            ) : (
              <JoinCode
                key={`${clusterID}:${railReissued?.code ?? ""}`}
                zh={zh}
                clusterID={clusterID}
                reissued={railReissued ?? (clusterID === reissued?.admission.cluster_id ? reissued : undefined)}
              />
            )}
          </section>
        </main>
        <aside className="join-rail-wrap">
          <JoinOperationRail
            key={clusterID}
            zh={zh}
            clusterID={clusterID}
            onOpenSSH={(name) => {
              setSelectedSSH({ record: name });
              setMethod("ssh");
            }}
            onOpenMachines={() => setMethod("machines")}
            onReissue={(issued) => {
              setRailReissued(issued);
              setMethod("code");
            }}
          />
        </aside>
      </div>
    </div>
  );
}
