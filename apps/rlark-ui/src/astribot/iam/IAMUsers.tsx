import { useMemo, useState } from "react";
import { Check, ChevronDown, Search, ShieldCheck, UserRoundPlus, UsersRound, X } from "lucide-react";
import { iamRoleText, iamText as text, type IAMMessage } from "./i18n";
import type { IAMRole, IAMUser } from "./api";
import { dateLabel, initials, Stats } from "./parts";

export type UserAction = "edit" | "reset" | "disable" | "enable" | "delete";
export type UserFilters = { query: string; role: "" | IAMRole; status: "" | IAMUser["status"] };
export const noUserFilters: UserFilters = { query: "", role: "", status: "" };

// The actions an administrator can take on another account, in menu order.
export function userActions(user: IAMUser): Array<{ kind: UserAction; label: IAMMessage }> {
  const toggle = user.status === "active" ? "disable" : "enable";
  return [{ kind: "edit", label: "edit" }, { kind: "reset", label: "reset" }, { kind: toggle, label: toggle }, { kind: "delete", label: "delete" }];
}

// The account list with its filters; a row opens the account in the page's drawer.
export function IAMUsers({ zh, users, currentUserId, roleOrder, filters, setFilters, onCreate, onAction, onSelect }: {
  zh: boolean;
  users: IAMUser[];
  currentUserId: string | null;
  roleOrder: IAMRole[];
  filters: UserFilters;
  setFilters: (filters: UserFilters) => void;
  onCreate: (trigger: HTMLElement) => void;
  onAction: (kind: UserAction, user: IAMUser, trigger: HTMLElement) => void;
  onSelect: (userId: string, trigger: HTMLElement) => void;
}) {
  const [menuUserId, setMenuUserId] = useState<string | null>(null);
  const filter = (patch: Partial<UserFilters>) => setFilters({ ...filters, ...patch });
  const filteredUsers = useMemo(() => users.filter((user) => {
    const query = filters.query.trim().toLowerCase();
    return (!filters.role || user.role === filters.role) && (!filters.status || user.status === filters.status) &&
      (!query || user.username.toLowerCase().includes(query) || user.displayName.toLowerCase().includes(query));
  }), [users, filters]);
  const count = (match: (user: IAMUser) => boolean) => users.filter(match).length;
  const table = filteredUsers.length === 0
    ? <div className="iam-state"><Search size={26} /><strong>{text(zh, "noMatch")}</strong><button type="button" onClick={() => setFilters(noUserFilters)}>{text(zh, "cancel")}</button></div>
    : <div className="iam-table-wrap"><table className="iam-table iam-users-table"><thead><tr>{(["userColumn", "role", "status", "lastLogin", "created", "actions"] as const).map((key) => <th key={key} scope="col">{text(zh, key)}</th>)}</tr></thead><tbody>
      {filteredUsers.map((user) => <tr key={user.id} className="iam-clickable-row" tabIndex={0} aria-label={`${text(zh, "userDetails")}: ${user.username}`} onClick={(event) => { setMenuUserId(null); onSelect(user.id, event.currentTarget); }} onKeyDown={(event) => { if (event.key === "Enter") onSelect(user.id, event.currentTarget); }}>
        <td data-label={text(zh, "userColumn")}><span className={`iam-user-cell ${user.role === "admin" ? "is-admin" : ""}`}><span className="iam-avatar">{initials(user.displayName || user.username)}</span><span><strong>{user.username}</strong><small>{user.displayName}</small></span></span></td>
        <td data-label={text(zh, "role")}><span className={`iam-pill ${user.role === "admin" ? "is-admin" : ""}`}>{iamRoleText(zh, user.role)}</span></td>
        <td data-label={text(zh, "status")}><span className={`iam-status ${user.status}`}><i />{text(zh, user.status)}</span></td>
        <td data-label={text(zh, "lastLogin")}>{dateLabel(user.lastLoginAt, zh)}</td>
        <td data-label={text(zh, "created")}>{dateLabel(user.createdAt, zh)}</td>
        <td data-label={text(zh, "actions")} onClick={(event) => event.stopPropagation()}>
          {user.id === currentUserId ? <span className="iam-self-pill">{text(zh, "you")}</span> : <div className="iam-action-menu">
            <button type="button" aria-expanded={menuUserId === user.id} aria-haspopup="menu" onClick={(event) => { event.stopPropagation(); setMenuUserId(menuUserId === user.id ? null : user.id); }}>{text(zh, "actions")} <ChevronDown size={14} /></button>
            {menuUserId === user.id && <div className="iam-action-popover" role="menu">
              {userActions(user).map(({ kind, label }) => <button key={kind} type="button" role="menuitem" className={kind === "delete" ? "is-danger" : undefined} onClick={(event) => {
                setMenuUserId(null);
                // Focus returns to the menu button once the dialog closes.
                onAction(kind, user, event.currentTarget.closest(".iam-action-menu")?.querySelector("button") ?? event.currentTarget);
              }}>{text(zh, label)}</button>)}
            </div>}
          </div>}
        </td>
      </tr>)}
    </tbody></table></div>;
  return <div className="iam-content">
    <div className="iam-page-heading"><div><span className="iam-eyebrow">{text(zh, "managementEyebrow")}</span><h1>{text(zh, "users")}</h1><p>{text(zh, "userDescription")}</p></div><button className="iam-primary" type="button" onClick={(event) => onCreate(event.currentTarget)}><UserRoundPlus size={16} />{text(zh, "createUser")}</button></div>
    <Stats items={[
      { label: text(zh, "totalUsers"), value: users.length, icon: UsersRound },
      { label: text(zh, "enabledUsers"), value: count((user) => user.status === "active"), icon: Check, tone: "success" },
      { label: text(zh, "adminCount"), value: count((user) => user.role === "admin"), icon: ShieldCheck, tone: "accent" },
      { label: text(zh, "disabledUsers"), value: count((user) => user.status === "disabled"), icon: X, tone: "muted" },
    ]} />
    <div className="iam-toolbar">
      <label className="iam-search"><Search size={17} /><span className="iam-visually-hidden">{text(zh, "searchUsers")}</span><input value={filters.query} onChange={(event) => filter({ query: event.target.value })} placeholder={text(zh, "searchUsers")} type="search" /></label>
      <label className="iam-filter"><span>{text(zh, "role")}</span><select value={filters.role} onChange={(event) => filter({ role: event.target.value as UserFilters["role"] })}><option value="">{text(zh, "allRoles")}</option>{roleOrder.map((entry) => <option key={entry} value={entry}>{iamRoleText(zh, entry)}</option>)}</select></label>
      <label className="iam-filter"><span>{text(zh, "status")}</span><select value={filters.status} onChange={(event) => filter({ status: event.target.value as UserFilters["status"] })}><option value="">{text(zh, "allStatuses")}</option><option value="active">{text(zh, "active")}</option><option value="disabled">{text(zh, "disabled")}</option></select></label>
    </div>
    <section className="iam-panel iam-users-panel" aria-live="polite"><div className="iam-panel-heading"><div><strong>{text(zh, "users")}</strong><small>{text(zh, "rowClickHint")}</small></div><span>{filteredUsers.length} / {users.length}</span></div>{table}<div className="iam-table-count">{filteredUsers.length} {text(zh, "count")}</div></section>
  </div>;
}
