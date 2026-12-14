import { useCallback, useEffect, useId, useRef, useState } from "react";
import { KeyRound, RefreshCw, ShieldCheck, Terminal } from "lucide-react";
import { machinesApi, nodeAdmissionsApi, robotModelsApi, type RobotModelItem } from "../api";
import { useAction } from "../components/useAction";
import { useAutoRefresh } from "../../hooks";
import {parseLabelLines, parseTaintLines, robotIDOfNode, robotTaint, type IssuedNodeAdmission, type NodeAdmission} from "../lib/siteNodeDisplay";
import {type MachineList} from "../lib/machine.js";
import { IssuedJoinCode, JoinAdvancedSummary, MethodGuide, ttlOptions } from "./JoinMethodShared";

type ClassProfile = MachineList["classes"][string];

function classModel(profile: ClassProfile | undefined): string {
  return profile?.model || profile?.labels?.["rlark.io/robot-model"] || "";
}

const admissionStates = {
  Joined: { label: ["已加入", "Joined"], tone: "status-online" },
  Pending: { label: ["待使用", "Waiting"], tone: "status-pending" },
  Expired: { label: ["已过期", "Expired"], tone: "status-failed" },
  Redeemed: { label: ["已兑换", "Redeemed"], tone: "status-pending" },
} as const;

export function JoinCode({
  zh,
  clusterID,
  reissued,
}: {
  zh: boolean;
  clusterID: string;
  reissued?: IssuedNodeAdmission;
}) {
  const advancedID = useId();
  const advanced = useRef<HTMLDetailsElement>(null);
  const [form, setForm] = useState({
    nodeName: "",
    kind: "Robot" as "Robot" | "Server",
    site: "",
    ttl: 7200,
    public: false,
    robotID: "",
    robotModel: "",
    nodeClass: "",
    labels: undefined as string | undefined,
    taints: undefined as string | undefined,
    address: "",
    uplink: "",
  });
  const { pending, error, run } = useAction();
  const [issued, setIssued] = useState(reissued);
  const [admissions, setAdmissions] = useState<NodeAdmission[]>([]);
  const [robotModels, setRobotModels] = useState<RobotModelItem[]>([]);
  const [classProfiles, setClassProfiles] = useState<MachineList["classes"]>({});

  const refreshAdmissions = useCallback(async () => {
    const result = await nodeAdmissionsApi.list(clusterID);
    setAdmissions(result.items.filter((admission) => !admission.ssh_login));
  }, [clusterID]);

  useEffect(() => {
    void Promise.all([robotModelsApi.list(), machinesApi.list()]).then(
      ([models, machines]) => {
        setRobotModels(models.items);
        setClassProfiles(machines.classes);
      },
      () => {},
    );
  }, []);
  useAutoRefresh(refreshAdmissions, 10000, [clusterID]);

  const update = (patch: Partial<typeof form>) => setForm((cur) => ({ ...cur, ...patch }));
  const langIdx = zh ? 0 : 1;
  const robot = form.kind === "Robot";
  const robotID = form.robotID.trim() || robotIDOfNode(form.nodeName);
  const profile = classProfiles[form.nodeClass];
  const model = classModel(profile) || form.robotModel;
  const profileLabels = profile?.labels ?? {};
  const defaultRobotLabels = Object.entries({
    ...profileLabels,
    "rlark.io/node-category": "robot",
    ...(model ? { "rlark.io/robot-model": model } : {}),
    ...(robotID ? { "rlark.io/robot-id": robotID } : {}),
  })
    .map(([key, value]) => `${key}=${value}`)
    .join("\n");
  const labelText = form.labels ?? (robot ? defaultRobotLabels : "");
  const taintText = form.taints ?? (robot ? robotTaint : "");
  const labels = parseLabelLines(labelText);
  const taints = parseTaintLines(taintText);
  const schedulingInvalid = Boolean(labels.error || taints.error);
  useEffect(() => {
    if (schedulingInvalid && advanced.current) advanced.current.open = true;
  }, [schedulingInvalid]);

  const advancedHint = schedulingInvalid
    ? zh ? "请检查节点标签或污点" : "Check node labels or taints"
    : robot
      ? zh ? "机器人编号、网络与节点调度" : "Robot ID, network, and scheduling"
      : zh ? "网络与节点调度" : "Network and scheduling";
  const robotProfileMissing = robot && (!model || !form.nodeClass);
  const ready = clusterID && form.nodeName.trim() && !robotProfileMissing && !labels.error && !taints.error;

  const submit = () =>
    !pending &&
    ready &&
    run(async () => {
      const answer = await nodeAdmissionsApi.issue({
        cluster_id: clusterID,
        node_name: form.nodeName.trim(),
        ...(form.site.trim() ? { site: form.site.trim() } : {}),
        ...(form.address.trim() ? { address: form.address.trim() } : {}),
        ...(form.uplink.trim() ? { uplink: form.uplink.trim() } : {}),
        ...(robot
          ? { node_class: form.nodeClass, machine: { category: "Robot" as const, model } }
          : { machine: { category: "Server" as const } }),
        ...(Object.keys(labels.labels).length ? { labels: labels.labels } : {}),
        ...(taints.taints.length ? { taints: taints.taints } : {}),
        ttl_seconds: form.ttl,
        ...(form.public ? { public: true } : {}),
      });
      setIssued(answer);
      await refreshAdmissions();
    });

  const admissionState = (admission: NodeAdmission) => {
    const key =
      admission.state === "Joined"
        ? "Joined"
        : admission.state === "Pending"
          ? "Pending"
          : admission.state === "Expired" || admission.stuck
            ? "Expired"
            : "Redeemed";
    return { label: admissionStates[key].label[langIdx], tone: admissionStates[key].tone };
  };

  const notes = [
    { icon: <KeyRound size={14} />, text: zh ? "RLark 只保存入网码的哈希。" : "Only the code's hash is kept." },
    { icon: <RefreshCw size={14} />, text: zh ? "同名节点再发码会替换原来的入网记录。" : "A new code for a node replaces its admission." },
    { icon: <Terminal size={14} />, text: zh ? "等待使用不代表已入网；执行命令后才开始。" : "Waiting does not mean joined; the join starts after the command runs." },
    ...(!robot
      ? [{ icon: <ShieldCheck size={14} />, text: zh ? "目标机需要能够访问 Station API，并能使用 sudo 执行安装命令。" : "The target machine must be able to reach the Station API and run the installer with sudo." }]
      : []),
  ];

  return (
    <section className="join-method-panel astribot-panel-card">
      <header className="join-method-head">
        <div>
          <h3>{zh ? "入网码" : "Join code"}</h3>
          <p>
            {zh
              ? "为机器人或普通 Linux 服务器生成一次性入网码，在目标机执行命令。"
              : "Generate a one-time join code for a robot or a Linux server and run the command on the target machine."}
          </p>
        </div>
      </header>
      <div className="join-method-body">
        <div className="join-method-layout">
          <form className="join-method-form" onSubmit={(event) => { event.preventDefault(); void submit(); }}>
            <div className="join-method-fields astribot-input-group">
              <label>
                {zh ? "节点名" : "Node name"} *
                <input
                  value={form.nodeName}
                  onChange={(event) => update({ nodeName: event.target.value })}
                  maxLength={253}
                  autoComplete="off"
                  placeholder={robot ? "s1u-09-x86" : "office-server-01"}
                />
                <small className="muted">
                  {zh
                    ? "Kubernetes 节点名（调度用，加入后不可改，之后只能改显示名）"
                    : "The Kubernetes Node name (used for scheduling; it cannot change after the join, only the display name can)"}
                </small>
              </label>
              <label>
                {zh ? "机器类型" : "Machine kind"}
                <select
                  value={form.kind}
                  onChange={(event) =>
                    update({ kind: event.target.value as "Robot" | "Server", labels: undefined, taints: undefined })
                  }
                >
                  <option value="Robot">Robot · {zh ? "机器人" : "Robot"}</option>
                  <option value="Server">Server · {zh ? "普通服务器" : "Server"}</option>
                </select>
              </label>
              {robot && (
                <>
                  <label>
                    {zh ? "机器人型号 *" : "Robot model *"}
                    <select
                      value={model || form.robotModel}
                      onChange={(event) => {
                        const matching =
                          Object.entries(classProfiles).find(([, item]) => classModel(item) === event.target.value)?.[0] ?? "";
                        update({ robotModel: event.target.value, nodeClass: matching, labels: undefined });
                      }}
                    >
                      <option value="">{zh ? "选择型号" : "Select model"}</option>
                      {robotModels.map((item) => (
                        <option key={item.name} value={item.name}>{item.displayName || item.name}</option>
                      ))}
                    </select>
                  </label>
                  <label>
                    {zh ? "机器人配置（NodeClass）*" : "Robot profile (NodeClass) *"}
                    <select
                      value={form.nodeClass}
                      onChange={(event) => {
                        const item = classProfiles[event.target.value];
                        update({ nodeClass: event.target.value, robotModel: classModel(item) || form.robotModel, labels: undefined });
                      }}
                    >
                      <option value="">{zh ? "选择 NodeClass" : "Select NodeClass"}</option>
                      {Object.entries(classProfiles)
                        .filter(([, item]) => {
                          const itemModel = classModel(item);
                          return (item.kind === "Robot" || Boolean(itemModel)) && (!form.robotModel || itemModel === form.robotModel);
                        })
                        .map(([name, item]) => (
                          <option key={name} value={name}>{name}{item.model ? ` · ${item.model}` : ""}</option>
                        ))}
                    </select>
                  </label>
                </>
              )}
              <label>
                {zh ? "场站" : "Site"}
                <input
                  value={form.site}
                  onChange={(event) => update({ site: event.target.value })}
                  maxLength={63}
                  autoComplete="off"
                  placeholder={zh ? "留空则使用集群所在场站" : "Defaults to the cluster's site"}
                />
              </label>
              <label>
                {zh ? "入网码有效期" : "Code valid for"}
                <select value={form.ttl} onChange={(event) => update({ ttl: Number(event.target.value) })}>
                  {ttlOptions.map((option) => (
                    <option key={option.seconds} value={option.seconds}>{zh ? option.zh : option.en}</option>
                  ))}
                </select>
              </label>
              <label>
                {zh ? "机器在哪" : "Where the machine is"}
                <select
                  value={form.public ? "public" : "site"}
                  onChange={(event) => update({ public: event.target.value === "public" })}
                >
                  <option value="site">{zh ? "场站的网络里" : "On a site's network"}</option>
                  <option value="public">{zh ? "只能上公网（经公网枢纽入网）" : "On the Internet only (through a public hub)"}</option>
                </select>
              </label>
            </div>
            <details className="join-node-advanced join-form-advanced astribot-disclosure" ref={advanced}>
              <JoinAdvancedSummary zh={zh} hint={advancedHint} />
              <div className="join-advanced-body join-code-advanced-body">
                {robot && (
                  <fieldset className="join-code-advanced-group">
                    <legend>{zh ? "机器人标识" : "Robot identity"}</legend>
                    <div className="join-method-fields astribot-input-group join-code-advanced-fields">
                      <label>
                        {zh ? "机器人编号" : "Robot ID"}
                        <input
                          value={form.robotID}
                          onChange={(event) => update({ robotID: event.target.value, labels: undefined })}
                          maxLength={63}
                          autoComplete="off"
                          placeholder={robotIDOfNode(form.nodeName) || "robot-01"}
                        />
                        <small>{zh ? "留空时从节点名推导。" : "Derived from the node name when left blank."}</small>
                      </label>
                    </div>
                  </fieldset>
                )}
                <fieldset className="join-code-advanced-group">
                  <legend>{zh ? "网络" : "Network"}</legend>
                  <div className="join-method-fields astribot-input-group join-code-advanced-fields">
                    <label>
                      {zh ? "固定隧道地址" : "Pinned tunnel address"}
                      <input
                        value={form.address}
                        onChange={(event) => update({ address: event.target.value })}
                        maxLength={15}
                        autoComplete="off"
                        placeholder={zh ? "自动分配" : "Automatically assigned"}
                      />
                    </label>
                    <label>
                      {zh ? "上联网关" : "Uplink gateway"}
                      <input
                        value={form.uplink}
                        onChange={(event) => update({ uplink: event.target.value })}
                        maxLength={15}
                        autoComplete="off"
                        placeholder={zh ? "使用默认路由" : "Use the default route"}
                      />
                      <small>{zh ? "默认路由无法接入时填写。" : "Enter a gateway when the default route cannot reach the site."}</small>
                    </label>
                  </div>
                </fieldset>
                <fieldset className="join-code-advanced-group">
                  <legend>{zh ? "节点调度" : "Scheduling"}</legend>
                  <div className="join-method-fields astribot-input-group join-code-advanced-fields">
                    <div className="join-advanced-field">
                      <label htmlFor={`${advancedID}-labels`}>{zh ? "节点标签" : "Node labels"}</label>
                      <textarea
                        id={`${advancedID}-labels`}
                        aria-invalid={!!labels.error}
                        aria-describedby={`${advancedID}-labels-help${labels.error ? ` ${advancedID}-labels-error` : ""}`}
                        value={labelText}
                        onChange={(event) => update({ labels: event.target.value })}
                        rows={3}
                        spellCheck={false}
                      />
                      <small id={`${advancedID}-labels-help`}>{zh ? "每行一个 key=value。" : "One key=value per line."}</small>
                      {labels.error && (
                        <small className="join-advanced-error" id={`${advancedID}-labels-error`} role="alert">
                          {zh ? `标签格式有误：${labels.error}` : `Invalid label: ${labels.error}`}
                        </small>
                      )}
                    </div>
                    <div className="join-advanced-field">
                      <label htmlFor={`${advancedID}-taints`}>{zh ? "污点" : "Taints"}</label>
                      <textarea
                        id={`${advancedID}-taints`}
                        aria-invalid={!!taints.error}
                        aria-describedby={`${advancedID}-taints-help${taints.error ? ` ${advancedID}-taints-error` : ""}`}
                        value={taintText}
                        onChange={(event) => update({ taints: event.target.value })}
                        rows={3}
                        spellCheck={false}
                      />
                      <small id={`${advancedID}-taints-help`}>{zh ? "每行一个 key=value:Effect。" : "One key=value:Effect per line."}</small>
                      {taints.error && (
                        <small className="join-advanced-error" id={`${advancedID}-taints-error`} role="alert">
                          {zh ? `污点格式有误：${taints.error}` : `Invalid taint: ${taints.error}`}
                        </small>
                      )}
                    </div>
                  </div>
                </fieldset>
              </div>
            </details>
            {error && <div className="cert-error" role="alert">{error}</div>}
            <div className="join-method-actions">
              {robotProfileMissing && form.nodeName.trim() && (
                <span className="join-method-submit-hint">
                  {zh ? "发码前请选择机器人型号和配置" : "Choose a robot model and profile before issuing a code"}
                </span>
              )}
              <button type="submit" className="primary-button" disabled={pending || !ready}>
                {pending ? (zh ? "发码中…" : "Issuing…") : zh ? "发入网码" : "Issue code"}
              </button>
            </div>
            {issued && <IssuedJoinCode key={issued.code} issued={issued} zh={zh} />}
          </form>
          <MethodGuide
            zh={zh}
            steps={[
              zh ? "生成一次性入网码" : "Generate a one-time code",
              zh ? "在机器上执行一行命令" : "Run one command on the machine",
              zh ? "节点 Ready 并登记到 RLark" : "Node Ready and known to RLark",
            ]}
            notes={notes}
          />
        </div>
        {admissions.length > 0 && (
          <section className="join-method-records">
            <header className="join-method-records-head">
              <h4>{zh ? "最近入网码" : "Recent join codes"}</h4>
              <span>{zh ? `${admissions.length} 条记录` : `${admissions.length} records`}</span>
            </header>
            <div className="join-code-records">
              <div className="join-code-record is-head">
                <span>{zh ? "节点名" : "Node"}</span>
                <span>{zh ? "状态" : "State"}</span>
                <span>{zh ? "有效期" : "Valid until"}</span>
              </div>
              {admissions.slice(0, 6).map((admission) => {
                const state = admissionState(admission);
                return (
                  <div className="join-code-record" key={`${admission.cluster_id}/${admission.node_name}/${admission.issued_at ?? ""}`}>
                    <strong>{admission.node_name}</strong>
                    <span><span className={`status ${state.tone}`}><i />{state.label}</span></span>
                    <small>{new Date(admission.expires_at).toLocaleString()}</small>
                  </div>
                );
              })}
            </div>
          </section>
        )}
      </div>
    </section>
  );
}
