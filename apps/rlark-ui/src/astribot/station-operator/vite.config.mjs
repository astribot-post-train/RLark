import { resolve } from "node:path";
import { defineConfig, mergeConfig } from "vite";
import consoleConfig from "../../../vite.config.ts";

export default defineConfig(async (options) => {
  const base = await (typeof consoleConfig === "function"
    ? consoleConfig(options)
    : consoleConfig);
  return mergeConfig(base, {
    base: "./",
    experimental: {
      // HTML is served at virtual routes. JS and CSS resolve their
      // dependencies relative to the hashed asset that loaded them.
      renderBuiltUrl: (filename, { hostType }) =>
        hostType === "html" ? `/${filename}` : { relative: true },
    },
    build: {
      rollupOptions: {
        input: {
          console: resolve("index.html"),
          stationOperator: resolve("src/astribot/station-operator/index.html"),
        },
      },
    },
  });
});
