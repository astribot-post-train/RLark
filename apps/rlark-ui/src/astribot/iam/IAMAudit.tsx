import { useMemo } from "react";
import { Activity, Search, UsersRound, X } from "lucide-react";
import { iamText as text } from "./i18n";
import type { AuditEvent } from "./api";
import { dateLabel, eventLabel, eventLabels, FilterSelect, initials, PageHeading, SearchField, Stats } from "./parts";

export type AuditFilters = { query: string; actor: string; action: string; result: "" | AuditEvent["result"]; hours: string };
export const noAuditFilters: AuditFilters = { query: "", actor: "", action: "", result: "", hours: "" };

const HOUR_MS = 60 * 60 * 1000;
const columns = ["time", "actor", "action", "target", "result", "ip"] as const;

const isWithin = (event: AuditEvent, hours: number) => Date.now() - Date.parse(event.time) <= hours * HOUR_MS;

function matches(event: AuditEvent, filters: AuditFilters) {
  const query = filters.query.trim().toLowerCase();
  return (
    [event.actor, event.target, event.ip, event.detail].some((value) => value.toLowerCase().includes(query)) &&
    (!filters.actor || event.actor === filters.actor) &&
    (!filters.action || event.action === filters.action) &&
    (!filters.result || event.result === filters.result) &&
    (!filters.hours || isWithin(event, Number(filters.hours)))
  );
}

function AuditStats({ zh, events }: { zh: boolean; events: AuditEvent[] }) {
  const today = new Date().toDateString();
  const recentActors = new Set(events.filter((event) => isWithin(event, 7 * 24)).map((event) => event.actor)).size;
  const todayEvents = events.filter((event) => new Date(event.time).toDateString() === today).length;
  const failedEvents = events.filter((event) => event.result === "failure").length;
  return (
    <Stats items={[
      { label: text(zh, "todayEvents"), value: todayEvents, icon: Activity },
      { label: text(zh, "failedEvents"), value: failedEvents, icon: X, tone: "danger" },
      { label: text(zh, "activeActors"), value: recentActors, icon: UsersRound, tone: "accent" },
    ]} />
  );
}

function AuditRow({ zh, event, onSelect }: {
  zh: boolean; event: AuditEvent; onSelect: (eventId: string, trigger: HTMLElement) => void;
}) {
  return (
    <tr
      className="iam-clickable-row"
      tabIndex={0}
      aria-label={`${text(zh, "eventDetails")}: ${event.action} · ${event.target}`}
      onClick={(click) => onSelect(event.id, click.currentTarget)}
      onKeyDown={(press) => {
        if (press.key === "Enter") onSelect(event.id, press.currentTarget);
      }}
    >
      <td data-label={text(zh, "time")}>{dateLabel(event.time, zh)}</td>
      <td data-label={text(zh, "actor")}>
        <span className="iam-actor-cell">
          <span className="iam-avatar is-small">{initials(event.actor)}</span>{event.actor}
        </span>
      </td>
      <td data-label={text(zh, "action")}>{eventLabel(zh, event.action)}</td>
      <td data-label={text(zh, "target")}>{event.target}</td>
      <td data-label={text(zh, "result")}>
        <span className={`iam-pill ${event.result === "success" ? "is-active" : "is-disabled"}`}>{text(zh, event.result)}</span>
      </td>
      <td data-label={text(zh, "ip")}><code>{event.ip}</code></td>
    </tr>
  );
}

function AuditToolbar({ zh, events, filters, setFilters }: {
  zh: boolean; events: AuditEvent[]; filters: AuditFilters; setFilters: (filters: AuditFilters) => void;
}) {
  const actors = useMemo(() => [...new Set(events.map((event) => event.actor))].sort(), [events]);
  const filter = (patch: Partial<AuditFilters>) => setFilters({ ...filters, ...patch });
  return (
    <div className="iam-toolbar iam-audit-toolbar">
      <SearchField label={text(zh, "searchAudit")} value={filters.query} onChange={(query) => filter({ query })} />
      <FilterSelect
        label={text(zh, "actor")} all={text(zh, "allActors")} value={filters.actor}
        options={actors.map((actor) => [actor, actor])} onChange={(actor) => filter({ actor })}
      />
      <FilterSelect
        label={text(zh, "action")} all={text(zh, "allActions")} value={filters.action}
        options={Object.entries(eventLabels).map(([action, label]) => [action, text(zh, label)])}
        onChange={(action) => filter({ action })}
      />
      <FilterSelect
        label={text(zh, "result")} all={text(zh, "allResults")} value={filters.result}
        options={[["success", text(zh, "success")], ["failure", text(zh, "failure")]]}
        onChange={(result) => filter({ result })}
      />
      <FilterSelect
        label={text(zh, "time")} all={text(zh, "anyTime")} value={filters.hours}
        options={[["24", text(zh, "day")], ["168", text(zh, "week")]]} onChange={(hours) => filter({ hours })}
      />
    </div>
  );
}

// The audit log with its filters; a row opens the event in the page's drawer.
export function IAMAudit({ zh, events, filters, setFilters, onSelect }: {
  zh: boolean;
  events: AuditEvent[];
  filters: AuditFilters;
  setFilters: (filters: AuditFilters) => void;
  onSelect: (eventId: string, trigger: HTMLElement) => void;
}) {
  const shown = useMemo(() => events.filter((event) => matches(event, filters)), [events, filters]);
  return (
    <div className="iam-content">
      <PageHeading
        eyebrow={text(zh, "managementEyebrow")}
        title={text(zh, "audit")}
        description={<>{text(zh, "auditDescription")} {text(zh, "auditScope")}{events.length}</>}
      />
      <AuditStats zh={zh} events={events} />
      <AuditToolbar zh={zh} events={events} filters={filters} setFilters={setFilters} />
      <section className="iam-panel iam-audit-panel" aria-live="polite">
        <div className="iam-panel-heading">
          <div><strong>{text(zh, "audit")}</strong><small>{text(zh, "eventDrawerHint")}</small></div>
          <span>{shown.length}</span>
        </div>
        {shown.length === 0 ? (
          <div className="iam-state"><Search size={26} /><strong>{text(zh, "noMatch")}</strong></div>
        ) : (
          <div className="iam-table-wrap">
            <table className="iam-table iam-audit-table">
              <thead><tr>{columns.map((key) => <th key={key} scope="col">{text(zh, key)}</th>)}</tr></thead>
              <tbody>{shown.map((event) => <AuditRow key={event.id} zh={zh} event={event} onSelect={onSelect} />)}</tbody>
            </table>
          </div>
        )}
        <div className="iam-table-count">{shown.length} {text(zh, "eventCountSuffix")}</div>
      </section>
    </div>
  );
}
