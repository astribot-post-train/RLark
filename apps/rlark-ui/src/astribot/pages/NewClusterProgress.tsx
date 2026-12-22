import { useState } from "react";
import { Server } from "lucide-react";
import type { Lang } from "../../i18n";
import { clusterProvisionsApi, selfHealApi } from "../api";
import { RetryClear } from "../components/RetryClear";
import { StageList } from "../components/StageList";
import { bilingual } from "../i18n";
import { provisionView, type ClusterProvision } from "../lib/clusterProvision";
import { provisionProgress } from "../lib/newClusterForm";
import type { IssuedNodeAdmission } from "../lib/siteNodeDisplay";
import { IssuedJoinCode, ttlOptions } from "./JoinMethodShared";
import "./IssuedJoinCode.css";

type Run = (action: () => Promise<unknown>) => Promise<void>;

function phaseStatus(phase: string | undefined, zh: boolean) {
  const t = bilingual(zh);
  if (phase === "Succeeded") return { tone: "status-online", label: t("已建好", "Made") };
  if (phase === "Failed") return { tone: "status-failed", label: t("失败", "Failed") };
  return { tone: "status-pending", label: t("进行中", "Running") };
}

function ProvisionPhase({ phase, zh }: { phase: string | undefined; zh: boolean }) {
  const { tone, label } = phaseStatus(phase, zh);
  return (
    <span className={`status ${tone}`}>
      <i />
      {label}
    </span>
  );
}

function StageProgress({
  progress,
  zh,
}: {
  progress: ReturnType<typeof provisionProgress>;
  zh: boolean;
}) {
  const t = bilingual(zh);
  return (
    <>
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
    </>
  );
}

function JoinCodeForm({
  name,
  ttl,
  busy,
  zh,
  run,
  onTTLChange,
  onIssued,
}: {
  name: string;
  ttl: number;
  busy: boolean;
  zh: boolean;
  run: Run;
  onTTLChange: (ttl: number) => void;
  onIssued: (admission: IssuedNodeAdmission) => void;
}) {
  const t = bilingual(zh);
  return (
    <div className="cert-form">
      <label>
        {t("入网码有效期", "Code valid for")}
        <select value={ttl} onChange={(event) => onTTLChange(Number(event.target.value))}>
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
        onClick={() => void run(async () => onIssued(await clusterProvisionsApi.code(name, ttl)))}
      >
        {t("生成入网码（之前的作废）", "Give out a code (an earlier one stops working)")}
      </button>
    </div>
  );
}

function clearTexts(succeeded: boolean, zh: boolean) {
  const t = bilingual(zh);
  if (succeeded) {
    return {
      clearNote: t(
        "集群删除以后，这次新建留下的场地、名字和节点声明还占着：清掉后才能用同一个场地或集群名重新建。集群还在时不能清。",
        "After the cluster is deleted, the declarations from this creation still hold the site and name. Clear them before reusing either. They cannot be cleared while the cluster is listed.",
      ),
      clearLabel: t("清掉这次新建留下的声明", "Clear creation declarations"),
    };
  }
  return {
    clearNote: t(
      "不想从这一步重试：撤销这次新建。RLark 撤掉机器上建到一半的控制面和隧道，删掉未完成的集群与凭据并清理场地声明。",
      "To abandon this attempt, clear it. RLark removes the partial control plane and tunnel, the unfinished cluster and credentials, and the site declarations.",
    ),
    clearLabel: t("撤销这次新建，清掉重来", "Clear this creation and start over"),
  };
}

function ProgressCard({
  current,
  lang,
  codeTTL,
  issued,
  busy,
  run,
  onCodeTTLChange,
  onIssued,
  onCleared,
  onRefresh,
}: {
  current: ClusterProvision;
  lang: Lang;
  codeTTL: number;
  issued?: IssuedNodeAdmission;
  busy: boolean;
  run: Run;
  onCodeTTLChange: (ttl: number) => void;
  onIssued: (admission: IssuedNodeAdmission) => void;
  onCleared: (steps: string[]) => void;
  onRefresh: () => Promise<unknown>;
}) {
  const zh = lang === "zh";
  const t = bilingual(zh);
  const name = current.metadata!.name!;
  const view = provisionView(current, lang);
  const progress = provisionProgress(current);
  const stoppedAt = current.status?.stage;
  const failedStageLabel =
    view.stages.find((stage) => stage.name === stoppedAt)?.label ?? stoppedAt ?? "—";

  return (
    <section
      className="cluster-enrollment-card provision-progress new-cluster-progress"
      aria-live="polite"
    >
      <div className="cluster-summary-head">
        <div>
          <small>{t("创建进度", "Provisioning")}</small>
          <h3>{name}</h3>
        </div>
        <ProvisionPhase phase={view.phase} zh={zh} />
      </div>
      <StageProgress progress={progress} zh={zh} />
      {view.givesCode && (
        <JoinCodeForm
          name={name}
          ttl={codeTTL}
          busy={busy}
          zh={zh}
          run={run}
          onTTLChange={onCodeTTLChange}
          onIssued={onIssued}
        />
      )}
      {issued?.admission.cluster_id === name && (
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
          await clusterProvisionsApi.retry(name, password, user);
          await onRefresh();
        }}
        clear={async (user, password, machineGone) => {
          onCleared(await selfHealApi.clearClusterProvision(name, password, user, machineGone));
          await onRefresh();
        }}
        {...clearTexts(view.phase === "Succeeded", zh)}
      />
    </section>
  );
}

// The code and its validity are kept here, not in the card of one creation: a code is shown once and must survive
// looking at another creation.
export function NewClusterProgress({
  current,
  ...card
}: {
  current?: ClusterProvision;
  lang: Lang;
  busy: boolean;
  run: Run;
  onCleared: (steps: string[]) => void;
  onRefresh: () => Promise<unknown>;
}) {
  const [codeTTL, setCodeTTL] = useState(86400);
  const [issued, setIssued] = useState<IssuedNodeAdmission>();
  if (!current) return null;
  return (
    <ProgressCard
      key={current.metadata?.name}
      {...card}
      current={current}
      codeTTL={codeTTL}
      issued={issued}
      onCodeTTLChange={setCodeTTL}
      onIssued={setIssued}
    />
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
  return (
    <section className="signed-clusters-panel new-cluster-history">
      <div className="signed-clusters-heading">
        <div>
          <h3>{t("新建历史", "Creation history")}</h3>
        </div>
        <span>{provisions.length}</span>
      </div>
      <div className="new-cluster-history-list">
        {provisions.map((p) => {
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
              <ProvisionPhase phase={p.status?.phase} zh={zh} />
              <time>{timestamp(p)}</time>
            </button>
          );
        })}
      </div>
    </section>
  );
}
