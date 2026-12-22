import { useCallback, useEffect, useId, useRef, useState } from "react";
import { KeyRound, Plus, Server, ShieldCheck, Terminal } from "lucide-react";
import { ApiError } from "../../api";
import { nodeJoinsApi } from "../api";
import { RetryClear } from "../components/RetryClear";
import { StageList } from "../components/StageList";
import { useAction } from "../components/useAction";
import { useAutoRefresh } from "../../hooks";
import { tunnelEndpointProblem } from "../lib/clusterProvision";
import { joinStageLabel, nodeJoinView, type NodeJoin, type NodeJoinTarget } from "../lib/nodeJoin";
import { sshJoinFailure } from "../lib/siteNodeDisplay";
import { JoinAdvancedSummary, MethodGuide } from "./JoinMethodShared";

export function SSHJoin({
  zh,
  clusterID,
  initial,
  selectedOperation,
  prefill,
}: {
  zh: boolean;
  clusterID: string;
  initial?: string;
  // The record opened from the lists: a new object on each click, so opening the same one again shows it again.
  selectedOperation?: { record: string };
  prefill?: NodeJoinTarget;
}) {
  const advancedID = useId();
  const lang = zh ? "zh" : "en";
  const [form, setForm] = useState(() => ({
    address: prefill?.address ?? "",
    user: prefill?.user ?? "",
    password: "",
    sudoPassword: "",
    port: prefill?.port ?? "22",
    nodeName: prefill?.nodeName ?? "",
    tunnelEndpoint: "",
  }));
  const { pending, error, run } = useAction();
  const [pollError, setPollError] = useState("");
  const [joins, setJoins] = useState<NodeJoin[]>([]);
  const [selected, setSelected] = useState(initial ?? "");
  const chosen = useRef(Boolean(initial));
  const [cleared, setCleared] = useState<string[]>([]);

  useEffect(() => {
    if (!selectedOperation) return;
    chosen.current = true;
    setSelected(selectedOperation.record);
  }, [selectedOperation]);

  const update = (patch: Partial<typeof form>) => setForm((cur) => ({ ...cur, ...patch }));
  const port = Number(form.port);
  const endpointProblem = tunnelEndpointProblem(form.tunnelEndpoint, lang);
  const ready =
    clusterID &&
    form.address.trim() &&
    form.user.trim() &&
    form.password &&
    Number.isInteger(port) &&
    port >= 1 &&
    port <= 65535 &&
    !endpointProblem;

  const refresh = useCallback(async () => {
    try {
      const list = await nodeJoinsApi.list(clusterID);
      setJoins(list);
      setPollError("");
      if (!chosen.current) {
        chosen.current = true;
        setSelected(list.find((j) => j.status?.phase === "Running")?.metadata?.name ?? "");
      }
    } catch (reason) {
      setPollError((reason as Error).message);
    }
  }, [clusterID]);
  useAutoRefresh(refresh, 3000, [refresh]);

  const submit = async () => {
    if (pending || !ready) return;
    setCleared([]);
    await run(async () => {
      try {
        const made = await nodeJoinsApi.create({
          cluster_id: clusterID,
          address: form.address.trim(),
          user: form.user.trim(),
          password: form.password,
          ...(form.sudoPassword ? { sudo_password: form.sudoPassword } : {}),
          ...(port !== 22 ? { port } : {}),
          ...(form.nodeName.trim() ? { node_name: form.nodeName.trim() } : {}),
          ...(form.tunnelEndpoint.trim() ? { tunnel_endpoint: form.tunnelEndpoint.trim() } : {}),
        });
        chosen.current = true;
        setSelected(made.metadata?.name ?? "");
        await refresh();
      } catch (reason) {
        const code = reason instanceof ApiError ? (reason.body as { reason?: string } | undefined)?.reason : undefined;
        throw new Error(sshJoinFailure(code, (reason as Error).message, zh));
      } finally {
        update({ password: "", sudoPassword: "" });
      }
    });
  };

  const current = joins.find((j) => j.metadata?.name === selected);
  const view = current ? nodeJoinView(current, lang) : undefined;
  const phaseText = (j: NodeJoin) =>
    j.status?.phase === "Succeeded"
      ? zh ? "已入网" : "Joined"
      : j.status?.phase === "Failed"
        ? zh ? `停在 ${joinStageLabel(j.status.stage ?? "", lang)}` : `Stopped at ${joinStageLabel(j.status.stage ?? "", lang)}`
        : zh ? `进行中：${joinStageLabel(j.status?.stage ?? "", lang)}` : `Running: ${joinStageLabel(j.status?.stage ?? "", lang)}`;

  return (
    <section className="join-method-panel astribot-panel-card">
      <header className="join-method-head">
        <div>
          <h3>{zh ? "SSH 入网" : "SSH join"}</h3>
          <p>
            {zh
              ? "提供地址和 SSH 凭据，由 RLark 远程完成入网。支持 S1U 机器人、普通电脑和 GPU 服务器。"
              : "Provide an address and SSH credentials for RLark to join remotely. Works for S1U robots, ordinary computers and GPU servers."}
          </p>
        </div>
      </header>
      <div className="join-method-body">
        <div className="join-method-layout">
          <form className="join-method-form" onSubmit={(event) => { event.preventDefault(); void submit(); }}>
            <div className="join-method-fields astribot-input-group">
              <label>
                {zh ? "IP 地址" : "IP address"} *
                <input
                  value={form.address}
                  onChange={(event) => update({ address: event.target.value })}
                  maxLength={253}
                  autoComplete="off"
                  placeholder="10.11.107.154"
                  disabled={pending}
                />
              </label>
              <label>
                {zh ? "账号" : "Account"} *
                <input
                  value={form.user}
                  onChange={(event) => update({ user: event.target.value })}
                  maxLength={64}
                  autoComplete="off"
                  disabled={pending}
                />
              </label>
              <label>
                {zh ? "密码" : "Password"} *
                <input
                  type="password"
                  value={form.password}
                  onChange={(event) => update({ password: event.target.value })}
                  maxLength={4096}
                  autoComplete="new-password"
                  disabled={pending}
                />
              </label>
              <label>
                {zh ? "sudo 密码（可选）" : "sudo password (optional)"}
                <input
                  type="password"
                  value={form.sudoPassword}
                  onChange={(event) => update({ sudoPassword: event.target.value })}
                  maxLength={4096}
                  autoComplete="new-password"
                  disabled={pending}
                />
                <small>{zh ? "和 SSH 密码不同才填写。" : "Only enter when it differs from the SSH password."}</small>
              </label>
            </div>
            <details className="join-node-advanced join-form-advanced astribot-disclosure">
              <JoinAdvancedSummary
                zh={zh}
                hint={
                  endpointProblem
                    ? zh ? "请检查隧道端点" : "Check the tunnel endpoint"
                    : zh ? "节点名、SSH 端口和隧道端点" : "Node name, SSH port, and tunnel endpoint"
                }
              />
              <div className="join-method-fields astribot-input-group join-advanced-body join-ssh-advanced-fields">
                <div className="join-advanced-field">
                  <label htmlFor={`${advancedID}-name`}>{zh ? "节点名" : "Node name"}</label>
                  <input
                    id={`${advancedID}-name`}
                    aria-describedby={`${advancedID}-name-help`}
                    value={form.nodeName}
                    onChange={(event) => update({ nodeName: event.target.value })}
                    maxLength={253}
                    autoComplete="off"
                    placeholder={zh ? "默认使用机器主机名" : "Defaults to the machine hostname"}
                    disabled={pending}
                  />
                  <small id={`${advancedID}-name-help`}>
                    {zh ? "用于 Kubernetes 调度，入网后只能修改显示名。" : "Used for Kubernetes scheduling. After joining, you can edit the display name."}
                  </small>
                </div>
                <div className="join-advanced-field">
                  <label htmlFor={`${advancedID}-port`}>{zh ? "SSH 端口" : "SSH port"}</label>
                  <input
                    id={`${advancedID}-port`}
                    aria-describedby={`${advancedID}-port-help`}
                    type="number"
                    min={1}
                    max={65535}
                    value={form.port}
                    onChange={(event) => update({ port: event.target.value })}
                    disabled={pending}
                  />
                  <small id={`${advancedID}-port-help`}>{zh ? "默认使用 22。" : "Defaults to 22."}</small>
                </div>
                <div className="join-advanced-field join-ssh-tunnel-field">
                  <label htmlFor={`${advancedID}-endpoint`}>{zh ? "隧道公网端点（UDP）" : "Public tunnel endpoint (UDP)"}</label>
                  <input
                    id={`${advancedID}-endpoint`}
                    aria-invalid={!!endpointProblem}
                    aria-describedby={`${advancedID}-endpoint-help${endpointProblem ? ` ${advancedID}-endpoint-error` : ""}`}
                    value={form.tunnelEndpoint}
                    onChange={(event) => update({ tunnelEndpoint: event.target.value })}
                    maxLength={21}
                    autoComplete="off"
                    placeholder={zh ? "公网 IP:UDP 端口" : "Public IP:UDP port"}
                    disabled={pending}
                  />
                  <small id={`${advancedID}-endpoint-help`}>
                    {zh
                      ? "若机器需要先建隧道，通过公网端口转发接入，请填写分配给它的端点。留空使用机器 IP 和端口 51820。"
                      : "For machines that need a tunnel first through a public port forward, enter the assigned endpoint. Leave blank to use the machine IP and port 51820."}
                  </small>
                  {endpointProblem && (
                    <small className="join-advanced-error" id={`${advancedID}-endpoint-error`} role="alert">
                      {endpointProblem}
                    </small>
                  )}
                </div>
              </div>
            </details>
            {error && <div className="cert-error" role="alert">{error}</div>}
            {pollError && (
              <div className="cert-error" role="status">
                {zh ? `读不到入网记录：${pollError}` : `The joins cannot be read: ${pollError}`}
              </div>
            )}
            {cleared.length > 0 && (
              <ol className="provision-cleared">
                {cleared.map((step) => <li key={step}>{step}</li>)}
              </ol>
            )}
            <div className="join-method-actions">
              <button type="submit" className="primary-button" disabled={pending || !ready}>
                {pending ? (zh ? "提交中…" : "Starting…") : zh ? "一键入网" : "Join"}
              </button>
            </div>
          </form>
          <MethodGuide
            zh={zh}
            steps={[
              zh ? "登录并预检 x86" : "Log in and pre-check the computer",
              zh ? "安装组件、建立隧道" : "Install components and bring up the tunnel",
              zh ? "节点 Ready 并登记到 RLark" : "Node Ready and known to RLark",
            ]}
            notes={[
              { icon: <KeyRound size={14} />, text: zh ? "密码只用于这次 SSH 入网，不保存。" : "The password is used by this join only and kept nowhere." },
              { icon: <ShieldCheck size={14} />, text: zh ? "首次连接会记录主机指纹。" : "The host key is recorded on first connect." },
              { icon: <Terminal size={14} />, text: zh ? "分步入网；离开页面后服务端继续。" : "Joins in stages and continues on the server when this page is left." },
              { icon: <Plus size={14} />, text: zh ? "提交后机器出现在列表的“手动添加”里。" : "The machine appears under Manual in the list after submission." },
            ]}
          />
        </div>
        {joins.length > 0 && (
          <section className="join-method-records">
            <header className="join-method-records-head">
              <h4>{zh ? "最近 SSH 入网" : "Recent SSH joins"}</h4>
              <span>{zh ? `${joins.length} 条记录` : `${joins.length} records`}</span>
            </header>
            <div className="join-ssh-records">
              <div className="cert-list">
                {joins.map((j) => (
                  <div key={j.metadata?.name} className="cert-list-item">
                    <div
                      className={"cert-list-row" + (j === current ? " expanded" : "")}
                      onClick={() => {
                        chosen.current = true;
                        setSelected(j === current ? "" : j.metadata?.name ?? "");
                      }}
                    >
                      <span className="cert-list-icon"><Server size={15} /></span>
                      <span className="cert-list-name">{j.spec.nodeName} · {j.spec.machine.address}</span>
                      <small className={"cert-list-date" + (j.status?.phase === "Failed" ? " cert-error" : "")}>
                        {phaseText(j)}
                      </small>
                    </div>
                    {j === current && view && (
                      <div className="provision-progress">
                        <small className="muted">
                          {zh
                            ? `主机指纹 ${j.status?.hostKey ?? ""} · 由 ${j.spec.requestedBy ?? ""} 发起`
                            : `Host key ${j.status?.hostKey ?? ""} · by ${j.spec.requestedBy ?? ""}`}
                        </small>
                        <StageList stages={view.stages} zh={zh} />
                        <RetryClear
                          zh={zh}
                          view={view}
                          clearReach={zh ? "要登录机器撤掉隧道" : "to take the tunnel away"}
                          user={j.spec.machine.user}
                          pending={pending}
                          run={run}
                          showSudo={j.metadata?.annotations?.["station.rlark.io/machine-type"] === "Server"}
                          retry={async (user, password, sudoPassword) => {
                            await nodeJoinsApi.retry(selected, password, user, sudoPassword);
                            await refresh();
                          }}
                          clear={async (user, password, machineGone, sudoPassword) => {
                            setCleared(await nodeJoinsApi.clear(selected, password, user, machineGone, sudoPassword));
                            setSelected("");
                            await refresh();
                          }}
                          clearNote={
                            view.phase === "Succeeded"
                              ? zh
                                ? "清掉这条记录。节点还在集群里；要删节点，到场站节点页删。"
                                : "Clear this record. The node stays in its cluster; remove it on the Site Nodes page."
                              : zh
                                ? "不从这一步重试（机器或名字填错）：清掉这次入网。还没执行入网码的，撤掉这次的 Hub 声明和机器上的隧道；已执行的，按名字删除节点。之后可以重新入网。"
                                : "Not retrying (a wrong machine or name): clear this join. Before its code's line ran, its hub declaration and the tunnel on the machine go; after, the node is removed by name. Then it can join again."
                          }
                          clearLabel={
                            view.phase === "Succeeded"
                              ? zh ? "清掉这条记录" : "Clear this record"
                              : zh ? "清掉这次入网" : "Clear this join"
                          }
                        />
                      </div>
                    )}
                  </div>
                ))}
              </div>
            </div>
          </section>
        )}
      </div>
    </section>
  );
}
