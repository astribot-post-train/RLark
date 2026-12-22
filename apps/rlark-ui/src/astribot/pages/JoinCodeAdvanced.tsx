import { useEffect, useId, useRef } from "react";
import { bilingual } from "../i18n";
import type { JoinCodeFacts, JoinCodeForm } from "../lib/joinCodeForm";
import { robotIDOfNode } from "../lib/siteNodeDisplay";
import { JoinAdvancedSummary } from "./JoinMethodShared";

type AdvancedProps = {
  form: JoinCodeForm;
  facts: JoinCodeFacts;
  zh: boolean;
  onChange: (patch: Partial<JoinCodeForm>) => void;
};

export function JoinCodeAdvanced(props: AdvancedProps) {
  const { zh, facts: { robot, labels, taints } } = props;
  const t = bilingual(zh);
  const advanced = useRef<HTMLDetailsElement>(null);
  const schedulingInvalid = Boolean(labels.error || taints.error);
  useEffect(() => {
    if (schedulingInvalid && advanced.current) advanced.current.open = true;
  }, [schedulingInvalid]);

  const contents = robot
    ? t("机器人编号、网络与节点调度", "Robot ID, network, and scheduling")
    : t("网络与节点调度", "Network and scheduling");
  const advancedHint = schedulingInvalid ? t("请检查节点标签或污点", "Check node labels or taints") : contents;
  return (
    <details className="join-node-advanced join-form-advanced astribot-disclosure" ref={advanced}>
      <JoinAdvancedSummary zh={zh} hint={advancedHint} />
      <div className="join-advanced-body join-code-advanced-body">
        {robot && <RobotIdentity {...props} />}
        <NetworkFields {...props} />
        <SchedulingFields {...props} />
      </div>
    </details>
  );
}

function RobotIdentity({ form, zh, onChange }: AdvancedProps) {
  const t = bilingual(zh);
  return (
    <fieldset className="join-code-advanced-group">
      <legend>{t("机器人标识", "Robot identity")}</legend>
      <div className="join-method-fields astribot-input-group join-code-advanced-fields">
        <label>
          {t("机器人编号", "Robot ID")}
          <input
            value={form.robotID}
            onChange={(event) => onChange({ robotID: event.target.value, labels: undefined })}
            maxLength={63}
            autoComplete="off"
            placeholder={robotIDOfNode(form.nodeName) || "robot-01"}
          />
          <small>{t("留空时从节点名推导。", "Derived from the node name when left blank.")}</small>
        </label>
      </div>
    </fieldset>
  );
}

function NetworkFields({ form, zh, onChange }: AdvancedProps) {
  const t = bilingual(zh);
  return (
    <fieldset className="join-code-advanced-group">
      <legend>{t("网络", "Network")}</legend>
      <div className="join-method-fields astribot-input-group join-code-advanced-fields">
        <label>
          {t("固定隧道地址", "Pinned tunnel address")}
          <input
            value={form.address}
            onChange={(event) => onChange({ address: event.target.value })}
            maxLength={15}
            autoComplete="off"
            placeholder={t("自动分配", "Automatically assigned")}
          />
        </label>
        <label>
          {t("上联网关", "Uplink gateway")}
          <input
            value={form.uplink}
            onChange={(event) => onChange({ uplink: event.target.value })}
            maxLength={15}
            autoComplete="off"
            placeholder={t("使用默认路由", "Use the default route")}
          />
          <small>
            {t("默认路由无法接入时填写。", "Enter a gateway when the default route cannot reach the site.")}
          </small>
        </label>
      </div>
    </fieldset>
  );
}

function SchedulingFields({ facts: { labelText, taintText, labels, taints }, zh, onChange }: AdvancedProps) {
  const t = bilingual(zh);
  const advancedID = useId();
  return (
    <fieldset className="join-code-advanced-group">
      <legend>{t("节点调度", "Scheduling")}</legend>
      <div className="join-method-fields astribot-input-group join-code-advanced-fields">
        <div className="join-advanced-field">
          <label htmlFor={`${advancedID}-labels`}>{t("节点标签", "Node labels")}</label>
          <textarea
            id={`${advancedID}-labels`}
            aria-invalid={!!labels.error}
            aria-describedby={`${advancedID}-labels-help${labels.error ? ` ${advancedID}-labels-error` : ""}`}
            value={labelText}
            onChange={(event) => onChange({ labels: event.target.value })}
            rows={3}
            spellCheck={false}
          />
          <small id={`${advancedID}-labels-help`}>{t("每行一个 key=value。", "One key=value per line.")}</small>
          {labels.error && (
            <small className="join-advanced-error" id={`${advancedID}-labels-error`} role="alert">
              {t(`标签格式有误：${labels.error}`, `Invalid label: ${labels.error}`)}
            </small>
          )}
        </div>
        <div className="join-advanced-field">
          <label htmlFor={`${advancedID}-taints`}>{t("污点", "Taints")}</label>
          <textarea
            id={`${advancedID}-taints`}
            aria-invalid={!!taints.error}
            aria-describedby={`${advancedID}-taints-help${taints.error ? ` ${advancedID}-taints-error` : ""}`}
            value={taintText}
            onChange={(event) => onChange({ taints: event.target.value })}
            rows={3}
            spellCheck={false}
          />
          <small id={`${advancedID}-taints-help`}>
            {t("每行一个 key=value:Effect。", "One key=value:Effect per line.")}
          </small>
          {taints.error && (
            <small className="join-advanced-error" id={`${advancedID}-taints-error`} role="alert">
              {t(`污点格式有误：${taints.error}`, `Invalid taint: ${taints.error}`)}
            </small>
          )}
        </div>
      </div>
    </fieldset>
  );
}
