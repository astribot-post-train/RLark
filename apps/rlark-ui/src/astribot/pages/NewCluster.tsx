import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent,
  type MutableRefObject,
} from "react";
import { Eye, EyeOff, Server, Shield } from "lucide-react";
import type { Lang } from "../../i18n";
import { clusterProvisionsApi, clusterTypes, type ClusterType } from "../api";
import { useAction } from "../components/useAction";
import { bilingual } from "../i18n";
import {
  defaultClusterName,
  provisionView,
  type ClusterProvision,
  type NewClusterForm,
} from "../lib/clusterProvision";
import {
  firstNewClusterProblem,
  newClusterFieldProblems,
  newClusterSummary,
  provisionProgress,
  type NewClusterField,
} from "../lib/newClusterForm";
import { newClusterProblem } from "../lib/newClusterForm.js";
import type { IssuedNodeAdmission } from "../lib/siteNodeDisplay";
import {
  NewClusterActionButtons,
  NewClusterHistory,
  NewClusterProgressCard,
  NewClusterSummaryCard,
  ValidationAlert,
} from "./NewClusterAside";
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

function clusterTypeDescription(value: ClusterType, zh: boolean): string {
  const t = bilingual(zh);
  return value === "gpu"
    ? t("面向 GPU 工作负载", "For GPU workloads")
    : t("面向机器人与具身设备", "For robots and embodied devices");
}

function NewClusterFieldInput({
  field,
  label,
  placeholder,
  value,
  error,
  type = "text",
  helper,
  full,
  reveal,
  showPassword,
  zh,
  refs,
  onChange,
  onTogglePassword,
}: {
  field: NewClusterField;
  label: string;
  placeholder: string;
  value: string;
  error?: string;
  type?: string;
  helper?: string;
  full?: boolean;
  reveal?: boolean;
  showPassword?: boolean;
  zh: boolean;
  refs: MutableRefObject<Partial<Record<NewClusterField, HTMLElement | null>>>;
  onChange: (value: string) => void;
  onTogglePassword?: () => void;
}) {
  const t = bilingual(zh);
  const errorID = `new-cluster-${field}-error`;
  const describedBy =
    [helper ? `${errorID}-help` : "", error ? errorID : ""].filter(Boolean).join(" ") || undefined;
  const control = (
    <input
      ref={(element) => {
        refs.current[field] = element;
      }}
      type={reveal ? (showPassword ? "text" : "password") : type}
      value={value}
      placeholder={placeholder || undefined}
      autoComplete={field === "password" ? "new-password" : "off"}
      onChange={(event) => onChange(event.target.value)}
      aria-invalid={Boolean(error)}
      aria-describedby={describedBy}
    />
  );
  return (
    <label className={`new-cluster-field${full ? " is-full" : ""}`}>
      <span>{label}</span>
      {reveal ? (
        <span className="new-cluster-password">
          {control}
          <button
            type="button"
            className="new-cluster-password-toggle"
            aria-label={showPassword ? t("隐藏密码", "Hide password") : t("显示密码", "Show password")}
            onClick={onTogglePassword}
          >
            {showPassword ? <EyeOff size={16} /> : <Eye size={16} />}
          </button>
        </span>
      ) : (
        control
      )}
      {helper && (
        <small id={`${errorID}-help`} className="new-cluster-helper">
          {helper}
        </small>
      )}
      {error && (
        <small className="field-error" id={errorID}>
          {error}
        </small>
      )}
    </label>
  );
}

function NewClusterFormPanel({
  form,
  fieldProblems,
  remaining,
  submitted,
  showPassword,
  busy,
  error,
  loadError,
  cleared,
  zh,
  refs,
  onUpdate,
  onTogglePassword,
  onSubmit,
  onReset,
  onRefresh,
}: {
  form: NewClusterForm;
  fieldProblems: Partial<Record<NewClusterField, string>>;
  remaining: number;
  submitted: boolean;
  showPassword: boolean;
  busy: boolean;
  error: string;
  loadError: string;
  cleared: string[];
  zh: boolean;
  refs: MutableRefObject<Partial<Record<NewClusterField, HTMLElement | null>>>;
  onUpdate: (key: NewClusterField, value: string) => void;
  onTogglePassword: () => void;
  onSubmit: (event: FormEvent<HTMLFormElement>) => void;
  onReset: () => void;
  onRefresh: () => void;
}) {
  const t = bilingual(zh);
  const defaultClusterHint = form.clusterType
    ? defaultClusterName(form.site || "<site>", form.clusterType)
    : t("选择类型后生成", "generated after type selection");
  const clusterValue =
    form.cluster || (form.clusterType ? defaultClusterName(form.site, form.clusterType) : "");

  return (
    <form
      id="new-cluster-form"
      className="new-cluster-form"
      onSubmit={onSubmit}
      noValidate
      aria-busy={busy}
    >
      {submitted && <ValidationAlert remaining={remaining} zh={zh} variant="form" />}
      <section className="cluster-enrollment-card new-cluster-card">
        <div className="cluster-enrollment-card-head">
          <span className="cluster-enrollment-step">01</span>
          <div>
            <strong>{t("场地与身份", "Site and identity")}</strong>
            <small>
              {t(
                "选择集群类型并命名场地与集群。",
                "Choose a cluster type and name the site and cluster.",
              )}
            </small>
          </div>
        </div>
        <fieldset
          className="new-cluster-type-field"
          aria-describedby={fieldProblems.clusterType ? "new-cluster-type-error" : undefined}
        >
          <legend>{t("集群类型", "Cluster type")}</legend>
          <div className="new-cluster-type-cards">
            {clusterTypes.map((type) => (
              <label
                key={type.value}
                className={`new-cluster-type-card${form.clusterType === type.value ? " is-selected" : ""}`}
              >
                <input
                  ref={
                    type.value === "gpu"
                      ? (element) => {
                          refs.current.clusterType = element;
                        }
                      : undefined
                  }
                  type="radio"
                  name="clusterType"
                  value={type.value}
                  checked={form.clusterType === type.value}
                  onChange={() => onUpdate("clusterType", type.value)}
                  aria-invalid={Boolean(fieldProblems.clusterType)}
                />
                <span className="new-cluster-type-icon">
                  <Server size={18} />
                </span>
                <span>
                  <strong>{t(type.zh, type.en)}</strong>
                  <small>{clusterTypeDescription(type.value, zh)}</small>
                </span>
              </label>
            ))}
          </div>
          {fieldProblems.clusterType && (
            <small className="field-error" id="new-cluster-type-error">
              {fieldProblems.clusterType}
            </small>
          )}
        </fieldset>
        <div className="new-cluster-fields">
          <NewClusterFieldInput
            field="site"
            label={t("场地名", "Site name")}
            placeholder="baidu"
            value={form.site}
            error={fieldProblems.site}
            helper={t("小写字母、数字和连字符", "Lower-case letters, digits and hyphens")}
            zh={zh}
            refs={refs}
            onChange={(value) => onUpdate("site", value)}
          />
          <NewClusterFieldInput
            field="cluster"
            label={t("集群名", "Cluster name")}
            placeholder=""
            value={clusterValue}
            error={fieldProblems.cluster}
            helper={t(`默认：${defaultClusterHint}`, `Default: ${defaultClusterHint}`)}
            zh={zh}
            refs={refs}
            onChange={(value) => onUpdate("cluster", value)}
          />
          {form.joinBy === "ssh" && (
            <NewClusterFieldInput
              field="tunnelEndpoint"
              label={t("隧道端点（选填）", "Tunnel endpoint (optional)")}
              placeholder={
                form.address.trim() ? `${form.address.trim()}:51820` : "1.2.3.4:51820"
              }
              value={form.tunnelEndpoint}
              error={fieldProblems.tunnelEndpoint}
              full
              helper={t(
                "留空使用机器 IP 和 UDP 51820。建议值仅作提示，不会自动填写。",
                "Leave empty to use the machine IP at UDP 51820. The suggestion is not filled in automatically.",
              )}
              zh={zh}
              refs={refs}
              onChange={(value) => onUpdate("tunnelEndpoint", value)}
            />
          )}
        </div>
      </section>
      <section className="cluster-enrollment-card new-cluster-card">
        <div className="cluster-enrollment-card-head">
          <span className="cluster-enrollment-step">02</span>
          <div>
            <strong>{t("第一台机器", "First machine")}</strong>
            <small>
              {t(
                "需要 systemd、tar 和 WireGuard 内核模块，且允许隧道 UDP 入站。",
                "Requires systemd, tar, WireGuard kernel module, and inbound tunnel UDP access.",
              )}
            </small>
          </div>
        </div>
        <div className="new-cluster-fields">
          <label className="new-cluster-field is-full">
            <span>{t("怎么接入", "How it joins")}</span>
            <select
              value={form.joinBy}
              onChange={(event) => onUpdate("joinBy", event.target.value)}
            >
              <option value="ssh">
                {t(
                  "RLark 经 SSH 登录（机器有能连到的地址）",
                  "RLark logs in over SSH (the machine has an address)",
                )}
              </option>
              <option value="code">
                {t(
                  "入网码（机器只能上公网，没有公网 IP）",
                  "A join code (the machine is on the Internet with no address of its own)",
                )}
              </option>
            </select>
          </label>
          {form.joinBy === "code" && (
            <NewClusterFieldInput
              field="nodeName"
              label={t("节点名", "Node name")}
              placeholder="shenzhen-desk"
              value={form.nodeName}
              error={fieldProblems.nodeName}
              full
              helper={t(
                "新建后在右侧“创建进度”里生成入网码，在那台机器上粘一行命令",
                "After creating, give out the code under Provisioning and paste its line on the machine",
              )}
              zh={zh}
              refs={refs}
              onChange={(value) => onUpdate("nodeName", value)}
            />
          )}
        </div>
        {form.joinBy === "ssh" && (
          <div className="new-cluster-fields">
            <NewClusterFieldInput
              field="address"
              label={t("机器 IP 或主机名", "Machine IP or hostname")}
              placeholder="1.2.3.4"
              value={form.address}
              error={fieldProblems.address}
              full
              zh={zh}
              refs={refs}
              onChange={(value) => onUpdate("address", value)}
            />
            <NewClusterFieldInput
              field="port"
              label={t("SSH 端口", "SSH port")}
              placeholder="22"
              value={form.port}
              error={fieldProblems.port}
              zh={zh}
              refs={refs}
              onChange={(value) => onUpdate("port", value)}
            />
            <NewClusterFieldInput
              field="user"
              label={t("SSH 账号", "SSH account")}
              placeholder="root"
              value={form.user}
              error={fieldProblems.user}
              zh={zh}
              refs={refs}
              onChange={(value) => onUpdate("user", value)}
            />
            <NewClusterFieldInput
              field="password"
              label={t("SSH 密码", "SSH password")}
              placeholder=""
              value={form.password}
              error={fieldProblems.password}
              reveal
              showPassword={showPassword}
              helper={t(
                "口令仅用于本次 SSH 操作，不会保存。",
                "Used for this SSH operation only and never saved.",
              )}
              zh={zh}
              refs={refs}
              onChange={(value) => onUpdate("password", value)}
              onTogglePassword={onTogglePassword}
            />
          </div>
        )}
        {error && (
          <div className="cert-error" role="alert">
            {error}
          </div>
        )}
        {loadError && (
          <div className="cert-error" role="alert">
            <span>{loadError}</span>
            <button type="button" className="secondary-button" onClick={onRefresh}>
              {t("重试加载", "Retry loading")}
            </button>
          </div>
        )}
        {cleared.length > 0 && (
          <ol className="provision-cleared">
            {cleared.map((step) => (
              <li key={step}>{step}</li>
            ))}
          </ol>
        )}
        <NewClusterActionButtons
          busy={busy}
          zh={zh}
          className="new-cluster-form-actions"
          submitId="new-cluster-submit"
          showBusyLabel
          onReset={onReset}
        />
      </section>
    </form>
  );
}

export function NewClusterPage({ lang }: { lang: Lang }) {
  const zh = lang === "zh";
  const t = bilingual(zh);
  const [form, setForm] = useState<NewClusterForm>(emptyForm);
  const [provisions, setProvisions] = useState<ClusterProvision[]>([]);
  const [selected, setSelected] = useState("");
  const [submitted, setSubmitted] = useState(false);
  const [showPassword, setShowPassword] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [cleared, setCleared] = useState<string[]>([]);
  const [codeTTL, setCodeTTL] = useState(86400);
  const [issued, setIssued] = useState<IssuedNodeAdmission>();
  const { pending: busy, error, setError, run } = useAction();
  const refs = useRef<Partial<Record<NewClusterField, HTMLElement | null>>>({});

  const problem = newClusterProblem(form, lang);
  const fieldProblems = useMemo(
    () => (submitted ? newClusterFieldProblems(form, lang) : {}),
    [submitted, form, lang],
  );
  const summary = newClusterSummary(form, lang);
  const current = provisions.find((p) => p.metadata?.name === selected) ?? provisions[0];
  const view = current ? provisionView(current, lang) : undefined;
  const progress = provisionProgress(current);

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
      return latest;
    } catch (reason) {
      setLoadError((reason as Error).message);
      return undefined;
    }
  }, []);

  useEffect(() => {
    let timer: number | undefined;
    let active = true;
    const poll = async () => {
      if (document.visibilityState !== "visible") return;
      const latest = await refresh();
      if (!active) return;
      const selectedProvision =
        latest?.find((item) => item.metadata?.name === selected) ?? latest?.[0];
      if (document.visibilityState === "visible") {
        timer = window.setTimeout(
          () => void poll(),
          selectedProvision?.status?.phase === "Running" ? 3000 : 20000,
        );
      }
    };
    const onVisibility = () => {
      if (document.visibilityState === "visible") void poll();
      else if (timer !== undefined) window.clearTimeout(timer);
    };
    void poll();
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      active = false;
      if (timer !== undefined) window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [refresh, selected]);

  const update = (key: NewClusterField, value: string) =>
    setForm((currentForm) => ({ ...currentForm, [key]: value }));

  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setSubmitted(true);
    if (problem) {
      const first = firstNewClusterProblem(newClusterFieldProblems(form, lang));
      if (first) refs.current[first]?.focus();
      return;
    }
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
      <div className="new-cluster-layout">
        <NewClusterFormPanel
          form={form}
          fieldProblems={fieldProblems}
          remaining={summary.remaining}
          submitted={submitted}
          showPassword={showPassword}
          busy={busy}
          error={error}
          loadError={loadError}
          cleared={cleared}
          zh={zh}
          refs={refs}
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
            zh={zh}
            problem={problem}
            submitted={submitted}
            summary={summary}
            busy={busy}
            onReset={reset}
          />
          {current && view && (
            <NewClusterProgressCard
              current={current}
              view={view}
              progress={progress}
              codeTTL={codeTTL}
              issued={issued}
              busy={busy}
              zh={zh}
              run={run}
              onCodeTTLChange={setCodeTTL}
              onIssued={setIssued}
              onCleared={setCleared}
              onClearSelected={() => setSelected("")}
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
