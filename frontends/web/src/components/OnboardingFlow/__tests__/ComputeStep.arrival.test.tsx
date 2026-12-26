/**
 * A usable machine that is there when the step opens moves onboarding on by
 * itself: the desktop app's own machine, or one connected from the download
 * steps before the page was reloaded. The model step is next, so the reload
 * continues the flow instead of showing the machine question again. And where
 * the desktop app leads, the panel runs the wait: the step adds no second one.
 */
import { render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";

import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { setRuntimeConfig } from "@/test/runtimeConfig";
import type { LaunchPlan } from "../types";

const registry = vi.hoisted(() => ({ daemons: [] as { status: number }[], loading: false }));
vi.mock("@/hooks/useDaemonStatus", () => ({
  useDaemonStatus: () => ({
    daemons: registry.daemons,
    activeDaemon: registry.daemons.find((d) => d.status === 1),
    loading: registry.loading,
    refresh: vi.fn(),
  }),
}));
vi.mock("@/hooks/useOnboardingQueries", () => ({
  useCloudEligibility: () => ({
    eligible: false,
    isLoading: false,
    grantedSmallDaemonSecondsRemaining: 0,
    refetch: vi.fn(),
  }),
}));
vi.mock("@/hooks/useCloudBillingQueries", () => ({
  usePlans: () => ({ isLoading: false, data: { plans: [] } }),
}));
vi.mock("@/components/RedeemCouponForm", () => ({ RedeemCouponForm: () => null }));
vi.mock("@/components/Machines/PairMachinePanel", () => ({
  PairMachinePanel: () => <div data-testid="pair-panel" />,
}));
vi.mock("@/hooks/useBundledDaemonPending", () => ({ useBundledDaemonPending: () => false }));
vi.mock("@/lib/analytics", () => ({ trackEvent: vi.fn() }));
vi.mock("@/services/controlPlane/capabilities", () => ({
  capabilities: { cloudDaemons: true, managedCredits: true, gitConnections: true },
}));
vi.mock("@/services/controlPlane/reliantAI", () => ({
  RedeemedCouponKind: { COMPUTE_MINUTES: 1, WALLET_CREDIT: 2 },
}));

import { ComputeStep } from "../steps/ComputeStep";

const updatePlan = vi.fn(async () => {});
const onNext = vi.fn();

function step(plan: Partial<LaunchPlan> = {}) {
  return <ComputeStep plan={plan} updatePlan={updatePlan} onNext={onNext} onBack={vi.fn()} />;
}

function renderStep(plan: Partial<LaunchPlan> = {}) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } });
  return render(step(plan), {
    wrapper: ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    ),
  });
}

beforeEach(() => {
  vi.clearAllMocks();
  registry.daemons = [];
  registry.loading = false;
});

describe("ComputeStep with a usable machine on arrival", () => {
  it.each([
    ["on a first visit", {}],
    ["after a reload with a size already picked", { computePlanId: "plan_compute_m" }],
  ])("moves on by itself %s", async (_, plan) => {
    registry.loading = true;
    const view = renderStep(plan);
    expect(onNext).not.toHaveBeenCalled();

    registry.loading = false;
    registry.daemons = [{ status: DaemonStatus.ACTIVE }];
    view.rerender(step(plan));

    await waitFor(() => expect(onNext).toHaveBeenCalledTimes(1));
    expect(updatePlan).toHaveBeenCalledWith(
      expect.objectContaining({ compute: "local_daemon", computeAutoSkipped: true }),
    );
  });
});

describe("ComputeStep's wait for your own computer", () => {
  it("is the panel's where the desktop app leads", () => {
    setRuntimeConfig({ CLI_DEFAULTS_BAKED: "true" });
    renderStep();
    expect(screen.getByTestId("pair-panel")).toBeInTheDocument();
    expect(screen.queryByTestId("connect-wait")).toBeNull();
    expect(screen.getByRole("button", { name: /On your computer/ })).toHaveTextContent(
      /Needs the Reliant desktop app\./,
    );
  });

  it("is the step's where the command line is the way", () => {
    renderStep();
    expect(screen.getByTestId("connect-wait")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /On your computer/ })).toHaveTextContent(/desktop app or CLI/);
  });
});
