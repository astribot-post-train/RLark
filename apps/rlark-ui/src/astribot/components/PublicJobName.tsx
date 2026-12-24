import type { Job } from "../../data";

// A Job's name in the public edition's list, which has no Job page to open.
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
