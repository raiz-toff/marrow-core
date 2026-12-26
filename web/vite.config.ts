import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { loadEnv } from "vite";
import { defineConfig } from "vitest/config";

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, ".", "");
  const apiOrigin = env.MARROW_API_ORIGIN || "http://127.0.0.1:8080";

  return {
    plugins: [tailwindcss(), react()],
    resolve: {
      alias: {
        "@marrow/ui-primitives": decodeURIComponent(
          new URL("./src/primitives/index.ts", import.meta.url).pathname,
        ),
        "cn": decodeURIComponent(
          new URL("./src/lib/cn.ts", import.meta.url).pathname,
        ),
        "@": decodeURIComponent(new URL("./src", import.meta.url).pathname),
      },
    },
    server: {
      host: "0.0.0.0",
      port: 5174,
      strictPort: true,
      proxy: {
        "/v1": {
          target: apiOrigin,
          changeOrigin: true,
        },
        "/ext": {
          target: apiOrigin,
          changeOrigin: true,
        },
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
  };
});
