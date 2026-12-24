import type { RobotModelItem } from "../joiningApi.js";
import { bilingual } from "../i18n.js";
import type { MachineList } from "./machine.js";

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
