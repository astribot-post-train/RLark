// Writes the sign-in page as one file, login.html, into the directory named: a browser without a session is given no
// script or style of the console (rlark-ui.nginx.conf), so the page brings its own.
import { readFile, writeFile } from "node:fs/promises";
import { resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { build } from "vite";

const source = (name) => fileURLToPath(new URL(name, import.meta.url));

const { output } = await build({
  configFile: false,
  logLevel: "warn",
  build: {
    write: false,
    minify: false,
    modulePreload: false,
    rollupOptions: { input: source("main.ts"), output: { format: "iife" } },
  },
});
const style = await readFile(source("login.css"), "utf8");
const page = (await readFile(source("login.html"), "utf8"))
  .replace('<link rel="stylesheet" href="login.css" />', () => `<style>\n${style}</style>`)
  .replace('<script type="module" src="main.ts"></script>', () => `<script>\n${output[0].code}</script>`);
await writeFile(resolve(process.argv[2], "login.html"), page);
