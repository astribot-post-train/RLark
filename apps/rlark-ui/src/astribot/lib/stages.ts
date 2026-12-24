// The stages of a cluster's making or a machine's join, as the console shows them.
import type { Lang } from "../../i18n.js";

// One stage of a making or a join, by the name its status records.
export interface Stage {
  name: string;
  zh: string;
  en: string;
}

// Whether a stage of defs comes no later than the one named last; false for a stage defs does not have.
export function stageUpTo(defs: Stage[], stage: string, last: string): boolean {
  const names = defs.map((def) => def.name);
  return names.slice(0, names.indexOf(last) + 1).includes(stage);
}

export type StageState = "Pending" | "Running" | "Done" | "Skipped" | "Failed";

export interface StageView {
  name: string;
  label: string;
  state: StageState;
  readback: string;
  message: string;
}

interface RecordedStage {
  name: string;
  state: StageState;
  readback?: string;
  message?: string;
}

// What the status records of a making or a join.
interface StagesStatus {
  phase?: "Running" | "Succeeded" | "Failed";
  stages?: RecordedStage[];
}

// How far one is: its stages in the order of defs, Pending while the status has none of the name. One that failed can
// be retried, and one that does not run can be cleared.
export function stagesView(defs: Stage[], status: StagesStatus | undefined, lang: Lang) {
  const stages = defs.map((stage): StageView => {
    const recorded = status?.stages?.find((item) => item.name === stage.name);
    return {
      name: stage.name,
      label: stage[lang],
      state: recorded?.state ?? "Pending",
      readback: recorded?.readback ?? "",
      message: recorded?.message ?? "",
    };
  });
  const phase = status?.phase ?? "Running";
  return { phase, stages, canRetry: phase === "Failed", canClear: phase !== "Running" };
}

export const stageState = (stages: StageView[], name: string) => stages.find((stage) => stage.name === name)!.state;
