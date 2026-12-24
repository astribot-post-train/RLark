import type { RobotModelItem } from "../joiningApi.js";
import { bilingual } from "../i18n.js";
import type { Machine, MachineList, NodeClassAccess, NodeClassPassword } from "./machine.js";

export type NodeClasses = MachineList["classes"];
type NodeClass = NodeClasses[string];
type Choice = [value: string, text: string];

// The robot model machines of the class are; empty when the class names none.
export function nodeClassModel(nodeClass: NodeClass | undefined): string {
  return nodeClass?.model || nodeClass?.labels?.["rlark.io/robot-model"] || "";
}

// The Gateway answers kind Robot too for a class that only its labels tell to be a robot's.
export function robotClasses(classes: NodeClasses): [string, NodeClass][] {
  return Object.entries(classes).filter(([, item]) => item.kind === "Robot");
}

export const nodeClassLabel = (name: string) => (name === "s1u" ? "S1U" : name);

// What a NodeClass select offers; nameText words a class's name.
export function nodeClassChoices(
  classes: [string, NodeClass][],
  zh: boolean,
  nameText = (name: string) => name,
): Choice[] {
  return [
    ["", bilingual(zh)("选择 NodeClass", "Select NodeClass")],
    ...classes.map(([name, item]): Choice => [name, [nameText(name), item.model].filter(Boolean).join(" · ")]),
  ];
}

// What a robot model select offers.
export function robotModelChoices(robotModels: RobotModelItem[], zh: boolean): Choice[] {
  return [
    ["", bilingual(zh)("选择型号", "Select model")],
    ...robotModels.map((item): Choice => [item.name, item.displayName || item.name]),
  ];
}

// The classes whose passwords the "add node" list shows: those that declare
// how their machines are logged in to, the ones still waiting for a password first.
export function machineClassAccess(classes: NodeClasses): Array<{ name: string; access: NodeClassAccess }> {
  return Object.entries(classes)
    .flatMap(([name, { access }]) => (access ? [{ name, access }] : []))
    .sort(
      (a, b) =>
        Number(a.access.node.configured) - Number(b.access.node.configured) ||
        a.name.localeCompare(b.name),
    );
}

// What the list says of one password of a class: entered or not, and where from.
export function classPasswordLabel(password: NodeClassPassword, zh: boolean): string {
  const t = bilingual(zh);
  const { configured, secret, set_by: by } = password;
  if (!configured) return t("未配置", "Not entered");
  if (secret && by) return t(`已配置（来自 ${secret}，${by} 录入）`, `Entered (in ${secret}, entered by ${by})`);
  if (secret) return t(`已配置（来自 ${secret}）`, `Entered (in ${secret})`);
  if (by) return t(`已配置（${by} 录入）`, `Entered by ${by}`);
  return t("已配置", "Entered");
}

// The labels an administrator may replace for the ticked machines: those
// their one class declares. Machines of several classes are admitted with
// each class's own.
export function machineLabelChoices(machines: Machine[], classes: NodeClasses): Record<string, string> {
  const names = new Set(machines.map((machine) => machine.node_class));
  return names.size === 1 ? (classes[[...names][0]]?.labels ?? {}) : {};
}
