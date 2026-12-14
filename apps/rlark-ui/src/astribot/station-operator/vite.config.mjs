import { resolve } from "node:path";
import { defineConfig, mergeConfig } from "vite";
import consoleConfig from "../../../vite.config.ts";

export default defineConfig((options) =>
  mergeConfig(consoleConfig(options), {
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
  }),
);
