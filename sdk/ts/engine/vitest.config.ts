import { defineConfig } from "vitest/config";

// The quickstart's examples import "@reliantlabs/engine" as a user's code does;
// here (and in frontends/web's vite.config.ts, whose web lane runs these tests
// too) it resolves to this package's source.
export default defineConfig({
  resolve: {
    alias: [{ find: /^@reliantlabs\/engine$/, replacement: new URL("./src/index.ts", import.meta.url).pathname }],
  },
  test: { include: ["src/**/*.test.ts"], environment: "node" },
});
