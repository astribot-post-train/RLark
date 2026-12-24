import { ChevronDown, Network } from "lucide-react";
import { bilingual } from "../i18n.js";
import { nodeLinkHealth, nodeLinkLine, type NodeNetworkDisplay } from "../lib/nodeNetwork.js";
import { nodeSelfLine, nodeSelfStep, nodeSelfTime, nodeSelfTone } from "../lib/nodeSelfLink.js";
import { formatChinaDateTime } from "../../utils/time.js";

type NodeSite = NonNullable<NodeNetworkDisplay["site"]>;

// The node's site-network links as each Hub sees them, for the node page.
// network is undefined until the first read.
export function NodeLinks({ network, zh, collapsible }: {
  network?: NodeNetworkDisplay;
  zh: boolean;
  collapsible?: boolean;
}) {
  const t = bilingual(zh);
  const site = network?.site;
  const title = t("站点网络链路", "Site network links");
  const description = t("每台 Hub 看到的这台节点，约 30 秒更新", "This node as each hub sees it, refreshed about every 30 s");

  if (collapsible && site) {
    return (
      <details className="station-network-links">
        <summary>
          <Network size={14} aria-hidden="true" />
          <span className="station-network-links-title">{title}</span>
          <span className={`node-link ${nodeLinkHealth(site)}`}>{nodeLinkLine(site, zh)}</span>
          <ChevronDown className="station-network-links-chevron" size={16} aria-hidden="true" />
        </summary>
        <div className="station-network-links-body">
          <p className="station-detail-note">{description}</p>
          <HubLinks site={site} zh={zh} />
        </div>
      </details>
    );
  }

  return (
    <section className="node-insight-section node-links">
      <div className="node-insight-section-head">
        <div>
          <span>{title}</span>
          <small>{description}</small>
        </div>
      </div>
      {site ? (
        <>
          <p className={`node-link ${nodeLinkHealth(site)}`}>{nodeLinkLine(site, zh)}</p>
          <HubLinks site={site} zh={zh} />
        </>
      ) : (
        <p className="muted">{network ? t("不在站点网络中", "Not in the site network") : t("读取中…", "Loading…")}</p>
      )}
    </section>
  );
}

// What each hub sees of the node, and what the node did by itself to be seen again.
function HubLinks({ site, zh }: { site: NodeSite; zh: boolean }) {
  const t = bilingual(zh);
  const states = {
    Connected: { text: t("已连通", "Connected"), tone: "connected" },
    Unanswered: { text: t("有请求无会话", "Unanswered"), tone: "down" },
    Silent: { text: t("收不到", "Silent"), tone: "down" },
    Unknown: { text: t("无近况", "Unknown"), tone: "unknown" },
  };
  const selfLine = nodeSelfLine(site, zh);
  return (
    <>
      {site.summary && <p className="node-link-summary">{site.summary}</p>}
      {site.links.length > 0 && (
        <dl className="node-info-list">
          {site.links.map((link) => (
            <div key={link.hub}>
              <dt>{link.hub}</dt>
              <dd>
                <span className={`node-link ${states[link.state].tone}`}>{states[link.state].text}</span>
                <small>
                  {t("自 ", "since ")}
                  {formatChinaDateTime(link.since)}
                  {link.latest_handshake && ` · ${t("最后握手", "last handshake")} ${formatChinaDateTime(link.latest_handshake)}`}
                </small>
              </dd>
            </div>
          ))}
        </dl>
      )}
      {site.self && selfLine && (
        <div className="node-link-self">
          <p className={`node-link ${nodeSelfTone(site)}`}>
            {t("节点自愈：", "Self-heal: ")}
            {selfLine}
          </p>
          <ul className="node-link-actions">
            {[...site.self.actions].reverse().map((action, index) => (
              <li key={index}>
                <small>{nodeSelfTime(action.at)}</small> {nodeSelfStep(action.step, zh)} — {action.result}
              </li>
            ))}
          </ul>
        </div>
      )}
    </>
  );
}
