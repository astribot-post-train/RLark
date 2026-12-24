import type { Job } from "../../data";
import { jobsApi } from "../../backend.js";
import { crdToJob } from "../../utils/crd.js";
import { summaryToJob } from "./jobSummary.js";
import { publicEdition } from "./webBase.js";

// The Jobs of the list page; the public edition is served their summaries only.
export async function listJobs(query: { tagSelector?: string }): Promise<Job[]> {
  if (publicEdition()) return (await jobsApi.listSummaries(query)).map(summaryToJob);
  return (await jobsApi.list(query)).map(crdToJob);
}
