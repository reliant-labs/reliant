/**
 * The checkout step's header when a sandbox cannot be bought.
 *
 * It said "Confirm and pay — Here's everything you picked. One card covers
 * both." above "Sandboxes can be bought once your organization is verified."
 * (or "We couldn't load machine pricing", or a paused sale), with nothing on
 * the page to pay for. The notices below now report themselves
 * (sandboxSaleAvailability), and the header stops promising a payment.
 */
import { render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { LaunchPlan } from "../types";

// OnboardingCheckout and MachineSaleConsent are real: the notices that report
// themselves live inside them. Only the org list and the readiness read are fed.

vi.mock("../useCommitLaunchPlan", () => ({
  useCommitLaunchPlan: () => ({
    commit: null,
    running: false,
    runCommit: vi.fn(),
    retry: vi.fn(),
  }),
}));

vi.mock("../commitLaunchPlan", () => ({
  ensureCommitKey: vi.fn(async () => "commit-key-1"),
}));

vi.mock("../useOnboardingFacts", () => ({
  useOnboardingFacts: () => ({
    computeEligible: false,
    walletFunded: false,
    reliantBillingAvailable: true,
    loading: false,
    refetch: vi.fn(async () => ({
      computeEligible: false,
      walletFunded: false,
      reliantBillingAvailable: true,
    })),
  }),
}));

const PLAN_M = { id: "plan_compute_m", name: "M", displayOrder: 1, priceCents: 2000n, structuredLimits: { allowedDaemonSizes: ["m"] } };
const m = vi.hoisted(() => ({
  org: null as { id: string; role: string } | null,
  readiness: { data: undefined as unknown, error: null as unknown, isPending: false, refetch: vi.fn() },
}));
vi.mock("@/hooks/useOrgs", () => ({
  useActiveOrg: () => ({ active: m.org, isLoading: false, error: null, refetch: vi.fn() }),
}));
vi.mock("@/hooks/controlplane/billing-service-hooks_gen", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/controlplane/billing-service-hooks_gen")>()),
  useGetMachinePricingReadiness: () => m.readiness,
}));

vi.mock("@/hooks/useCloudBillingQueries", () => ({
  usePlans: () => ({ data: { plans: [PLAN_M] }, isLoading: false }),
  useCreateComputeSubscriptionIntent: () => ({ mutateAsync: vi.fn() }),
  useCreateWalletTopupPaymentIntent: () => ({ mutateAsync: vi.fn() }),
  useWalletTopupQuote: () => ({ data: undefined, isLoading: false }),
  isCheckoutIdentityRequired: () => false,
}));

vi.mock("@/components/RedeemCouponForm", () => ({
  RedeemCouponForm: () => <div data-testid="redeem-coupon" />,
}));

vi.mock("@/lib/analytics", () => ({ trackEvent: vi.fn() }));

import { CheckoutStep } from "../steps/CheckoutStep";

const TERMS = { activationReady: true, activationState: "ready_for_explicit_signup_checkout", holdReasons: [], pricingVersion: "v", termsSha256: "h", routeId: "r", size: "m", monthlyPriceCents: 2000n, includedOwnSizeHours: 160n, includedDiskGib: 60n, exactHourlyRateCents: "49/1", exactCostWeight: "1/1" };

function renderStep(plan: Partial<LaunchPlan>) {
  return render(<CheckoutStep plan={plan as LaunchPlan} updatePlan={vi.fn()} onNext={vi.fn()} onBack={vi.fn()} />);
}

const BOTH: Partial<LaunchPlan> = { compute: "cloud_paid", computePlanId: "plan_compute_m", modelProvider: "reliant_credits", aiCreditCents: 1000 };

beforeEach(() => {
  vi.clearAllMocks();
  m.org = { id: "org-1", role: "owner" };
  m.readiness = { data: TERMS, error: null, isPending: false, refetch: vi.fn() };
});

describe("CheckoutStep header when a sandbox can't be bought", () => {
  it("does not say Confirm and pay above 'once your organization is verified'", () => {
    m.org = null;
    renderStep(BOTH);
    expect(screen.getByText("Sandboxes can be bought once your organization is verified.")).toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 2 })).toHaveTextContent("Choose how to continue");
    expect(screen.queryByText(/Confirm and pay/)).toBeNull();
    expect(screen.queryByText(/One card covers both/)).toBeNull();
    expect(screen.getByText("A Reliant Cloud sandbox can't be bought right now.")).toBeInTheDocument();
  });

  it("does the same when pricing could not be loaded", () => {
    m.readiness = { data: undefined, error: new Error("unavailable"), isPending: false, refetch: vi.fn() };
    renderStep({ compute: "cloud_paid", computePlanId: "plan_compute_m", modelProvider: "anthropic" });
    expect(screen.getByRole("alert")).toHaveTextContent(/couldn't load machine pricing/);
    expect(screen.getByRole("heading", { level: 2 })).toHaveTextContent("Choose how to continue");
  });

  it("does the same for a paused sale", () => {
    m.readiness = { data: { ...TERMS, activationReady: false, holdReasons: ["machine route x has not been commissioned"] }, error: null, isPending: false, refetch: vi.fn() };
    renderStep(BOTH);
    expect(screen.getByText(/Machine checkout is paused/)).toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 2 })).toHaveTextContent("Choose how to continue");
  });

  it("keeps Confirm and pay while the sandbox can be bought", () => {
    renderStep(BOTH);
    expect(screen.getByRole("button", { name: "Continue" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 2 })).toHaveTextContent("Confirm and pay");
    expect(screen.getByText("Here's everything you picked. One card covers both.")).toBeInTheDocument();
  });

  it("goes back to Confirm and pay once a retry makes it buyable", () => {
    m.readiness = { data: undefined, error: new Error("unavailable"), isPending: false, refetch: vi.fn() };
    const view = renderStep(BOTH);
    expect(screen.getByRole("heading", { level: 2 })).toHaveTextContent("Choose how to continue");
    m.readiness = { data: TERMS, error: null, isPending: false, refetch: vi.fn() };
    view.rerender(<CheckoutStep plan={BOTH as LaunchPlan} updatePlan={vi.fn()} onNext={vi.fn()} onBack={vi.fn()} />);
    expect(screen.getByRole("heading", { level: 2 })).toHaveTextContent("Confirm and pay");
  });
});
