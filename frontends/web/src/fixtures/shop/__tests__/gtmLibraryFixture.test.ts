// @vitest-environment node
// Copyright (c) 2026 Reliant Labs

/**
 * ../data/gtmLibrary.gen.ts is current with the embedded idea bank:
 * `scripts/gtm/gen-library-fixture.mjs --check` regenerates it from
 * internal/gtm/library/ideas/*.yaml and fails on any drift.
 *
 * The merge gate's affected-tests planner selects a vitest file whose text
 * names a changed file (tools/test-affected, namesFile). So this file names
 * the script, the generated fixture and every bank file, and the first test
 * fails when the bank gains a file this list does not name.
 */

import { describe, expect, it } from "vitest";
import { execFileSync } from "node:child_process";
import { existsSync } from "node:fs";
import path from "node:path";

const WEB = path.resolve(".");
const SCRIPT = path.join(WEB, "scripts", "gtm", "gen-library-fixture.mjs");
const FIXTURE = path.join(WEB, "src", "fixtures", "shop", "data", "gtmLibrary.gen.ts");
const BANK_DIR = path.join(WEB, "..", "..", "internal", "gtm", "library", "ideas");

/** Every bank file, one per category. */
const BANK_FILES = [
  "pricing_offers_incentives.yaml",
  "referral_viral_growth.yaml",
  "paid_acquisition.yaml",
  "organic_content_seo.yaml",
  "outbound_sales_prospecting.yaml",
  "partnerships_distribution.yaml",
  "launches_pr.yaml",
  "community_events.yaml",
  "product_led_growth.yaml",
  "conversion_optimization.yaml",
  "retention_expansion.yaml",
  "trust_reputation.yaml",
  "market_research_positioning.yaml",
];

describe("gen-library-fixture.mjs --check", () => {
  it("names every bank file, so a change to one selects this test", () => {
    const tracked = execFileSync("git", ["ls-files", "--", "*.yaml"], { cwd: BANK_DIR, encoding: "utf8" })
      .split("\n")
      .filter(Boolean)
      .sort();
    expect(tracked).toEqual([...BANK_FILES].sort());
    for (const f of BANK_FILES) expect(existsSync(path.join(BANK_DIR, f))).toBe(true);
  });

  it("finds gtmLibrary.gen.ts current with the bank", () => {
    expect(existsSync(FIXTURE)).toBe(true);
    // Throws, with the script's stderr, when the fixture is stale.
    const out = execFileSync(process.execPath, [SCRIPT, "--check"], { cwd: WEB, encoding: "utf8", timeout: 30_000 });
    expect(out).toContain("is up to date");
  });
});
