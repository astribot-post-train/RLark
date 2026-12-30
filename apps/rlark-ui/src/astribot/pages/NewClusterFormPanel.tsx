import type { FormEvent, ReactNode } from "react";
import { Eye, EyeOff, Server } from "lucide-react";
import { ClearedSteps } from "../components/ClearedSteps";
import { ErrorNotice } from "../components/ErrorNotice";
import { OptionSelect } from "../components/OptionSelect";
import { bilingual } from "../i18n";
import { defaultClusterName, type NewClusterForm } from "../lib/clusterProvision";
import { clusterTypes, type ClusterType } from "../lib/clusterType";
import type { NewClusterField, NewClusterProblems } from "../lib/newClusterForm";
import { NewClusterActionButtons } from "./NewClusterSummary";

// One field's name, value, problem and change handler, spread into its input.
type FieldBinding = (field: NewClusterField) => {
  field: NewClusterField;
  value: string;
  error?: string;
  onChange: (value: string) => void;
};

function clusterTypeDescription(value: ClusterType, zh: boolean): string {
  const t = bilingual(zh);
  return value === "gpu"
    ? t("面向 GPU 工作负载", "For GPU workloads")
    : t("面向机器人与具身设备", "For robots and embodied devices");
}

// The input's id is new-cluster-<field>: the page focuses the first field with a problem by it.
function NewClusterFieldInput({
  field,
  label,
  placeholder,
  value,
  error,
  helper,
  full,
  type = "text",
  onChange,
  children,
}: ReturnType<FieldBinding> & {
  label: string;
  placeholder?: string;
  helper?: string;
  full?: boolean;
  type?: string;
  // The button inside a password field.
  children?: ReactNode;
}) {
  const errorID = `new-cluster-${field}-error`;
  const helpID = `${errorID}-help`;
  const describedBy = [helper && helpID, error && errorID].filter(Boolean).join(" ") || undefined;
  const control = (
    <input
      id={`new-cluster-${field}`}
      type={type}
      value={value}
      placeholder={placeholder}
      autoComplete={field === "password" ? "new-password" : "off"}
      onChange={(event) => onChange(event.target.value)}
      aria-invalid={Boolean(error)}
      aria-describedby={describedBy}
    />
  );
  return (
    <label className={`new-cluster-field${full ? " is-full" : ""}`}>
      <span>{label}</span>
      {children ? (
        <span className="new-cluster-password">
          {control}
          {children}
        </span>
      ) : (
        control
      )}
      {helper && (
        <small id={helpID} className="new-cluster-helper">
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

function SectionHead({ step, title, description }: { step: string; title: string; description: string }) {
  return (
    <div className="cluster-enrollment-card-head">
      <span className="cluster-enrollment-step">{step}</span>
      <div>
        <strong>{title}</strong>
        <small>{description}</small>
      </div>
    </div>
  );
}

function ClusterTypeField({
  value,
  problem,
  zh,
  onChange,
}: {
  value: NewClusterForm["clusterType"];
  problem?: string;
  zh: boolean;
  onChange: (value: ClusterType) => void;
}) {
  const t = bilingual(zh);
  return (
    <fieldset
      className="new-cluster-type-field"
      aria-describedby={problem ? "new-cluster-type-error" : undefined}
    >
      <legend>{t("集群类型", "Cluster type")}</legend>
      <div className="new-cluster-type-cards">
        {clusterTypes.map((type) => (
          <label
            key={type.value}
            className={`new-cluster-type-card${value === type.value ? " is-selected" : ""}`}
          >
            <input
              id={type.value === "gpu" ? "new-cluster-clusterType" : undefined}
              type="radio"
              name="clusterType"
              value={type.value}
              checked={value === type.value}
              onChange={() => onChange(type.value)}
              aria-invalid={Boolean(problem)}
            />
            <span className="new-cluster-type-icon">
              <Server size={18} />
            </span>
            <span>
              <strong>{t(...type.label)}</strong>
              <small>{clusterTypeDescription(type.value, zh)}</small>
            </span>
          </label>
        ))}
      </div>
      {problem && (
        <small className="field-error" id="new-cluster-type-error">
          {problem}
        </small>
      )}
    </fieldset>
  );
}

type SiteSectionProps = {
  form: NewClusterForm;
  problems: NewClusterProblems;
  field: FieldBinding;
  zh: boolean;
};

function SiteSection({ form, problems, field, zh }: SiteSectionProps) {
  const t = bilingual(zh);
  const defaultClusterHint = form.clusterType
    ? defaultClusterName(form.site || "<site>", form.clusterType)
    : t("选择类型后生成", "generated after type selection");
  const address = form.address.trim() || "1.2.3.4";
  return (
    <section className="cluster-enrollment-card new-cluster-card">
      <SectionHead
        step="01"
        title={t("场地与身份", "Site and identity")}
        description={t(
          "选择集群类型并命名场地与集群。",
          "Choose a cluster type and name the site and cluster.",
        )}
      />
      <ClusterTypeField
        value={form.clusterType}
        problem={problems.clusterType}
        zh={zh}
        onChange={field("clusterType").onChange}
      />
      <div className="new-cluster-fields">
        <NewClusterFieldInput
          {...field("site")}
          label={t("场地名", "Site name")}
          placeholder="baidu"
          helper={t("小写字母、数字和连字符", "Lower-case letters, digits and hyphens")}
        />
        <NewClusterFieldInput
          {...field("cluster")}
          label={t("集群名", "Cluster name")}
          placeholder={defaultClusterHint}
          helper={t(`默认：${defaultClusterHint}`, `Default: ${defaultClusterHint}`)}
        />
        {form.joinBy === "ssh" && (
          <NewClusterFieldInput
            {...field("tunnelEndpoint")}
            label={t("隧道端点（选填）", "Tunnel endpoint (optional)")}
            placeholder={`${address}:51820`}
            full
            helper={t(
              "留空使用机器 IP 和 UDP 51820。建议值仅作提示，不会自动填写。",
              "Leave empty to use the machine IP at UDP 51820. The suggestion is not filled in automatically.",
            )}
          />
        )}
      </div>
    </section>
  );
}

function SSHLoginFields({
  field,
  showPassword,
  zh,
  onTogglePassword,
}: {
  field: FieldBinding;
  showPassword: boolean;
  zh: boolean;
  onTogglePassword: () => void;
}) {
  const t = bilingual(zh);
  return (
    <div className="new-cluster-fields">
      <NewClusterFieldInput
        {...field("address")}
        label={t("机器 IP 或主机名", "Machine IP or hostname")}
        placeholder="1.2.3.4"
        full
      />
      <NewClusterFieldInput {...field("port")} label={t("SSH 端口", "SSH port")} placeholder="22" />
      <NewClusterFieldInput
        {...field("user")}
        label={t("SSH 账号", "SSH account")}
        placeholder="root"
      />
      <NewClusterFieldInput
        {...field("password")}
        label={t("SSH 密码", "SSH password")}
        type={showPassword ? "text" : "password"}
        helper={t(
          "口令仅用于本次 SSH 操作，不会保存。",
          "Used for this SSH operation only and never saved.",
        )}
      >
        <button
          type="button"
          className="new-cluster-password-toggle"
          aria-label={showPassword ? t("隐藏密码", "Hide password") : t("显示密码", "Show password")}
          onClick={onTogglePassword}
        >
          {showPassword ? <EyeOff size={16} /> : <Eye size={16} />}
        </button>
      </NewClusterFieldInput>
    </div>
  );
}

function JoinByFields({ joinBy, field, zh }: { joinBy: string; field: FieldBinding; zh: boolean }) {
  const t = bilingual(zh);
  return (
    <div className="new-cluster-fields">
      <label className="new-cluster-field is-full">
        <span>{t("怎么接入", "How it joins")}</span>
        <OptionSelect
          value={joinBy}
          options={[
            [
              "ssh",
              t(
                "AstriGuard 经 SSH 登录（机器有能连到的地址）",
                "AstriGuard logs in over SSH (the machine has an address)",
              ),
            ],
            [
              "code",
              t(
                "入网码（机器只能上公网，没有公网 IP）",
                "A join code (the machine is on the Internet with no address of its own)",
              ),
            ],
          ]}
          onChange={field("joinBy").onChange}
        />
      </label>
      {joinBy === "code" && (
        <NewClusterFieldInput
          {...field("nodeName")}
          label={t("节点名", "Node name")}
          placeholder="shenzhen-desk"
          full
          helper={t(
            "新建后在右侧“创建进度”里生成入网码，在那台机器上粘一行命令",
            "After creating, give out the code under Provisioning and paste its line on the machine",
          )}
        />
      )}
    </div>
  );
}

// What the page says between the fields and the buttons: failures, and what a clearing took away.
export function NewClusterMessages({
  error,
  loadError,
  cleared,
  zh,
  onRefresh,
}: {
  error: string;
  loadError: string;
  cleared: string[];
  zh: boolean;
  onRefresh: () => void;
}) {
  return (
    <>
      <ErrorNotice message={error} />
      <ErrorNotice
        message={loadError}
        retry={{ label: bilingual(zh)("重试加载", "Retry loading"), onRetry: onRefresh }}
      />
      <ClearedSteps steps={cleared} />
    </>
  );
}

function MachineSection({
  joinBy,
  field,
  showPassword,
  zh,
  onTogglePassword,
  children,
}: {
  joinBy: string;
  field: FieldBinding;
  showPassword: boolean;
  zh: boolean;
  onTogglePassword: () => void;
  // What stands under the fields: the page's messages and the buttons.
  children: ReactNode;
}) {
  const t = bilingual(zh);
  return (
    <section className="cluster-enrollment-card new-cluster-card">
      <SectionHead
        step="02"
        title={t("第一台机器", "First machine")}
        description={t(
          "需要 systemd、tar 和 WireGuard 内核模块，且允许隧道 UDP 入站。",
          "Requires systemd, tar, WireGuard kernel module, and inbound tunnel UDP access.",
        )}
      />
      <JoinByFields joinBy={joinBy} field={field} zh={zh} />
      {joinBy === "ssh" && (
        <SSHLoginFields
          field={field}
          showPassword={showPassword}
          zh={zh}
          onTogglePassword={onTogglePassword}
        />
      )}
      {children}
    </section>
  );
}

type NewClusterFormPanelProps = {
  form: NewClusterForm;
  // Empty until the form was submitted once.
  problems: NewClusterProblems;
  showPassword: boolean;
  busy: boolean;
  zh: boolean;
  // The messages shown above the buttons.
  children?: ReactNode;
  onUpdate: (key: NewClusterField, value: string) => void;
  onTogglePassword: () => void;
  onSubmit: (event: FormEvent<HTMLFormElement>) => void;
  onReset: () => void;
};

export function NewClusterFormPanel({
  form,
  problems,
  showPassword,
  busy,
  zh,
  children,
  onUpdate,
  onTogglePassword,
  onSubmit,
  onReset,
}: NewClusterFormPanelProps) {
  const t = bilingual(zh);
  const remaining = Object.keys(problems).length;
  const field: FieldBinding = (name) => ({
    field: name,
    value: form[name],
    error: problems[name],
    onChange: (value) => onUpdate(name, value),
  });

  return (
    <form
      id="new-cluster-form"
      className="new-cluster-form"
      onSubmit={onSubmit}
      noValidate
      aria-busy={busy}
    >
      {remaining > 0 && (
        <div className="new-cluster-validation-summary" role="alert">
          {t(
            `还需填写 ${remaining} 项`,
            `${remaining} field${remaining === 1 ? "" : "s"} still need attention`,
          )}
        </div>
      )}
      <SiteSection form={form} problems={problems} field={field} zh={zh} />
      <MachineSection
        joinBy={form.joinBy}
        field={field}
        showPassword={showPassword}
        zh={zh}
        onTogglePassword={onTogglePassword}
      >
        {children}
        <NewClusterActionButtons
          busy={busy}
          zh={zh}
          className="new-cluster-form-actions"
          submitId="new-cluster-submit"
          showBusyLabel
          onReset={onReset}
        />
      </MachineSection>
    </form>
  );
}
