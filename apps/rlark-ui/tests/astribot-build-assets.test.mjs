import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import test from "node:test";

const verifier = resolve("scripts/verify-build-assets.mjs");

function writeEntry(directory, name, script, stylesheet) {
  const file = join(directory, name);
  mkdirSync(dirname(file), { recursive: true });
  writeFileSync(file, `<script src="/assets/${script}"></script><link href="/assets/${stylesheet}">`);
}

test("release build validation requires every console entry asset", () => {
  const directory = mkdtempSync(join(tmpdir(), "rlark-ui-build-assets-"));
  try {
    mkdirSync(join(directory, "assets"));
    writeEntry(directory, "index.html", "console.js", "console.css");
    writeEntry(directory, "src/astribot/station-operator/index.html", "operator.js", "operator.css");
    for (const asset of ["console.js", "console.css", "operator.js", "operator.css"]) {
      writeFileSync(join(directory, "assets", asset), "fixture");
    }

    const valid = spawnSync(process.execPath, [verifier, directory], { encoding: "utf8" });
    assert.equal(valid.status, 0, valid.stderr);

    rmSync(join(directory, "assets", "operator.js"));
    const missing = spawnSync(process.execPath, [verifier, directory], { encoding: "utf8" });
    assert.notEqual(missing.status, 0);
    assert.match(missing.stderr, /station-operator\/index\.html references missing asset \/assets\/operator\.js/);
  } finally {
    rmSync(directory, { recursive: true, force: true });
  }
});
