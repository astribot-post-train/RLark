import { ExternalLink } from "lucide-react";
import type { CRDNode } from "../../types";
import { bilingual } from "../i18n.js";
import { CopyButton } from "./CopyButton.js";
import {
  nodeClockContested,
  nodeClockLine,
  nodeLinkHealth,
  nodeLinkLine,
  nodeNetworkModel,
  nodeSelfLine,
  nodeSelfTone,
  vendorPageURL,
  type NodeNetworkDisplay,
} from "../lib/nodeNetwork.js";
import { formatChinaDateTime } from "../../utils/time.js";

// lan is the address of a robot's entry device (its Orin) on its site's network, where a scan last saw it.
export function NodeNetworkAddresses({ node, network, lan, zh }: {
  node: CRDNode;
  network?: NodeNetworkDisplay;
  lan?: string;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const model = nodeNetworkModel(node, network);
  const vendorPage = vendorPageURL(node);
  const messages = {
    unreported: t("未上报", "Not reported"),
    stale: t("上次上报", "Last reported"),
    unavailable: t("数据不可用", "Unavailable"),
  };
  return (
    <span className="node-network-addresses">
      {!model.addresses.some((entry) => entry.kind === "node") && (
        <span className="node-network-line">
          <span className="node-network-label">{t("节点", "Node")}</span>
          <span>—</span>
        </span>
      )}
      {model.addresses.map((entry) => (
        <span className="node-network-line" key={`${entry.kind}/${entry.address}`}>
          <span className="node-network-label">{entry.kind === "wg" ? "WG" : t("节点", "Node")}</span>
          <code className="node-row-ip" title={[entry.interface, entry.cidr ?? entry.address].filter(Boolean).join(" · ")}>
            {entry.address}
          </code>
          {!(entry.kind === "wg" && model.message === "stale") && (
            <CopyButton
              value={entry.address}
              zh={zh}
              iconOnly
              className="node-network-copy"
              label={`${t("复制", "Copy")} ${entry.kind === "wg" ? "WG" : t("节点 IP", "node IP")} ${entry.address}`}
            />
          )}
        </span>
      ))}
      {lan && (
        <span
          className="node-network-line"
          title={t("Orin 在局域网的地址，最近一次扫描看到的", "The Orin's address on the site's network, where a scan last saw it")}
        >
          <span className="node-network-label">{t("局域网", "LAN")}</span>
          <code className="node-row-ip">{lan}</code>
          <CopyButton value={lan} zh={zh} iconOnly className="node-network-copy" label={`${t("复制 局域网", "Copy LAN")} ${lan}`} />
        </span>
      )}
      {vendorPage && (
        <span className="node-network-line">
          <span className="node-network-label">{t("厂商", "Vendor")}</span>
          <a className="node-vendor-page" href={vendorPage} target="_blank" rel="noreferrer" onClick={(event) => event.stopPropagation()}>
            {t("厂商页面", "Vendor page")}
            <ExternalLink size={12} aria-hidden="true" />
          </a>
        </span>
      )}
      {model.message && (
        <span className={`node-network-line node-network-note ${model.message}`}>
          <span className="node-network-label">WG</span>
          <span>
            {messages[model.message]}
            {model.message === "stale" && model.reportedAt ? ` · ${formatChinaDateTime(model.reportedAt)}` : ""}
          </span>
        </span>
      )}
    </span>
  );
}

// A node's site link, clock and self-heal lines: they say whether it can be
// reached, so the list shows them under its status rather than its addresses.
export function NodeLinkState({ network, zh }: { network?: NodeNetworkDisplay; zh: boolean }) {
  if (!network?.site) return null;
  const t = bilingual(zh);
  const site = network.site;
  const selfLine = nodeSelfLine(site, zh);
  const clockTone = (clock: NonNullable<typeof site.clock>) =>
    nodeClockContested(clock) ? "down" : { Aligned: "connected", Off: "down", Unknown: "unknown" }[clock.state];
  return (
    <span className="node-network-addresses">
      <span className={`node-network-line node-link ${nodeLinkHealth(site)}`} title={site.summary || undefined}>
        <span className="node-network-label">{t("链路", "Link")}</span>
        <span>{nodeLinkLine(site, zh)}</span>
      </span>
      {site.clock && (
        <span
          className={`node-network-line node-link ${clockTone(site.clock)}`}
          title={site.clock.reason || `${t("测量误差 ", "")}±${(site.clock.round_trip_ms / 2).toFixed(0)} ms`}
        >
          <span className="node-network-label">{t("时钟", "Clock")}</span>
          <span>{nodeClockLine(site.clock, zh)}</span>
        </span>
      )}
      {site.self && selfLine && (
        <span className={`node-network-line node-link ${nodeSelfTone(site)}`} title={site.self.actions.at(-1)?.result}>
          <span className="node-network-label">{t("自愈", "Self-heal")}</span>
          <span>{selfLine}</span>
        </span>
      )}
    </span>
  );
}
