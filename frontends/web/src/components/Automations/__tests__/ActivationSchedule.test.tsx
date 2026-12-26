// Copyright (c) 2026 Reliant Labs

/**
 * Changing the days and time of a workflow's scheduled automation: the edit is
 * sent as the activation's own schedule with the rest of the definition as it
 * was, the reset clears it, a server that ignores the field is not reported as
 * saved, and an automation whose schedule is its own definition shows nothing.
 */

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import {
  ScheduleSourceSchema,
  type UpdateTriggerRequest,
} from "@/gen/reliant/v1/trigger_pb";
import type { Trigger } from "@/hooks/trigger-model";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { ActivationSchedule } from "../ActivationSchedule";

let queryClient: QueryClient;

function wrapper({ children }: { children: ReactNode }) {
  return (
    <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
  );
}

const declared = {
  cron: ["0 9 * * 1-5"],
  timezone: "owner",
  overlap: "skip" as const,
};

function activation(overrides: Partial<Trigger> = {}): Trigger {
  return {
    id: "trg-1",
    name: "Nightly",
    projectId: "proj-1",
    enabled: true,
    workflow: "triage",
    workflowTrigger: "nightly",
    presets: {},
    params: {},
    message: "",
    daemonId: "",
    noMachine: false,
    machinePoolId: "pool-1",
    notifyOnComplete: false,
    actingIdentity: "owner",
    health: {
      status: "healthy",
      consecutiveFailures: 0,
      consecutiveSkips: 0,
      lastFailureDetail: "",
    },
    createdAt: "",
    updatedAt: "",
    source: {
      kind: "activation",
      workflowTrigger: "nightly",
      declared: { kind: "schedule", schedule: declared },
    },
    webhookManaged: false,
    unattendedFunding: "any",
    ...overrides,
  };
}

const moved = activation({
  ownSchedule: { cron: ["0 7 * * 1"], timezone: "Europe/London" },
  declaredSchedule: declared,
  source: {
    kind: "activation",
    workflowTrigger: "nightly",
    declared: {
      kind: "schedule",
      schedule: {
        cron: ["0 7 * * 1"],
        timezone: "Europe/London",
        overlap: "skip",
      },
    },
  },
});

/** Records every UpdateTrigger and answers it as `answer` says. */
function serve(answer: (request: UpdateTriggerRequest) => unknown) {
  const updates: UpdateTriggerRequest[] = [];
  setTransport(
    mockTransport({
      "TriggerService.UpdateTrigger": (request: unknown) => {
        updates.push(request as UpdateTriggerRequest);
        return answer(request as UpdateTriggerRequest) as object;
      },
    }),
  );
  return updates;
}

const saved = (request: UpdateTriggerRequest) => ({
  trigger: {
    id: request.id,
    ownSchedule: request.trigger?.ownSchedule,
    source: {
      case: "schedule" as const,
      value: create(ScheduleSourceSchema, {
        cron: request.trigger?.ownSchedule?.cron ?? ["0 9 * * 1-5"],
      }),
    },
  },
});

beforeEach(() => {
  queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false, gcTime: Infinity },
      mutations: { retry: false },
    },
  });
  setTransport(mockTransport({}));
});

afterEach(() => {
  cleanup();
  setTransport(null);
});

describe("ActivationSchedule", () => {
  it("saves a new time and day as the activation's own schedule, keeping the rest", async () => {
    const updates = serve(saved);
    render(<ActivationSchedule trigger={activation()} />, { wrapper });
    expect(
      screen.queryByRole("button", {
        name: "Reset to the workflow's schedule",
      }),
    ).not.toBeInTheDocument();

    await userEvent.click(
      screen.getByRole("button", { name: "Change days or time" }),
    );
    await userEvent.selectOptions(screen.getByLabelText("Repeat"), "weekly");
    await userEvent.selectOptions(screen.getByLabelText("Day"), "1");
    const time = screen.getByLabelText("At");
    await userEvent.clear(time);
    await userEvent.type(time, "07:00");
    await userEvent.click(
      screen.getByRole("button", { name: "Save schedule" }),
    );

    await waitFor(() => expect(updates).toHaveLength(1));
    const definition = updates[0]!.trigger!;
    expect(updates[0]!.id).toBe("trg-1");
    expect(definition.ownSchedule?.cron).toEqual(["0 7 * * 1"]);
    expect(definition.ownSchedule?.timezone).toBe("owner");
    expect(definition.clearOwnSchedule).toBe(false);
    expect(definition.source).toEqual({
      case: "workflowTrigger",
      value: "nightly",
    });
    expect(definition.machinePoolId).toBe("pool-1");
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: "Change days or time" }),
      ).toBeInTheDocument(),
    );
  });

  it("says both schedules when it was changed, and resets to the workflow's", async () => {
    const updates = serve(saved);
    render(<ActivationSchedule trigger={moved} />, { wrapper });
    expect(screen.getByTestId("activation-schedule")).toHaveTextContent(
      "The workflow's schedule:",
    );

    await userEvent.click(
      screen.getByRole("button", { name: "Reset to the workflow's schedule" }),
    );

    await waitFor(() => expect(updates).toHaveLength(1));
    expect(updates[0]!.trigger!.clearOwnSchedule).toBe(true);
    expect(updates[0]!.trigger!.ownSchedule).toBeUndefined();
  });

  it("does not report a schedule saved when the server ignored it", async () => {
    serve(() => ({ trigger: { id: "trg-1" } }));
    render(<ActivationSchedule trigger={activation()} />, { wrapper });
    await userEvent.click(
      screen.getByRole("button", { name: "Change days or time" }),
    );
    await userEvent.click(
      screen.getByRole("button", { name: "Save schedule" }),
    );

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "could not save a schedule of your own",
    );
    expect(
      screen.getByRole("button", { name: "Save schedule" }),
    ).toBeInTheDocument();
  });

  it("shows the server's refusal", async () => {
    serve(() => {
      throw new ConnectError(
        "interval: must be at least 1m0s, got 5s",
        Code.InvalidArgument,
      );
    });
    render(<ActivationSchedule trigger={activation()} />, { wrapper });
    await userEvent.click(
      screen.getByRole("button", { name: "Change days or time" }),
    );
    await userEvent.click(
      screen.getByRole("button", { name: "Save schedule" }),
    );

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "must be at least 1m0s",
    );
  });

  it("shows nothing for an automation that is not a workflow's scheduled trigger", () => {
    const { container } = render(
      <>
        <ActivationSchedule
          trigger={activation({
            workflowTrigger: undefined,
            source: { kind: "schedule", schedule: declared },
          })}
        />
        <ActivationSchedule
          trigger={activation({
            source: { kind: "activation", workflowTrigger: "nightly" },
          })}
        />
      </>,
      { wrapper },
    );
    expect(container.textContent).toBe("");
  });
});
