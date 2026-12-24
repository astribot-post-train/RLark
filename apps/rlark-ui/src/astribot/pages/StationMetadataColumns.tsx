import type { ReactNode } from "react";
import { Fingerprint, KeyRound, ListFilter } from "lucide-react";
import type { ClusterSummary } from "../../types";
import { formatChinaDateTime } from "../../utils/time.js";
import type { StationItem } from "../api";
import { StatusPill } from "../components/StatusPill";
import { bilingual } from "../i18n";
import { cameraCells, publishedCameras, type CameraCell } from "../lib/cameras";
import { isRobotNode } from "../lib/robotPower.js";
import { admissionStateClass, type NodeAdmission, type SiteNode } from "../lib/siteNodeDisplay";
import { stationNetworkState, stationPhase } from "../lib/stationDisplay";
import { admissionLabels, conditionView } from "../lib/stationDrawer";
import { CopyValue, DetailField, NetworkBadge } from "./StationFields";
import type { SiteDataState } from "./useSiteNodes";

function DetailColumn({
  icon,
  title,
  children,
}: {
  icon: ReactNode;
  title: string;
  children: ReactNode;
}) {
  return (
    <section className="station-detail-column" aria-label={title}>
      <h4>
        {icon}
        {title}
      </h4>
      {children}
    </section>
  );
}

const worthShowing = (cell: CameraCell) =>
  cell.present !== false &&
  (cell.tone === "failed" || cell.tone === "pending" || Boolean(cell.note || cell.advice));

function CameraIssues({
  siteNode,
  siteDataState,
  zh,
}: {
  siteNode?: SiteNode;
  siteDataState: SiteDataState;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const cells = cameraCells(publishedCameras(siteNode?.cameras), zh, siteDataState !== "unavailable");
  const cameraIssues = cells.filter(worthShowing);
  if (!cameraIssues.length) return null;
  return (
    <div className="station-detail-diagnostics">
      <h5>{t("相机诊断", "Camera diagnostics")}</h5>
      <ul>
        {cameraIssues.map((cell) => (
          <li key={cell.view}>
            <strong>
              {cell.name} · {cell.badge}
            </strong>
            {(cell.note || cell.advice) && (
              <small>{[cell.note, cell.advice].filter(Boolean).join(" · ")}</small>
            )}
          </li>
        ))}
      </ul>
    </div>
  );
}

function IdentityColumn({
  station,
  cluster,
  siteNode,
  zh,
  children,
}: {
  station: StationItem;
  cluster?: ClusterSummary;
  siteNode?: SiteNode;
  zh: boolean;
  children: ReactNode;
}) {
  const t = bilingual(zh);
  return (
    <DetailColumn
      icon={<Fingerprint size={14} aria-hidden="true" />}
      title={t("身份", "Identity")}
    >
      <dl className="station-detail-fields">
        <DetailField label={t("记录名", "Record name")}>
          <CopyValue value={station.metadata.name} zh={zh} />
        </DetailField>
        <DetailField label={t("集群", "Cluster")}>
          <strong>{cluster?.name ?? t("集群未确定", "Cluster unresolved")}</strong>
        </DetailField>
        <DetailField label={t("集群 ID", "Cluster ID")}>
          <CopyValue value={cluster?.id} zh={zh} />
        </DetailField>
        <DetailField label={t("声明类型 / 型号", "Declared type / model")}>
          <strong>
            {[siteNode?.declared_type, siteNode?.declared_model].filter(Boolean).join(" · ") ||
              "—"}
          </strong>
        </DetailField>
        <DetailField label={t("观测类型 / 型号", "Observed type / model")}>
          <strong>
            {[siteNode?.observed_type, siteNode?.observed_model].filter(Boolean).join(" · ") ||
              "—"}
            {siteNode?.identity_verified && (
              <small className={siteNode.identity_verified === "False" ? "is-alert" : undefined}>
                {siteNode.identity_verified}
                {siteNode.identity_reason ? ` · ${siteNode.identity_reason}` : ""}
              </small>
            )}
          </strong>
        </DetailField>
        <DetailField label="Node UID">
          <CopyValue value={station.spec.nodeUID} zh={zh} />
        </DetailField>
        <DetailField label="System UUID">
          <CopyValue value={station.status?.observation?.systemUUID} zh={zh} />
        </DetailField>
      </dl>
      {children}
    </DetailColumn>
  );
}

function AdmissionFields({ admission, zh }: { admission?: NodeAdmission; zh: boolean }) {
  const t = bilingual(zh);
  const admissionText = admissionLabels(admission, zh);
  return (
    <>
      <DetailField label={t("隧道地址", "Tunnel address")} wide>
        <CopyValue value={admission?.tunnel_address} zh={zh} />
      </DetailField>
      <DetailField label={t("入网状态", "Admission status")}>
        <StatusPill tone={admission ? admissionStateClass(admission.state) : "status-stopped"}>
          {admissionText.state}
        </StatusPill>
      </DetailField>
      <DetailField label={t("发码人", "Issued by")}>
        <strong>{admissionText.issuer}</strong>
      </DetailField>
      <DetailField label={t("过期时间", "Expires")}>
        <strong>{formatChinaDateTime(admission?.expires_at)}</strong>
      </DetailField>
      <DetailField label={t("SSH 登录", "SSH login")} wide>
        {admission?.ssh_login ? (
          <code className="inline-code">{admission.ssh_login}</code>
        ) : (
          <strong>—</strong>
        )}
      </DetailField>
      <DetailField label={t("SSH 主机指纹", "SSH host fingerprint")} wide>
        <CopyValue value={admission?.ssh_host_key} zh={zh} />
      </DetailField>
      {admission?.reason && (
        <DetailField label={t("入网说明", "Admission detail")} wide>
          <strong>{admission.reason}</strong>
        </DetailField>
      )}
    </>
  );
}

function NetworkColumn({
  station,
  siteNode,
  admission,
  siteDataState,
  zh,
}: {
  station: StationItem;
  siteNode?: SiteNode;
  admission?: NodeAdmission;
  siteDataState: SiteDataState;
  zh: boolean;
}) {
  const t = bilingual(zh);
  return (
    <DetailColumn
      icon={<KeyRound size={14} aria-hidden="true" />}
      title={t("网络与入网", "Network and admission")}
    >
      {siteDataState === "loading" && (
        <p className="station-detail-note" role="status">
          {t("正在读取网络与入网信息…", "Loading network and admission details…")}
        </p>
      )}
      {siteDataState === "unavailable" && (
        <p className="station-detail-note">
          {t("网络与入网信息暂不可用。", "Network and admission details are unavailable.")}
        </p>
      )}
      <dl className="station-detail-fields">
        <DetailField label={t("网络已验证", "Network verified")}>
          <NetworkBadge state={stationNetworkState(station)} zh={zh} />
        </DetailField>
        <DetailField label={t("WireGuard 公钥", "WireGuard public key")} wide>
          <CopyValue value={siteNode?.network?.public_key ?? admission?.public_key} zh={zh} />
        </DetailField>
        <AdmissionFields admission={admission} zh={zh} />
      </dl>
      {siteDataState === "ready" && !siteNode && (
        <p className="station-detail-note">
          {t("该节点当前不在场站网络中。", "This node is not currently in the site network.")}
        </p>
      )}
    </DetailColumn>
  );
}

function ConditionsColumn({
  station,
  now,
  zh,
}: {
  station: StationItem;
  now: number;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const conditions = conditionView(station, now, zh);
  return (
    <DetailColumn
      icon={<ListFilter size={14} aria-hidden="true" />}
      title={t("条件", "Conditions")}
    >
      {conditions.length > 0 ? (
        <ul className="station-condition-list">
          {conditions.map((condition) => (
            <li key={condition.type}>
              <div className="station-condition-main">
                <strong>{condition.label}</strong>
                <small>{condition.type}</small>
              </div>
              <div className="station-condition-side">
                <span className={`station-condition-pill is-${condition.status.toLowerCase()}`}>
                  <i />
                  {condition.status}
                </span>
                {condition.lastTransitionTime && (
                  <small title={formatChinaDateTime(condition.lastTransitionTime)}>
                    {condition.relativeTime}
                  </small>
                )}
              </div>
              {(condition.reason || condition.message) && (
                <small className="station-condition-detail">
                  {[condition.reason, condition.message].filter(Boolean).join(" · ")}
                </small>
              )}
            </li>
          ))}
        </ul>
      ) : (
        <p className="station-detail-note">{t("暂无条件上报", "No conditions reported")}</p>
      )}
    </DetailColumn>
  );
}

export function StationMetadataColumns({
  station,
  cluster,
  siteNode,
  admission,
  labels,
  siteDataState,
  now,
  zh,
}: {
  station: StationItem;
  cluster?: ClusterSummary;
  siteNode?: SiteNode;
  admission?: NodeAdmission;
  labels?: Record<string, string>;
  siteDataState: SiteDataState;
  now: number;
  zh: boolean;
}) {
  const robot = isRobotNode(labels) && stationPhase(station) !== "Retired";
  return (
    <div className="station-detail-columns">
      <IdentityColumn station={station} cluster={cluster} siteNode={siteNode} zh={zh}>
        {robot && <CameraIssues siteNode={siteNode} siteDataState={siteDataState} zh={zh} />}
      </IdentityColumn>
      <NetworkColumn
        station={station}
        siteNode={siteNode}
        admission={admission}
        siteDataState={siteDataState}
        zh={zh}
      />
      <ConditionsColumn station={station} now={now} zh={zh} />
    </div>
  );
}
