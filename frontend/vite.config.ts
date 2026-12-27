import { readFileSync } from "node:fs";
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { VitePWA } from "vite-plugin-pwa";

// VERSION at the repository root is the single source of the version (e.g. 0.5 or 0.5.1, set by
// scripts/bump.ps1); package.json must match it as X.Y.Z (npm wants three numeric parts).
const version = readFileSync(new URL("../VERSION", import.meta.url), "utf8").trim();
const [base, dash] = version.split("-");
const parts = base.split(".");
const npmVersion = parts.length === 2 ? `${base}.${dash ?? "0"}` : version.replace("-", ".");
const pkg = JSON.parse(readFileSync(new URL("./package.json", import.meta.url), "utf8")) as { version: string };
if (pkg.version !== npmVersion) {
  throw new Error(`package.json version ${pkg.version} does not match VERSION ${version} (expected ${npmVersion}; run scripts/bump.ps1)`);
}

export default defineConfig({
  define: {
    __APP_VERSION__: JSON.stringify(version),
  },
  plugins: [
    react(),
    tailwindcss(),
    VitePWA({
      registerType: "autoUpdate",
      includeAssets: ["favicon.svg", "theme.js", "icons/apple-touch-icon.png"],
      manifest: {
        name: "plain.audio.fs",
        short_name: "plain.audio.fs",
        description: "directory-first audio streaming for large collections",
        lang: "en",
        start_url: "/",
        scope: "/",
        display: "standalone",
        orientation: "any",
        background_color: "#0f1114",
        theme_color: "#0f1114",
        icons: [
          { src: "/icons/icon-192.png", sizes: "192x192", type: "image/png" },
          { src: "/icons/icon-512.png", sizes: "512x512", type: "image/png" },
          { src: "/icons/maskable-512.png", sizes: "512x512", type: "image/png", purpose: "maskable" },
        ],
      },
      workbox: {
        navigateFallback: "/index.html",
        navigateFallbackDenylist: [/^\/api\//, /^\/healthz/, /^\/readyz/],
        globPatterns: ["**/*.{js,css,html,svg,png,woff2}"],
        // audio is never cached: range requests and size
        runtimeCaching: [],
      },
    }),
  ],
  build: {
    outDir: "../backend/internal/web/dist",
    emptyOutDir: true,
    target: "es2022",
  },
  server: {
    port: 5173,
    // PAFS_DEV_API: another server for the API (e.g. one built from a branch)
    proxy: { "/api": process.env.PAFS_DEV_API ?? "http://127.0.0.1:8080" },
  },
});
