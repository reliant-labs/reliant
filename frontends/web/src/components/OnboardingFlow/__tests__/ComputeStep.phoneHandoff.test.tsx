/**
 * A phone always gets the laptop handoff, whether or not this build sells
 * Reliant Cloud sandboxes.
 *
 * `onPhone` was `capabilities.cloudDaemons && isPhoneViewport()`, a leftover
 * from when a phone hid the free row and needed hosted machines to show
 * anything. On a build without them a phone got the pairing panel, with its
 * "Download for Linux x86_64" button: nothing a phone can run. The hosted
 * option still appears beside the handoff only where the build has it
 * (ComputeStep.freeFirst covers that side).
 */
import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";

import type { LaunchPlan } from "../types";

const NO_DAEMON = { daemons: [], activeDaemon: undefined, loading: false, refresh: vi.fn() };
const mockDaemons = vi.fn((): Record<string, unknown> => NO_DAEMON);
vi.mock("@/hooks/useDaemonStatus", () => ({
  useDaemonStatus: () => mockDaemons(),
}));
const mockEligible = vi.fn(() => false);
vi.mock("@/hooks/useOnboardingQueries", () => ({
  useCloudEligibility: () => ({
    eligible: mockEligible(),
    reason: null,
    isLoading: false,
    grantedSmallDaemonSecondsRemaining: 0,
    refetch: vi.fn(),
  }),
  computeIneligibleCopy: () => "",
}));
const PLAN_M = {
  id: "plan_compute_m",
  name: "M",
  displayOrder: 1,
  priceCents: 2000n,
  structuredLimits: {
    allowedDaemonSizes: ["m"],
    includedSmallDaemonHours: 17n,
  },
};
const mockPlans = vi.fn((): unknown[] => [PLAN_M]);
vi.mock("@/hooks/useCloudBillingQueries", () => ({
  usePlans: () => ({
    isLoading: false,
    data: { plans: mockPlans() },
  }),
}));
vi.mock("@/components/RedeemCouponForm", () => ({
  RedeemCouponForm: () => <div data-testid="redeem-coupon" />,
}));
vi.mock("@/components/Machines/PairMachinePanel", () => ({
  PairMachinePanel: () => <div data-testid="self-hosted-connect" />,
}));
vi.mock("@/hooks/useBundledDaemonPending", () => ({
  useBundledDaemonPending: () => false,
}));
const mockIsPhone = vi.fn(() => false);
vi.mock("@/lib/mobileRedirect", () => ({ isPhoneViewport: () => mockIsPhone() }));
vi.mock("@/lib/analytics", () => ({ trackEvent: vi.fn() }));
vi.mock("@/services/controlPlane/capabilities", () => ({
  capabilities: { cloudDaemons: false, managedCredits: true, gitConnections: true },
}));
vi.mock("@/services/controlPlane/reliantAI", () => ({
  RedeemedCouponKind: { COMPUTE_MINUTES: 1, WALLET_CREDIT: 2 },
}));

import { ComputeStep } from "../steps/ComputeStep";

function renderStep(plan: Partial<LaunchPlan> = {}, updatePlan = vi.fn(async () => {})) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  });
  render(
    <ComputeStep plan={plan} updatePlan={updatePlan} onNext={vi.fn()} onBack={vi.fn()} />,
    {
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      ),
    },
  );
  return updatePlan;
}


beforeEach(() => {
  vi.clearAllMocks();
  mockEligible.mockReturnValue(false);
  mockPlans.mockReturnValue([PLAN_M]);
  mockDaemons.mockReturnValue(NO_DAEMON);
});

describe("ComputeStep on a phone, on a build without hosted sandboxes", () => {
  beforeEach(() => mockIsPhone.mockReturnValue(true));

  it("offers the laptop handoff, never the pairing panel or a download", () => {
    renderStep();
    expect(screen.getByTestId("compute-step-phone-local")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Continue on your computer: copy link/ })).toBeInTheDocument();
    expect(screen.queryByTestId("self-hosted-connect")).toBeNull();
    expect(screen.queryByText(/Download for/)).toBeNull();
    // "Nothing to install" is the cloud answer's own words, so match a button that installs.
    expect(screen.queryByRole("button", { name: /download|install reliant/i })).toBeNull();
  });

  it("waits for the laptop with phone words", () => {
    renderStep();
    expect(screen.getByRole("button", { name: /Waiting for your computer to connect/ })).toBeDisabled();
    expect(screen.getByText(/looking for your computer/i)).toBeInTheDocument();
  });

  it("shows no hosted option, since this build has none", () => {
    renderStep();
    expect(screen.queryByTestId("compute-cloud-toggle")).toBeNull();
    expect(screen.queryByText(/Reliant Cloud sandboxes/)).toBeNull();
  });
});

describe("ComputeStep on a computer, on a build without hosted sandboxes", () => {
  beforeEach(() => mockIsPhone.mockReturnValue(false));

  it("still pairs the computer it is on", () => {
    renderStep();
    expect(screen.getByTestId("self-hosted-connect")).toBeInTheDocument();
    expect(screen.queryByTestId("compute-step-phone-local")).toBeNull();
  });
});
