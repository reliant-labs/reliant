// Copyright (c) 2026 Reliant Labs

/**
 * `?group=` IS THE SHELL'S PROJECT GROUP (lib/urlState/legacyGroupKey.ts). ML
 * and Workflow runs kept their own state under `group` too, so grouping a
 * list there dropped the person's project group. Each page now writes a key
 * of its own (`groupBy`/`slice`, `groupRepeats`, Dashboards' `section`), and
 * an old link's `?group=<page value>` opens under the new key.
 */

import { fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeAll, describe, expect, it, vi } from "vitest";

import { GROUP_WORLD_GROUP_ID } from "@/fixtures/shop/groupWorld";

import { harnessUrl, openConsole, stubResizeObserver } from "./groupHarness";

vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@/services/controlPlane/config", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/config")>()),
  CONTROL_PLANE_API_URL: "https://cp.test.invalid",
}));
vi.mock("@/services/controlPlane/orgs", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/orgs")>()),
  currentOrgId: async () => (await import("@/fixtures/shop/shopStory")).DEMO_ORG,
}));

const WAIT = { timeout: 20_000 };

/** Waits until the console's URL query holds `expected` (a key absent: undefined). */
async function urlHas(expected: Record<string, string | undefined>) {
  await waitFor(() => {
    const search = harnessUrl().searchParams;
    for (const [key, value] of Object.entries(expected)) expect(search.get(key) ?? undefined, `${key} in ${harnessUrl().search}`).toBe(value);
  }, WAIT);
}

describe("ML keeps the shell's project group", () => {
  beforeAll(stubResizeObserver);

  it("grouping the runs by experiment inside the group keeps the group", async () => {
    openConsole("/forge/ml/runs", "group");
    await screen.findByTestId("ml-page-runs", {}, WAIT);
    await urlHas({ group: GROUP_WORLD_GROUP_ID });
    fireEvent.click(await screen.findByTestId("ml-runs-group", {}, WAIT));
    await urlHas({ group: GROUP_WORLD_GROUP_ID, groupBy: "experiment" });
  });

  it("an old link's ?group=experiment opens grouped by experiment", async () => {
    openConsole("/forge/ml/runs?group=experiment", "one");
    await screen.findByTestId("ml-page-runs", {}, WAIT);
    await urlHas({ groupBy: "experiment", group: undefined });
  });
});

describe("Workflow runs keep the shell's project group", () => {
  it("turning off Group repeats inside the group keeps the group", async () => {
    openConsole("/workflows/runs", "group");
    const repeats = await screen.findByRole("checkbox", { name: "Group repeats" }, WAIT);
    await urlHas({ group: GROUP_WORLD_GROUP_ID });
    fireEvent.click(repeats);
    await urlHas({ group: GROUP_WORLD_GROUP_ID, groupRepeats: "false" });
    expect(repeats).not.toBeChecked();
  });

  it("an old link's ?group=false opens with repeats ungrouped", async () => {
    openConsole("/workflows/runs?group=false", "one");
    const repeats = await screen.findByRole("checkbox", { name: "Group repeats" }, WAIT);
    await urlHas({ groupRepeats: "false", group: undefined });
    expect(repeats).not.toBeChecked();
  });
});

describe("Dashboards: an old section link", () => {
  it("?group=services opens the services section", async () => {
    openConsole("observability/dashboards?group=services", "one");
    await urlHas({ section: "services", group: undefined });
  });
});
