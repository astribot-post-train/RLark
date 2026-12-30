import { Cpu } from "lucide-react";
import type { Job } from "../../data";
import { effectiveJobPhase, type JobDisplayPhase } from "../../utils/jobPhase";
import { bilingual } from "../i18n";
import { isActiveGPUJob } from "../lib/jobQuickFilters";
import { publicEdition } from "../lib/webBase";
import "./jobQuickFilters.css";

export type JobPhasePillKey =
  | "all"
  | "Running"
  | "Pending"
  | "Succeeded"
  | "Stopped"
  | "Failed";

export type JobPhasePill = {
  key: JobPhasePillKey;
  phase: JobDisplayPhase | null;
  labelZh: string;
  labelEn: string;
};

export const JOB_PHASE_PILLS: readonly JobPhasePill[] = [
  { key: "all", phase: null, labelZh: "全部", labelEn: "All" },
  { key: "Running", phase: "Running", labelZh: "运行中", labelEn: "Running" },
  { key: "Pending", phase: "Pending", labelZh: "等待中", labelEn: "Pending" },
  { key: "Succeeded", phase: "Succeeded", labelZh: "已完成", labelEn: "Succeeded" },
  { key: "Stopped", phase: "Stopped", labelZh: "已停止", labelEn: "Stopped" },
  { key: "Failed", phase: "Failed", labelZh: "失败", labelEn: "Failed" },
];

export function countJobsByPhasePill(jobs: readonly Job[]): Record<JobPhasePillKey, number> {
  const counts: Record<JobPhasePillKey, number> = {
    all: jobs.length,
    Running: 0,
    Pending: 0,
    Succeeded: 0,
    Stopped: 0,
    Failed: 0,
  };
  for (const job of jobs) {
    const phase = effectiveJobPhase(job);
    if (phase === "Running" || phase === "Pending" || phase === "Succeeded" || phase === "Stopped" || phase === "Failed") {
      counts[phase] += 1;
    }
  }
  return counts;
}

export function isPhasePillActive(pill: JobPhasePill, phases: readonly string[]): boolean {
  if (pill.phase === null) return phases.length === 0;
  return phases.length === 1 && phases[0] === pill.phase;
}

export function nextPhaseSelection(pill: JobPhasePill, phases: readonly string[]): string[] {
  if (pill.phase === null) return [];
  return isPhasePillActive(pill, phases) ? [] : [pill.phase];
}

// Phase segmented pill bar + GPU toggle beside the Job search. Each single-phase pill writes directly
// into the status column's filter so the two controls stay in lockstep; the GPU toggle is omitted in
// the public edition, whose job summaries do not expose GPU requests.
export function JobQuickFilters({
  jobs,
  phases,
  onPhases,
  gpuOnly,
  onGPUOnly,
  zh,
}: {
  jobs: Job[];
  phases: string[];
  onPhases: (phases: string[]) => void;
  gpuOnly: boolean;
  onGPUOnly: (on: boolean) => void;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const counts = countJobsByPhasePill(jobs);
  return (
    <div className="job-quick-filters-bar">
      <div className="job-phase-pills" role="group" aria-label={t("按任务状态筛选", "Filter jobs by status")}>
        {JOB_PHASE_PILLS.map((pill) => {
          const active = isPhasePillActive(pill, phases);
          const label = t(pill.labelZh, pill.labelEn);
          return (
            <button
              key={pill.key}
              type="button"
              className="job-phase-pill"
              aria-pressed={active}
              title={
                pill.phase === null
                  ? t("显示全部状态的任务", "Show jobs in all statuses")
                  : t(
                      `只看${pill.labelZh}的任务，再点一次恢复全部`,
                      `Only ${pill.labelEn.toLowerCase()} jobs; press again to show all`,
                    )
              }
              onClick={() => onPhases(nextPhaseSelection(pill, phases))}
            >
              <span>{label}</span>
              <strong>{counts[pill.key]}</strong>
            </button>
          );
        })}
      </div>
      {!publicEdition() && (
        <button
          type="button"
          className="secondary-button job-quick-filter"
          aria-pressed={gpuOnly}
          title={t(
            "只看申请了 GPU 且还没结束的任务（运行、排队、停止中），再点一次取消",
            "Only unfinished jobs that ask for GPUs (running, queued or stopping); press again to clear",
          )}
          onClick={() => onGPUOnly(!gpuOnly)}
        >
          <Cpu size={14} />
          {t("GPU 任务", "GPU jobs")}
          <strong>{jobs.filter(isActiveGPUJob).length}</strong>
        </button>
      )}
    </div>
  );
}
