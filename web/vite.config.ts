import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import type { Plugin } from "vite";
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

const SHELL_EXTRAS = ["/", "/manifest.webmanifest", "/icons/icon-192.png", "/icons/apple-touch-icon.png"];

// Emits /sw.js from sw/sw.js with the list of built files to precache.
function serviceWorker(): Plugin {
  return {
    name: "harbor-service-worker",
    apply: "build",
    generateBundle(_options, bundle) {
      const files = Object.keys(bundle)
        .filter((name) => /\.(js|css)$/.test(name) || /geist(-mono)?-latin-wght-normal.*\.woff2$/.test(name))
        .map((name) => "/" + name);
      const precache = [...SHELL_EXTRAS, ...files].sort();
      const template = readFileSync(new URL("./sw/sw.js", import.meta.url), "utf8");
      const version = createHash("sha256").update(precache.join("\n")).update(template).digest("hex").slice(0, 12);
      const source = template
        .replace("__HARBOR_VERSION__", version)
        .replace('"__HARBOR_PRECACHE__"', JSON.stringify(precache));
      this.emitFile({ type: "asset", fileName: "sw.js", source });
    },
  };
}

export default defineConfig({
  plugins: [react(), serviceWorker()],
  server: {
    port: 5173,
    proxy: { "/api": { target: "http://127.0.0.1:8787", changeOrigin: false } },
  },
  build: {
    outDir: "dist",
    emptyOutDir: true,
    target: "es2022",
    sourcemap: false,
    chunkSizeWarningLimit: 400,
  },
});
