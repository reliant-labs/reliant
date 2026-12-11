/**
 * The compute step's waits on a machine are no longer silent.
 *
 *  - Desktop: the app's own machine has not registered yet (the "Getting your
 *    machine ready…" state).
 *  - Own computer: "Use your own computer" is chosen and the machine has not
 *    connected ("Waiting for your computer to connect…").
 *
 * Both show a counter from the first second and, past ~30s, a retry that asks
 * the registry again plus a way forward. One user waited 4m36s on a bare
 * spinner before giving up.
 */
import { act, fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";

import type { LaunchPlan } from "../types";
import { CONNECT_WAIT_PERSON_MS, CONNECT_WAIT_SLOW_MS } from "../ConnectWait";

const mocks = vi.hoisted(() => ({
  refresh: vi.fn(),
  bundledPending: false,
  loading: false,
}));

vi.mock("@/hooks/useDaemonStatus", () => ({
  useDaemonStatus: () => ({
    daemons: [],
    activeDaemon: undefined,
    loading: mocks.loading,
    unreachable: false,
    refresh: mocks.refresh,
  }),
}));
vi.mock("@/hooks/useBundledDaemonPending", () => ({
  useBundledDaemonPending: () => mocks.bundledPending,
}));
vi.mock("@/hooks/useOnboardingQueries", () => ({
  useCloudEligibility: () => ({
    eligible: false,
    reason: null,
    isLoading: false,
    grantedSmallDaemonSecondsRemaining: 0,
    refetch: vi.fn(),
  }),
  computeIneligibleCopy: () => "",
}));
vi.mock("@/hooks/useCloudBillingQueries", () => ({
  usePlans: () => ({ isLoading: false, data: { plans: [] } }),
}));
vi.mock("@/components/RedeemCouponForm", () => ({ RedeemCouponForm: () => null }));
vi.mock("@/components/Machines/PairMachinePanel", () => ({
  // Approving here is what the real panel reports through onApproved.
  PairMachinePanel: ({ onApproved }: { onApproved?: (m: { hostname: string }) => void }) => (
    <div data-testid="pair-panel">
      <button type="button" onClick={() => onApproved?.({ hostname: "build-box.local" })}>
        approve-in-panel
      </button>
    </div>
  ),
}));
vi.mock("@/lib/analytics", () => ({ trackEvent: vi.fn() }));
vi.mock("@/services/controlPlane/capabilities", () => ({
  capabilities: { cloudDaemons: true, managedCredits: true, gitConnections: true },
}));
vi.mock("@/services/controlPlane/reliantAI", () => ({
  RedeemedCouponKind: { COMPUTE_MINUTES: 1, WALLET_CREDIT: 2 },
}));

import { ComputeStep } from "../steps/ComputeStep";
import { StepFooterOutlet, StepFooterProvider } from "../StepFooter";

function renderStep(plan: Partial<LaunchPlan> = {}) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } });
  return render(
    <StepFooterProvider>
      <ComputeStep plan={plan} updatePlan={vi.fn()} onNext={vi.fn()} onBack={vi.fn()} />
      <StepFooterOutlet />
    </StepFooterProvider>,
    { wrapper: ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider> },
  );
}

const tick = async (ms: number) => {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
};

beforeEach(() => {
  vi.useFakeTimers();
  vi.clearAllMocks();
  mocks.bundledPending = false;
  mocks.loading = false;
});
afterEach(() => vi.useRealTimers());

describe("ComputeStep — waiting for the desktop app's machine", () => {
  beforeEach(() => {
    mocks.bundledPending = true;
  });

  it("shows progress, not a bare spinner", async () => {
    renderStep();
    expect(screen.getByTestId("compute-step-loading")).toBeInTheDocument();
    await tick(4_000);
    expect(screen.getByTestId("connect-wait-elapsed")).toHaveTextContent("4s");
  });

  it("after ~30s offers retry, which asks the registry again", async () => {
    renderStep();
    await tick(CONNECT_WAIT_SLOW_MS);

    fireEvent.click(screen.getByRole("button", { name: /retry/i }));
    expect(mocks.refresh).toHaveBeenCalledTimes(1);
  });

  it("'Choose a machine myself' gets the user out of the wait and onto the choice", async () => {
    renderStep();
    await tick(CONNECT_WAIT_SLOW_MS);

    fireEvent.click(screen.getByRole("button", { name: /choose a sandbox myself/i }));

    expect(screen.queryByTestId("compute-step-loading")).toBeNull();
    expect(screen.getByRole("button", { name: /your own computer/i })).toBeInTheDocument();
  });
});

describe("ComputeStep — 'your own computer' chosen, machine not connected yet", () => {
  it("shows a counter next to the pairing panel and, once the person has had time, a retry", async () => {
    renderStep({ compute: "local_daemon" });
    expect(screen.getByTestId("pair-panel")).toBeInTheDocument();
    expect(screen.getByText(/looking for your computer/i)).toBeInTheDocument();
    expect(screen.queryByTestId("connect-wait-slow")).toBeNull();

    await tick(CONNECT_WAIT_PERSON_MS);
    expect(screen.getByTestId("connect-wait-slow")).toHaveTextContent(/run the command above/i);
    fireEvent.click(screen.getByRole("button", { name: /retry/i }));
    expect(mocks.refresh).toHaveBeenCalledTimes(1);
  });

  // 2026-12-04: "taking longer than usual" fired at 30s while the person was
  // still installing and typing the code — the clock had started when the
  // step opened, not when there was anything to wait for.
  it("does not call the wait slow while the person is still doing the steps", async () => {
    renderStep({ compute: "local_daemon" });
    await tick(CONNECT_WAIT_SLOW_MS * 2);
    expect(screen.queryByTestId("connect-wait-slow")).toBeNull();
    expect(screen.queryByText(/taking longer than usual/i)).toBeNull();
  });

  it("restarts the clock when a machine is approved, and names it", async () => {
    renderStep({ compute: "local_daemon" });
    await tick(90_000);
    fireEvent.click(screen.getByRole("button", { name: "approve-in-panel" }));

    expect(screen.getByText(/waiting for build-box\.local to connect/i)).toBeInTheDocument();
    expect(screen.getByTestId("connect-wait-elapsed")).toHaveTextContent("0s");
    await tick(CONNECT_WAIT_SLOW_MS - 1_000);
    expect(screen.queryByTestId("connect-wait-slow")).toBeNull();

    await tick(1_000);
    expect(screen.getByTestId("connect-wait-slow")).toHaveTextContent(
      "build-box.local was approved but has not connected yet.",
    );
  });
});
