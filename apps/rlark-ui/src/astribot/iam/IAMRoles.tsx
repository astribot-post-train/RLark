import { Fragment } from "react";
import {
  Activity, Box, Bot, ClipboardList, Database, Eye, Fingerprint, HardDrive, KeyRound, Network, Server, Settings, ShieldCheck,
  UsersRound, Workflow,
} from "lucide-react";
import { iamText as text, type IAMMessage } from "./i18n";
import type { IAMRole } from "./api";
import { PageHeading } from "./parts";

const platformModules = [
  "jobs", "workflows", "tasks", "pods", "nodes", "clusters", "storage", "images", "robots", "users", "audit", "settings",
] as const;
type PlatformModule = (typeof platformModules)[number];
const iamModules: readonly PlatformModule[] = ["users", "audit", "settings"];
const userWriteModules = new Set<PlatformModule>(["jobs", "workflows", "tasks", "pods", "storage"]);
const roleDescriptions: Record<IAMRole, IAMMessage> = {
  admin: "roleCardAdmin",
  operator: "roleCardOperator",
  viewer: "roleCardViewer",
  "robot-operator": "roleCardRobotOperator",
};
const moduleGroups = [
  ["workloads", ["jobs", "workflows", "tasks", "pods"]],
  ["infrastructure", ["nodes", "clusters", "storage", "images", "robots"]],
  ["platform", iamModules],
] as const satisfies ReadonlyArray<readonly [IAMMessage, readonly PlatformModule[]]>;
const roleIcons = { admin: ShieldCheck, operator: Bot, viewer: Eye, "robot-operator": Bot };
const moduleIcons: Record<PlatformModule, typeof Server> = {
  jobs: ClipboardList,
  workflows: Workflow,
  tasks: Activity,
  pods: Box,
  nodes: Server,
  clusters: Network,
  storage: HardDrive,
  images: Database,
  robots: Bot,
  users: UsersRound,
  audit: Fingerprint,
  settings: Settings,
};
const levelText = { full: "fullAccess", write: "readWrite", read: "readOnly", none: "noAccess" } as const;

function permissionLevel(role: IAMRole, module: PlatformModule): keyof typeof levelText {
  if (role === "admin") return "full";
  if (role === "robot-operator") {
    if (module === "robots") return "write";
    return module === "nodes" || module === "clusters" ? "read" : "none";
  }
  if (iamModules.includes(module)) return "none";
  if (role === "viewer") return "read";
  if (userWriteModules.has(module) || module === "robots") return "write";
  return "read";
}

function RoleCard({ zh, role, selected, onSelect }: {
  zh: boolean; role: IAMRole; selected: boolean; onSelect: () => void;
}) {
  const Icon = roleIcons[role];
  const count = platformModules.filter((module) => permissionLevel(role, module) !== "none").length;
  return (
    <button type="button" className={`iam-role-card ${selected ? "is-selected" : ""}`} aria-pressed={selected} onClick={onSelect}>
      <span className="iam-role-icon"><Icon size={18} /></span>
      <span className="iam-role-copy">
        <strong>{text(zh, role)}</strong>
        <small>{text(zh, roleDescriptions[role])}</small>
        <em>{count} {text(zh, "permissionCount")}</em>
      </span>
    </button>
  );
}

function ModuleRow({ zh, module, roleOrder, role }: {
  zh: boolean; module: PlatformModule; roleOrder: IAMRole[]; role: IAMRole;
}) {
  const Icon = moduleIcons[module];
  return (
    <tr>
      <th scope="row"><span className="iam-module-name"><Icon size={15} />{text(zh, module)}</span></th>
      {roleOrder.map((entry) => {
        const level = permissionLevel(entry, module);
        return (
          <td key={entry} className={entry === role ? "is-selected" : ""}>
            <span className={`iam-access-chip ${level}`}><i />{text(zh, levelText[level])}</span>
          </td>
        );
      })}
    </tr>
  );
}

function PermissionMatrix({ zh, roleOrder, role }: { zh: boolean; roleOrder: IAMRole[]; role: IAMRole }) {
  return (
    <table className="iam-compare-table">
      <thead>
        <tr>
          <th scope="col">{text(zh, "module")}</th>
          {roleOrder.map((entry) => (
            <th scope="col" key={entry} className={entry === role ? "is-selected" : ""}>{text(zh, entry)}</th>
          ))}
        </tr>
      </thead>
      <tbody>
        {moduleGroups.map(([group, modules]) => (
          <Fragment key={group}>
            <tr className="iam-group-row"><th colSpan={roleOrder.length + 1}>{text(zh, group)}</th></tr>
            {modules.map((module) => (
              <ModuleRow key={module} zh={zh} module={module} roleOrder={roleOrder} role={role} />
            ))}
          </Fragment>
        ))}
      </tbody>
    </table>
  );
}

// The role cards and the permission matrix of every role the console offers.
export function IAMRoles({ zh, roleOrder, role, setRole }: {
  zh: boolean; roleOrder: IAMRole[]; role: IAMRole; setRole: (role: IAMRole) => void;
}) {
  const levels = (["full", "write", "read", "none"] as const).map((level) => text(zh, levelText[level])).join(" · ");
  return (
    <div className="iam-content">
      <PageHeading
        eyebrow={text(zh, "managementEyebrow")}
        title={text(zh, "roles")}
        description={text(zh, "roleDescription")}
      />
      <div className="iam-role-workspace">
        <div className="iam-role-rail" aria-label={text(zh, "role")}>
          {roleOrder.map((entry) => (
            <RoleCard key={entry} zh={zh} role={entry} selected={role === entry} onSelect={() => setRole(entry)} />
          ))}
        </div>
        <section className="iam-panel iam-compare-panel">
          <div className="iam-panel-heading">
            <div><strong>{text(zh, "roles")}</strong><small>{levels}</small></div>
            <span className="iam-active-role"><ShieldCheck size={15} />{text(zh, role)}</span>
          </div>
          <div className="iam-matrix-scroll"><PermissionMatrix zh={zh} roleOrder={roleOrder} role={role} /></div>
          <p className="iam-note">
            <span><Bot size={15} /></span>{text(zh, "robotPermissions")} {text(zh, "terminalsAllowed")}
          </p>
        </section>
        <section className="iam-panel iam-iam-permissions">
          <div className="iam-iam-card-icon"><KeyRound size={18} /></div>
          <div>
            <h2>{text(zh, "iamPermissions")}</h2>
            <p>{text(zh, "iamAdminOnly")}</p>
            <div className="iam-iam-tags">{iamModules.map((module) => <span key={module}>{text(zh, module)}</span>)}</div>
          </div>
        </section>
      </div>
    </div>
  );
}
