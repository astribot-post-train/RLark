import type { MachineList } from "./machine.js";

export type NodeClasses = MachineList["classes"];
type NodeClass = NodeClasses[string];

// The robot model machines of the class are; empty when the class names none.
export function nodeClassModel(nodeClass: NodeClass | undefined): string {
  return nodeClass?.model || nodeClass?.labels?.["rlark.io/robot-model"] || "";
}

export function robotClasses(classes: NodeClasses): [string, NodeClass][] {
  return Object.entries(classes).filter(([, item]) => item.kind === "Robot" || nodeClassModel(item) !== "");
}

export const nodeClassLabel = (name: string) => (name === "s1u" ? "S1U" : name);
