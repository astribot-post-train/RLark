import { resolve } from "node:path";
import { defineConfig, mergeConfig } from "vite";
import consoleConfig from "../../../vite.config.ts";

export default defineConfig(async (options) => {
  const base = await (typeof consoleConfig === "function"
    ? consoleConfig(options)
    : consoleConfig);
  return mergeConfig(base, {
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
