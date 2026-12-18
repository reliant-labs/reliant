// Copyright (c) 2026 Reliant Labs

/**
 * Onboarding's daily brief offer. It is ON by default and skippable, and it
 * has NO side effects of its own: Continue and Skip only record the answer in
 * the plan, and the trigger is created by applyBriefChoice after onboarding
 * completes, only for an answer of "on".
 */

import { create } from "@bufbuild/protobuf";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { ConnectionOwnerKind, ConnectionSchema, ConnectionStatus } from "@/gen/reliant/v1/connection_pb";
import { TriggerSchema } from "@/gen/reliant/v1/trigger_pb";
import type { Connection } from "@/hooks/connection-queries";

const state = vi.hoisted(() => ({
  connections: [] as Connection[],
  listTriggers: vi.fn(),
  createTrigger: vi.fn(),
  listConnections: vi.fn(),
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

// The only ways the brief could be created. Neither may be reached from the step.
vi.mock("@/lib/connect", () => ({
  connectClient: (service: { typeName: string }) =>
    service.typeName.endsWith("TriggerService")
      ? { listTriggers: state.listTriggers, createTrigger: state.createTrigger }
      : { listConnections: state.listConnections },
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
  state.listConnections.mockReset().mockResolvedValue({ connections: [] });
});

describe("BriefStep", () => {
  it("offers the brief on by default, and Continue records it without creating anything", () => {
    const updatePlan = renderStep();
    expect(screen.getByRole("switch", { name: "Send me a daily brief" })).toHaveAttribute("aria-checked", "true");

    fireEvent.click(screen.getByTestId("onboarding-brief-continue"));

    expect(updatePlan).toHaveBeenCalledWith({ brief: "on" });
    expect(state.createTrigger).not.toHaveBeenCalled();
    expect(state.listTriggers).not.toHaveBeenCalled();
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
  it("creates nothing when the offer was skipped or never answered", async () => {
    expect(await applyBriefChoice({ brief: "off" }, "proj_1")).toBe("skipped");
    expect(await applyBriefChoice({}, "proj_1")).toBe("skipped");
    expect(state.listTriggers).not.toHaveBeenCalled();
    expect(state.createTrigger).not.toHaveBeenCalled();
  });

  it("creates the brief with Reliant's runs, plus only the sources already connected", async () => {
    state.listConnections.mockResolvedValue({
      connections: [create(ConnectionSchema, { id: "c1", integrationId: "gmail", status: ConnectionStatus.ACTIVE, ownerKind: ConnectionOwnerKind.USER })],
    });
    expect(await applyBriefChoice({ brief: "on" }, "proj_1")).toBe("created");

    expect(state.createTrigger).toHaveBeenCalledTimes(1);
    const definition = state.createTrigger.mock.calls[0][0].trigger;
    expect(definition.workflow).toBe("builtin://daily-brief");
    expect(definition.projectId).toBe("proj_1");
    expect(definition.noMachine).toBe(true);
    expect(definition.source.case).toBe("schedule");
    expect(definition.source.value.cron).toEqual(["0 8 * * 1-5"]);
    expect(definition.params.sections.kind.value.values.map((v: { kind: { value: string } }) => v.kind.value)).toEqual(["work", "email"]);
    // The model is left to the workflow's default (the flagship tier).
    expect(definition.params.model).toBeUndefined();
  });

  it("does not create a second brief when one exists, and never throws", async () => {
    state.listTriggers.mockResolvedValue({
      triggers: [
        create(TriggerSchema, {
          id: "t1",
          name: "Daily brief",
          workflow: "builtin://daily-brief",
          enabled: true,
          source: { case: "schedule", value: { cron: ["0 8 * * *"], timezone: "UTC" } },
        }),
      ],
    });
    expect(await applyBriefChoice({ brief: "on" }, "proj_1")).toBe("exists");
    expect(state.createTrigger).not.toHaveBeenCalled();

    state.listTriggers.mockRejectedValue(new Error("down"));
    expect(await applyBriefChoice({ brief: "on" }, "proj_1")).toBe("failed");
  });
});
