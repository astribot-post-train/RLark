import type { ReactNode } from "react";
import { ExternalLink } from "lucide-react";
import type { CRDNode } from "../../types";
import { formatChinaDateTime } from "../../utils/time.js";
import { bilingual } from "../i18n.js";
import { nodeClockContested, nodeClockLine } from "../lib/nodeClock.js";
import {
  nodeLinkHealth,
  nodeLinkLine,
  nodeNetworkModel,
  type NodeNetworkDisplay,
} from "../lib/nodeNetwork.js";
import { nodeSelfLine, nodeSelfTone } from "../lib/nodeSelfLink.js";
import { vendorPageURL } from "../lib/vendorPage.js";
import { CopyButton } from "./CopyButton.js";

function NetworkLine({ label, tone = "", title, children }: { label: string; tone?: string; title?: string; children: ReactNode }) {
  return (
    <span className={`node-network-line${tone && ` ${tone}`}`} title={title}>
      <span className="node-network-label">{label}</span>
      {children}
    </span>
  );
}

// lan is the address of a robot's entry device (its Orin) on its site's network, where a scan last saw it.
export function NodeNetworkAddresses({ node, network, lan, zh }: {
  node: CRDNode;
  network?: NodeNetworkDisplay;
  lan?: string;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const { addresses, message, reportedAt } = nodeNetworkModel(node, network);
  const vendorPage = vendorPageURL(node);
  const messages = {
    unreported: t("未上报", "Not reported"),
    stale: t("上次上报", "Last reported"),
    unavailable: t("数据不可用", "Unavailable"),
  };
  const copyButton = (address: string, label: string) => (
    <CopyButton value={address} zh={zh} iconOnly className="node-network-copy" label={`${label} ${address}`} />
  );
  return (
    <span className="node-network-addresses">
      {!addresses.some((entry) => entry.kind === "node") && <NetworkLine label={t("节点", "Node")}><span>—</span></NetworkLine>}
      {addresses.map((entry) => {
        const isTunnel = entry.kind === "wg";
        return (
          <NetworkLine key={`${entry.kind}/${entry.address}`} label={isTunnel ? "WG" : t("节点", "Node")}>
            <code className="node-row-ip" title={[entry.interface, entry.cidr ?? entry.address].filter(Boolean).join(" · ")}>
              {entry.address}
            </code>
            {!(isTunnel && message === "stale") &&
              copyButton(entry.address, isTunnel ? t("复制 WG", "Copy WG") : t("复制 节点 IP", "Copy node IP"))}
          </NetworkLine>
        );
      })}
      {lan && (
        <NetworkLine
          label={t("局域网", "LAN")}
          title={t("Orin 在局域网的地址，最近一次扫描看到的", "The Orin's address on the site's network, where a scan last saw it")}
        >
          <code className="node-row-ip">{lan}</code>
          {copyButton(lan, t("复制 局域网", "Copy LAN"))}
        </NetworkLine>
      )}
      {vendorPage && (
        <NetworkLine label={t("厂商", "Vendor")}>
          <a className="node-vendor-page" href={vendorPage} target="_blank" rel="noreferrer" onClick={(event) => event.stopPropagation()}>
            {t("厂商页面", "Vendor page")}
            <ExternalLink size={12} aria-hidden="true" />
          </a>
        </NetworkLine>
      )}
      {message && (
        <NetworkLine label="WG" tone={`node-network-note ${message}`}>
          <span>
            {messages[message]}
            {message === "stale" && reportedAt ? ` · ${formatChinaDateTime(reportedAt)}` : ""}
          </span>
        </NetworkLine>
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
      <NetworkLine label={t("链路", "Link")} tone={`node-link ${nodeLinkHealth(site)}`} title={site.summary || undefined}>
        <span>{nodeLinkLine(site, zh)}</span>
      </NetworkLine>
      {site.clock && (
        <NetworkLine
          label={t("时钟", "Clock")}
          tone={`node-link ${clockTone(site.clock)}`}
          title={site.clock.reason || `${t("测量误差 ", "")}±${(site.clock.round_trip_ms / 2).toFixed(0)} ms`}
        >
          <span>{nodeClockLine(site.clock, zh)}</span>
        </NetworkLine>
      )}
      {site.self && selfLine && (
        <NetworkLine label={t("自愈", "Self-heal")} tone={`node-link ${nodeSelfTone(site)}`} title={site.self.actions.at(-1)?.result}>
          <span>{selfLine}</span>
        </NetworkLine>
      )}
    </span>
  );
}
