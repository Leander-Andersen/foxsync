import preact from "@preact/preset-vite";
import { defineConfig } from "vite";

// base "./" so the same build works under /app/ (Worker) and at / (agent).
export default defineConfig({
  base: "./",
  plugins: [preact()],
  build: { outDir: "dist", emptyOutDir: true, target: "es2022", sourcemap: false, assetsInlineLimit: 0 },
});
