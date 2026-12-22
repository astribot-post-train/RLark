import { useCallback, useState, type FormEvent } from "react";
import { Shield } from "lucide-react";
import { useAutoRefresh } from "../../hooks";
import type { Lang } from "../../i18n";
import { clusterProvisionsApi, type ClusterType } from "../api";
import { useAction } from "../components/useAction";
import { bilingual } from "../i18n";
import type { ClusterProvision, NewClusterForm } from "../lib/clusterProvision";
import {
  firstNewClusterProblem,
  newClusterFieldProblems,
  newClusterSummary,
  type NewClusterField,
} from "../lib/newClusterForm";
import type { IssuedNodeAdmission } from "../lib/siteNodeDisplay";
import { NewClusterFormPanel } from "./NewClusterFormPanel";
import { NewClusterHistory, NewClusterProgressCard } from "./NewClusterProgress";
import { NewClusterSummaryCard } from "./NewClusterSummary";
import "../components/provision.css";

const emptyForm: NewClusterForm = {
  clusterType: "",
  site: "",
  cluster: "",
  joinBy: "ssh",
  nodeName: "",
  address: "",
  port: "22",
  user: "root",
  password: "",
  tunnelEndpoint: "",
};

// The clusters made here, read every few seconds while the one shown is being made.
function useClusterProvisions() {
  const [provisions, setProvisions] = useState<ClusterProvision[]>([]);
  const [selected, setSelected] = useState("");
  const [loadError, setLoadError] = useState("");
  const current = provisions.find((p) => p.metadata?.name === selected) ?? provisions[0];

  const refresh = useCallback(async () => {
    try {
      const latest = await clusterProvisionsApi.list();
      setProvisions(latest);
      setLoadError("");
      setSelected((value) =>
        value && latest.some((item) => item.metadata?.name === value)
          ? value
          : (latest[0]?.metadata?.name ?? ""),
      );
    } catch (reason) {
      setLoadError((reason as Error).message);
    }
  }, []);
  useAutoRefresh(refresh, current?.status?.phase === "Running" ? 3000 : 20000, [refresh]);

  return { provisions, current, loadError, refresh, setSelected };
}

function NewClusterHeading({ zh }: { zh: boolean }) {
  const t = bilingual(zh);
  return (
    <div className="section-heading create-cluster-heading">
      <div>
        <span className="eyebrow">
          <Shield size={13} />
          {t("新建集群", "New Cluster")}
        </span>
        <h2>
          {t("新建集群", "New Cluster")}
          <span className="new-cluster-heading-count">{t(" · 2 步", " · 2 steps")}</span>
        </h2>
        <p>
          {t(
            "从场地身份开始，再用 SSH 配置第一台机器。",
            "Set the site identity, then configure its first machine over SSH.",
          )}
        </p>
      </div>
    </div>
  );
}

export function NewClusterPage({ lang }: { lang: Lang }) {
  const zh = lang === "zh";
  const [form, setForm] = useState<NewClusterForm>(emptyForm);
  const [submitted, setSubmitted] = useState(false);
  const [showPassword, setShowPassword] = useState(false);
  const [cleared, setCleared] = useState<string[]>([]);
  // Kept here, not in the card of one creation: a code is shown once and must survive looking at another creation.
  const [codeTTL, setCodeTTL] = useState(86400);
  const [issued, setIssued] = useState<IssuedNodeAdmission>();
  const { provisions, current, loadError, refresh, setSelected } = useClusterProvisions();
  const { pending: busy, error, setError, run } = useAction();

  const problems = newClusterFieldProblems(form, lang);
  const summary = newClusterSummary(form, lang);

  const update = (key: NewClusterField, value: string) =>
    setForm((currentForm) => ({ ...currentForm, [key]: value }));

  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setSubmitted(true);
    const firstProblem = firstNewClusterProblem(problems);
    if (firstProblem) {
      document.getElementById(`new-cluster-${firstProblem}`)?.focus();
      return;
    }
    setCleared([]);
    void run(async () => {
      const made = await clusterProvisionsApi.create({
        ...form,
        clusterType: form.clusterType as ClusterType,
      });
      setForm(emptyForm);
      setSubmitted(false);
      await refresh();
      setSelected(made.metadata?.name ?? "");
    });
  };

  const reset = () => {
    setForm(emptyForm);
    setSubmitted(false);
    setShowPassword(false);
    setError("");
    setCleared([]);
  };

  return (
    <div className="page-content resource-page create-cluster-page">
      <NewClusterHeading zh={zh} />
      <div className="new-cluster-layout">
        <NewClusterFormPanel
          form={form}
          problems={submitted ? problems : {}}
          showPassword={showPassword}
          busy={busy}
          error={error}
          loadError={loadError}
          cleared={cleared}
          zh={zh}
          onUpdate={update}
          onTogglePassword={() => setShowPassword((value) => !value)}
          onSubmit={submit}
          onReset={reset}
          onRefresh={() => void refresh()}
        />
        <aside className="new-cluster-aside">
          <NewClusterSummaryCard
            form={form}
            lang={lang}
            submitted={submitted}
            summary={summary}
            busy={busy}
            onReset={reset}
          />
          {current && (
            <NewClusterProgressCard
              key={current.metadata?.name}
              current={current}
              lang={lang}
              codeTTL={codeTTL}
              issued={issued}
              busy={busy}
              run={run}
              onCodeTTLChange={setCodeTTL}
              onIssued={setIssued}
              onCleared={(steps) => {
                setCleared(steps);
                setSelected("");
              }}
              onRefresh={refresh}
            />
          )}
        </aside>
      </div>
      <NewClusterHistory
        provisions={provisions}
        currentName={current?.metadata?.name}
        zh={zh}
        onSelect={setSelected}
      />
    </div>
  );
}
