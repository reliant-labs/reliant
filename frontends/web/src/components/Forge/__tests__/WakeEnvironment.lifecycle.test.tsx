// Copyright (c) 2026 Reliant Labs

import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";

const wakeEnvironment = vi.fn();

vi.mock("@/services/forge/cloudEnvs", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/services/forge/cloudEnvs")>();
  return {
    ...actual,
    wakeEnvironment: (_transport: unknown, ...args: unknown[]) => wakeEnvironment(...args),
  };
});

import type { CloudEnvStatus } from "@/services/forge/cloudEnvs";
import type { ForgeHostedWorkload } from "@/services/forge/topology";

import { EnvLifecycleControls } from "../EnvPage/EnvLifecycleControls";

function wrap(ui: React.ReactElement) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

const asleep = (name: string, over: Partial<ForgeHostedWorkload> = {}): ForgeHostedWorkload => ({
  name,
  tier: "backend",
  deployment_id: `dep_${name}`,
  declared_run_state: "running",
  observed_state: "suspended",
  suspend_reason: "sleeping",
  verdict: "converged",
  ...over,
});

const status = (workloads: ForgeHostedWorkload[]): CloudEnvStatus => ({ verdict: "converged", currentPromotion: null, workloads });

beforeEach(() => {
  wakeEnvironment.mockReset().mockResolvedValue({ sleeping: true, woken: 2, alreadyWaking: 0, data: false });
});

describe("Wake now", () => {
  it("is not offered while nothing is asleep", () => {
    wrap(<EnvLifecycleControls environmentId="env_1" envName="staging" status={status([asleep("api", { observed_state: "ready", suspend_reason: undefined })])} />);
    expect(screen.queryByTestId("env-action-wake")).toBeNull();
  });

  it("wakes the environment without a confirm, and says what happens next", async () => {
    wrap(<EnvLifecycleControls environmentId="env_1" envName="staging" status={status([asleep("api"), asleep("worker")])} />);
    // Asleep is not stopped: Stop stays offered, Start does not.
    expect(screen.getByTestId("env-action-stop")).toBeTruthy();
    expect(screen.queryByTestId("env-action-start")).toBeNull();
    await userEvent.click(screen.getByTestId("env-action-wake"));
    await waitFor(() => expect(wakeEnvironment).toHaveBeenCalledWith("env_1"));
    expect((await screen.findByTestId("env-wake-requested")).textContent).toBe("Waking staging. It serves again in a few seconds.");
  });

  it("is off, saying why, when the owner stopped a workload (a wake never undoes a stop)", async () => {
    wrap(
      <EnvLifecycleControls
        environmentId="env_1"
        envName="staging"
        status={status([asleep("api"), asleep("worker", { declared_run_state: "suspended", suspend_reason: "owner" })])}
      />,
    );
    const wake = screen.getByTestId("env-action-wake") as HTMLButtonElement;
    expect(wake.disabled).toBe(true);
    expect(wake.title).toContain("worker is stopped by you");
    expect(screen.getByTestId("env-wake-blocked").textContent).toContain("waking never undoes a stop");
    await userEvent.click(wake);
    expect(wakeEnvironment).not.toHaveBeenCalled();
    expect(screen.queryByTestId("env-wake-requested")).toBeNull();
  });

  it("is off for a billing hold, naming the fix", async () => {
    wrap(<EnvLifecycleControls environmentId="env_1" envName="staging" status={status([asleep("api"), asleep("worker", { suspend_reason: "no_compute_plan" })])} />);
    const wake = screen.getByTestId("env-action-wake") as HTMLButtonElement;
    expect(wake.disabled).toBe(true);
    expect(screen.getByTestId("env-wake-blocked").textContent).toContain("Enable independent Reliant Cloud billing");
    await userEvent.click(wake);
    expect(wakeEnvironment).not.toHaveBeenCalled();
    expect(screen.queryByTestId("env-wake-requested")).toBeNull();
  });

  it("shows a FailedPrecondition refusal verbatim, inline", async () => {
    wakeEnvironment.mockRejectedValue(
      new ConnectError("deployment api is suspended because the organization's plan lapsed; waking cannot start it until billing is restored", Code.FailedPrecondition),
    );
    wrap(<EnvLifecycleControls environmentId="env_1" envName="staging" status={status([asleep("api")])} />);
    await userEvent.click(screen.getByTestId("env-action-wake"));
    const refusal = await screen.findByTestId("env-wake-refused");
    expect(refusal.textContent).toContain("Couldn't wake staging");
    expect(refusal.textContent).toContain("waking cannot start it until billing is restored");
    expect(screen.queryByTestId("env-wake-requested")).toBeNull();
  });
});
