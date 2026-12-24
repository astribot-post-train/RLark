import { Cpu, Play } from "lucide-react";
import type { Job } from "../../data";
import { effectiveJobPhase } from "../../utils/jobPhase";
import { bilingual } from "../i18n";
import { isActiveGPUJob } from "../lib/jobQuickFilters";
import { publicEdition } from "../lib/webBase";
import "./jobQuickFilters.css";

// The one-click filters beside the Job search. Running is the status column's own filter, so the two never disagree;
// the GPU filter combines with every other one, and is left out of the public edition, whose Jobs do not say their GPUs.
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
  const running = phases.length === 1 && phases[0] === "Running";
  return (
    <>
      <button
        type="button"
        className="secondary-button job-quick-filter"
        aria-pressed={running}
        title={t("只看运行中的任务，再点一次取消", "Only running jobs; press again to clear")}
        onClick={() => onPhases(running ? [] : ["Running"])}
      >
        <Play size={14} />
        {t("运行中", "Running")}
        <strong>
          {jobs.filter((job) => effectiveJobPhase(job) === "Running").length}
        </strong>
      </button>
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
    </>
  );
}
