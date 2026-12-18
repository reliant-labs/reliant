// Copyright (c) 2026 Reliant Labs

/**
 * The Overview's services chips (landing/OverviewServicesStrip ServiceChips,
 * console revamp U6): a grid of borderless cells, the troubled first, status
 * a dot and never a coloured border.
 */

import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import type { LiveStateRow } from "../../LiveState/liveStateModel";
import { ServiceChips } from "../landing/OverviewServicesStrip";

const row = (name: string, tone: LiveStateRow["tone"]) =>
  ({
    key: `prod/${name}`,
    type: "service",
    name,
    envName: "prod",
    tone,
    status: tone === "danger" ? "Crash-looping" : "Healthy",
    kindLabel: "Service",
  }) as unknown as LiveStateRow;

afterEach(cleanup);

describe("ServiceChips", () => {
  it("leads with the crash-looping service, marked by its dot, with no border on any chip", () => {
    render(<ServiceChips rows={[row("api", "success"), row("worker", "danger"), row("web", "warning")]} showEnv={false} hrefOf={(r) => `/s/${r.name}`} />);
    const chips = within(screen.getByTestId("overview-strip-chips")).getAllByRole("link");
    expect(chips.map((chip) => chip.getAttribute("data-testid"))).toEqual(["overview-strip-prod/worker", "overview-strip-prod/web", "overview-strip-prod/api"]);
    for (const chip of chips) expect(chip.className).not.toMatch(/\bborder\b|border-(danger|warning|border)/);
    expect(chips[0]).toHaveAttribute("data-tone", "danger");
    expect(chips[0]!.querySelector(".bg-danger")).not.toBeNull();
    expect(chips[0]).toHaveTextContent("Crash-looping");
    expect(chips[0]).toHaveAttribute("href", "/s/worker");
  });
});
