/**
 * The free sandbox trial on the machine step, against a fake BillingService:
 * what is shown, what the click claims, and what it records.
 */
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  BillingService,
  SandboxTrialState,
  SandboxTrialStatusSchema,
  SandboxTrialUnavailableReason,
  type SandboxTrialStatus,
} from "@/gen/controlplane/services/billing/v1/billing_pb";
import { setTransport } from "@/lib/connect";
import type { LaunchPlan } from "../types";

const capability = vi.hoisted(() => ({ billing: true }));
vi.mock("@/services/controlPlane/capabilities", () => ({
  capabilities: {
    cloudDaemons: true,
    managedCredits: true,
    gitConnections: true,
    get billing() {
      return capability.billing;
    },
  },
}));
vi.mock("@/hooks/useDaemonStatus", () => ({
  useDaemonStatus: () => ({ daemons: [], activeDaemon: undefined, loading: false, refresh: vi.fn() }),
}));
vi.mock("@/hooks/useOnboardingQueries", () => ({
  useCloudEligibility: () => ({ eligible: false, reason: null, isLoading: false, refetch: vi.fn() }),
}));
const refetchFacts = vi.fn();
vi.mock("../useOnboardingFacts", () => ({ useOnboardingFacts: () => ({ refetch: refetchFacts }) }));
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
          structuredLimits: { allowedDaemonSizes: ["m"], includedSmallDaemonHours: 17n },
        },
      ],
    },
  }),
}));
vi.mock("@/components/RedeemCouponForm", () => ({ RedeemCouponForm: () => <div /> }));
vi.mock("@/components/Machines/PairMachinePanel", () => ({
  PairMachinePanel: () => <div data-testid="self-hosted-connect" />,
}));
vi.mock("@/hooks/useBundledDaemonPending", () => ({ useBundledDaemonPending: () => false }));
vi.mock("@/lib/mobileRedirect", () => ({ isPhoneViewport: () => false }));
vi.mock("@/lib/analytics", () => ({ trackEvent: vi.fn() }));
vi.mock("@/services/controlPlane/reliantAI", () => ({
  RedeemedCouponKind: { COMPUTE_MINUTES: 1, WALLET_CREDIT: 2 },
}));

import { ComputeStep } from "../steps/ComputeStep";
import { TRIAL_STATUS_WAIT_MS } from "../useTrialChoice";

type StatusInit = Partial<Omit<SandboxTrialStatus, "$typeName">>;

const OFFER: StatusInit = {
  state: SandboxTrialState.AVAILABLE,
  offerMinutes: 600n,
  offerDays: 7,
  offerFilesKeptDays: 3,
  aiCreditCents: 300n,
};
const ACTIVE: StatusInit = {
  state: SandboxTrialState.ACTIVE,
  minutesRemaining: 570n,
  endsAt: timestampFromDate(new Date("2027-01-05T12:00:00Z")),
  filesDeletedAt: timestampFromDate(new Date("2027-01-08T12:00:00Z")),
  aiCreditCents: 300n,
};
const unavailable = (unavailableReason: SandboxTrialUnavailableReason): StatusInit => ({
  state: SandboxTrialState.UNAVAILABLE,
  unavailableReason,
});

const statusRpc = vi.fn<() => StatusInit | Promise<StatusInit>>();
const claimRpc = vi.fn<() => StatusInit>();
let restore: () => void;

function fakeServer() {
  return createRouterTransport(({ service }) => {
    service(BillingService, {
      getSandboxTrialStatus: async () => ({ status: create(SandboxTrialStatusSchema, await statusRpc()) }),
      claimSandboxTrial: () => ({ status: create(SandboxTrialStatusSchema, claimRpc()) }),
    });
  });
}

function renderStep(plan: Partial<LaunchPlan> = {}) {
  const updatePlan = vi.fn(async (_: Partial<LaunchPlan>) => {});
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const view = render(<ComputeStep plan={plan} updatePlan={updatePlan} onNext={vi.fn()} onBack={vi.fn()} />, {
    wrapper: ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    ),
  });
  return { updatePlan, ...view };
}

/** The step once the status has been answered. */
async function settled() {
  await screen.findByRole("heading", { name: "Choose your machine" });
  await waitFor(() => expect(statusRpc).toHaveBeenCalled());
}

const trialRow = () => screen.queryByTestId("compute-trial-option");
const start = async () => userEvent.click(await screen.findByRole("button", { name: "Start free trial" }));

beforeEach(() => {
  vi.clearAllMocks();
  capability.billing = true;
  statusRpc.mockReturnValue(OFFER);
  claimRpc.mockReturnValue(ACTIVE);
  refetchFacts.mockResolvedValue({ computeEligible: true, walletFunded: true, reliantBillingAvailable: true });
  restore = setTransport(fakeServer());
});
afterEach(() => {
  vi.useRealTimers();
  restore();
});

describe("no trial on offer: the step is what it was", () => {
  /** The step's markup on a build that never asks. */
  async function withoutTrialMarkup() {
    capability.billing = false;
    const { container, unmount } = renderStep();
    await screen.findByRole("heading", { name: "Choose your machine" });
    const html = container.innerHTML;
    unmount();
    capability.billing = true;
    return html;
  }

  it.each([
    ["the rpc is missing", () => { throw new ConnectError("unimplemented", Code.Unimplemented); }],
    ["the rpc fails", () => { throw new ConnectError("boom", Code.Internal); }],
    ["the trial is off", () => unavailable(SandboxTrialUnavailableReason.OFF)],
    ["the account has had a sandbox", () => unavailable(SandboxTrialUnavailableReason.HAS_COMPUTE)],
  ] as const)("when %s", async (_, answer) => {
    const before = await withoutTrialMarkup();
    statusRpc.mockImplementation(answer);
    const { container } = renderStep();
    await settled();

    await waitFor(() => expect(container.innerHTML).toBe(before));
    expect(trialRow()).toBeNull();
    expect(screen.getByRole("button", { name: /On your computer/ })).toHaveAttribute("aria-pressed", "true");
  });
});

describe("a slow answer", () => {
  it("holds the step briefly, then shows it and drops a late offer rather than shifting it", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let answer: (status: StatusInit) => void = () => {};
    statusRpc.mockReturnValue(new Promise<StatusInit>((resolve) => (answer = resolve)));
    renderStep();
    expect(screen.getByTestId("compute-step-loading")).toBeInTheDocument();

    await vi.advanceTimersByTimeAsync(TRIAL_STATUS_WAIT_MS);
    expect(screen.getByRole("heading", { name: "Choose your machine" })).toBeInTheDocument();
    answer(OFFER);
    await vi.advanceTimersByTimeAsync(100);

    expect(trialRow()).toBeNull();
  });
});

describe("a reason worth telling", () => {
  it.each([
    [SandboxTrialUnavailableReason.ALREADY_USED, /already used your free sandbox.*desktop app, which is free/],
    [SandboxTrialUnavailableReason.EMAIL_UNVERIFIED, /verified email.*Check again/],
    [SandboxTrialUnavailableReason.ALL_IN_USE, /all free sandboxes are in use.*try again later/i],
    [SandboxTrialUnavailableReason.DAILY_LIMIT, /no more free sandboxes today.*tomorrow/i],
  ])("reason %s is said once, with a next step", async (reason, copy) => {
    statusRpc.mockReturnValue(unavailable(reason));
    renderStep();

    expect(await screen.findByTestId("compute-trial-note")).toHaveTextContent(copy);
    expect(trialRow()).toBeNull();
  });
});

describe("the offer", () => {
  it("leads, states the server's terms, and claims nothing on its own", async () => {
    statusRpc.mockReturnValue({ ...OFFER, offerMinutes: 240n, offerDays: 5, offerFilesKeptDays: 2 });
    renderStep();

    const row = await screen.findByTestId("compute-trial-option");
    expect(row).toHaveAttribute("aria-pressed", "true");
    expect(row).toHaveTextContent("4 hours on one M sandbox, to use within 5 days");
    expect(row).toHaveTextContent("Files are kept about 2 days");
    expect(row).toHaveTextContent("Includes $3 of AI credit");
    expect(screen.getByRole("group").firstElementChild).toBe(row);
    expect(screen.queryByTestId("self-hosted-connect")).toBeNull();
    expect(claimRpc).not.toHaveBeenCalled();
  });

  it("promises no credit when there is none", async () => {
    statusRpc.mockReturnValue({ ...OFFER, aiCreditCents: 0n });
    renderStep();

    const row = await screen.findByTestId("compute-trial-option");
    expect(row).toHaveTextContent("No AI credit is included right now");
    expect(row).not.toHaveTextContent("$");
  });

  it("can be passed over for your own computer", async () => {
    renderStep();
    await screen.findByTestId("compute-trial-option");

    await userEvent.click(screen.getByRole("button", { name: /On your computer/ }));

    expect(screen.getByTestId("self-hosted-connect")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Start free trial" })).toBeNull();
  });
});

describe("the claim", () => {
  it("with credit: goes to Reliant's models with nothing owed", async () => {
    const { updatePlan } = renderStep();
    await start();

    await waitFor(() => expect(updatePlan).toHaveBeenCalled());
    expect(claimRpc).toHaveBeenCalledTimes(1);
    expect(refetchFacts).toHaveBeenCalled();
    expect(updatePlan.mock.calls[0][0]).toMatchObject({
      compute: "cloud_free_trial",
      intent: "chat",
      modelProvider: "reliant_credits",
      computeSettled: true,
      creditSettled: true,
    });
  });

  it("without credit: leaves the model for the person to choose", async () => {
    claimRpc.mockReturnValue({ ...ACTIVE, aiCreditCents: 0n });
    const { updatePlan } = renderStep();
    await start();

    await waitFor(() => expect(updatePlan).toHaveBeenCalled());
    const recorded = updatePlan.mock.calls[0][0];
    expect(recorded).toMatchObject({ compute: "cloud_free_trial", computeSettled: true });
    expect(recorded.modelProvider).toBeUndefined();
    expect(recorded.creditSettled).toBeUndefined();
  });

  it.each([
    ["sandbox_trial_already_used", /already used your free sandbox/, false],
    ["sandbox_trial_has_compute", /accounts that haven.t had a sandbox before/, false],
    ["email_unverified", /verified email/, false],
    ["sandbox_trial_off", /isn't available right now/, false],
    ["sandbox_trial_all_in_use", /all free sandboxes are in use/i, true],
    ["sandbox_trial_daily_limit", /no more free sandboxes today/i, true],
  ])("refused with %s: says why and stays on the step", async (reason, copy, rowStays) => {
    claimRpc.mockImplementation(() => {
      throw new ConnectError("refused", Code.FailedPrecondition, { "x-forge-error-reason": reason });
    });
    const { updatePlan } = renderStep();
    await start();

    expect(await screen.findByTestId("compute-trial-note")).toHaveTextContent(copy);
    expect(screen.getByRole("heading", { name: "Choose your machine" })).toBeInTheDocument();
    expect(updatePlan).not.toHaveBeenCalled();
    await waitFor(() => expect(trialRow() !== null).toBe(rowStays));
  });

  it("failing for no known reason says so and can be tried again", async () => {
    claimRpc.mockImplementationOnce(() => {
      throw new ConnectError("boom", Code.Internal);
    });
    const { updatePlan } = renderStep();
    await start();

    expect(await screen.findByRole("alert")).toHaveTextContent("couldn't start your trial");
    await start();
    await waitFor(() => expect(updatePlan).toHaveBeenCalled());
  });
});

describe("a live trial", () => {
  it("shows hours left and both dates, and continues without a new offer", async () => {
    statusRpc.mockReturnValue(ACTIVE);
    renderStep();

    const row = await screen.findByTestId("compute-trial-option");
    expect(row).toHaveTextContent("9.5 hours left");
    expect(row).toHaveTextContent(/Ends Jan 5/);
    expect(row).toHaveTextContent(/around Jan 8, or sooner if your hours run out first/);
    expect(screen.getByRole("button", { name: "Continue with your trial" })).toBeInTheDocument();
  });
});
