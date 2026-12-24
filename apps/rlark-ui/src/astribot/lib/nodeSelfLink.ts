import { formatChinaDateTime } from "../../utils/time.js";
import { bilingual, type ZhEn } from "../i18n.js";
import { parseAnnotation } from "./annotation.js";
import { nodeLinkHealth, type SiteNodeLinks } from "./nodeNetwork.js";

interface SelfAction {
  at: number;
  step: string;
  result: string;
}

// The node's own record of its tunnel (site-nodes link, the Node annotation rlark.io/link: its station-gateway's
// link.json as last reported once Station API answered). Times are Unix seconds of the node's clock.
export interface NodeSelfLink {
  state: "up" | "down";
  since: number;
  // What restarts the machine when its tunnel stays down; absent: a person does.
  restartOwner?: string;
  restarts: number;
  restart?: { id: number; at: number; why: string };
  // The last 10; step is down, recovered, uplink, wireguard, restart, unowned or rlark.
  actions: SelfAction[];
}

// The record Station API writes; a node that has done nothing yet has null for its actions.
export function nodeSelfLink(raw?: string): NodeSelfLink | undefined {
  const link = parseAnnotation<
    (Omit<NodeSelfLink, "actions"> & { actions: SelfAction[] | null }) | undefined
  >(raw, undefined);
  return link && { ...link, actions: link.actions ?? [] };
}

const selfSteps: Record<string, ZhEn> = {
  down: ["断网", "down"],
  recovered: ["恢复", "recovered"],
  uplink: ["重新拉起网卡", "uplink taken up again"],
  wireguard: ["重建 WireGuard", "WireGuard made anew"],
  restart: ["重启", "restart"],
  unowned: ["需人工重启", "needs a person to restart"],
  rlark: ["Station API", "Station API"],
};

export function nodeSelfStep(step: string, zh: boolean): string {
  return bilingual(zh)(...(selfSteps[step] ?? [step, step]));
}

// MM-DD HH:MM in China time.
export function nodeSelfTime(at: number): string {
  return formatChinaDateTime(new Date(at * 1000).toISOString()).slice(5, 16);
}

// The hubs hear the node down and nothing on it owns its restart (by the owner it last reported): a person restarts it.
export function nodeNeedsPerson(site: SiteNodeLinks): boolean {
  return (
    !!site.self && !site.self.restartOwner && nodeLinkHealth(site) === "down"
  );
}

export function nodeSelfTone(site: SiteNodeLinks): "down" | "connected" {
  return site.self?.state === "down" || nodeNeedsPerson(site) ? "down" : "connected";
}

// One short line of what the node did of itself: down since when and its last step, or when it recovered and after
// how long; "" for nothing to say. The record reaches RLark only once the node is back, so whether a person must
// restart it now comes from the hubs' links and the owner it last reported; a past outage nothing restarted is marked.
export function nodeSelfLine(site: SiteNodeLinks, zh: boolean): string {
  const link = site.self;
  if (!link) return "";
  const person = nodeNeedsPerson(site) ? nodeSelfStep("unowned", zh) : "";
  const newest = [...link.actions].reverse();
  if (!newest.length) return person;
  const mark = outageMark(newest, person, zh);
  return link.state === "down" ? downLine(link, newest[0], zh) + mark : recoveryLine(link, newest, mark, zh);
}

function downLine(link: NodeSelfLink, last: SelfAction, zh: boolean): string {
  const since = nodeSelfTime(link.since);
  const step = nodeSelfStep(last.step, zh);
  return bilingual(zh)(`断网自 ${since} · 最近：${step}`, `Down since ${since} · last: ${step}`);
}

// A node up with no recovery in its record has no outage for mark to speak of.
function recoveryLine(link: NodeSelfLink, newest: SelfAction[], mark: string, zh: boolean): string {
  const t = bilingual(zh);
  const recovered = newest.find((action) => action.step === "recovered");
  if (!recovered) {
    const since = nodeSelfTime(link.since);
    return t(`通 自 ${since}`, `Up since ${since}`);
  }
  const at = nodeSelfTime(recovered.at);
  const down = newest.find((action) => action.step === "down" && action.at <= recovered.at);
  const minutes = down && Math.max(1, Math.round((recovered.at - down.at) / 60));
  const after = minutes ? t(`（断 ${minutes} 分钟）`, ` after ${minutes} min`) : "";
  return t(`${at} 恢复`, `Recovered ${at}`) + after + mark;
}

// What the line ends with: a person must restart it now, or nothing on the node restarted it in its last outage.
function outageMark(newest: SelfAction[], person: string, zh: boolean): string {
  if (person) return ` · ${person}`;
  const lastDown = newest.findIndex((action) => action.step === "down");
  const sinceDown = lastDown < 0 ? newest : newest.slice(0, lastDown);
  const unowned = sinceDown.some((action) => action.step === "unowned");
  return unowned ? bilingual(zh)(" · 未自动重启", " · not restarted automatically") : "";
}
