// DEV-ONLY: the voice calls' live E2E (src/components/Voice/__live__/*.live.ts)
// against a running control-plane dev stack, run by scripts/voice-e2e.sh.
// Separate from vite.config.ts on purpose: the unit suite's setup refuses every
// network request, and these tests are nothing but network.
import path from "node:path";
import { defineConfig } from "vitest/config";

export default defineConfig({
  resolve: { alias: [{ find: "@", replacement: path.resolve(import.meta.dirname, "./src") }] },
  test: {
    environment: "node",
    include: ["src/components/Voice/__live__/*.live.ts"],
    testTimeout: 15 * 60_000,
    fileParallelism: false,
  },
});
