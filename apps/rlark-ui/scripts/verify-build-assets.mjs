import { existsSync } from "node:fs";
import { readFile } from "node:fs/promises";
import { resolve } from "node:path";

const outputDirectory = resolve(process.argv[2] ?? "dist");
const entryPages = [
  "index.html",
  "src/astribot/station-operator/index.html",
];

for (const entryPage of entryPages) {
  const html = await readFile(resolve(outputDirectory, entryPage), "utf8");
  const assets = [...html.matchAll(/(?:src|href)="([^"]+)"/g)]
    .map((match) => match[1])
    .filter((path) => path.startsWith("/assets/"));

  if (!assets.some((path) => path.endsWith(".js")) || !assets.some((path) => path.endsWith(".css"))) {
    throw new Error(`${entryPage} must reference JavaScript and CSS assets`);
  }

  for (const asset of assets) {
    if (!existsSync(resolve(outputDirectory, asset.slice(1)))) {
      throw new Error(`${entryPage} references missing asset ${asset}`);
    }
  }
}
