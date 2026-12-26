/**
 * The step asks one thing first: your computer or the cloud. The sandbox sizes
 * appear under "In the cloud" once it is the answer, so with your own computer
 * chosen the connect instructions sit right under the two rows.
 */
import { fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";

import type { LaunchPlan } from "../types";

vi.mock("@/hooks/useDaemonStatus", () => ({
  useDaemonStatus: () => ({
    daemons: [],
    activeDaemon: undefined,
    loading: false,
    refresh: vi.fn(),
  }),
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
  usePlans: () => ({
    isLoading: false,
    data: {
      plans: [
        {
          id: "plan_compute_m",
          name: "M",
          displayOrder: 1,
          priceCents: 2000n,
          structuredLimits: {
            allowedDaemonSizes: ["m"],
            includedSmallDaemonHours: 17n,
          },
        },
      ],
    },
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
vi.mock("@/lib/analytics", () => ({ trackEvent: vi.fn() }));
vi.mock("@/services/controlPlane/capabilities", () => ({
  capabilities: { cloudDaemons: true, managedCredits: true, gitConnections: true },
}));
vi.mock("@/services/controlPlane/reliantAI", () => ({
  RedeemedCouponKind: { COMPUTE_MINUTES: 1, WALLET_CREDIT: 2 },
}));

import { ComputeStep } from "../steps/ComputeStep";

function renderStep(updatePlan = vi.fn(async () => {})) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  });
  render(
    <ComputeStep
      plan={{ compute: "cloud_paid" } as Partial<LaunchPlan>}
      updatePlan={updatePlan}
      onNext={vi.fn()}
      onBack={vi.fn()}
    />,
    {
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      ),
    },
  );
  return updatePlan;
}

beforeEach(() => vi.clearAllMocks());

describe("ComputeStep — sizes come after choosing the cloud", () => {
  const cloud = () => screen.getByTestId("compute-cloud-toggle");

  it("shows the sizes under the chosen cloud answer", () => {
    renderStep();
    expect(cloud()).toHaveAttribute("aria-pressed", "true");
    expect(cloud()).toHaveAttribute("aria-controls", "compute-cloud-options");
    expect(screen.getByText("M")).toBeVisible();
  });

  it("keeps both answers and drops the sizes when your computer is chosen", () => {
    renderStep();
    fireEvent.click(screen.getByRole("button", { name: /On your computer/ }));

    expect(cloud()).toHaveAttribute("aria-pressed", "false");
    expect(cloud()).toHaveTextContent("In the cloud");
    expect(cloud()).toHaveTextContent("from $20/mo");
    expect(screen.queryByText("M")).toBeNull();
    expect(screen.getByTestId("self-hosted-connect")).toBeVisible();

    fireEvent.click(cloud());
    expect(cloud()).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByText("M")).toBeVisible();
    expect(screen.queryByTestId("self-hosted-connect")).toBeNull();
  });

  it("records the size picked", () => {
    const updatePlan = renderStep();
    fireEvent.click(screen.getByText("M"));
    expect(updatePlan).toHaveBeenCalledWith({ computePlanId: "plan_compute_m" });
  });
});
