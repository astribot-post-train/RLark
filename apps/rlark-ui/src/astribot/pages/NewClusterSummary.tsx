import { LoaderCircle } from "lucide-react";
import type { Lang } from "../../i18n";
import { clusterTypes } from "../clustersApi";
import { bilingual } from "../i18n";
import type { NewClusterForm } from "../lib/clusterProvision";
import type { newClusterSummary } from "../lib/newClusterForm";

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
  submitted,
  summary,
  busy,
  onReset,
}: {
  form: NewClusterForm;
  lang: Lang;
  submitted: boolean;
  summary: ReturnType<typeof newClusterSummary>;
  busy: boolean;
  onReset: () => void;
}) {
  const zh = lang === "zh";
  const t = bilingual(zh);
  const incomplete = summary.remaining > 0;
  return (
    <section className="cluster-enrollment-card cluster-summary">
      <div className="cluster-summary-head">
        <div>
          <small>{t("创建摘要", "Creation summary")}</small>
          <h3>{t("集群信息", "Cluster details")}</h3>
        </div>
        <span className={`status ${incomplete ? "status-pending" : "status-online"}`}>
          <i />
          {incomplete ? t("待完善", "Incomplete") : t("已就绪", "Ready")}
        </span>
      </div>
      {submitted && incomplete && (
        <p className="new-cluster-summary-alert" role="status">
          {t(`还需填写 ${summary.remaining} 项`, `${summary.remaining} fields remain`)}
        </p>
      )}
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
            {summary.port && <small>:{summary.port}</small>}
          </dd>
        </div>
        <div>
          <dt>{t("隧道端点", "Tunnel endpoint")}</dt>
          <dd>
            <code>{summary.tunnelEndpoint}</code>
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
