import assert from "node:assert/strict";
import test from "node:test";
import { isActiveGPUJob } from "../../dist/test/astribot/lib/jobQuickFilters.js";

const job = (phase, gpus, stopped = false) => ({ phase, stopped, resources: gpus.map((gpu) => ({ gpu })) });

test("the GPU filter keeps unfinished Jobs any role of which asks for GPUs", () => {
  assert.equal(isActiveGPUJob(job("Running", ["0", "8"])), true);
  assert.equal(isActiveGPUJob(job("Pending", ["1"])), true);
  assert.equal(isActiveGPUJob(job("Running", ["1"], true)), true);
  assert.equal(isActiveGPUJob(job("Running", ["0"])), false);
  assert.equal(isActiveGPUJob(job("Stopped", ["8"], true)), false);
  assert.equal(isActiveGPUJob(job("Failed", ["8"])), false);
});
