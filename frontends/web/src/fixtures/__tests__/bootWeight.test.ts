// Copyright (c) 2026 Reliant Labs

/**
 * What a fixture page downloads before its first render: everything
 * src/fixtures/install.ts imports STATICALLY. The public demo paints nothing of
 * the app until that is in, so sample data only some pages read stays behind a
 * dynamic import: the ML world, the GTM sample and the named overlays, which
 * together were over half of it. One stray static import brings one back.
 */
import { existsSync, readFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

import { createClient } from "@connectrpc/connect";
import { createSourceFile, isExportDeclaration, isImportDeclaration, isStringLiteral, ScriptTarget } from "typescript";
import { describe, expect, it } from "vitest";

import { MlEarlyAccessService } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";
import { GtmService } from "@/gen/reliant/v1/gtm_pb";

import { createShopAppTransport } from "../shop/app";
import { DEMO_ORG } from "../shop/shopStory";

const FIXTURES = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const SRC = resolve(FIXTURES, "..");

/** The modules under src/ that `entry` loads with it: its runtime static imports, transitively. */
function staticGraph(entry: string): Set<string> {
  const seen = new Set<string>();
  const queue = [entry];
  while (queue.length > 0) {
    const file = queue.pop()!;
    if (seen.has(file)) continue;
    seen.add(file);
    if (!/\.tsx?$/.test(file) || file.includes("/src/gen/")) continue;
    for (const node of createSourceFile(file, readFileSync(file, "utf8"), ScriptTarget.Latest).statements) {
      if (!isImportDeclaration(node) && !isExportDeclaration(node)) continue;
      if (isImportDeclaration(node) ? node.importClause?.isTypeOnly : node.isTypeOnly) continue;
      if (!node.moduleSpecifier || !isStringLiteral(node.moduleSpecifier)) continue;
      const spec = node.moduleSpecifier.text.split("?")[0];
      const base = spec.startsWith("@/") ? join(SRC, spec.slice(2)) : spec.startsWith(".") ? resolve(dirname(file), spec) : null;
      const found = base && [base, `${base}.ts`, `${base}.tsx`, join(base, "index.ts"), join(base, "index.tsx")].find((f) => /\.\w+$/.test(f) && existsSync(f));
      if (found) queue.push(found);
    }
  }
  return seen;
}

describe("the fixture pack's boot", () => {
  it("loads no ML world, GTM sample or overlay before the first render", () => {
    const loaded = [...staticGraph(join(FIXTURES, "install.ts"))].map((f) => f.slice(FIXTURES.length + 1));
    expect(loaded).toContain("shop/app.ts");
    const onDemand = [/^shop\/overlays[./]/, /^shop\/handlers\/ml\.ts$/, /^shop\/model\/ml\.ts$/, /^shop\/model\/ml\/(?!world\.ts|telemetryScope\.ts)/, /^shop\/handlers\/reliant\/gtm(Ads)?\.ts$/, /^shop\/data\/gtm/];
    expect(loaded.filter((f) => onDemand.some((re) => re.test(f)))).toEqual([]);
  });

  it("still answers both, from the chunk the first read loads", async () => {
    const transport = createShopAppTransport();
    const runs = await createClient(MlEarlyAccessService, transport).listMlRuns({ orgId: DEMO_ORG });
    expect(runs.runs.length).toBeGreaterThan(0);
    const gtm = createClient(GtmService, transport);
    expect((await gtm.getGtmAccess({ orgId: DEMO_ORG })).enabled).toBe(false);
    expect((await gtm.listCampaigns({ orgId: DEMO_ORG })).campaigns.length).toBeGreaterThan(0);
  });
});
