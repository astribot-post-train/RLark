// What the dialog that joins the ticked machines asks for: the numbers of the robots and the passwords of their classes.
import { bilingual } from "../i18n.js";
import type { Machine, MachineList, NodeClassAccess } from "./machine.js";

// The passwords a join needs are the class's, one set for every machine of it. The dialog groups the selected
// machines so one password is typed per class, never per machine.
export interface JoinCredentialGroup {
  name: string;
  machines: Machine[];
  access?: NodeClassAccess;
}

export interface JoinCredentialInput {
  password: string;
  sudo: string;
}

export function joinCredentialGroups(
  machines: Machine[],
  classes: MachineList["classes"],
): JoinCredentialGroup[] {
  const names = new Set(machines.map((machine) => machine.node_class));
  return [...names].sort((a, b) => a.localeCompare(b)).map((name) => ({
    name,
    machines: machines.filter((machine) => machine.node_class === name),
    access: classes[name]?.access,
  }));
}

// Why the numbers typed for the machines, by machine name, cannot be submitted; an empty one is the first free number.
export function joinNumberProblem(
  numbers: Record<string, string>,
  zh: boolean,
): string {
  const t = bilingual(zh);
  const typed = Object.values(numbers)
    .map((number) => number.trim())
    .filter(Boolean);
  if (typed.some((number) => !/^\d{1,3}$/.test(number)))
    return t("号是 0–999，填机器人 SN 的后三位。", "A number is 0 to 999: the last three digits of the robot's SN.");
  if (new Set(typed.map(Number)).size < typed.length)
    return t("两台机器填了同一个号。", "Two machines have the same number.");
  return "";
}

// Why the dialog cannot submit yet: a class whose entry device password is missing, or whose x86 password is neither
// stored nor typed, or whose sudo password is typed alone: the Gateway stores it only with the x86 password. Empty when
// every group can be joined.
export function joinCredentialProblem(
  groups: JoinCredentialGroup[],
  credentials: Record<string, JoinCredentialInput>,
  zh: boolean,
): string {
  const t = bilingual(zh);
  if (groups.length === 0) return t("没有选中的机器。", "No machines are selected.");
  for (const { name, access } of groups) {
    if (!access) return t(`机型 ${name} 没有声明登录方式。`, `NodeClass ${name} declares no access.`);
    if (!access.entry.configured)
      return t(
        `机型 ${name} 的 Orin 入口口令还没有配置，请先在密钥里配置。`,
        `The entry-device password of NodeClass ${name} is not configured. Configure it in Secrets first.`,
      );
    const typed = credentials[name];
    if (typed?.password.trim()) continue;
    if (!access.node.configured)
      return t(`请填写机型 ${name} 的 x86 登录口令。`, `Enter the x86 password for NodeClass ${name}.`);
    if (typed?.sudo.trim())
      return t(
        `机型 ${name} 的 sudo 口令要和 x86 登录口令一起填写。`,
        `Enter the x86 password for NodeClass ${name} together with its sudo password.`,
      );
  }
  return "";
}
