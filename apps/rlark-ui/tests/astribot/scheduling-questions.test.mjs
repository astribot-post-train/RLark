import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import { drainQuestion, resumeSchedulingQuestion } from "../../dist/test/astribot/lib/schedulingQuestions.js";

test("node drain and resume confirmations require an explicit Job start", async () => {
  const page = await readFile(new URL("../../src/admin/AdminPage.tsx", import.meta.url), "utf8");
  for (const [handler, question] of [["toggleCordon", resumeSchedulingQuestion], ["drainNode", drainQuestion]]) {
    const match = page.match(new RegExp(`const ${handler} = async[\\s\\S]*?(?=\\n  const |$)`));
    assert.ok(match, handler);
    assert.match(match[0], new RegExp(`${question.name}\\(node\\.metadata\\.name, zh\\)`));
    assert.match(question("gpu-1", true), /“gpu-1”.*显式启动对应的任务（Job）/);
    assert.match(question("gpu-1", false), /"gpu-1".*Explicitly start the corresponding Job/);
  }
});
