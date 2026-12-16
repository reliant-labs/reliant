// Copyright (c) 2026 Reliant Labs

/**
 * The console's blended pages (dev-docs/design/group-console.md): which pages
 * stand in for the route's page while the shell shows several projects
 * (severalModeOf), and that the registry agrees. Each page's own test file
 * covers what it shows.
 */

import { describe, expect, it, vi } from "vitest";

vi.mock("../../../../Layout/sidebar/shellProject", () => ({
  useShellLastPick: () => undefined,
  useShellSeveral: () => ({ mode: null, rows: [] }),
  sectionsAppOf: () => null,
  deployedAppOf: () => null,
}));

const { severalModeOf } = await import("../../severalProjects");
const { aggregateKinds, aggregatePageOf, hasAggregatePage } = await import("../registry");

/** Every list page of the console: each is blended, or blends itself. */
const BLENDED = [
  "overview",
  "tests",
  "tests-coverage",
  "tests-runs",
  "tests-flaky",
  "environments",
  "data",
  "secrets",
  "domains",
  "users",
  "auth",
  "vulnerabilities",
  "sboms",
  "experiments",
  "analytics",
  "events",
  "site-insights",
  "speed-insights",
  "usage",
  "releases",
  "activity",
  "runbooks",
] as const;

describe("severalModeOf", () => {
  it("blends every list page, and keeps a page about one object about it", () => {
    for (const kind of BLENDED) expect(severalModeOf({ kind } as Parameters<typeof severalModeOf>[0])).toBe("blended");
    expect(severalModeOf({ kind: "services" })).toBe("self");
    expect(severalModeOf({ kind: "storage" })).toBe("self");
    expect(severalModeOf({ kind: "obs-overview" })).toBe("self");
    expect(severalModeOf({ kind: "obs-view", view: "logs" })).toBe("self");
    expect(severalModeOf({ kind: "release", version: "v1" })).toBe("one");
    expect(severalModeOf({ kind: "workload", env: "prod", name: "api" })).toBe("one");
    expect(severalModeOf({ kind: "tests-run", run: "r1" })).toBe("one");
    // An extension page has no known shape: once per project.
    expect(severalModeOf({ kind: "extension", id: "x", segment: "x" })).toBe("sections");
  });

  it("agrees with the registry", () => {
    expect([...aggregateKinds()].sort()).toEqual([...BLENDED].sort());
    for (const kind of aggregateKinds()) {
      const page = { kind } as Parameters<typeof hasAggregatePage>[0];
      expect(hasAggregatePage(page)).toBe(true);
      expect(aggregatePageOf(page)).not.toBeNull();
    }
    expect(aggregatePageOf({ kind: "release", version: "v1" })).toBeNull();
  });
});
