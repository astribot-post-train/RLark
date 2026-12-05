import { ExternalLink } from "lucide-react";
import type { CRDNode } from "../../types";
import { CopyButton } from "./CopyButton.js";
import {
  nodeClockContested,
  nodeClockLine,
  nodeLinkHealth,
  nodeLinkLine,
  nodeNeedsPerson,
  nodeNetworkModel,
  nodeSelfLine,
  vendorPageURL,
  type NodeNetworkDisplay,
} from "../lib/nodeNetwork.js";
import { formatChinaDateTime } from "../../utils/time.js";

// lan is the address of a robot's entry device (its Orin) on its site's network, where a scan last saw it.
export function NodeNetworkAddresses({
  node,
  network,
  lan,
  zh,
}: {
  node: CRDNode;
  network?: NodeNetworkDisplay;
  lan?: string;
  zh: boolean;
}) {
  const model = nodeNetworkModel(node, network);
  const vendorPage = vendorPageURL(node);
  const messages = {
    unreported: zh ? "未上报" : "Not reported",
    stale: zh ? "上次上报" : "Last reported",
    unavailable: zh ? "数据不可用" : "Unavailable",
  };
  return (
    <span className="node-network-addresses">
      {!model.addresses.some((entry) => entry.kind === "node") && (
        <span className="node-network-line">
          <span className="node-network-label">{zh ? "节点" : "Node"}</span>
          <span>—</span>
        </span>
      )}
      {model.addresses.map((entry) => (
        <span
          className="node-network-line"
          key={`${entry.kind}/${entry.address}`}
        >
          <span className="node-network-label">
            {entry.kind === "wg" ? "WG" : zh ? "节点" : "Node"}
          </span>
          <code
            className="node-row-ip"
            title={[entry.interface, entry.cidr ?? entry.address]
              .filter(Boolean)
              .join(" · ")}
          >
            {entry.address}
          </code>
          {!(entry.kind === "wg" && model.message === "stale") && (
            <CopyButton
              value={entry.address}
              zh={zh}
              iconOnly
              className="node-network-copy"
              label={`${zh ? "复制" : "Copy"} ${entry.kind === "wg" ? "WG" : zh ? "节点 IP" : "node IP"} ${entry.address}`}
            />
          )}
        </span>
      ))}
      {lan && (
        <span
          className="node-network-line"
          title={
            zh
              ? "Orin 在局域网的地址，最近一次扫描看到的"
              : "The Orin's address on the site's network, where a scan last saw it"
          }
        >
          <span className="node-network-label">{zh ? "局域网" : "LAN"}</span>
          <code className="node-row-ip">{lan}</code>
          <CopyButton
            value={lan}
            zh={zh}
            iconOnly
            className="node-network-copy"
            label={`${zh ? "复制 局域网" : "Copy LAN"} ${lan}`}
          />
        </span>
      )}
      {vendorPage && (
        <span className="node-network-line">
          <span className="node-network-label">{zh ? "厂商" : "Vendor"}</span>
          <a
            className="node-vendor-page"
            href={vendorPage}
            target="_blank"
            rel="noreferrer"
            onClick={(event) => event.stopPropagation()}
          >
            {zh ? "厂商页面" : "Vendor page"}
            <ExternalLink size={12} aria-hidden="true" />
          </a>
        </span>
      )}
      {model.message && (
        <span
          className={`node-network-line node-network-note ${model.message}`}
        >
          <span className="node-network-label">WG</span>
          <span>
            {messages[model.message]}
            {model.message === "stale" && model.reportedAt
              ? ` · ${formatChinaDateTime(model.reportedAt)}`
              : ""}
          </span>
        </span>
      )}
    </span>
  );
}

// A node's site link, clock and self-heal lines: they say whether it can be
// reached, so the list shows them under its status rather than its addresses.
export function NodeLinkState({
  network,
  zh,
}: {
  network?: NodeNetworkDisplay;
  zh: boolean;
}) {
  if (!network?.site) return null;
  const selfLine = nodeSelfLine(network.site, zh);
  return (
    <span className="node-network-addresses">
      <span
        className={`node-network-line node-link ${nodeLinkHealth(network.site)}`}
        title={network.site.summary || undefined}
      >
        <span className="node-network-label">{zh ? "链路" : "Link"}</span>
        <span>{nodeLinkLine(network.site, zh)}</span>
      </span>
      {network.site.clock && (
        <span
          className={`node-network-line node-link ${nodeClockContested(network.site.clock) ? "down" : { Aligned: "connected", Off: "down", Unknown: "unknown" }[network.site.clock.state]}`}
          title={
            network.site.clock.reason ||
            (zh
              ? `测量误差 ±${(network.site.clock.round_trip_ms / 2).toFixed(0)} ms`
              : `±${(network.site.clock.round_trip_ms / 2).toFixed(0)} ms`)
          }
        >
          <span className="node-network-label">{zh ? "时钟" : "Clock"}</span>
          <span>{nodeClockLine(network.site.clock, zh)}</span>
        </span>
      )}
      {network.site.self && selfLine && (
        <span
          className={`node-network-line node-link ${network.site.self.state === "down" || nodeNeedsPerson(network.site) ? "down" : "connected"}`}
          title={network.site.self.actions.at(-1)?.result}
        >
          <span className="node-network-label">
            {zh ? "自愈" : "Self-heal"}
          </span>
          <span>{selfLine}</span>
        </span>
      )}
    </span>
  );
}
