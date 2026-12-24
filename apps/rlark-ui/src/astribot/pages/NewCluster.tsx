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
import { NewClusterFormPanel, NewClusterMessages } from "./NewClusterFormPanel";
import { NewClusterHistory, NewClusterProgress } from "./NewClusterProgress";
import { NewClusterSummaryCard } from "./NewClusterSummary";
import "./NewCluster.css";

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
  const current = provisions.find((p) => p.metadata.name === selected) ?? provisions[0];

  const refresh = useCallback(async () => {
    try {
      const latest = await clusterProvisionsApi.list();
      setProvisions(latest);
      setLoadError("");
      setSelected((value) =>
        value && latest.some((item) => item.metadata.name === value)
          ? value
          : (latest[0]?.metadata.name ?? ""),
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

// What is typed for the new cluster. Its problems are shown once it was submitted, not while it is first filled in.
function useNewClusterForm(lang: Lang) {
  const [form, setForm] = useState<NewClusterForm>(emptyForm);
  const [submitted, setSubmitted] = useState(false);
  const [showPassword, setShowPassword] = useState(false);
  const problems = newClusterFieldProblems(form, lang);

  // Whether the form can be sent; if not, the first field with a problem gets the focus.
  const check = () => {
    setSubmitted(true);
    const firstProblem = firstNewClusterProblem(problems);
    if (firstProblem) document.getElementById(`new-cluster-${firstProblem}`)?.focus();
    return !firstProblem;
  };
  const clear = () => {
    setForm(emptyForm);
    setSubmitted(false);
  };
  return {
    form,
    submitted,
    problems: submitted ? problems : {},
    summary: newClusterSummary(form, lang),
    showPassword,
    setShowPassword,
    update: (key: NewClusterField, value: string) =>
      setForm((current) => ({ ...current, [key]: value })),
    check,
    clear,
  };
}

// The form with its creation: submit sends it and shows the new cluster's progress, reset empties the page's form.
function useNewCluster(lang: Lang) {
  const entry = useNewClusterForm(lang);
  const [cleared, setCleared] = useState<string[]>([]);
  const provisioning = useClusterProvisions();
  const { refresh, setSelected } = provisioning;
  const { pending: busy, error, setError, run } = useAction();

  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!entry.check()) return;
    setCleared([]);
    void run(async () => {
      const made = await clusterProvisionsApi.create({
        ...entry.form,
        clusterType: entry.form.clusterType as ClusterType,
      });
      entry.clear();
      await refresh();
      setSelected(made.metadata.name);
    });
  };

  const reset = () => {
    entry.clear();
    entry.setShowPassword(false);
    setError("");
    setCleared([]);
  };
  const showCleared = (steps: string[]) => {
    setCleared(steps);
    setSelected("");
  };
  return { ...provisioning, entry, cleared, showCleared, busy, error, run, submit, reset };
}

export function NewClusterPage({ lang }: { lang: Lang }) {
  const zh = lang === "zh";
  const { entry, busy, run, current, refresh, reset, ...page } = useNewCluster(lang);

  return (
    <div className="page-content resource-page create-cluster-page">
      <NewClusterHeading zh={zh} />
      <div className="new-cluster-layout">
        <NewClusterFormPanel
          form={entry.form}
          problems={entry.problems}
          showPassword={entry.showPassword}
          busy={busy}
          zh={zh}
          onUpdate={entry.update}
          onTogglePassword={() => entry.setShowPassword((value) => !value)}
          onSubmit={page.submit}
          onReset={reset}
        >
          <NewClusterMessages
            error={page.error}
            loadError={page.loadError}
            cleared={page.cleared}
            zh={zh}
            onRefresh={() => void refresh()}
          />
        </NewClusterFormPanel>
        <aside className="new-cluster-aside">
          <NewClusterSummaryCard
            zh={zh}
            submitted={entry.submitted}
            summary={entry.summary}
            busy={busy}
            onReset={reset}
          />
          <NewClusterProgress
            current={current}
            lang={lang}
            busy={busy}
            run={run}
            onCleared={page.showCleared}
            onRefresh={refresh}
          />
        </aside>
      </div>
      <NewClusterHistory
        provisions={page.provisions}
        currentName={current?.metadata.name}
        zh={zh}
        onSelect={page.setSelected}
      />
    </div>
  );
}
