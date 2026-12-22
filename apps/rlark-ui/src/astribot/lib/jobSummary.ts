import type { Job, JobTag, JobType, Phase } from "../../data";
import { tagId } from "../../utils/crd.js";

// Fields published by GET /api/v1/rlinf.io/v1alpha1/job-summaries.
// Workload templates are not in this contract.
export interface PublicJobSummary {
  name: string;
  displayName: string;
  type: JobType;
  phase: Phase;
  submittedBy?: string;
  submittedAt: string | null;
  stoppedAt?: string;
  workers: number;
  runningWorkers: number;
  roleCount: number;
  tags?: Array<{ key: string; values: string[] | null }>;
}

export function summaryToJob(summary: PublicJobSummary): Job {
  const { name, phase, workers, runningWorkers } = summary;
  const submittedAt = summary.submittedAt ?? "—";
  return {
    id: name,
    name,
    displayName: summary.displayName,
    type: summary.type,
    phase,
    submittedBy: summary.submittedBy,
    cluster: "",
    target: "",
    workers,
    runningWorkers,
    startedAt: submittedAt,
    submittedAt,
    stoppedAt: summary.stoppedAt ?? "—",
    roleCount: summary.roleCount,
    duration: "—",
    progress:
      phase === "Succeeded"
        ? 100
        : Math.round((runningWorkers / Math.max(workers, 1)) * 100),
    defaultRoles: [],
    image: "",
    command: "",
    env: [],
    mounts: [],
    headerRole: "",
    headerWorker: "",
    sshAddress: "",
    domain: "",
    sshPublicKey: "",
    tags: (summary.tags ?? []).flatMap(({ key, values }) =>
      (values ?? []).map((value): JobTag => ({ id: tagId(key, value), key, value })),
    ),
    resources: [],
    taskStatuses: [],
  };
}
