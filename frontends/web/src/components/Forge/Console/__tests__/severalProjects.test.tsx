// Copyright (c) 2026 Reliant Labs

/**
 * A scope that shows one app is that app's console (U3; severalProjects.tsx):
 * which app a scope of several resolves to (oneAppOf), that every page then
 * answers "one" (severalModeOf), and the in-page app filter: All apps first,
 * the selection an ink wash, an undeployed app a muted pill that says so.
 * consoleRouting.test.tsx covers the route that opens the app's own page.
 */

import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

vi.mock("../../../Layout/sidebar/shellProject", () => ({
  useShellLastPick: () => undefined,
  useShellSeveral: () => ({ mode: null, rows: [] }),
  sectionsAppOf: () => null,
  deployedAppOf: () => null,
}));

const { oneAppOf, ProjectFilter, severalModeOf } = await import("../severalProjects");

const SHOP = { key: "p1", name: "Shop", app: "shop", deployed: true };
const BILLING = { key: "p2", name: "Billing", app: "billing", deployed: true };
const LEDGER = { key: "p3", name: "Ledger", app: "ledger", deployed: false };

afterEach(cleanup);

describe("oneAppOf", () => {
  it("is the app ?only= names", () => {
    expect(oneAppOf([SHOP, BILLING, LEDGER], "billing")).toBe(BILLING);
    // An app with nothing deployed too: its own page says so.
    expect(oneAppOf([SHOP, BILLING, LEDGER], "ledger")).toBe(LEDGER);
  });

  it("is the only deployed app of a group", () => {
    expect(oneAppOf([LEDGER, BILLING])).toBe(BILLING);
    expect(oneAppOf([BILLING])).toBe(BILLING);
    // A lens of one project, deployed or not.
    expect(oneAppOf([LEDGER])).toBe(LEDGER);
  });

  it.each(["tests", "tests-coverage", "tests-runs", "tests-flaky", "tests-cost"] as const)("does not infer a single app from deployments on %s", (kind) => {
    const page = { kind };
    expect(oneAppOf([LEDGER, BILLING], undefined, page)).toBeNull();
    expect(oneAppOf([LEDGER, BILLING], "ledger", page)).toBe(LEDGER);
    expect(oneAppOf([LEDGER], undefined, page)).toBe(LEDGER);
  });

  it("is none while several are deployed, or may be", () => {
    expect(oneAppOf([SHOP, BILLING, LEDGER])).toBeNull();
    expect(oneAppOf([SHOP, BILLING], "elsewhere")).toBeNull();
    // Whether an app is deployed is unknown while it loads: it may be.
    expect(oneAppOf([BILLING, { key: "p4", name: "Search", app: "search" }])).toBeNull();
    // Nothing deployed anywhere: still the group, each page saying so per app.
    expect(oneAppOf([LEDGER, { ...LEDGER, key: "p5", app: "docs", name: "Docs" }])).toBeNull();
  });
});

describe("severalModeOf with a scope of one app", () => {
  it("answers one on every page", () => {
    const scope = { one: BILLING };
    expect(severalModeOf({ kind: "overview" }, scope)).toBe("one");
    expect(severalModeOf({ kind: "services" }, scope)).toBe("one");
    expect(severalModeOf({ kind: "obs-view", view: "logs" }, scope)).toBe("one");
    expect(severalModeOf({ kind: "extension", id: "x", segment: "x" }, scope)).toBe("one");
    expect(severalModeOf({ kind: "overview" }, { one: null })).toBe("blended");
  });
});

describe("ProjectFilter", () => {
  it("leads with All apps, and marks the selection with ink, not blue", () => {
    render(<ProjectFilter apps={[SHOP, BILLING]} only="billing" onChange={() => {}} />);
    const buttons = screen.getAllByRole("button");
    expect(buttons.map((button) => button.textContent)).toEqual(["All apps", "SShop", "BBilling"]);
    expect(screen.getByRole("button", { name: "All apps" })).toHaveAttribute("aria-pressed", "false");
    const selected = screen.getByTestId("project-filter-billing");
    expect(selected).toHaveAttribute("aria-pressed", "true");
    expect(selected.className).toContain("bg-ink/5");
    expect(selected.className).toContain("text-ink");
    expect(selected.className).not.toMatch(/primary/);
  });

  it("mutes an app with nothing deployed, and says so in its tooltip", () => {
    render(<ProjectFilter apps={[SHOP, LEDGER]} only={undefined} onChange={() => {}} />);
    const ledger = screen.getByTestId("project-filter-ledger");
    expect(ledger).toHaveAttribute("data-deployed", "false");
    expect(ledger.className).toContain("text-ink-subtle");
    expect(ledger).toHaveAccessibleDescription("Not deployed");
    expect(screen.getByTestId("project-filter-shop")).not.toHaveAccessibleDescription("Not deployed");
  });

  it("picks an app, and picking it again shows them all", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    const { rerender } = render(<ProjectFilter apps={[SHOP, BILLING]} only={undefined} onChange={onChange} />);
    await user.click(screen.getByTestId("project-filter-shop"));
    expect(onChange).toHaveBeenLastCalledWith("shop");
    rerender(<ProjectFilter apps={[SHOP, BILLING]} only="shop" onChange={onChange} />);
    await user.click(screen.getByTestId("project-filter-shop"));
    expect(onChange).toHaveBeenLastCalledWith(undefined);
  });
});
