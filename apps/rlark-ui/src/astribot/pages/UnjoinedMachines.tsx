import { useCallback, useEffect, useRef, useState } from "react";
import { KeyRound, Plus, RefreshCw, Search, Terminal } from "lucide-react";
import { machinesApi, nodeJoinsApi } from "../api";
import { DiscoveryScanControl, useDiscoveryScan } from "../components/DiscoveryScan";
import { useAction } from "../components/useAction";
import { useAutoRefresh } from "../../hooks";
import { joinStageLabel, type NodeJoin } from "../lib/nodeJoin";
import { machineJoinProgress } from "../lib/machineJoin";
import {
  type MachineList,
  type Machine,
  scanJoinMachines,
  machineUnseen,
  machineLabelChoices,
  machineClassAccess,
} from "../lib/machine.js";
import { JoinMachinesDialog } from "./JoinMachinesDialog";
import type { JoinMethod } from "./JoinMethodShared";
import { ClassCredentialsPanel } from "./ClassCredentialsPanel";
import {
  machineKindLabel,
  ManualSSHRow,
  ScannedMachineCard,
  type ManualJoinRow,
} from "./UnjoinedMachineRows";

type MachineSource = "all" | "scanned" | "manual";
type MachineKindFilter = "all" | "Robot" | "Server" | "Unknown";

function emptyMachinesHint(
  source: MachineSource,
  scanPhase: string | undefined,
  scanID: string | undefined,
  zh: boolean,
) {
  if (source === "manual") {
    return zh
      ? "没有手动添加的机器。点击右上角“添加普通电脑/GPU”打开 SSH 入网表单。"
      : "No manually added machines. Use Add computer/GPU to open the SSH form.";
  }
  if (scanPhase === "Running") {
    return zh ? "正在等待 Hub 返回发现结果…" : "Waiting for Hub scan results…";
  }
  if (!scanID) {
    return zh
      ? "点击右上角「开始扫描」查找此站点的未入网机器。"
      : "Select Start scan above to find unjoined machines at this site.";
  }
  return zh
    ? "没有符合筛选条件的近期结果。可重新扫描、调整筛选或使用 SSH 入网。"
    : "No recent scan results match. Scan again, adjust filters, or join over SSH.";
}

export function UnjoinedMachines({
  zh,
  clusterID,
  clusterName,
  site,
  scanEnabled,
  ticked,
  setTicked,
  onViewProgress,
  onUseMethod,
  onOpenSSHJoin,
}: {
  zh: boolean;
  clusterID: string;
  clusterName: string;
  site: string;
  scanEnabled: boolean;
  ticked: string[];
  setTicked: (update: string[] | ((current: string[]) => string[])) => void;
  onViewProgress: () => void;
  onUseMethod: (method: JoinMethod) => void;
  onOpenSSHJoin: (record: string) => void;
}) {
  const [list, setList] = useState<MachineList>();
  const [joins, setJoins] = useState<NodeJoin[]>([]);
  const [labels, setLabels] = useState<Record<string, string>>({});
  const [query, setQuery] = useState("");
  const [source, setSource] = useState<MachineSource>("all");
  const [kindFilter, setKindFilter] = useState<MachineKindFilter>("all");
  const [dialogOpen, setDialogOpen] = useState(false);
  const [dialogMachines, setDialogMachines] = useState<Machine[]>([]);
  const [dialogLabels, setDialogLabels] = useState<Record<string, string>>({});
  const [now, setNow] = useState(Date.now);
  const { error, setError } = useAction();
  const listRequest = useRef(0);

  const load = useCallback(async () => {
    const request = ++listRequest.current;
    setNow(Date.now());
    const [machineResult, joinResult] = await Promise.allSettled([
      machinesApi.list(site),
      nodeJoinsApi.list(clusterID),
    ]);
    if (request !== listRequest.current) return;
    if (machineResult.status === "fulfilled") {
      setList(machineResult.value);
      setError("");
    }
    if (joinResult.status === "fulfilled") setJoins(joinResult.value);
    const failed = [machineResult, joinResult].find((r) => r.status === "rejected");
    if (failed?.status === "rejected") setError((failed.reason as Error).message);
  }, [clusterID, setError, site]);

  const discovery = useDiscoveryScan(site, zh);
  const scanID = discovery.scan?.id;
  const scanPhase = discovery.scan?.phase;
  useEffect(() => {
    if (scanID && scanPhase !== "Running") void load();
  }, [scanID, scanPhase, load]);

  const progress = machineJoinProgress(list?.items ?? [], clusterID, now, zh);
  const joining = progress.running > 0;
  const joinRunning = joins.some((join) => join.status?.phase === "Running");
  useAutoRefresh(load, joining || joinRunning ? 3000 : 10000, [
    joining,
    joinRunning,
    site,
    clusterID,
  ]);

  const scanned = scanJoinMachines(list?.items ?? [], clusterID, now, scanID);
  const lang = zh ? "zh" : "en";
  const manual: ManualJoinRow[] = joins
    .filter((join) => join.status?.phase !== "Succeeded")
    .map((join) => ({
      join,
      record: join.metadata?.name ?? "",
      name: join.spec.nodeName || join.spec.machine.address,
      address: join.spec.machine.address,
      user: join.spec.machine.user,
      phase: join.status?.phase ?? "Running",
      stage: join.status?.stage ? joinStageLabel(join.status.stage, lang) : "",
    }));

  const selectable = (machine: Machine) =>
    machine.admissible && !(machine.joining && machine.admit_cluster_id === clusterID);
  const chosen = scanned.filter(
    (machine) => selectable(machine) && ticked.includes(machine.name),
  );
  const canSubmitMachines = () => {
    const submittedAt = Date.now();
    return dialogMachines.every((selected) => {
      const current = list?.items.find((machine) => machine.name === selected.name);
      return (
        current &&
        selectable(current) &&
        scanID &&
        current.discovery_scan_id === scanID &&
        !machineUnseen(current, submittedAt) &&
        current.address === selected.address &&
        current.port === selected.port &&
        current.host_key === selected.host_key
      );
    });
  };
  const choices = machineLabelChoices(chosen, list?.classes ?? {});
  const search = query.trim().toLocaleLowerCase();
  const matches = (values: Array<string | undefined>) =>
    values.some((value) => value?.toLocaleLowerCase().includes(search));
  const visibleScanned =
    source === "manual"
      ? []
      : scanned.filter(
          (machine) =>
            (kindFilter === "all" || machine.machine_type === kindFilter) &&
            matches([
              machine.body_serial,
              machine.serial,
              machine.mac,
              machine.host_key,
              machine.name,
              machine.node_class,
              machine.site,
              machine.address,
              machine.node_name,
            ]),
        );
  const visibleManual =
    source === "scanned"
      ? []
      : manual.filter((item) => matches([item.name, item.address, item.user, item.stage]));
  const visibleAdmissible = visibleScanned
    .filter(selectable)
    .map((machine) => machine.name);
  const visibleCount = visibleScanned.length + visibleManual.length;
  const scanClasses = machineClassAccess(list?.classes ?? {});
  const labelOverrides = Object.fromEntries(
    Object.entries(labels)
      .filter(
        ([key, value]) => key in choices && value.trim() && value.trim() !== choices[key],
      )
      .map(([key, value]) => [key, value.trim()]),
  );
  const toggle = (name: string) =>
    setTicked((cur) =>
      cur.includes(name) ? cur.filter((item) => item !== name) : [...cur, name],
    );
  // The label form is about the ticked machines: a row's own Join of another machine takes none of it.
  const openJoinDialog = (targets: Machine[]) => {
    setDialogMachines(targets);
    setDialogLabels(targets.every((machine) => ticked.includes(machine.name)) ? labelOverrides : {});
    setDialogOpen(true);
  };

  return (
    <>
      <section className="join-panel astribot-panel-card join-machines-panel" aria-busy={!list}>
        <header className="join-panel-head">
          <div className="join-panel-title">
            <h3>
              {zh ? "未加入的机器" : "Machines that have not joined"}{" "}
              <span className="count-pill">
                {visibleCount}
                {zh ? " 台" : ""}
              </span>
            </h3>
            <p>
              {zh ? (
                <>
                  扫描发现 <strong>{scanned.length}</strong> 台 · 手动入网{" "}
                  <strong>{manual.length}</strong> 台
                </>
              ) : (
                <>
                  Scanned: <strong>{scanned.length}</strong> · Manual joins:{" "}
                  <strong>{manual.length}</strong>
                </>
              )}
            </p>
          </div>
          <div className="join-panel-tools">
            <DiscoveryScanControl
              {...discovery}
              zh={zh}
              disabledReason={
                !scanEnabled
                  ? zh
                    ? "请先配置站点扫描"
                    : "Configure site discovery first"
                  : undefined
              }
            />
            <button
              type="button"
              className="icon-button"
              onClick={() => void load()}
              aria-label={zh ? "刷新机器列表" : "Refresh machines"}
              title={zh ? "刷新机器列表" : "Refresh machines"}
            >
              <RefreshCw size={15} />
            </button>
          </div>
        </header>

        <ClassCredentialsPanel zh={zh} scanClasses={scanClasses} onSaved={() => load()} />

        <div className="join-machine-filters">
          <div className="join-filter-groups">
            <div
              className="join-machine-filter"
              role="group"
              aria-label={zh ? "机器来源" : "Machine source"}
            >
              <button
                type="button"
                className={source === "all" ? "is-active" : ""}
                onClick={() => setSource("all")}
              >
                {zh ? "全部" : "All"} <span>{scanned.length + manual.length}</span>
              </button>
              <button
                type="button"
                className={source === "scanned" ? "is-active" : ""}
                onClick={() => setSource("scanned")}
              >
                {zh ? "扫描发现" : "Scanned"} <span>{scanned.length}</span>
              </button>
              <button
                type="button"
                className={source === "manual" ? "is-active" : ""}
                onClick={() => setSource("manual")}
              >
                {zh ? "手动添加" : "Manual"} <span>{manual.length}</span>
              </button>
            </div>
            {source !== "manual" && (
              <div
                className="join-machine-filter"
                role="group"
                aria-label={zh ? "机器类型" : "Machine type"}
              >
                {(["all", "Robot", "Server", "Unknown"] as const).map((kind) => (
                  <button
                    key={kind}
                    type="button"
                    className={kindFilter === kind ? "is-active" : ""}
                    onClick={() => setKindFilter(kind)}
                  >
                    {kind === "all" ? (zh ? "全部类型" : "All types") : machineKindLabel(kind, zh)}
                    <span>
                      {kind === "all"
                        ? scanned.length
                        : scanned.filter((machine) => machine.machine_type === kind).length}
                    </span>
                  </button>
                ))}
              </div>
            )}
          </div>
          <div className="join-filter-tools">
            <label className="join-machine-search astribot-focus-ring">
              <Search size={14} />
              <input
                value={query}
                onChange={(event) => setQuery(event.target.value)}
                placeholder={zh ? "搜索序列号、MAC、地址" : "Search serial, MAC, address"}
                aria-label={zh ? "搜索机器" : "Search machines"}
              />
            </label>
            <button
              type="button"
              className="secondary-button join-add-ssh-btn"
              onClick={() => onUseMethod("ssh")}
            >
              <Plus size={14} />
              {zh ? "添加普通电脑/GPU" : "Add computer/GPU"}
            </button>
          </div>
        </div>

        <div className="join-machine-columns">
          <label
            className="join-select-all"
            title={zh ? "全选可加入的扫描机器" : "Select all joinable scanned machines"}
          >
            <input
              type="checkbox"
              aria-label={zh ? "全选可加入的扫描机器" : "Select all joinable scanned machines"}
              checked={
                visibleAdmissible.length > 0 &&
                visibleAdmissible.every((name) => ticked.includes(name))
              }
              disabled={visibleAdmissible.length === 0}
              onChange={(event) =>
                setTicked((cur) =>
                  event.target.checked
                    ? [...new Set([...cur, ...visibleAdmissible])]
                    : cur.filter((name) => !visibleAdmissible.includes(name)),
                )
              }
            />
          </label>
          <span>{zh ? "机器" : "Machine"}</span>
          <span>{zh ? "位置" : "Location"}</span>
          <span>{zh ? "可达性" : "Reachability"}</span>
          <span>{zh ? "状态" : "State"}</span>
          <span className="join-col-action">{zh ? "操作" : "Action"}</span>
        </div>

        {!list ? (
          <div className="join-machines-empty muted" role="status">
            {error
              ? zh
                ? "机器列表读取失败…"
                : "Could not load machines…"
              : zh
                ? "正在读取机器…"
                : "Loading machines…"}
          </div>
        ) : visibleCount === 0 ? (
          <div className="join-machines-empty muted">
            {emptyMachinesHint(source, scanPhase, scanID, zh)}
          </div>
        ) : (
          <div className="join-machine-grid">
            {visibleScanned.map((machine) => {
              const canSelect = selectable(machine);
              return (
                <ScannedMachineCard
                  key={machine.name}
                  zh={zh}
                  machine={machine}
                  classes={list?.classes ?? {}}
                  clusterID={clusterID}
                  now={now}
                  selectable={canSelect}
                  checked={canSelect && ticked.includes(machine.name)}
                  onToggle={() => toggle(machine.name)}
                  onJoin={() => openJoinDialog([machine])}
                  onViewProgress={onViewProgress}
                />
              );
            })}
            {visibleManual.map((item) => (
              <ManualSSHRow
                key={item.record}
                zh={zh}
                item={item}
                site={site}
                onOpen={() => onOpenSSHJoin(item.record)}
              />
            ))}
          </div>
        )}

        {source !== "manual" && visibleScanned.length > 0 && visibleAdmissible.length === 0 && (
          <div className="join-no-selectable" role="status">
            <div>
              <strong>{zh ? "当前没有可加入的机器" : "No machine can join right now"}</strong>
              <small>
                {zh
                  ? "先看机器行里的具体原因；检查网络或机型口令后刷新，也可以直接改用其他方式。"
                  : "Check the reason on the machine; fix its network or class password and refresh, or use another method."}
              </small>
            </div>
            <div className="join-no-selectable-actions">
              <button
                type="button"
                className="secondary-button"
                onClick={() => onUseMethod("ssh")}
              >
                <Terminal size={14} />
                {zh ? "改用 SSH 入网" : "Use SSH join"}
              </button>
              <button
                type="button"
                className="secondary-button"
                onClick={() => onUseMethod("code")}
              >
                <KeyRound size={14} />
                {zh ? "生成入网码" : "Use a join code"}
              </button>
            </div>
          </div>
        )}

        {visibleAdmissible.length > 0 && (
          <footer className={`join-selection-bar${chosen.length ? " is-floating" : ""}`}>
            <div>
              <strong>
                {chosen.length > 0
                  ? zh
                    ? `已选 ${chosen.length} 台`
                    : `${chosen.length} selected`
                  : zh
                    ? "勾选多台可批量加入，或直接点击行尾「加入」"
                    : "Tick machines for batch join, or click Join on a row"}
              </strong>
              {chosen.length > 0 && (
                <button
                  type="button"
                  className="table-action-button"
                  onClick={() => setTicked([])}
                >
                  {zh ? "清空" : "Clear"}
                </button>
              )}
            </div>
            <button
              type="button"
              className="primary-button"
              onClick={() => openJoinDialog(chosen)}
              disabled={chosen.length === 0 || !clusterID}
            >
              {chosen.length > 0
                ? zh
                  ? `加入所选机器（${chosen.length}）`
                  : `Join selected (${chosen.length})`
                : zh
                  ? "加入所选机器"
                  : "Join selected machines"}
            </button>
          </footer>
        )}
      </section>

      {Object.keys(choices).length > 0 && (
        <details className="join-node-advanced astribot-disclosure">
          <summary>
            {zh ? "这几台和机型预设不一样的地方" : "Where these machines differ from their class"}
          </summary>
          <div className="form-grid astribot-input-group">
            {Object.entries(choices).map(([key, value]) => (
              <label key={key}>
                {key}
                <input
                  value={labels[key] ?? value}
                  onChange={(event) => setLabels((cur) => ({ ...cur, [key]: event.target.value }))}
                  maxLength={63}
                  autoComplete="off"
                />
              </label>
            ))}
          </div>
        </details>
      )}
      {error && (
        <div className="cert-error" role="alert">
          {error}
        </div>
      )}
      {dialogOpen && dialogMachines.length > 0 && (
        <JoinMachinesDialog
          zh={zh}
          clusterID={clusterID}
          clusterName={clusterName}
          machines={dialogMachines}
          classes={list?.classes ?? {}}
          labels={dialogLabels}
          canSubmitMachines={canSubmitMachines}
          onClose={() => {
            setDialogOpen(false);
            setDialogMachines([]);
          }}
          onJoined={async (joined) => {
            setTicked((cur) => cur.filter((name) => !joined.includes(name)));
            await load();
            // A refused machine stays in the dialog, to be corrected and submitted again.
            setDialogMachines((cur) => cur.filter((machine) => !joined.includes(machine.name)));
          }}
          onUseCode={() => {
            setDialogOpen(false);
            setDialogMachines([]);
            onUseMethod("code");
          }}
        />
      )}
    </>
  );
}
