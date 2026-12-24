import { KeyRound } from "lucide-react";
import type { ClusterSummary } from "../../types";
import { formatChinaDateTime } from "../../utils/time.js";
import { bilingual } from "../i18n";
import { joinStageLabel } from "../lib/nodeJoin";
import {
  admissionStateClass,
  admissionStateLabel,
  keyFingerprint,
  type NodeAdmission,
} from "../lib/siteNodeDisplay";
import { useAdmissionActions } from "./useAdmissionActions";
import type { OpenJoin } from "./useStationsPage";

const none = <span className="muted">—</span>;

function AdmissionNode({ admission, zh, onJoin }: { admission: NodeAdmission; zh: boolean; onJoin: OpenJoin }) {
  const t = bilingual(zh);
  const { node_name, cluster_id, join_phase } = admission;
  const stage = joinStageLabel(admission.join_stage ?? "", zh ? "zh" : "en");
  return (
    <td>
      <strong>{node_name}</strong>
      {admission.ssh_login && (
        <small
          className="muted station-admission-ssh"
          title={t("首次连接时记下的主机指纹", "Host key as first seen")}
        >
          SSH {admission.ssh_login} · {admission.ssh_host_key}
        </small>
      )}
      {join_phase && join_phase !== "Succeeded" && (
        <button
          type="button"
          className="table-action-button station-admission-join"
          onClick={() => onJoin(undefined, { clusterID: cluster_id, name: `${cluster_id}.${node_name}` })}
        >
          {join_phase === "Failed"
            ? t(`SSH 入网：停在 ${stage}`, `SSH join: stopped at ${stage}`)
            : t(`SSH 入网：${stage}`, `SSH join: ${stage}`)}
        </button>
      )}
    </td>
  );
}

function AdmissionState({ admission, zh }: { admission: NodeAdmission; zh: boolean }) {
  const t = bilingual(zh);
  const { state, stuck, reason } = admission;
  return (
    <td>
      <span className={`status ${stuck ? "status-failed" : admissionStateClass(state)}`} title={reason}>
        <i />
        {stuck ? t("卡住", "Stuck") : admissionStateLabel(state, zh)}
      </span>
      {state !== "Joined" && reason && <small className="muted station-admission-step">{reason}</small>}
      {admission.self_healed && (
        <small className="station-admission-healed">
          {t("已自动处理：", "Put right by RLark: ")}
          {admission.self_healed}
        </small>
      )}
    </td>
  );
}

function AdmissionRow({ admission, cluster, actions, zh, onJoin }: {
  admission: NodeAdmission;
  cluster?: ClusterSummary;
  actions: ReturnType<typeof useAdmissionActions>;
  zh: boolean;
  onJoin: OpenJoin;
}) {
  const t = bilingual(zh);
  const { pending, reissue, revoke, restart } = actions;
  const busy = Boolean(pending);
  return (
    <tr>
      <AdmissionNode admission={admission} zh={zh} onJoin={onJoin} />
      <td>{cluster?.name ?? admission.cluster_id}</td>
      <AdmissionState admission={admission} zh={zh} />
      <td>{admission.issued_by || none}</td>
      <td><small>{formatChinaDateTime(admission.issued_at)}</small></td>
      <td><small>{formatChinaDateTime(admission.expires_at)}</small></td>
      <td>
        {admission.public_key
          ? <code className="inline-code" title={admission.public_key}>{keyFingerprint(admission.public_key)}</code>
          : none}
      </td>
      <td>{admission.tunnel_address || none}</td>
      <td className="station-admission-actions">
        <button type="button" className="table-action-button" disabled={busy} onClick={() => void reissue(admission)}>
          {t("重发", "Reissue")}
        </button>
        {admission.state === "Pending" && (
          <button type="button" className="table-action-button danger" disabled={busy} onClick={() => void revoke(admission)}>
            {t("作废", "Revoke")}
          </button>
        )}
        {admission.state === "Redeemed" && (
          <button type="button" className="table-action-button danger" disabled={busy} onClick={() => void restart(admission)}>
            {pending === admission.node_name ? t("清理中…", "Clearing…") : t("清掉重来", "Start over")}
          </button>
        )}
      </td>
    </tr>
  );
}

function AdmissionTable({ admissions, clusters, actions, zh, onJoin }: {
  admissions: NodeAdmission[];
  clusters: ClusterSummary[];
  actions: ReturnType<typeof useAdmissionActions>;
  zh: boolean;
  onJoin: OpenJoin;
}) {
  const t = bilingual(zh);
  return (
    <table className="stations-table">
      <thead>
        <tr>
          <th>{t("节点", "Node")}</th>
          <th>{t("集群", "Cluster")}</th>
          <th>{t("状态", "State")}</th>
          <th>{t("发码人", "Issued by")}</th>
          <th>{t("发码时间", "Issued")}</th>
          <th>{t("过期时间", "Expires")}</th>
          <th>{t("WireGuard 公钥", "WireGuard key")}</th>
          <th>{t("隧道地址", "Tunnel address")}</th>
          <th />
        </tr>
      </thead>
      <tbody>
        {admissions.map((admission) => (
          <AdmissionRow
            key={`${admission.cluster_id}/${admission.node_name}`}
            admission={admission}
            cluster={clusters.find((cluster) => cluster.id === admission.cluster_id)}
            actions={actions}
            zh={zh}
            onJoin={onJoin}
          />
        ))}
      </tbody>
    </table>
  );
}

// One record per node that joined by a code or over SSH: reissue, revoke, or clear a join that never made a node
// (one Redeemed, not Joined).
export function AdmissionRecords({ admissions, clusters, loadError, zh, onJoin, onChanged }: {
  admissions: NodeAdmission[];
  clusters: ClusterSummary[];
  // Why the admissions of a cluster could not be read.
  loadError: string;
  zh: boolean;
  onJoin: OpenJoin;
  onChanged: () => Promise<void>;
}) {
  const t = bilingual(zh);
  const actions = useAdmissionActions({ zh, onReissued: onJoin, onChanged });
  const error = actions.error || loadError;
  const title = t("入网记录", "Admission records");
  return (
    <section className="table-panel station-admissions" aria-label={title}>
      <div className="station-operation-history-heading">
        <strong>
          <KeyRound size={14} /> {title}
        </strong>
        <small className="muted">
          {t(
            "每台用入网码加入的节点一条：码是否已用、谁发的、何时过期。码本身不保存。",
            "One per node that joined by a code: whether the code was used, who issued it, when it expires. The code itself is not kept.",
          )}
        </small>
      </div>
      {error && <div className="cert-error" role="alert">{error}</div>}
      {admissions.length === 0 ? (
        <div className="stations-state muted">{t("没有入网记录", "No admission records")}</div>
      ) : (
        <AdmissionTable admissions={admissions} clusters={clusters} actions={actions} zh={zh} onJoin={onJoin} />
      )}
    </section>
  );
}
