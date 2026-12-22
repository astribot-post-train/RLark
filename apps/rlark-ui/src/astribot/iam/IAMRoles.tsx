import { Fragment } from "react";
import { Activity, Box, Bot, ClipboardList, Database, Eye, Fingerprint, HardDrive, KeyRound, Network, Server, Settings, ShieldCheck, UsersRound, Workflow } from "lucide-react";
import { iamRoleText, iamText as text, type IAMMessage } from "./i18n";
import type { IAMRole } from "./api";

const platformModules = ["jobs", "workflows", "tasks", "pods", "nodes", "clusters", "storage", "images", "robots", "iamUsers", "iamAudit", "settings"] as const;
type PlatformModule = (typeof platformModules)[number];
const iamModules: readonly PlatformModule[] = ["iamUsers", "iamAudit", "settings"];
const userWriteModules = new Set<PlatformModule>(["jobs", "workflows", "tasks", "pods", "storage"]);
const roleDescriptions: Record<IAMRole, IAMMessage> = { admin: "roleCardAdmin", operator: "roleCardOperator", viewer: "roleCardViewer", "robot-operator": "roleCardRobotOperator" };
const moduleGroups = [
  ["workloads", ["jobs", "workflows", "tasks", "pods"]],
  ["infrastructure", ["nodes", "clusters", "storage", "images", "robots"]],
  ["platform", iamModules],
] as const satisfies ReadonlyArray<readonly [IAMMessage, readonly PlatformModule[]]>;
const roleIcons = { admin: ShieldCheck, operator: Bot, viewer: Eye, "robot-operator": Bot };
const moduleIcons: Record<PlatformModule, typeof Server> = { jobs: ClipboardList, workflows: Workflow, tasks: Activity, pods: Box, nodes: Server, clusters: Network, storage: HardDrive, images: Database, robots: Bot, iamUsers: UsersRound, iamAudit: Fingerprint, settings: Settings };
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

// The role cards and the permission matrix of every role the console offers.
export function IAMRoles({ zh, roleOrder, role, setRole }: { zh: boolean; roleOrder: IAMRole[]; role: IAMRole; setRole: (role: IAMRole) => void }) {
  return (
    <div className="iam-content">
      <div className="iam-page-heading"><div><span className="iam-eyebrow">{text(zh, "managementEyebrow")}</span><h1>{text(zh, "roles")}</h1><p>{text(zh, "roleDescription")}</p></div></div>
      <div className="iam-role-workspace">
        <div className="iam-role-rail" aria-label={text(zh, "role")}>
          {roleOrder.map((entry) => {
            const Icon = roleIcons[entry];
            const count = platformModules.filter((module) => permissionLevel(entry, module) !== "none").length;
            return <button type="button" key={entry} className={`iam-role-card ${role === entry ? "is-selected" : ""}`} aria-pressed={role === entry} onClick={() => setRole(entry)}>
              <span className="iam-role-icon"><Icon size={18} /></span><span className="iam-role-copy"><strong>{iamRoleText(zh, entry)}</strong><small>{text(zh, roleDescriptions[entry])}</small><em>{count} {text(zh, "permissionCount")}</em></span>
            </button>;
          })}
        </div>
        <section className="iam-panel iam-compare-panel">
          <div className="iam-panel-heading"><div><strong>{text(zh, "roles")}</strong><small>{text(zh, "fullAccess")} · {text(zh, "readWrite")} · {text(zh, "readOnly")} · {text(zh, "noAccess")}</small></div><span className="iam-active-role"><ShieldCheck size={15} />{iamRoleText(zh, role)}</span></div>
          <div className="iam-matrix-scroll"><table className="iam-compare-table"><thead><tr><th scope="col">{text(zh, "module")}</th>{roleOrder.map((entry) => <th scope="col" key={entry} className={entry === role ? "is-selected" : ""}>{iamRoleText(zh, entry)}</th>)}</tr></thead><tbody>
            {moduleGroups.map(([group, modules]) => <Fragment key={group}>
              <tr className="iam-group-row"><th colSpan={roleOrder.length + 1}>{text(zh, group)}</th></tr>
              {modules.map((module) => {
                const Icon = moduleIcons[module];
                return <tr key={module}>
                  <th scope="row"><span className="iam-module-name"><Icon size={15} />{text(zh, module)}</span></th>
                  {roleOrder.map((entry) => {
                    const level = permissionLevel(entry, module);
                    return <td key={entry} className={entry === role ? "is-selected" : ""}><span className={`iam-access-chip ${level}`}><i />{text(zh, levelText[level])}</span></td>;
                  })}
                </tr>;
              })}
            </Fragment>)}
          </tbody></table></div>
          <p className="iam-note"><span><Bot size={15} /></span>{text(zh, "robotPermissions")} {text(zh, "terminalsAllowed")}</p>
        </section>
        <section className="iam-panel iam-iam-permissions"><div className="iam-iam-card-icon"><KeyRound size={18} /></div><div><h2>{text(zh, "iamPermissions")}</h2><p>{text(zh, "iamAdminOnly")}</p><div className="iam-iam-tags">{iamModules.map((module) => <span key={module}>{text(zh, module)}</span>)}</div></div></section>
      </div>
    </div>
  );
}
