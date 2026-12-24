import type { ReactNode } from "react";
import { ArrowDown, ArrowRight, X } from "lucide-react";
import { bilingual, type ZhEn } from "../../i18n";
import { stationLinkRates, type StationTelemetryPath } from "../../lib/stationTelemetry";
import { StationLinkHealth } from "./StationLinkCharts";
import {
  pathRttMs,
  stationLinkNeedsAttention,
  stationLinkPriority,
  stationMapTone,
  stationNodeName,
} from "./linkMetrics";
import { linkFormatters, linkWords, probeFailedLabel, stationLinkStatuses } from "./linkText";
import type { StationLinkRow, StationNodeSelection } from "./stationMap";
import type { StationMapIDs } from "./stationMapIDs";
import type { StationMapVertex } from "./stationMapLayout";
import type { StationMapSelection } from "./useStationMapSelection";

type Props = {
  ids: StationMapIDs;
  // The slowest first.
  links: StationLinkRow[];
  alerts: boolean;
  selection: StationMapSelection;
  siteLabel: (site: string) => string;
  zh: boolean;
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

function PathPicker({ paths, path, zh, onPathKey }: {
  paths: StationTelemetryPath[];
  path: StationTelemetryPath;
  zh: boolean;
  onPathKey: (key: string) => void;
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
  link, selection, ids, zh, onInspect,
}: Pick<Props, "selection" | "ids" | "zh" | "onInspect"> & { link: StationLinkRow }) {
  const t = bilingual(zh);
  const { paths } = link.edge;
  const path = paths.find((candidate) => keyOf(candidate) === selection.path) ?? paths[0];
  return (
    <section className="station-map-selected">
      <RailHeader
        title={t("链路详情", "Link details")}
        closeLabel={t("关闭链路详情", "Close link details")}
        onClose={selection.close}
      />
      <div className="station-rail-endpoints">
        {link.sites.map((name, index) => (
          <strong key={index}>{name}</strong>
        ))}
      </div>
      <LinkDirections link={link} zh={zh} />
      <PathPicker paths={paths} path={path} zh={zh} onPathKey={selection.selectPath} />
      <PathReadings path={path} zh={zh} />
      <button
        type="button"
        className="station-map-inspect-action"
        onClick={() => document.getElementById(ids.distribution)?.focus()}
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
  site, selection, siteLabel, ids, zh,
}: Pick<Props, "selection" | "siteLabel" | "ids" | "zh"> & { site: StationMapVertex }) {
  const t = bilingual(zh);
  return (
    <section className="station-map-selected">
      <RailHeader
        title={siteLabel(site.id)}
        closeLabel={t("收起站点网络", "Collapse site network")}
        onClose={selection.close}
      />
      <p>{t(`${site.members.length} 个已接入节点`, `${site.members.length} enrolled nodes`)}</p>
      <button
        type="button"
        className="station-map-inspect-action"
        onClick={() => document.getElementById(ids.siteNetwork)?.focus()}
      >
        {t("查看站点网络", "View site network")}
        <ArrowDown size={14} aria-hidden="true" />
      </button>
    </section>
  );
}

/** The links the overview lists: the worst of those with issues, or of all when none has any. */
function linksToWatch(links: StationLinkRow[]) {
  const attention = links.filter(({ edge }) => stationLinkNeedsAttention(edge.tone));
  const observed = (attention.length ? attention : [...links])
    .sort((a, b) => stationLinkPriority(a.edge.tone) - stationLinkPriority(b.edge.tone))
    .slice(0, 3);
  return { observed, hasAttention: attention.length > 0 };
}

function LinkList({ ids, links, alerts, selection, zh, onExpandAll }: Props) {
  const t = bilingual(zh);
  const { observed, hasAttention } = linksToWatch(links);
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
          onClick={() => selection.selectLink(edge.id)}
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
            document.getElementById(ids.linkStats)?.focus();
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
  const { link, site } = props.selection;
  if (link) return <LinkDetails {...props} link={link} />;
  if (site) return <SiteSummary {...props} site={site} />;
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
      ref={props.selection.inspectorRef}
      tabIndex={-1}
      className="station-map-inspector"
      aria-label={bilingual(props.zh)("拓扑详情", "Topology details")}
    >
      <InspectorView {...props} />
    </aside>
  );
}
