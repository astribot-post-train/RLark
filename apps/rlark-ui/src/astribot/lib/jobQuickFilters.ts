import type { Job } from "../../data";
import { isActiveJob } from "../../utils/jobPhase.js";

// An unfinished Job that asks for GPUs: it holds them, or it is queued or stopping.
export function isActiveGPUJob(job: Job): boolean {
  return (
    isActiveJob(job) &&
    (job.resources ?? []).some((role) => Number(role.gpu) > 0)
  );
}
