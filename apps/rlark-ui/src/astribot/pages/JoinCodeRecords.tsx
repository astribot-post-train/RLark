import { formatChinaDateTime } from "../../utils/time.js";
import { bilingual } from "../i18n";
import type { NodeAdmission } from "../lib/siteNodeDisplay";
import { AdmissionStatus } from "./AdmissionStatus";
import { MethodRecords } from "./JoinMethodShared";

function JoinCodeRecord({ admission, zh }: { admission: NodeAdmission; zh: boolean }) {
  return (
    <div className="join-code-record">
      <strong>{admission.node_name}</strong>
      <AdmissionStatus admission={admission} stuckLabel={["入网停住", "Join stopped"]} zh={zh} />
      <small>{formatChinaDateTime(admission.expires_at)}</small>
    </div>
  );
}

export function JoinCodeRecords({ admissions, zh }: { admissions: NodeAdmission[]; zh: boolean }) {
  const t = bilingual(zh);
  return (
    <MethodRecords title={t("最近入网码", "Recent join codes")} count={admissions.length} zh={zh}>
      <div className="join-code-records">
        <div className="join-code-record is-head">
          <span>{t("节点名", "Node")}</span>
          <span>{t("状态", "State")}</span>
          <span>{t("有效期", "Valid until")}</span>
        </div>
        {admissions.slice(0, 6).map((admission) => (
          <JoinCodeRecord
            key={`${admission.cluster_id}/${admission.node_name}/${admission.issued_at ?? ""}`}
            admission={admission}
            zh={zh}
          />
        ))}
      </div>
    </MethodRecords>
  );
}
