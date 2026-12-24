import type { ReactNode } from "react";
import type { Job } from "../../data";
import { bilingual } from "../i18n";
import { publicEdition } from "../lib/webBase";

// What the Job list shows in the public edition, which serves summaries only; children are the full console's own.

export function JobListDescription({ zh, children }: { zh: boolean; children: ReactNode }) {
  if (!publicEdition()) return children;
  return bilingual(zh)(
    "查看任务摘要。这里没有工作负载、详情和操作。",
    "Review job summaries. Workload, detail, and actions are not shown.",
  );
}

// The public edition has no Job page for a name to open.
export function JobListName({ job, children }: { job: Job; children: ReactNode }) {
  if (!publicEdition()) return children;
  return (
    <strong
      className={`job-id-cell${job.id.length > 28 ? " is-long" : ""}`}
      title={job.displayName}
    >
      {job.displayName}
    </strong>
  );
}

// The list's last column. The public edition has no actions on a Job, so it has no such column.
export function JobActionCell({ as: Cell = "td", children }: { as?: "th" | "td"; children: ReactNode }) {
  return publicEdition() ? null : <Cell>{children}</Cell>;
}

export const jobListColumns = () => (publicEdition() ? 9 : 10);
