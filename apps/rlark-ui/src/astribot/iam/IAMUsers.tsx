import { useMemo, useState } from "react";
import { Check, ChevronDown, Search, ShieldCheck, UserRoundPlus, UsersRound, X } from "lucide-react";
import { iamText as text, type IAMMessage } from "./i18n";
import type { IAMRole, IAMUser } from "./api";
import { dateLabel, FilterSelect, initials, PageHeading, SearchField, Stats } from "./parts";

export type UserAction = "edit" | "reset" | "disable" | "enable" | "delete";
export type OnUserAction = (kind: UserAction, user: IAMUser, trigger: HTMLElement) => void;
export type UserFilters = { query: string; role: "" | IAMRole; status: "" | IAMUser["status"] };
export const noUserFilters: UserFilters = { query: "", role: "", status: "" };

const columns = ["userColumn", "role", "status", "lastLogin", "created", "actions"] as const;

// The actions an administrator can take on another account, in menu order.
export function userActions(user: IAMUser): Array<{ kind: UserAction; label: IAMMessage }> {
  const toggle = user.status === "active" ? "disable" : "enable";
  return [
    { kind: "edit", label: "edit" },
    { kind: "reset", label: "reset" },
    { kind: toggle, label: toggle },
    { kind: "delete", label: "delete" },
  ];
}

function matches(user: IAMUser, filters: UserFilters) {
  const query = filters.query.trim().toLowerCase();
  const named = user.username.toLowerCase().includes(query) || user.displayName.toLowerCase().includes(query);
  return named && (!filters.role || user.role === filters.role) && (!filters.status || user.status === filters.status);
}

function ActionMenu({ zh, user, open, setOpen, onAction }: {
  zh: boolean;
  user: IAMUser;
  open: boolean;
  setOpen: (open: boolean) => void;
  onAction: OnUserAction;
}) {
  const choose = (kind: UserAction, item: HTMLElement) => {
    setOpen(false);
    // Focus returns to the menu button once the dialog closes.
    onAction(kind, user, item.closest(".iam-action-menu")?.querySelector("button") ?? item);
  };
  return (
    <div className="iam-action-menu">
      <button type="button" aria-expanded={open} aria-haspopup="menu" onClick={() => setOpen(!open)}>
        {text(zh, "actions")} <ChevronDown size={14} />
      </button>
      {open && (
        <div className="iam-action-popover" role="menu">
          {userActions(user).map(({ kind, label }) => (
            <button
              key={kind}
              type="button"
              role="menuitem"
              className={kind === "delete" ? "is-danger" : undefined}
              onClick={(event) => choose(kind, event.currentTarget)}
            >
              {text(zh, label)}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

function UserRow({ zh, user, self, menuOpen, setMenuOpen, onAction, onSelect }: {
  zh: boolean;
  user: IAMUser;
  self: boolean;
  menuOpen: boolean;
  setMenuOpen: (open: boolean) => void;
  onAction: OnUserAction;
  onSelect: (userId: string, trigger: HTMLElement) => void;
}) {
  const adminClass = user.role === "admin" ? "is-admin" : "";
  return (
    <tr
      className="iam-clickable-row"
      tabIndex={0}
      aria-label={`${text(zh, "userDetails")}: ${user.username}`}
      onClick={(event) => {
        setMenuOpen(false);
        onSelect(user.id, event.currentTarget);
      }}
      onKeyDown={(event) => {
        // Enter on the actions menu inside the row is the menu's own.
        if (event.key === "Enter" && event.target === event.currentTarget) onSelect(user.id, event.currentTarget);
      }}
    >
      <td data-label={text(zh, "userColumn")}>
        <span className={`iam-user-cell ${adminClass}`}>
          <span className="iam-avatar">{initials(user.displayName || user.username)}</span>
          <span><strong>{user.username}</strong><small>{user.displayName}</small></span>
        </span>
      </td>
      <td data-label={text(zh, "role")}><span className={`iam-pill ${adminClass}`}>{text(zh, user.role)}</span></td>
      <td data-label={text(zh, "status")}>
        <span className={`iam-status ${user.status}`}><i />{text(zh, user.status)}</span>
      </td>
      <td data-label={text(zh, "lastLogin")}>{dateLabel(user.lastLoginAt, zh)}</td>
      <td data-label={text(zh, "created")}>{dateLabel(user.createdAt, zh)}</td>
      <td data-label={text(zh, "actions")} onClick={(event) => event.stopPropagation()}>
        {self ? (
          <span className="iam-self-pill">{text(zh, "you")}</span>
        ) : (
          <ActionMenu zh={zh} user={user} open={menuOpen} setOpen={setMenuOpen} onAction={onAction} />
        )}
      </td>
    </tr>
  );
}

function UserStats({ zh, users }: { zh: boolean; users: IAMUser[] }) {
  const count = (match: (user: IAMUser) => boolean) => users.filter(match).length;
  return (
    <Stats items={[
      { label: text(zh, "totalUsers"), value: users.length, icon: UsersRound },
      { label: text(zh, "enabledUsers"), value: count((user) => user.status === "active"), icon: Check, tone: "success" },
      { label: text(zh, "adminCount"), value: count((user) => user.role === "admin"), icon: ShieldCheck, tone: "accent" },
      { label: text(zh, "disabledUsers"), value: count((user) => user.status === "disabled"), icon: X, tone: "muted" },
    ]} />
  );
}

function UserToolbar({ zh, roleOrder, filters, setFilters }: {
  zh: boolean; roleOrder: IAMRole[]; filters: UserFilters; setFilters: (filters: UserFilters) => void;
}) {
  const filter = (patch: Partial<UserFilters>) => setFilters({ ...filters, ...patch });
  return (
    <div className="iam-toolbar">
      <SearchField label={text(zh, "searchUsers")} value={filters.query} onChange={(query) => filter({ query })} />
      <FilterSelect
        label={text(zh, "role")} all={text(zh, "allRoles")} value={filters.role}
        options={roleOrder.map((role) => [role, text(zh, role)])} onChange={(role) => filter({ role })}
      />
      <FilterSelect
        label={text(zh, "status")} all={text(zh, "allStatuses")} value={filters.status}
        options={[["active", text(zh, "active")], ["disabled", text(zh, "disabled")]]}
        onChange={(status) => filter({ status })}
      />
    </div>
  );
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
  onAction: OnUserAction;
  onSelect: (userId: string, trigger: HTMLElement) => void;
}) {
  const [menuUserId, setMenuUserId] = useState<string | null>(null);
  const shown = useMemo(() => users.filter((user) => matches(user, filters)), [users, filters]);
  return (
    <div className="iam-content">
      <PageHeading
        eyebrow={text(zh, "managementEyebrow")}
        title={text(zh, "users")}
        description={text(zh, "userDescription")}
      >
        <button className="iam-primary" type="button" onClick={(event) => onCreate(event.currentTarget)}>
          <UserRoundPlus size={16} />{text(zh, "createUser")}
        </button>
      </PageHeading>
      <UserStats zh={zh} users={users} />
      <UserToolbar zh={zh} roleOrder={roleOrder} filters={filters} setFilters={setFilters} />
      <section className="iam-panel iam-users-panel" aria-live="polite">
        <div className="iam-panel-heading">
          <div><strong>{text(zh, "users")}</strong><small>{text(zh, "rowClickHint")}</small></div>
          <span>{shown.length} / {users.length}</span>
        </div>
        {shown.length === 0 ? (
          <div className="iam-state">
            <Search size={26} />
            <strong>{text(zh, "noMatch")}</strong>
            <button type="button" onClick={() => setFilters(noUserFilters)}>{text(zh, "clearFilters")}</button>
          </div>
        ) : (
          <div className="iam-table-wrap">
            <table className="iam-table iam-users-table">
              <thead><tr>{columns.map((key) => <th key={key} scope="col">{text(zh, key)}</th>)}</tr></thead>
              <tbody>
                {shown.map((user) => (
                  <UserRow
                    key={user.id} zh={zh} user={user} self={user.id === currentUserId}
                    menuOpen={menuUserId === user.id} setMenuOpen={(open) => setMenuUserId(open ? user.id : null)}
                    onAction={onAction} onSelect={onSelect}
                  />
                ))}
              </tbody>
            </table>
          </div>
        )}
        <div className="iam-table-count">{shown.length} {text(zh, "count")}</div>
      </section>
    </div>
  );
}
