import { useCallback, useEffect, useRef, useState } from "react";
import { ChevronDown, KeyRound, Plus, RefreshCw, Search, Terminal } from "lucide-react";
import { machinesApi, nodeJoinsApi } from "../api";
import { DiscoveryScanControl, useDiscoveryScan } from "../components/DiscoveryScan";
import { useAction } from "../components/useAction";
import { useAutoRefresh } from "../../hooks";
import { joinStageLabel, type NodeJoin } from "../lib/nodeJoin";
import { machineJoinProgress } from "../lib/machineJoin";

import {type Reach} from "../lib/machine.js";
import {type NodeClassAccess} from "../lib/machine.js";
import {type MachineList} from "../lib/machine.js";
import {type Machine} from "../lib/machine.js";
import {unseenFor} from "../lib/machine.js";
import {seenTime} from "../lib/machine.js";
import {scanJoinMachines} from "../lib/machine.js";
import {reachLabel} from "../lib/machine.js";
import {machineUnseen} from "../lib/machine.js";
import {machineStateLabel} from "../lib/machine.js";
import {machineReach} from "../lib/machine.js";
import {machineNotTickable} from "../lib/machine.js";
import {machineLabelChoices} from "../lib/machine.js";
import {machineClassAccess} from "../lib/machine.js";
import {hasRegisteredRobotClass} from "../lib/machine.js";
import {classPasswordLabel} from "../lib/machine.js";
import { JoinMachinesDialog } from "./JoinMachinesDialog";
import type { JoinMethod } from "./JoinMethodShared";

type MachineSource = "all" | "scanned" | "manual";
type MachineKindFilter = "all" | "Robot" | "Server" | "Unknown";
type ManualJoinRow = {
  join: NodeJoin;
  record: string;
  name: string;
  address: string;
  user: string;
  phase: string;
  stage: string;
};

const machineKindLabel = (kind: Machine["machine_type"], zh: boolean) =>
  ({ Robot: zh ? "机器人" : "Robot", Server: zh ? "服务器" : "Server", Unknown: zh ? "类型待确认" : "Unclassified" })[kind];

function ClassPasswords({
  zh,
  name,
  access,
  onSaved,
}: {
  zh: boolean;
  name: string;
  access: NodeClassAccess;
  onSaved: () => Promise<unknown>;
}) {
  const [editing, setEditing] = useState(false);
  const [password, setPassword] = useState("");
  const [sudo, setSudo] = useState("");
  const { pending, error, run } = useAction();
  const open = editing || !access.node.configured;

  const save = () =>
    run(async () => {
      await machinesApi.setClassAccess(name, {
        node_password: password,
        ...(sudo ? { sudo_password: sudo } : {}),
      });
      setPassword("");
      setSudo("");
      setEditing(false);
      await onSaved();
    });

  return (
    <div className="join-class-access">
      <div className="join-class-access-state">
        <strong>{zh ? `机型 ${name}` : `Class ${name}`}</strong>
        <span>
          {zh ? "Orin 口令：" : "Entry device password: "}
          <span className={access.entry.configured ? "" : "join-missing"}>
            {classPasswordLabel(access.entry, zh)}
          </span>
        </span>
        <span>
          {zh ? "x86 口令：" : "Computer password: "}
          <span className={access.node.configured ? "" : "join-missing"}>
            {classPasswordLabel(access.node, zh)}
          </span>
        </span>
        {access.node.configured && !editing && (
          <button type="button" className="secondary-button" onClick={() => setEditing(true)}>
            {zh ? "更改" : "Change"}
          </button>
        )}
      </div>
      {!access.entry.configured && (
        <small className="muted">
          {zh
            ? `Orin 口令在“密钥”里的 ${access.entry.secret}（键 ${access.entry.key}）录入。`
            : `The entry device's password is entered under Secrets, in ${access.entry.secret} (key ${access.entry.key}).`}
        </small>
      )}
      {open && (
        <form onSubmit={(event) => { event.preventDefault(); void save(); }}>
          <div className="form-grid astribot-input-group">
            <label>
              {zh ? "x86 登录口令" : "Computer login password"}
              <input
                type="password"
                value={password}
                onChange={(event) => setPassword(event.target.value)}
                maxLength={256}
                autoComplete="new-password"
              />
            </label>
            <label>
              {zh ? "sudo 口令（和登录口令相同就不填）" : "sudo password (empty: the login password)"}
              <input
                type="password"
                value={sudo}
                onChange={(event) => setSudo(event.target.value)}
                maxLength={256}
                autoComplete="new-password"
              />
            </label>
          </div>
          <small className="muted">
            {zh
              ? "每个机型填一次，存进 RLark 的密钥，之后只显示有没有、不显示内容。没填之前 RLark 不登录这个机型的机器，它们也不能勾选。"
              : "Entered once for the class and kept as an RLark secret; afterwards only whether it is there is shown. Until then RLark logs in to no machine of the class and none can be ticked."}
          </small>
          {error && <div className="cert-error" role="alert">{error}</div>}
          <div className="join-node-actions">
            {editing && (
              <button
                type="button"
                className="secondary-button"
                onClick={() => { setEditing(false); setPassword(""); setSudo(""); }}
                disabled={pending}
              >
                {zh ? "取消" : "Cancel"}
              </button>
            )}
            <button type="submit" className="primary-button" disabled={pending || !password}>
              {pending ? (zh ? "保存中…" : "Saving…") : zh ? "保存" : "Save"}
            </button>
          </div>
        </form>
      )}
    </div>
  );
}

function ReachCell({ zh, reach, machine, now }: { zh: boolean; reach: Reach; machine: Machine; now: number }) {
  const looked = machine.inspected_at
    ? zh
      ? `检查于 ${seenTime(machine.inspected_at, now)}`
      : `checked ${seenTime(machine.inspected_at, now)}`
    : "";
  const title = [reach.reason, reach.state === "fail" ? machine.message : "", looked]
    .filter(Boolean)
    .join(zh ? "；" : "; ");
  const pill = { ok: "status-online", fail: "status-failed", checking: "status-pending", unknown: "" }[reach.state];
  return (
    <span className="join-reach-cell" title={title}>
      {pill ? (
        <span className={`status ${pill}`}>
          <i />
          {reachLabel(reach.state, zh)}
        </span>
      ) : (
        <span className="muted">{reachLabel(reach.state, zh)}</span>
      )}
      {reach.state !== "ok" && (
        <small className={reach.state === "fail" ? "join-missing join-reach-reason" : "muted join-reach-reason"}>
          {reach.reason}
        </small>
      )}
      {reach.state === "ok" && looked && <small className="muted join-reach-reason">{looked}</small>}
    </span>
  );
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
  const [dialogFromBatch, setDialogFromBatch] = useState(false);
  const [accessOpen, setAccessOpen] = useState<boolean>();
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
  useAutoRefresh(load, joining || joinRunning ? 3000 : 10000, [joining, joinRunning, site, clusterID]);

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
  const chosen = scanned.filter((machine) => selectable(machine) && ticked.includes(machine.name));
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
  const visibleAdmissible = visibleScanned.filter(selectable).map((machine) => machine.name);
  const visibleCount = visibleScanned.length + visibleManual.length;
  const scanClasses = machineClassAccess(list?.classes ?? {});
  const allClassesConfigured =
    scanClasses.length > 0 && scanClasses.every(({ access }) => access.node.configured);
  const labelOverrides = Object.fromEntries(
    Object.entries(labels)
      .filter(([key, value]) => key in choices && value.trim() && value.trim() !== choices[key])
      .map(([key, value]) => [key, value.trim()]),
  );
  const toggle = (name: string) =>
    setTicked((cur) => (cur.includes(name) ? cur.filter((item) => item !== name) : [...cur, name]));
  const openJoinDialog = (targets: Machine[], fromBatch: boolean) => {
    setDialogMachines(targets);
    setDialogFromBatch(fromBatch);
    setDialogOpen(true);
  };

  return (
    <>
      <section className="join-panel astribot-panel-card join-machines-panel" aria-busy={!list}>
        <header className="join-panel-head">
          <div className="join-panel-title">
            <h3>
              {zh ? "未加入的机器" : "Machines that have not joined"}{" "}
              <span className="count-pill">{visibleCount}{zh ? " 台" : ""}</span>
            </h3>
            <p>
              {zh ? (
                <>扫描发现 <strong>{scanned.length}</strong> 台 · 手动入网 <strong>{manual.length}</strong> 台</>
              ) : (
                <>Scanned: <strong>{scanned.length}</strong> · Manual joins: <strong>{manual.length}</strong></>
              )}
            </p>
          </div>
          <div className="join-panel-tools">
            <DiscoveryScanControl
              {...discovery}
              zh={zh}
              disabledReason={!scanEnabled ? (zh ? "请先配置站点扫描" : "Configure site discovery first") : undefined}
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

        <details
          className={`join-class-access-panel astribot-disclosure${allClassesConfigured ? " is-ready" : scanClasses.length ? " is-warn" : ""}`}
          open={accessOpen ?? (scanClasses.length > 0 && !allClassesConfigured)}
          onToggle={(event) => setAccessOpen(event.currentTarget.open)}
        >
          <summary>
            <span className="join-class-access-title">
              <KeyRound size={14} />
              {zh ? "机型登录凭据" : "Scanned-machine credentials"}
            </span>
            <span className="join-class-access-summary">
              {scanClasses.length
                ? scanClasses
                    .map(
                      ({ name, access }) =>
                        `${name === "s1u" ? "S1U" : name} ${access.node.configured ? (zh ? "已配置" : "configured") : zh ? "未配置" : "missing"}`,
                    )
                    .join(" · ")
                : zh
                  ? "没有声明登录方式的机型"
                  : "No NodeClass declares access"}
            </span>
            <span className="join-class-access-state">
              <span className={`status ${allClassesConfigured ? "status-online" : "status-pending"}`}>
                <i />
                {allClassesConfigured
                  ? zh ? "凭据已配置" : "Credentials configured"
                  : scanClasses.length
                    ? zh ? "有未配置" : "Needs setup"
                    : zh ? "无凭据" : "No credentials"}
              </span>
              <ChevronDown className="astribot-disclosure-chevron" size={14} aria-hidden="true" />
            </span>
          </summary>
          <div className="join-class-access-body">
            {scanClasses.length ? (
              scanClasses.map(({ name, access }) => (
                <ClassPasswords key={name} zh={zh} name={name} access={access} onSaved={() => load()} />
              ))
            ) : (
              <p className="muted">
                {zh
                  ? "没有声明登录方式的机型；扫描到的机器无法自动登录。"
                  : "No NodeClass declares how to log in; scanned machines cannot be joined automatically."}
              </p>
            )}
            <p className="join-class-access-note">
              {zh
                ? "手动添加的普通电脑/GPU 不使用机型凭据；它们用 SSH 表单里的账号和口令。"
                : "Manually added computers/GPUs do not use class credentials; their SSH account and password are in the SSH form."}
            </p>
          </div>
        </details>

        <div className="join-machine-filters">
          <div className="join-filter-groups">
            <div className="join-machine-filter" role="group" aria-label={zh ? "机器来源" : "Machine source"}>
              <button type="button" className={source === "all" ? "is-active" : ""} onClick={() => setSource("all")}>
                {zh ? "全部" : "All"} <span>{scanned.length + manual.length}</span>
              </button>
              <button type="button" className={source === "scanned" ? "is-active" : ""} onClick={() => setSource("scanned")}>
                {zh ? "扫描发现" : "Scanned"} <span>{scanned.length}</span>
              </button>
              <button type="button" className={source === "manual" ? "is-active" : ""} onClick={() => setSource("manual")}>
                {zh ? "手动添加" : "Manual"} <span>{manual.length}</span>
              </button>
            </div>
            {source !== "manual" && (
              <div className="join-machine-filter" role="group" aria-label={zh ? "机器类型" : "Machine type"}>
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
              checked={visibleAdmissible.length > 0 && visibleAdmissible.every((name) => ticked.includes(name))}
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
              ? zh ? "机器列表读取失败…" : "Could not load machines…"
              : zh ? "正在读取机器…" : "Loading machines…"}
          </div>
        ) : visibleCount === 0 ? (
          <div className="join-machines-empty muted">
            {source === "manual"
              ? zh
                ? "没有手动添加的机器。点击右上角“添加普通电脑/GPU”打开 SSH 入网表单。"
                : "No manually added machines. Use Add computer/GPU to open the SSH form."
              : discovery.scan?.phase === "Running"
                ? zh ? "正在等待 Hub 返回发现结果…" : "Waiting for Hub scan results…"
                : !scanID
                  ? zh
                    ? "点击右上角「开始扫描」查找此站点的未入网机器。"
                    : "Select Start scan above to find unjoined machines at this site."
                  : zh
                    ? "没有符合筛选条件的近期结果。可重新扫描、调整筛选或使用 SSH 入网。"
                    : "No recent scan results match. Scan again, adjust filters, or join over SSH."}
          </div>
        ) : (
          <div className="join-machine-grid">
            {visibleScanned.map((machine) => {
              const hasClassMatch = hasRegisteredRobotClass(machine, list?.classes ?? {});
              const reach = hasClassMatch ? machineReach(machine, zh) : undefined;
              const why =
                machine.admissible && machine.problem
                  ? machineStateLabel(machine, zh)
                  : hasClassMatch
                    ? machineNotTickable(machine, zh)
                    : "";
              const inProgress = machine.joining && machine.admit_cluster_id === clusterID;
              const checked = selectable(machine) && ticked.includes(machine.name);
              return (
                <article
                  className={`join-machine-card${machine.admissible ? "" : " is-disabled"}${inProgress ? " is-joining" : ""}${checked ? " is-selected" : ""}`}
                  key={machine.name}
                >
                  <label className="join-machine-check">
                    <input
                      type="checkbox"
                      aria-label={machine.serial || machine.name}
                      title={why || undefined}
                      checked={checked}
                      disabled={!selectable(machine)}
                      onChange={() => toggle(machine.name)}
                    />
                  </label>
                  <div className="join-machine-identity">
                    <strong title={machine.serial || machine.name}>
                      {machine.body_serial || machine.serial || machine.name}
                    </strong>
                    <small>
                      {machine.node_class || (zh ? "无 NodeClass" : "No NodeClass")} ·{" "}
                      <span className="mono" title={machine.host_key}>
                        {machine.mac || machine.host_key || "—"}
                      </span>
                      <span className="join-source-tag">{zh ? "扫描" : "scanned"}</span>
                    </small>
                    <span
                      className={`join-machine-kind is-${machine.machine_type.toLowerCase()}`}
                      title={
                        machine.identity_reason ||
                        (machine.machine_type === "Unknown"
                          ? zh
                            ? "只发现 SSH 入口，入网时确认设备类型。"
                            : "Only SSH was discovered. Confirm the device type when joining."
                          : undefined)
                      }
                    >
                      {machineKindLabel(machine.machine_type, zh)}
                      {machine.machine_model ? ` · ${machine.machine_model}` : ""}
                      {machine.identity_verified === "False"
                        ? zh ? " · 身份不匹配" : " · identity mismatch"
                        : ""}
                    </span>
                  </div>
                  <div className="join-machine-location">
                    <strong>{machine.site || "—"}</strong>
                    <small className="mono">{machine.address || "—"}</small>
                    <small>
                      {zh ? "最近发现" : "Seen"} {seenTime(machine.last_seen, now)}
                      {machineUnseen(machine, now) && (
                        <span className="join-missing"> · {unseenFor(machine.last_seen, now, zh)}</span>
                      )}
                    </small>
                  </div>
                  <div className="join-machine-reach">
                    {reach ? (
                      <>
                        <div className="join-reach-pair">
                          <div>
                            <small>Orin {zh ? "上联" : "entry"}</small>
                            <ReachCell zh={zh} reach={reach.orin} machine={machine} now={now} />
                          </div>
                          <div>
                            <small>x86 {zh ? "计算机" : "computer"}</small>
                            <ReachCell zh={zh} reach={reach.x86} machine={machine} now={now} />
                          </div>
                        </div>
                        {!inProgress && machine.phase === "Admitted" && (
                          <small className="join-reach-reason">
                            {zh ? "入网停住了，点击加入可重新发起入网" : "Its join stopped: click Join to retry"}
                          </small>
                        )}
                      </>
                    ) : machine.port ? (
                      <small className="muted">SSH · {zh ? `端口 ${machine.port}` : `port ${machine.port}`}</small>
                    ) : null}
                  </div>
                  <div className="join-machine-state">
                    {inProgress ? (
                      <span className="status status-pending"><i />{zh ? "已在入网中" : "Joining"}</span>
                    ) : machine.admissible ? (
                      <span className="status status-online"><i />{zh ? "可加入" : "Ready to join"}</span>
                    ) : (
                      <span className="status status-failed"><i />{zh ? "暂不可加入" : "Cannot join yet"}</span>
                    )}
                    {why && <small className="join-machine-blocker">{why}</small>}
                    {machine.node_name && <small className="muted join-machine-node">{machine.node_name}</small>}
                  </div>
                  <div className="join-machine-action">
                    {inProgress ? (
                      <button type="button" className="table-action-button" onClick={onViewProgress}>
                        {zh ? "查看进度" : "View progress"}
                      </button>
                    ) : machine.admissible ? (
                      <button
                        type="button"
                        className="table-action-button is-primary"
                        disabled={!clusterID}
                        onClick={() => openJoinDialog([machine], false)}
                      >
                        {zh ? "加入" : "Join"}
                      </button>
                    ) : (
                      <span className="muted">—</span>
                    )}
                  </div>
                </article>
              );
            })}
            {visibleManual.map((item) => (
              <article className="join-machine-card is-manual" key={item.record}>
                <span className="join-machine-check join-machine-check-empty" aria-hidden="true">—</span>
                <div className="join-machine-identity">
                  <strong>{item.address}</strong>
                  <small>
                    {item.user}@{item.address}
                    <span className="join-source-tag">{zh ? "手动" : "manual"}</span>
                  </small>
                </div>
                <div className="join-machine-location">
                  <strong>{site || "—"}</strong>
                  <small>{zh ? "SSH 手动添加" : "Added over SSH"}</small>
                </div>
                <div className="join-machine-reach">
                  <span className={`status ${item.phase === "Failed" ? "status-failed" : "status-pending"}`}>
                    <i />
                    {item.phase === "Failed" ? (zh ? "SSH 停住" : "SSH stopped") : zh ? "SSH 进行中" : "SSH joining"}
                  </span>
                  {item.stage && (
                    <small className="join-reach-reason">
                      {item.phase === "Failed"
                        ? zh ? `停在 ${item.stage}` : `Stopped at ${item.stage}`
                        : zh ? `当前 ${item.stage}` : `At ${item.stage}`}
                    </small>
                  )}
                </div>
                <div className="join-machine-state">
                  <span className={`status ${item.phase === "Failed" ? "status-failed" : "status-pending"}`}>
                    <i />
                    {item.phase === "Failed" ? (zh ? "失败" : "Failed") : zh ? "进行中" : "Running"}
                  </span>
                  {item.name !== item.address && <small className="muted join-machine-node">{item.name}</small>}
                </div>
                <div className="join-machine-action">
                  <button type="button" className="table-action-button" onClick={() => onOpenSSHJoin(item.record)}>
                    {zh ? "打开 SSH 记录" : "Open SSH record"}
                  </button>
                </div>
              </article>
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
              <button type="button" className="secondary-button" onClick={() => onUseMethod("ssh")}>
                <Terminal size={14} />
                {zh ? "改用 SSH 入网" : "Use SSH join"}
              </button>
              <button type="button" className="secondary-button" onClick={() => onUseMethod("code")}>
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
                  ? zh ? `已选 ${chosen.length} 台` : `${chosen.length} selected`
                  : zh ? "勾选多台可批量加入，或直接点击行尾「加入」" : "Tick machines for batch join, or click Join on a row"}
              </strong>
              {chosen.length > 0 && (
                <button type="button" className="table-action-button" onClick={() => setTicked([])}>
                  {zh ? "清空" : "Clear"}
                </button>
              )}
            </div>
            <button
              type="button"
              className="primary-button"
              onClick={() => openJoinDialog(chosen, true)}
              disabled={chosen.length === 0 || !clusterID}
            >
              {chosen.length > 0
                ? zh ? `加入所选机器（${chosen.length}）` : `Join selected (${chosen.length})`
                : zh ? "加入所选机器" : "Join selected machines"}
            </button>
          </footer>
        )}
      </section>

      {Object.keys(choices).length > 0 && (
        <details className="join-node-advanced astribot-disclosure">
          <summary>{zh ? "这几台和机型预设不一样的地方" : "Where these machines differ from their class"}</summary>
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
      {error && <div className="cert-error" role="alert">{error}</div>}
      {dialogOpen && dialogMachines.length > 0 && (
        <JoinMachinesDialog
          zh={zh}
          clusterID={clusterID}
          clusterName={clusterName}
          machines={dialogMachines}
          classes={list?.classes ?? {}}
          labels={labelOverrides}
          canSubmitMachines={canSubmitMachines}
          onClose={() => {
            setDialogOpen(false);
            setDialogMachines([]);
            if (dialogFromBatch) setTicked([]);
          }}
          onJoined={async () => {
            const joinedNames = new Set(dialogMachines.map((item) => item.name));
            setTicked((cur) => cur.filter((name) => !joinedNames.has(name)));
            await load();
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
