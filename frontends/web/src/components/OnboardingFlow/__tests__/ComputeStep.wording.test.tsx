/**
 * The machine step follows the naming rule (2026-11-27): a "machine" is any
 * host, the user's own computer included, and a "sandbox" is a box Reliant
 * hosts. The step used to ask "Choose your agent sandbox" and list "Your own
 * computer" as one, while the progress bar, the provisioning list and the
 * waits all said machine. Sandbox now appears only on the hosted rows.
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
  capabilities: { cloudDaemons: true, managedCredits: true, gitConnections: true },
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


/** The innermost elements whose own text says "sandbox". */
const sandboxMentions = () =>
  [...document.body.querySelectorAll("*")]
    .filter((el) => /sandbox/i.test(el.textContent ?? "") && ![...el.children].some((c) => /sandbox/i.test(c.textContent ?? "")))
    .map((el) => (el.textContent ?? "").replace(/\s+/g, " ").trim());

beforeEach(() => {
  vi.clearAllMocks();
  mockIsPhone.mockReturnValue(false);
  mockEligible.mockReturnValue(false);
  mockPlans.mockReturnValue([PLAN_M]);
  mockDaemons.mockReturnValue(NO_DAEMON);
});

describe("ComputeStep wording", () => {
  it("asks which machine, and says sandbox only about the hosted rows", () => {
    renderStep();
    expect(screen.getByRole("heading", { name: "Choose your machine" })).toBeInTheDocument();
    expect(screen.getByText(/You can add more machines later/)).toBeInTheDocument();
    expect(screen.getByRole("group", { name: "Choose your machine" })).toBeInTheDocument();
    // The free row is the user's own computer, never a sandbox.
    expect(screen.getByRole("button", { name: /On your computer/ })).not.toHaveTextContent(/sandbox/i);
    expect(sandboxMentions()).toEqual([expect.stringMatching(/^A Reliant Cloud sandbox:/)]);
  });

  it("says machine for a connected own computer", () => {
    mockDaemons.mockReturnValue({ ...NO_DAEMON, activeDaemon: { daemonId: "d1" } });
    renderStep({ compute: "local_daemon" });
    expect(screen.getByText("Your machine is connected")).toBeInTheDocument();
  });

  it("keeps sandbox on the hosted choice itself", () => {
    mockPlans.mockReturnValue([]);
    renderStep({ compute: "cloud_paid" });
    expect(screen.getByRole("button", { name: "Continue with a Reliant sandbox" })).toBeInTheDocument();
  });
});
