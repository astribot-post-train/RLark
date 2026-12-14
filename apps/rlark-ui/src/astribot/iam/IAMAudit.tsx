import { useMemo } from "react";
import { Activity, ClipboardList, Search, UsersRound, X } from "lucide-react";
import { iamText as text } from "./i18n";
import type { AuditEvent } from "./api";
import { dateLabel, eventLabels, initials, Stats } from "./parts";

export type AuditFilters = { query: string; actor: string; action: string; result: "" | AuditEvent["result"]; hours: string };
export const noAuditFilters: AuditFilters = { query: "", actor: "", action: "", result: "", hours: "" };

// The audit log with its filters; a row opens the event in the page's drawer.
export function IAMAudit({ zh, events, filters, setFilters, onSelect }: {
  zh: boolean;
  events: AuditEvent[];
  filters: AuditFilters;
  setFilters: (filters: AuditFilters) => void;
  onSelect: (eventId: string, trigger: HTMLElement) => void;
}) {
  const filter = (patch: Partial<AuditFilters>) => setFilters({ ...filters, ...patch });
  const actors = useMemo(() => [...new Set(events.map((event) => event.actor))].sort(), [events]);
  const filteredEvents = useMemo(() => events.filter((event) => {
    const query = filters.query.trim().toLowerCase();
    const withinTime = !filters.hours || Date.parse(event.time) >= Date.now() - Number(filters.hours) * 60 * 60 * 1000;
    const queryMatch = !query || [event.actor, event.target, event.ip, event.detail].some((value) => value.toLowerCase().includes(query));
    return queryMatch && (!filters.actor || event.actor === filters.actor) && (!filters.action || event.action === filters.action) &&
      (!filters.result || event.result === filters.result) && withinTime;
  }), [events, filters]);
  const today = new Date().toDateString();
  const recentActors = new Set(events.filter((entry) => Date.now() - Date.parse(entry.time) < 7 * 24 * 60 * 60 * 1000).map((entry) => entry.actor)).size;
  return <div className="iam-content"><div className="iam-page-heading"><div><span className="iam-eyebrow">{text(zh, "managementEyebrow")}</span><h1>{text(zh, "audit")}</h1><p>{text(zh, "auditDescription")}</p></div></div>
    <Stats items={[
      { label: text(zh, "todayEvents"), value: events.filter((entry) => new Date(entry.time).toDateString() === today).length, icon: Activity },
      { label: text(zh, "failedEvents"), value: events.filter((entry) => entry.result === "failure").length, icon: X, tone: "danger" },
      { label: text(zh, "activeActors"), value: recentActors, icon: UsersRound, tone: "accent" },
      { label: text(zh, "retentionDays"), value: 90, icon: ClipboardList },
    ]} />
    <div className="iam-toolbar iam-audit-toolbar">
      <label className="iam-search"><Search size={17} /><span className="iam-visually-hidden">{text(zh, "searchAudit")}</span><input type="search" value={filters.query} onChange={(event) => filter({ query: event.target.value })} placeholder={text(zh, "searchAudit")} /></label>
      <label className="iam-filter"><span>{text(zh, "actor")}</span><select value={filters.actor} onChange={(event) => filter({ actor: event.target.value })}><option value="">{text(zh, "allActors")}</option>{actors.map((actor) => <option key={actor}>{actor}</option>)}</select></label>
      <label className="iam-filter"><span>{text(zh, "action")}</span><select value={filters.action} onChange={(event) => filter({ action: event.target.value })}><option value="">{text(zh, "allActions")}</option>{Object.keys(eventLabels).map((action) => <option key={action} value={action}>{text(zh, eventLabels[action])}</option>)}</select></label>
      <label className="iam-filter"><span>{text(zh, "result")}</span><select value={filters.result} onChange={(event) => filter({ result: event.target.value as AuditFilters["result"] })}><option value="">{text(zh, "allResults")}</option><option value="success">{text(zh, "success")}</option><option value="failure">{text(zh, "failure")}</option></select></label>
      <label className="iam-filter"><span>{text(zh, "time")}</span><select value={filters.hours} onChange={(event) => filter({ hours: event.target.value })}><option value="">{text(zh, "anyTime")}</option><option value="24">{text(zh, "day")}</option><option value="168">{text(zh, "week")}</option></select></label>
    </div>
    <section className="iam-panel iam-audit-panel" aria-live="polite"><div className="iam-panel-heading"><div><strong>{text(zh, "audit")}</strong><small>{text(zh, "eventDrawerHint")}</small></div><span>{filteredEvents.length}</span></div>
      {filteredEvents.length === 0
        ? <div className="iam-state"><Search size={26} /><strong>{text(zh, "noMatch")}</strong></div>
        : <div className="iam-table-wrap"><table className="iam-table iam-audit-table"><thead><tr>{(["time", "actor", "action", "target", "result", "ip"] as const).map((key) => <th key={key} scope="col">{text(zh, key)}</th>)}</tr></thead><tbody>{filteredEvents.map((entry) => <tr key={entry.id} className="iam-clickable-row" tabIndex={0} aria-label={`${text(zh, "eventDetails")}: ${entry.action} · ${entry.target}`} onClick={(event) => onSelect(entry.id, event.currentTarget)} onKeyDown={(event) => { if (event.key === "Enter") onSelect(entry.id, event.currentTarget); }}>
          <td data-label={text(zh, "time")}>{dateLabel(entry.time, zh)}</td><td data-label={text(zh, "actor")}><span className="iam-actor-cell"><span className="iam-avatar is-small">{initials(entry.actor)}</span>{entry.actor}</span></td>
          <td data-label={text(zh, "action")}>{text(zh, eventLabels[entry.action] ?? "action")}</td><td data-label={text(zh, "target")}>{entry.target}</td>
          <td data-label={text(zh, "result")}><span className={`iam-pill ${entry.result === "success" ? "is-active" : "is-disabled"}`}>{text(zh, entry.result)}</span></td>
          <td data-label={text(zh, "ip")}><code>{entry.ip}</code></td>
        </tr>)}</tbody></table></div>}
      <div className="iam-table-count">{filteredEvents.length} {text(zh, "eventCountSuffix")}</div></section>
  </div>;
}
