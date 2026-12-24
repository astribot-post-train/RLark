import {
  useId,
  useState,
  type ChangeEvent,
  type ComponentProps,
  type FormEvent,
  type ReactNode,
} from "react";
import { nodeJoinsApi } from "../api";
import type { useAction } from "../components/useAction";
import { bilingual } from "../i18n";
import { tunnelEndpointProblem } from "../lib/clusterProvision";
import type { NodeJoinTarget } from "../lib/nodeJoin";
import { sshJoinFailure, sshJoinFailureReason } from "../lib/joinForm";
import { JoinAdvancedSummary } from "./JoinMethodShared";

const emptyForm = (prefill?: NodeJoinTarget) => ({
  address: prefill?.address ?? "",
  user: prefill?.user ?? "",
  password: "",
  sudoPassword: "",
  port: prefill?.port ?? "22",
  nodeName: prefill?.nodeName ?? "",
  tunnelEndpoint: "",
});

type SSHJoinFormState = ReturnType<typeof emptyForm>;

// One field's value, change handler and disabled state, spread into its input.
type FieldBinding = (field: keyof SSHJoinFormState) => {
  value: string;
  disabled: boolean;
  onChange: (event: ChangeEvent<HTMLInputElement>) => void;
};

const isPort = (port: number) => Number.isInteger(port) && port >= 1 && port <= 65535;

// The request of a filled form: what was left empty or at its default is not sent.
function joinRequest(clusterID: string, form: SSHJoinFormState) {
  const port = Number(form.port);
  const nodeName = form.nodeName.trim();
  const tunnelEndpoint = form.tunnelEndpoint.trim();
  return {
    cluster_id: clusterID,
    address: form.address.trim(),
    user: form.user.trim(),
    password: form.password,
    ...(form.sudoPassword ? { sudo_password: form.sudoPassword } : {}),
    ...(port !== 22 ? { port } : {}),
    ...(nodeName ? { node_name: nodeName } : {}),
    ...(tunnelEndpoint ? { tunnel_endpoint: tunnelEndpoint } : {}),
  };
}

function LoginFields({ field, zh }: { field: FieldBinding; zh: boolean }) {
  const t = bilingual(zh);
  return (
    <div className="join-method-fields astribot-input-group">
      <label>
        {t("IP 地址", "IP address")} *
        <input {...field("address")} maxLength={253} autoComplete="off" placeholder="10.11.107.154" />
      </label>
      <label>
        {t("账号", "Account")} *
        <input {...field("user")} maxLength={64} autoComplete="off" />
      </label>
      <label>
        {t("密码", "Password")} *
        <input {...field("password")} type="password" maxLength={4096} autoComplete="new-password" />
      </label>
      <label>
        {t("sudo 密码（可选）", "sudo password (optional)")}
        <input {...field("sudoPassword")} type="password" maxLength={4096} autoComplete="new-password" />
        <small>
          {t("和 SSH 密码不同才填写。", "Only enter when it differs from the SSH password.")}
        </small>
      </label>
    </div>
  );
}

// An input tied to its label, its help and, while there is one, its problem.
function AdvancedField({
  label,
  help,
  problem,
  className,
  ...input
}: ComponentProps<"input"> & { label: string; help: string; problem?: string }) {
  const id = useId();
  const helpID = `${id}-help`;
  const errorID = `${id}-error`;
  return (
    <div className={`join-advanced-field${className ? ` ${className}` : ""}`}>
      <label htmlFor={id}>{label}</label>
      <input {...input} id={id} aria-describedby={problem ? `${helpID} ${errorID}` : helpID} />
      <small id={helpID}>{help}</small>
      {problem && (
        <small className="join-advanced-error" id={errorID} role="alert">
          {problem}
        </small>
      )}
    </div>
  );
}

function AdvancedFields({
  field,
  endpointProblem,
  zh,
}: {
  field: FieldBinding;
  endpointProblem: string;
  zh: boolean;
}) {
  const t = bilingual(zh);
  return (
    <details className="join-node-advanced join-form-advanced astribot-disclosure">
      <JoinAdvancedSummary
        zh={zh}
        hint={
          endpointProblem
            ? t("请检查隧道端点", "Check the tunnel endpoint")
            : t("节点名、SSH 端口和隧道端点", "Node name, SSH port, and tunnel endpoint")
        }
      />
      <div className="join-method-fields astribot-input-group join-advanced-body join-ssh-advanced-fields">
        <AdvancedField
          {...field("nodeName")}
          label={t("节点名", "Node name")}
          help={t(
            "用于 Kubernetes 调度，入网后只能修改显示名。",
            "Used for Kubernetes scheduling. After joining, you can edit the display name.",
          )}
          maxLength={253}
          autoComplete="off"
          placeholder={t("默认使用机器主机名", "Defaults to the machine hostname")}
        />
        <AdvancedField
          {...field("port")}
          label={t("SSH 端口", "SSH port")}
          help={t("默认使用 22。", "Defaults to 22.")}
          type="number"
          min={1}
          max={65535}
        />
        <AdvancedField
          {...field("tunnelEndpoint")}
          className="join-ssh-tunnel-field"
          label={t("隧道公网端点（UDP）", "Public tunnel endpoint (UDP)")}
          help={t(
            "若机器需要先建隧道，通过公网端口转发接入，请填写分配给它的端点。留空使用机器 IP 和端口 51820。",
            "For machines that need a tunnel first through a public port forward, enter the assigned endpoint. Leave blank to use the machine IP and port 51820.",
          )}
          problem={endpointProblem}
          aria-invalid={!!endpointProblem}
          maxLength={21}
          autoComplete="off"
          placeholder={t("公网 IP:UDP 端口", "Public IP:UDP port")}
        />
      </div>
    </details>
  );
}

export function SSHJoinForm({
  zh,
  clusterID,
  prefill,
  pending,
  run,
  onSubmit,
  onStarted,
  children,
}: {
  zh: boolean;
  clusterID: string;
  prefill?: NodeJoinTarget;
  pending: boolean;
  run: ReturnType<typeof useAction>["run"];
  onSubmit: () => void;
  onStarted: (record: string) => Promise<void>;
  // The page's messages, above the submit button.
  children: ReactNode;
}) {
  const t = bilingual(zh);
  const [form, setForm] = useState(() => emptyForm(prefill));
  const update = (patch: Partial<SSHJoinFormState>) => setForm((cur) => ({ ...cur, ...patch }));
  const field: FieldBinding = (name) => ({
    value: form[name],
    disabled: pending,
    onChange: (event) => update({ [name]: event.target.value }),
  });
  const endpointProblem = tunnelEndpointProblem(form.tunnelEndpoint, zh ? "zh" : "en");
  const loginFilled = Boolean(form.address.trim() && form.user.trim() && form.password);
  const canSubmit =
    !pending && Boolean(clusterID) && loginFilled && isPort(Number(form.port)) && !endpointProblem;

  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (!canSubmit) return;
    onSubmit();
    void run(async () => {
      try {
        const made = await nodeJoinsApi.create(joinRequest(clusterID, form));
        await onStarted(made.metadata!.name!);
      } catch (reason) {
        const said = (reason as Error).message;
        throw new Error(sshJoinFailure(sshJoinFailureReason(reason), said, zh));
      } finally {
        update({ password: "", sudoPassword: "" });
      }
    });
  };

  return (
    <form className="join-method-form" onSubmit={submit}>
      <LoginFields field={field} zh={zh} />
      <AdvancedFields field={field} endpointProblem={endpointProblem} zh={zh} />
      {children}
      <div className="join-method-actions">
        <button type="submit" className="primary-button" disabled={!canSubmit}>
          {pending ? t("提交中…", "Starting…") : t("一键入网", "Join")}
        </button>
      </div>
    </form>
  );
}
