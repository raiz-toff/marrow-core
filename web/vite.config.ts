import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

export default defineConfig({
  plugins: [react()],
  resolve: {
    alias: {
      "@marrow/ui-primitives": decodeURIComponent(
        new URL("./src/primitives/index.ts", import.meta.url).pathname,
      ),
    },
  },
  build: {
    outDir: "../internal/api/static",
    emptyOutDir: true,
    assetsInlineLimit: 0,
    assetsDir: "assets",
  },
  test: {
    environment: "jsdom",
  },
});
