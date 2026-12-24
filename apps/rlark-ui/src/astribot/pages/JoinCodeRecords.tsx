import { StatusPill } from "../components/StatusPill";
import { bilingual } from "../i18n";
import { admissionStateClass, admissionStateLabel, type NodeAdmission } from "../lib/siteNodeDisplay";

function JoinCodeRecord({ admission, zh }: { admission: NodeAdmission; zh: boolean }) {
  const { stuck, state } = admission;
  return (
    <div className="join-code-record">
      <strong>{admission.node_name}</strong>
      <span title={admission.reason}>
        <StatusPill tone={stuck ? "status-failed" : admissionStateClass(state)}>
          {stuck ? bilingual(zh)("入网停住", "Join stopped") : admissionStateLabel(state, zh)}
        </StatusPill>
      </span>
      <small>{new Date(admission.expires_at).toLocaleString()}</small>
    </div>
  );
}

export function JoinCodeRecords({ admissions, zh }: { admissions: NodeAdmission[]; zh: boolean }) {
  const t = bilingual(zh);
  return (
    <section className="join-method-records">
      <header className="join-method-records-head">
        <h4>{t("最近入网码", "Recent join codes")}</h4>
        <span>{t(`${admissions.length} 条记录`, `${admissions.length} records`)}</span>
      </header>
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
    </section>
  );
}
