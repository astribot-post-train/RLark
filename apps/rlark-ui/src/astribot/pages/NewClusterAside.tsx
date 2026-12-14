import { LoaderCircle, Server } from "lucide-react";
import type { Lang } from "../../i18n";
import { clusterProvisionsApi, clusterTypes, selfHealApi } from "../api";
import { RetryClear } from "../components/RetryClear";
import { StageList } from "../components/StageList";
import { bilingual } from "../i18n";
import {
  provisionView,
  type ClusterProvision,
  type NewClusterForm,
} from "../lib/clusterProvision";
import type { newClusterSummary, provisionProgress } from "../lib/newClusterForm";
import type { IssuedNodeAdmission } from "../lib/siteNodeDisplay";
import { IssuedJoinCode, ttlOptions } from "./JoinNode";

export function provisionPhaseLabel(phase: string | undefined, zh: boolean) {
  const t = bilingual(zh);
  if (phase === "Succeeded") return t("已建好", "Made");
  if (phase === "Failed") return t("失败", "Failed");
  return t("进行中", "Running");
}

export function provisionPhaseClass(phase: string | undefined) {
  if (phase === "Succeeded") return "status-online";
  if (phase === "Failed") return "status-failed";
  return "status-pending";
}

export function ValidationAlert({
  remaining,
  zh,
  variant,
}: {
  remaining: number;
  zh: boolean;
  variant: "form" | "summary";
}) {
  const t = bilingual(zh);
  if (remaining <= 0) return null;
  if (variant === "form") {
    return (
      <div className="new-cluster-validation-summary" role="alert">
        {t(
          `还需填写 ${remaining} 项`,
          `${remaining} field${remaining === 1 ? "" : "s"} still need attention`,
        )}
      </div>
    );
  }
  return (
    <p className="new-cluster-summary-alert" role="status">
      {t(`还需填写 ${remaining} 项`, `${remaining} fields remain`)}
    </p>
  );
}

export function NewClusterActionButtons({
  busy,
  zh,
  className,
  submitId,
  formId,
  showBusyLabel,
  onReset,
}: {
  busy: boolean;
  zh: boolean;
  className: string;
  submitId?: string;
  formId?: string;
  showBusyLabel?: boolean;
  onReset: () => void;
}) {
  const t = bilingual(zh);
  const submitLabel =
    showBusyLabel && busy ? t("提交中…", "Starting…") : t("新建集群", "Create cluster");
  return (
    <div className={className}>
      <button type="button" className="secondary-button" onClick={onReset} disabled={busy}>
        {t("重置", "Reset")}
      </button>
      <button
        id={submitId}
        type="submit"
        form={formId}
        className="primary-button"
        disabled={busy}
      >
        {busy && <LoaderCircle size={15} className="job-action-loading" />}
        {submitLabel}
      </button>
    </div>
  );
}

export function NewClusterSummaryCard({
  form,
  lang,
  zh,
  problem,
  submitted,
  summary,
  busy,
  onReset,
}: {
  form: NewClusterForm;
  lang: Lang;
  zh: boolean;
  problem: string;
  submitted: boolean;
  summary: ReturnType<typeof newClusterSummary>;
  busy: boolean;
  onReset: () => void;
}) {
  const t = bilingual(zh);
  const statusLabel = problem ? t("待完善", "Incomplete") : t("已就绪", "Ready");
  return (
    <section className="cluster-enrollment-card cluster-summary">
      <div className="cluster-summary-head">
        <div>
          <small>{t("创建摘要", "Creation summary")}</small>
          <h3>{t("集群信息", "Cluster details")}</h3>
        </div>
        <span className={`status ${problem ? "status-pending" : "status-online"}`}>
          <i />
          {statusLabel}
        </span>
      </div>
      {submitted && <ValidationAlert remaining={summary.remaining} zh={zh} variant="summary" />}
      <dl>
        <div>
          <dt>{t("类型", "Type")}</dt>
          <dd>
            {form.clusterType
              ? clusterTypes.find((type) => type.value === form.clusterType)?.[lang]
              : summary.clusterType}
          </dd>
        </div>
        <div>
          <dt>{t("场地", "Site")}</dt>
          <dd>{summary.site}</dd>
        </div>
        <div>
          <dt>{t("集群名", "Cluster")}</dt>
          <dd>
            <code>{summary.cluster}</code>
          </dd>
        </div>
        <div>
          <dt>{t("首台机器", "First machine")}</dt>
          <dd>
            {summary.machine}
            {form.address && <small>:{form.port}</small>}
          </dd>
        </div>
        <div>
          <dt>{t("隧道端点", "Tunnel endpoint")}</dt>
          <dd>
            <code>
              {form.tunnelEndpoint.trim() ||
                (form.address.trim() ? `${form.address.trim()}:51820` : "—")}
            </code>
          </dd>
        </div>
      </dl>
      <NewClusterActionButtons
        busy={busy}
        zh={zh}
        className="new-cluster-summary-actions"
        formId="new-cluster-form"
        onReset={onReset}
      />
    </section>
  );
}

export function NewClusterProgressCard({
  current,
  view,
  progress,
  codeTTL,
  issued,
  busy,
  zh,
  run,
  onCodeTTLChange,
  onIssued,
  onCleared,
  onClearSelected,
  onRefresh,
}: {
  current: ClusterProvision;
  view: ReturnType<typeof provisionView>;
  progress: ReturnType<typeof provisionProgress>;
  codeTTL: number;
  issued?: IssuedNodeAdmission;
  busy: boolean;
  zh: boolean;
  run: (action: () => Promise<unknown>) => Promise<void>;
  onCodeTTLChange: (ttl: number) => void;
  onIssued: (admission: IssuedNodeAdmission) => void;
  onCleared: (steps: string[]) => void;
  onClearSelected: () => void;
  onRefresh: () => Promise<unknown>;
}) {
  const t = bilingual(zh);
  const succeeded = view.phase === "Succeeded";
  const clearNote = succeeded
    ? t(
        "集群删除以后，这次新建留下的场地、名字和节点声明还占着：清掉后才能用同一个场地或集群名重新建。集群还在时不能清。",
        "After the cluster is deleted, the declarations from this creation still hold the site and name. Clear them before reusing either. They cannot be cleared while the cluster is listed.",
      )
    : t(
        "不想从这一步重试：撤销这次新建。RLark 撤掉机器上建到一半的控制面和隧道，删掉未完成的集群与凭据并清理场地声明。",
        "To abandon this attempt, clear it. RLark removes the partial control plane and tunnel, the unfinished cluster and credentials, and the site declarations.",
      );
  const clearLabel = succeeded
    ? t("清掉这次新建留下的声明", "Clear creation declarations")
    : t("撤销这次新建，清掉重来", "Clear this creation and start over");
  const failedStageLabel =
    view.stages.find((stage) => stage.name === current.status?.stage)?.label ??
    current.status?.stage ??
    "—";

  return (
    <section
      className="cluster-enrollment-card provision-progress new-cluster-progress"
      aria-live="polite"
    >
      <div className="cluster-summary-head">
        <div>
          <small>{t("创建进度", "Provisioning")}</small>
          <h3>{current.metadata?.name}</h3>
        </div>
        <span className={`status ${provisionPhaseClass(view.phase)}`}>
          <i />
          {provisionPhaseLabel(view.phase, zh)}
        </span>
      </div>
      <div className="new-cluster-progress-meta">
        <strong>
          {t(
            `阶段 ${progress.stageNumber}/${progress.total}`,
            `Stage ${progress.stageNumber}/${progress.total}`,
          )}
        </strong>
        <span>
          {progress.completed}/{progress.total}
        </span>
      </div>
      <progress
        className="new-cluster-progress-track"
        value={progress.percent}
        max={100}
        aria-label={t("创建进度", "Provisioning progress")}
      />
      {view.givesCode && (
        <div className="cert-form">
          <label>
            {t("入网码有效期", "Code valid for")}
            <select
              value={codeTTL}
              onChange={(event) => onCodeTTLChange(Number(event.target.value))}
            >
              {ttlOptions.map((option) => (
                <option key={option.seconds} value={option.seconds}>
                  {t(option.zh, option.en)}
                </option>
              ))}
            </select>
          </label>
          <button
            type="button"
            className="primary-button"
            disabled={busy}
            onClick={() =>
              void run(async () =>
                onIssued(await clusterProvisionsApi.code(current.metadata!.name!, codeTTL)),
              )
            }
          >
            {t("生成入网码（之前的作废）", "Give out a code (an earlier one stops working)")}
          </button>
        </div>
      )}
      {issued && issued.admission.cluster_id === current.metadata?.name && (
        <IssuedJoinCode key={issued.code} issued={issued} zh={zh} />
      )}
      {view.phase === "Failed" && (
        <p className="new-cluster-failure">
          {t("失败阶段：", "Failed stage: ")}
          {failedStageLabel}
          {progress.failedStage && ` · ${progress.failedStage}`}
        </p>
      )}
      <StageList stages={view.stages} zh={zh} />
      <RetryClear
        zh={zh}
        view={view}
        clearReach={t("要登录机器把它恢复原样", "to put the machine back")}
        goneWhy={t("（重装或退还）", " (reinstalled or returned)")}
        user={current.spec.machine?.user ?? ""}
        pending={busy}
        run={run}
        retry={async (user, password) => {
          await clusterProvisionsApi.retry(current.metadata!.name!, password, user);
          await onRefresh();
        }}
        clear={async (user, password, machineGone) => {
          onCleared(
            await selfHealApi.clearClusterProvision(
              current.metadata!.name!,
              password,
              user,
              machineGone,
            ),
          );
          onClearSelected();
          await onRefresh();
        }}
        clearNote={clearNote}
        clearLabel={clearLabel}
      />
    </section>
  );
}

export function NewClusterHistory({
  provisions,
  currentName,
  zh,
  onSelect,
}: {
  provisions: ClusterProvision[];
  currentName?: string;
  zh: boolean;
  onSelect: (name: string) => void;
}) {
  const t = bilingual(zh);
  if (provisions.length === 0) return null;
  const timestamp = (provision: ClusterProvision) =>
    provision.metadata?.creationTimestamp
      ? new Date(provision.metadata.creationTimestamp).toLocaleString(zh ? "zh-CN" : "en-US")
      : "—";
  const sorted = [...provisions].sort(
    (a, b) =>
      Date.parse(b.metadata?.creationTimestamp ?? "") -
      Date.parse(a.metadata?.creationTimestamp ?? ""),
  );
  return (
    <section className="signed-clusters-panel new-cluster-history">
      <div className="signed-clusters-heading">
        <div>
          <h3>{t("新建历史", "Creation history")}</h3>
        </div>
        <span>{provisions.length}</span>
      </div>
      <div className="new-cluster-history-list">
        {sorted.map((p) => {
          const selectedRow = p.metadata?.name === currentName;
          return (
            <button
              type="button"
              key={p.metadata?.name}
              className={`new-cluster-history-row${selectedRow ? " is-current" : ""}`}
              onClick={() => onSelect(p.metadata?.name ?? "")}
              aria-expanded={selectedRow}
            >
              <span className="new-cluster-history-icon">
                <Server size={16} />
              </span>
              <span className="new-cluster-history-main">
                <strong>{p.metadata?.name}</strong>
                <small>
                  {p.spec.site} ·{" "}
                  {p.spec.machine
                    ? `${p.spec.machine.address} · ${p.spec.machine.user}`
                    : p.spec.nodeName}
                </small>
                {selectedRow && <small>{p.status?.stage ?? "—"}</small>}
              </span>
              <span className={`status ${provisionPhaseClass(p.status?.phase)}`}>
                <i />
                {provisionPhaseLabel(p.status?.phase, zh)}
              </span>
              <time>{timestamp(p)}</time>
            </button>
          );
        })}
      </div>
    </section>
  );
}
