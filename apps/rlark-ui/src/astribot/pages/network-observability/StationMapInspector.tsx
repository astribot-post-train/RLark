import type { ReactNode, RefObject } from "react";
import { ArrowDown, ArrowRight, X } from "lucide-react";
import { bilingual, type ZhEn } from "../../i18n";
import { stationLinkRates, type StationTelemetryPath } from "../../lib/stationTelemetry";
import { StationLinkHealth } from "./StationLinkCharts";
import { pathRttMs, stationMapTone, stationNodeName } from "./linkMetrics";
import { linkFormatters, linkWords, probeFailedLabel, stationLinkStatuses } from "./linkText";
import type { StationLinkRow, StationNodeSelection } from "./stationMap";
import type { StationMapVertex } from "./stationMapLayout";

type Props = {
  id: string;
  inspectorRef: RefObject<HTMLElement | null>;
  distributionID: string;
  siteNetworkID: string;
  zh: boolean;
  alerts: boolean;
  links: StationLinkRow[];
  observed: StationLinkRow[];
  hasAttention: boolean;
  selected?: StationLinkRow;
  pathKey?: string;
  selectedSite?: StationMapVertex;
  siteLabel: (site: string) => string;
  onPathKey: (key: string) => void;
  onSelectLink: (linkID: string) => void;
  onClose: () => void;
  onExpandAll: () => void;
  onInspect: (target: StationNodeSelection) => void;
};

const listHeadLabels: Record<"attention" | "all", ZhEn> = {
  attention: ["待关注链路", "Links with issues"],
  all: ["站间链路", "Inter-site links"],
};

const emptyLabels: Record<"alerts" | "all", ZhEn> = {
  alerts: ["没有异常链路", "No links with issues"],
  all: ["暂无站间链路上报", "No inter-site link reports yet"],
};

const keyOf = (path: StationTelemetryPath) => JSON.stringify([path.source, path.destination]);

function RailHeader({ title, closeLabel, onClose }: { title: string; closeLabel: string; onClose: () => void }) {
  return (
    <header className="station-rail-header">
      <h3>{title}</h3>
      <button type="button" aria-label={closeLabel} onClick={onClose}>
        <X size={15} aria-hidden="true" />
      </button>
    </header>
  );
}

function PathReadings({ path, zh }: { path: StationTelemetryPath; zh: boolean }) {
  const t = bilingual(zh);
  const { rate, rtt } = linkFormatters(zh);
  const tone = stationMapTone(path);
  const { upload, download } = stationLinkRates(path);
  const readings: { label: string; value: ReactNode; tone?: string }[] = [
    { label: "HTTP RTT", value: rtt(pathRttMs(path)) },
    {
      label: t("探测状态", "Probe status"),
      value: t(...(tone === "down" ? probeFailedLabel : stationLinkStatuses[tone])),
      tone,
    },
    { label: t("上传速率", "Upload rate"), value: rate(upload) },
    { label: t("下载速率", "Download rate"), value: rate(download) },
    { label: t("丢包率", "Packet loss"), value: t(...linkWords.lossNotMeasured) },
    {
      label: t("上报时间", "Reported"),
      value: new Date(path.observedAt).toLocaleTimeString(zh ? "zh-CN" : "en"),
    },
  ];
  return (
    <dl className="station-rail-readings">
      {readings.map(({ label, value, tone }) => (
        <div key={label}>
          <dt>{label}</dt>
          <dd data-tone={tone}>{value}</dd>
        </div>
      ))}
    </dl>
  );
}

function LinkDirections({ link, zh }: { link: StationLinkRow; zh: boolean }) {
  const t = bilingual(zh);
  const { rate } = linkFormatters(zh);
  return (
    <div className="station-rail-directions" aria-label={t("站间流量", "Inter-site traffic")}>
      {(["outbound", "inbound"] as const).map((direction) => (
        <div data-direction={direction} key={direction}>
          <span>{t(...linkWords[direction])}</span>
          <strong>{rate(link[direction], t(...linkWords.noSample))}</strong>
        </div>
      ))}
    </div>
  );
}

function PathPicker({ paths, path, zh, onPathKey }: Pick<Props, "zh" | "onPathKey"> & {
  paths: StationTelemetryPath[];
  path: StationTelemetryPath;
}) {
  return (
    <label className="station-map-direction">
      {bilingual(zh)("节点上报方向", "Reported node direction")}
      <select value={keyOf(path)} onChange={(event) => onPathKey(event.target.value)}>
        {paths.map((option) => (
          <option
            title={`${option.source} → ${option.destination}`}
            key={keyOf(option)}
            value={keyOf(option)}
          >
            {option.sourceNode} → {stationNodeName(option.destination)}
          </option>
        ))}
      </select>
    </label>
  );
}

function LinkDetails({
  link, pathKey, distributionID, zh, onPathKey, onClose, onInspect,
}: Pick<Props, "pathKey" | "distributionID" | "zh" | "onPathKey" | "onClose" | "onInspect"> & {
  link: StationLinkRow;
}) {
  const t = bilingual(zh);
  const { paths } = link.edge;
  const path = paths.find((candidate) => keyOf(candidate) === pathKey) ?? paths[0];
  return (
    <section className="station-map-selected">
      <RailHeader
        title={t("链路详情", "Link details")}
        closeLabel={t("关闭链路详情", "Close link details")}
        onClose={onClose}
      />
      <div className="station-rail-endpoints">
        {link.sites.map((name, index) => (
          <strong key={index}>{name}</strong>
        ))}
      </div>
      <LinkDirections link={link} zh={zh} />
      <PathPicker paths={paths} path={path} zh={zh} onPathKey={onPathKey} />
      <PathReadings path={path} zh={zh} />
      <button
        type="button"
        className="station-map-inspect-action"
        onClick={() => document.getElementById(distributionID)?.focus()}
      >
        {t("查看节点流量分布", "View traffic by node")}
        <ArrowDown size={14} />
      </button>
      <button
        type="button"
        className="station-map-inspect-action"
        onClick={() => onInspect({ source: path.source, target: path.destination })}
      >
        {t("查看节点路径", "Inspect node path")}
        <ArrowRight size={14} />
      </button>
    </section>
  );
}

function SiteSummary({
  site, siteLabel, siteNetworkID, zh, onClose,
}: Pick<Props, "siteLabel" | "siteNetworkID" | "zh" | "onClose"> & { site: StationMapVertex }) {
  const t = bilingual(zh);
  return (
    <section className="station-map-selected">
      <RailHeader
        title={siteLabel(site.id)}
        closeLabel={t("收起站点网络", "Collapse site network")}
        onClose={onClose}
      />
      <p>{t(`${site.members.length} 个已接入节点`, `${site.members.length} enrolled nodes`)}</p>
      <button
        type="button"
        className="station-map-inspect-action"
        onClick={() => document.getElementById(siteNetworkID)?.focus()}
      >
        {t("查看站点网络", "View site network")}
        <ArrowDown size={14} aria-hidden="true" />
      </button>
    </section>
  );
}

function LinkList({
  id, links, observed, hasAttention, alerts, zh, onSelectLink, onExpandAll,
}: Pick<Props, "id" | "links" | "observed" | "hasAttention" | "alerts" | "zh" | "onSelectLink" | "onExpandAll">) {
  const t = bilingual(zh);
  if (!observed.length) {
    return (
      <div className="station-rail-empty">
        <p>{t(...emptyLabels[alerts ? "alerts" : "all"])}</p>
      </div>
    );
  }
  return (
    <section className="station-rail-links">
      <header className="station-rail-list-head">
        <h3>{t(...listHeadLabels[hasAttention ? "attention" : "all"])}</h3>
        <small>{t("最高 RTT", "Max RTT")}</small>
      </header>
      {observed.map(({ edge, sites, label, maxRttMs }) => (
        <button
          key={edge.id}
          type="button"
          className="station-rail-link"
          data-tone={edge.tone}
          aria-label={label}
          onClick={() => onSelectLink(edge.id)}
        >
          <span className="station-rail-endpoints">
            {sites.map((name, index) => (
              <span key={index}>{name}</span>
            ))}
          </span>
          <span className="station-rail-signal">
            <strong>{linkFormatters(zh).rtt(maxRttMs)}</strong>
            <small>{t(...stationLinkStatuses[edge.tone])}</small>
          </span>
        </button>
      ))}
      {links.length > observed.length && (
        <button
          type="button"
          className="station-rail-all"
          onClick={() => {
            onExpandAll();
            document.getElementById(`${id}-link-stats`)?.focus();
          }}
        >
          {t(`查看全部 ${links.length} 条链路`, `View all ${links.length} links`)}
          <ArrowDown size={14} />
        </button>
      )}
    </section>
  );
}

function InspectorView(props: Props) {
  if (props.selected) return <LinkDetails {...props} link={props.selected} />;
  if (props.selectedSite) return <SiteSummary {...props} site={props.selectedSite} />;
  return (
    <>
      <StationLinkHealth links={props.links} zh={props.zh} />
      <LinkList {...props} />
    </>
  );
}

export function StationMapInspector(props: Props) {
  return (
    <aside
      ref={props.inspectorRef}
      tabIndex={-1}
      className="station-map-inspector"
      aria-label={bilingual(props.zh)("拓扑详情", "Topology details")}
    >
      <InspectorView {...props} />
    </aside>
  );
}
