import { bilingual, type ZhEn } from "../i18n";
import { admissionStateClass, admissionStateLabel, type NodeAdmission } from "../lib/siteNodeDisplay";

// Where an admission stands; stuckLabel is what the page calls a join that stopped on its way.
export function AdmissionStatus({ admission, stuckLabel, zh }: {
  admission: NodeAdmission;
  stuckLabel: ZhEn;
  zh: boolean;
}) {
  const { stuck, state, reason } = admission;
  return (
    <span title={reason}>
      <span className={`status ${stuck ? "status-failed" : admissionStateClass(state)}`}>
        <i />
        {stuck ? bilingual(zh)(...stuckLabel) : admissionStateLabel(state, zh)}
      </span>
    </span>
  );
}
