import { useState } from "react";
import { Server } from "lucide-react";
import type { Lang } from "../../i18n";
import { formatChinaDateTime } from "../../utils/time.js";
import { clusterProvisionsApi, selfHealApi } from "../api";
import { RetryClear } from "../components/RetryClear";
import { StageList } from "../components/StageList";
import { StatusPill } from "../components/StatusPill";
import { bilingual } from "../i18n";
import { provisionView, type ClusterProvision } from "../lib/clusterProvision";
import { provisionProgress } from "../lib/newClusterForm";
import type { IssuedNodeAdmission } from "../lib/siteNodeDisplay";
import type { StageView } from "../lib/stages";
import { IssuedJoinCode, JoinCodeTTL } from "./JoinMethodShared";

type Run = (action: () => Promise<unknown>) => Promise<void>;

function phaseStatus(phase: string | undefined, zh: boolean) {
  const t = bilingual(zh);
  if (phase === "Succeeded") return { tone: "status-online", label: t("已建好", "Made") };
  if (phase === "Failed") return { tone: "status-failed", label: t("失败", "Failed") };
  return { tone: "status-pending", label: t("进行中", "Running") };
}

function ProvisionPhase({ phase, zh }: { phase: string | undefined; zh: boolean }) {
  const { tone, label } = phaseStatus(phase, zh);
  return <StatusPill tone={tone}>{label}</StatusPill>;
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

// The join code last given out, and how long the next one is valid.
type JoinCodeState = {
  ttl: number;
  setTTL: (ttl: number) => void;
  issued?: IssuedNodeAdmission;
  setIssued: (issued: IssuedNodeAdmission) => void;
};

function JoinCodeForm({
  name,
  code: { ttl, setTTL, setIssued },
  busy,
  zh,
  run,
}: {
  name: string;
  code: JoinCodeState;
  busy: boolean;
  zh: boolean;
  run: Run;
}) {
  const t = bilingual(zh);
  return (
    <div className="cert-form">
      <JoinCodeTTL seconds={ttl} zh={zh} onChange={setTTL} />
      <button
        type="button"
        className="primary-button"
        disabled={busy}
        onClick={() => void run(async () => setIssued(await clusterProvisionsApi.code(name, ttl)))}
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

function FailedStage({
  stages,
  stoppedAt,
  message,
  zh,
}: {
  stages: StageView[];
  stoppedAt?: string;
  message: string;
  zh: boolean;
}) {
  const label = stages.find((stage) => stage.name === stoppedAt)?.label ?? stoppedAt ?? "—";
  return (
    <p className="new-cluster-failure">
      {bilingual(zh)("失败阶段：", "Failed stage: ")}
      {label}
      {message && ` · ${message}`}
    </p>
  );
}

type ClearingProps = {
  current: ClusterProvision;
  busy: boolean;
  run: Run;
  onCleared: (steps: string[]) => void;
  onRefresh: () => Promise<unknown>;
};

function CreationRetryClear({
  current,
  view,
  busy,
  zh,
  run,
  onCleared,
  onRefresh,
}: ClearingProps & { view: ReturnType<typeof provisionView>; zh: boolean }) {
  const t = bilingual(zh);
  const { name } = current.metadata;
  return (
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
  );
}

function ProgressCard({
  current,
  lang,
  code,
  busy,
  run,
  onCleared,
  onRefresh,
}: ClearingProps & { lang: Lang; code: JoinCodeState }) {
  const zh = lang === "zh";
  const t = bilingual(zh);
  const { name } = current.metadata;
  const view = provisionView(current, lang);
  const progress = provisionProgress(current);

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
      {view.givesCode && <JoinCodeForm name={name} code={code} busy={busy} zh={zh} run={run} />}
      {code.issued?.admission.cluster_id === name && (
        <IssuedJoinCode key={code.issued.code} issued={code.issued} zh={zh} />
      )}
      {view.phase === "Failed" && (
        <FailedStage
          stages={view.stages}
          stoppedAt={current.status?.stage}
          message={progress.failedStage}
          zh={zh}
        />
      )}
      <StageList stages={view.stages} zh={zh} />
      <CreationRetryClear
        current={current}
        view={view}
        busy={busy}
        zh={zh}
        run={run}
        onCleared={onCleared}
        onRefresh={onRefresh}
      />
    </section>
  );
}

// The code and its validity are kept here, not in the card of one creation: a code is shown once and must survive
// looking at another creation.
export function NewClusterProgress({
  current,
  ...card
}: Omit<ClearingProps, "current"> & { current?: ClusterProvision; lang: Lang }) {
  const [ttl, setTTL] = useState(86400);
  const [issued, setIssued] = useState<IssuedNodeAdmission>();
  if (!current) return null;
  return (
    <ProgressCard
      key={current.metadata.name}
      {...card}
      current={current}
      code={{ ttl, setTTL, issued, setIssued }}
    />
  );
}

function HistoryRow({
  provision: { metadata, spec, status },
  selected,
  zh,
  onSelect,
}: {
  provision: ClusterProvision;
  selected: boolean;
  zh: boolean;
  onSelect: (name: string) => void;
}) {
  const machine = spec.machine ? `${spec.machine.address} · ${spec.machine.user}` : spec.nodeName;
  return (
    <button
      type="button"
      className={`new-cluster-history-row${selected ? " is-current" : ""}`}
      onClick={() => onSelect(metadata.name)}
      aria-expanded={selected}
    >
      <span className="new-cluster-history-icon">
        <Server size={16} />
      </span>
      <span className="new-cluster-history-main">
        <strong>{metadata.name}</strong>
        <small>
          {spec.site} · {machine}
        </small>
        {selected && <small>{status?.stage ?? "—"}</small>}
      </span>
      <ProvisionPhase phase={status?.phase} zh={zh} />
      <time>{formatChinaDateTime(metadata.creationTimestamp)}</time>
    </button>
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
  return (
    <section className="signed-clusters-panel new-cluster-history">
      <div className="signed-clusters-heading">
        <div>
          <h3>{t("新建历史", "Creation history")}</h3>
        </div>
        <span>{provisions.length}</span>
      </div>
      <div className="new-cluster-history-list">
        {provisions.map((provision) => (
          <HistoryRow
            key={provision.metadata.name}
            provision={provision}
            selected={provision.metadata.name === currentName}
            zh={zh}
            onSelect={onSelect}
          />
        ))}
      </div>
    </section>
  );
}
