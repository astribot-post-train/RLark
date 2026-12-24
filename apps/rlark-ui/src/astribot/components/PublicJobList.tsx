import type { Job } from "../../data";
import { bilingual } from "../i18n";

// What the Job list shows in the public edition in place of the full console's own.

export const publicJobListDescription = (zh: boolean) =>
  bilingual(zh)(
    "查看任务摘要。这里没有工作负载、详情和操作。",
    "Review job summaries. Workload, detail, and actions are not shown.",
  );

// There is no Job page for a name to open.
export function PublicJobName({ job }: { job: Job }) {
  return (
    <strong
      className={`job-id-cell${job.id.length > 28 ? " is-long" : ""}`}
      title={job.displayName}
    >
      {job.displayName}
    </strong>
  );
}
