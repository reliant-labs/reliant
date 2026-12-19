// Copyright (c) 2026 Reliant Labs

/**
 * Onboarding's daily brief offer. It is ON by default and skippable, and it
 * has NO side effects of its own: Continue and Skip only record the answer in
 * the plan, and applyBriefChoice sends it to the server (ChooseDailyBrief)
 * after onboarding completes: "on" creates the brief, "off" records the no.
 */

import { fireEvent, render, screen, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { Connection } from "@/hooks/connection-queries";

const state = vi.hoisted(() => ({
  connections: [] as Connection[],
  listTriggers: vi.fn(),
  createTrigger: vi.fn(),
  chooseDailyBrief: vi.fn(),
}));

vi.mock("@/hooks/connection-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/connection-queries")>()),
  useAllConnections: () => ({ data: state.connections, isLoading: false }),
  useIntegrations: () => ({
    data: [
      { id: "gmail", displayName: "Gmail", methods: [], params: [] },
      { id: "google_calendar", displayName: "Google Calendar", methods: [], params: [] },
      { id: "slack", displayName: "Slack", methods: [], params: [] },
    ],
  }),
}));

vi.mock("@/components/workflow/connections/ConnectIntegrationDialog", () => ({
  ConnectIntegrationDialog: ({ target }: { target: { integrationId: string } | null }) =>
    target ? <div data-testid="connect-dialog">{target.integrationId}</div> : null,
}));

// The only ways the brief could be created. None may be reached from the step.
vi.mock("@/lib/connect", () => ({
  connectClient: () => ({ listTriggers: state.listTriggers, createTrigger: state.createTrigger, chooseDailyBrief: state.chooseDailyBrief }),
}));

import { BriefStep } from "../steps/BriefStep";
import { applyBriefChoice } from "../applyBriefChoice";
import type { LaunchPlan } from "../types";

function renderStep(plan: Partial<LaunchPlan> = { compute: "local_daemon", modelProvider: "anthropic" }) {
  const updatePlan = vi.fn();
  render(<BriefStep plan={plan} updatePlan={updatePlan} onNext={() => {}} onBack={() => {}} />);
  return updatePlan;
}

beforeEach(() => {
  state.connections = [];
  state.listTriggers.mockReset().mockResolvedValue({ triggers: [] });
  state.createTrigger.mockReset().mockResolvedValue({});
  state.chooseDailyBrief.mockReset().mockResolvedValue({ created: true });
});

describe("BriefStep", () => {
  it("offers the brief on by default, and Continue records it without creating anything", () => {
    const updatePlan = renderStep();
    expect(screen.getByRole("switch", { name: "Send me a daily brief" })).toHaveAttribute("aria-checked", "true");

    fireEvent.click(screen.getByTestId("onboarding-brief-continue"));

    expect(updatePlan).toHaveBeenCalledWith({ brief: "on" });
    expect(state.createTrigger).not.toHaveBeenCalled();
    expect(state.chooseDailyBrief).not.toHaveBeenCalled();
  });

  it("is skippable: Skip records off", () => {
    const updatePlan = renderStep();
    fireEvent.click(screen.getByTestId("onboarding-brief-skip"));
    expect(updatePlan).toHaveBeenCalledWith({ brief: "off" });
    expect(state.createTrigger).not.toHaveBeenCalled();
  });

  it("records off when the switch is turned off before Continue", () => {
    const updatePlan = renderStep();
    fireEvent.click(screen.getByRole("switch", { name: "Send me a daily brief" }));
    fireEvent.click(screen.getByTestId("onboarding-brief-continue"));
    expect(updatePlan).toHaveBeenCalledWith({ brief: "off" });
  });

  it("offers to connect Gmail, Calendar and Slack, and opens the connect dialog", () => {
    state.connections = [{ id: "c1", integrationId: "slack", status: "active", ownerKind: "user" } as Connection];
    renderStep();

    expect(within(screen.getByTestId("brief-offer-slack")).getByText("Connected")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Connect Google Calendar" }));
    expect(screen.getByTestId("connect-dialog")).toHaveTextContent("google_calendar");
    expect(screen.getByRole("button", { name: "Connect Gmail" })).toBeInTheDocument();
    expect(state.createTrigger).not.toHaveBeenCalled();
  });
});

describe("applyBriefChoice (after onboarding completes)", () => {
  it("sends nothing when the offer was never answered, or on has no project", async () => {
    expect(await applyBriefChoice({}, "proj_1")).toBe("skipped");
    expect(await applyBriefChoice({ brief: "on" }, undefined)).toBe("skipped");
    expect(state.chooseDailyBrief).not.toHaveBeenCalled();
  });

  it("records off with the server, so the brief is never turned on later", async () => {
    expect(await applyBriefChoice({ brief: "off" }, undefined)).toBe("off");
    expect(state.chooseDailyBrief).toHaveBeenCalledWith(expect.objectContaining({ on: false }));
  });

  it("asks the server to turn the brief on in the project, in the browser's time zone", async () => {
    expect(await applyBriefChoice({ brief: "on" }, "proj_1")).toBe("created");
    expect(state.chooseDailyBrief).toHaveBeenCalledTimes(1);
    const req = state.chooseDailyBrief.mock.calls[0][0];
    expect(req).toMatchObject({ on: true, projectId: "proj_1" });
    expect(req.timezone).toBe(Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC");
    // The definition is the server's: nothing is created from the browser.
    expect(state.createTrigger).not.toHaveBeenCalled();
  });

  it("reports a brief that already existed, and never throws", async () => {
    state.chooseDailyBrief.mockResolvedValue({ created: false });
    expect(await applyBriefChoice({ brief: "on" }, "proj_1")).toBe("exists");

    state.chooseDailyBrief.mockRejectedValue(new Error("down"));
    expect(await applyBriefChoice({ brief: "on" }, "proj_1")).toBe("failed");
  });
});
