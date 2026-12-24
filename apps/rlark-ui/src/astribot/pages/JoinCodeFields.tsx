import type { RobotModelItem } from "../joiningApi";
import { bilingual } from "../i18n";
import type { JoinCodeFacts, JoinCodeForm } from "../lib/joinCodeForm";
import { nodeClassModel, robotClasses, type NodeClasses } from "../lib/nodeClass";
import { ttlOptions } from "./JoinMethodShared";

type FieldsProps = {
  form: JoinCodeForm;
  facts: JoinCodeFacts;
  models: RobotModelItem[];
  classes: NodeClasses;
  zh: boolean;
  onChange: (patch: Partial<JoinCodeForm>) => void;
};

// A model and a NodeClass follow each other: choosing one chooses the other, and the default labels are made anew.
function RobotProfileSelects({ form, facts, models: robotModels, classes, zh, onChange }: FieldsProps) {
  const t = bilingual(zh);
  const chooseModel = (robotModel: string) => {
    const matching = Object.entries(classes).find(([, item]) => nodeClassModel(item) === robotModel);
    onChange({ robotModel, nodeClass: matching?.[0] ?? "", labels: undefined });
  };
  const chooseClass = (nodeClass: string) =>
    onChange({
      nodeClass,
      robotModel: nodeClassModel(classes[nodeClass]) || form.robotModel,
      labels: undefined,
    });
  const offeredClasses = robotClasses(classes).filter(
    ([, item]) => !form.robotModel || nodeClassModel(item) === form.robotModel,
  );
  return (
    <>
      <label>
        {t("机器人型号 *", "Robot model *")}
        <select value={facts.model} onChange={(event) => chooseModel(event.target.value)}>
          <option value="">{t("选择型号", "Select model")}</option>
          {robotModels.map((item) => (
            <option key={item.name} value={item.name}>{item.displayName || item.name}</option>
          ))}
        </select>
      </label>
      <label>
        {t("机器人配置（NodeClass）*", "Robot profile (NodeClass) *")}
        <select value={form.nodeClass} onChange={(event) => chooseClass(event.target.value)}>
          <option value="">{t("选择 NodeClass", "Select NodeClass")}</option>
          {offeredClasses.map(([name, item]) => (
            <option key={name} value={name}>{name}{item.model ? ` · ${item.model}` : ""}</option>
          ))}
        </select>
      </label>
    </>
  );
}

function MachineFields({ form, facts: { robot }, zh, onChange }: FieldsProps) {
  const t = bilingual(zh);
  return (
    <>
      <label>
        {t("节点名", "Node name")} *
        <input
          value={form.nodeName}
          onChange={(event) => onChange({ nodeName: event.target.value })}
          maxLength={253}
          autoComplete="off"
          placeholder={robot ? "s1u-09-x86" : "office-server-01"}
        />
        <small className="muted">
          {t(
            "Kubernetes 节点名（调度用，加入后不可改，之后只能改显示名）",
            "The Kubernetes Node name (used for scheduling; it cannot change after the join, only the display name can)",
          )}
        </small>
      </label>
      <label>
        {t("机器类型", "Machine kind")}
        <select
          value={form.kind}
          onChange={(event) =>
            onChange({ kind: event.target.value as JoinCodeForm["kind"], labels: undefined, taints: undefined })
          }
        >
          <option value="Robot">Robot · {t("机器人", "Robot")}</option>
          <option value="Server">Server · {t("普通服务器", "Server")}</option>
        </select>
      </label>
    </>
  );
}

export function JoinCodeFields(props: FieldsProps) {
  const { form, facts, zh, onChange } = props;
  const t = bilingual(zh);
  return (
    <div className="join-method-fields astribot-input-group">
      <MachineFields {...props} />
      {facts.robot && <RobotProfileSelects {...props} />}
      <label>
        {t("场站", "Site")}
        <input
          value={form.site}
          onChange={(event) => onChange({ site: event.target.value })}
          maxLength={63}
          autoComplete="off"
          placeholder={t("留空则使用集群所在场站", "Defaults to the cluster's site")}
        />
      </label>
      <label>
        {t("入网码有效期", "Code valid for")}
        <select value={form.ttl} onChange={(event) => onChange({ ttl: Number(event.target.value) })}>
          {ttlOptions.map((option) => (
            <option key={option.seconds} value={option.seconds}>{t(option.zh, option.en)}</option>
          ))}
        </select>
      </label>
      <label>
        {t("机器在哪", "Where the machine is")}
        <select
          value={form.public ? "public" : "site"}
          onChange={(event) => onChange({ public: event.target.value === "public" })}
        >
          <option value="site">{t("场站的网络里", "On a site's network")}</option>
          <option value="public">
            {t("只能上公网（经公网枢纽入网）", "On the Internet only (through a public hub)")}
          </option>
        </select>
      </label>
    </div>
  );
}
