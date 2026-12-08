import { defineConfig, loadEnv } from "vite";
import react from "@vitejs/plugin-react";

// Same switch as the release image: empty keeps the internal console at /.
function viteBase(value: string | undefined): "/" | "/rlark/" {
  const raw = (value ?? "").trim();
  if (raw === "" || raw === "/") return "/";
  if (raw === "/rlark" || raw === "/rlark/") return "/rlark/";
  throw new Error("RLARK_WEB_BASE must be empty or /rlark");
}

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, ".", "");
  const apiProxyTarget = env.VITE_API_PROXY_TARGET || "http://localhost:9000";
  const base = viteBase(env.VITE_BASE || env.RLARK_WEB_BASE);
  const apiPrefix = base === "/" ? "/api" : `${base}api`;

  return {
    base,
    plugins: [react()],
    server: {
      proxy: {
        [apiPrefix]: {
          target: apiProxyTarget,
          // Preserve the browser-facing Host for Gateway's strict WebSocket
          // origin check. Rewriting Host to the backend target makes the
          // terminal Origin (the Vite address) look cross-origin and the
          // upgrade is rejected with HTTP 403.
          changeOrigin: false,
          secure: false,
          ws: true,
          rewrite:
            base === "/" ? undefined : (path) => path.replace(/^\/rlark/, ""),
        },
      },
    },
    esbuild: {
      minifyIdentifiers: false, // 防止跟 xterm 压缩冲突
      keepNames: true,
    },
    build: {
      minify: false,
      rollupOptions: {
        output: {
          manualChunks: {
            xterm: [
              "@xterm/xterm",
              "@xterm/addon-fit",
              "@xterm/addon-web-links",
            ],
          },
        },
      },
    },
  };
});
