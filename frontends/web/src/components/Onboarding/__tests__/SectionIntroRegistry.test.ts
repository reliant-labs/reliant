// @vitest-environment node

/** Every intro has a real guide to link and a page that shows it. */

import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

import { describe, expect, it } from "vitest";

import type { ConsolePage } from "@/components/Forge/Console/paths";
import { LEARN_SLUGS, type LearnSection } from "@/lib/learnLinks";

import { areaIntro, consolePageIntro, SECTION_INTROS } from "../SectionIntroRegistry";

const components = join(dirname(fileURLToPath(import.meta.url)), "../..");
const source = (file: string) => readFileSync(join(components, file), "utf8");

// Checked against the ConsolePage union by the compiler, not by this list's author.
const CONSOLE_KINDS: ConsolePage["kind"][] = [
  "domains",
  "data",
  "obs-overview",
  "obs-view",
  "dashboard",
  "site-insights",
  "speed-insights",
  "events",
  "analytics",
  "releases",
  "release",
  "environments",
  "environment",
  "secrets",
  "vulnerabilities",
  "vulnerability",
  "sboms",
  "usage",
];

describe("section intros", () => {
  it("links a guide that exists and is mounted on a page", () => {
    const mounted = new Set<string>([
      ...CONSOLE_KINDS.map((kind) => consolePageIntro({ kind } as ConsolePage) ?? ""),
      ...(Object.keys(LEARN_SLUGS) as LearnSection[]).map((learn) => areaIntro(learn) ?? ""),
    ]);
    // The two pages outside those frames name their intro themselves.
    if (source("Settings/cloud/machines.tsx").includes('<SectionIntro section="sandboxes"')) mounted.add("sandboxes");
    if (source("workflows/WorkflowsShell.tsx").includes(': "workflows"}')) mounted.add("workflows");

    for (const [id, intro] of Object.entries(SECTION_INTROS)) {
      expect(LEARN_SLUGS, id).toHaveProperty([intro.learn]);
      expect(mounted, id).toContain(id);
    }
  });
});
