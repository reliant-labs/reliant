/**
 * Our own top-up page.
 *
 * ── What is under test, and what deliberately is not ──────────────────
 *
 * Not Stripe. `@stripe/react-stripe-js` is stubbed: `<PaymentElement>` renders
 * cross-origin iframes that jsdom cannot mount, and asserting on Stripe's own
 * fields would be testing their product. What IS pinned is the contract
 * between this page and Stripe — what we do with each `confirmPayment`
 * outcome — because that is where a user ends up believing they paid when they
 * did not.
 *
 * The rule these tests exist to defend: `confirmPayment` returning `succeeded`
 * is a PRESENTATION signal. Entitlement comes from the webhook, so success is
 * claimed only after `confirmSettlement` — a read of the SERVER — agrees.
 */
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

// ── Mocks ────────────────────────────────────────────────────────────────

const mockConfirmPayment = vi.fn();

vi.mock("@stripe/react-stripe-js", () => ({
  // Renders children directly: the provider's only job here is supplying the
  // stripe/elements objects, which the two hooks below stub.
  Elements: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  PaymentElement: () => <div data-testid="payment-element" />,
  useStripe: () => ({ confirmPayment: mockConfirmPayment }),
  useElements: () => ({}),
}));

vi.mock("../stripe", () => ({
  getStripe: () => Promise.resolve({}),
  isStripeConfigured: () => true,
}));

const mockIntentState = {
  current: {
    status: "ready" as const,
    clientSecret: "pi_test_secret",
    topupId: "topup-1",
  },
};
vi.mock("../useWalletTopupIntent", () => ({
  useWalletTopupIntent: () => mockIntentState.current,
}));

/**
 * The fee quote, stubbed as a plain value.
 *
 * The real hook is a react-query call, and this suite mounts the component
 * without a QueryClientProvider — so it is mocked here for the same reason
 * `useWalletTopupIntent` above is. The quote's own arithmetic belongs to the
 * server and is pinned in control-plane's service_fee_test.go; the fee's
 * DISPLAY is pinned in the "total up front" tests below.
 *
 * `mockQuote.current` lets a test hand the page a quote that is NOT 5% of the
 * credit, which is the only way to prove the page renders the server's numbers
 * rather than recomputing ones that happen to match.
 */
type QuoteStub = {
  creditCents: bigint;
  feeCents: bigint;
  totalCents: bigint;
  feePercent: bigint;
};
const mockQuote: { current: ((creditCents: number) => QuoteStub) | null } = {
  current: null,
};
function fivePercentQuote(creditCents: number): QuoteStub {
  return {
    creditCents: BigInt(creditCents),
    feeCents: BigInt(Math.floor((creditCents * 5) / 100)),
    totalCents: BigInt(creditCents + Math.floor((creditCents * 5) / 100)),
    feePercent: 5n,
  };
}
vi.mock("@/hooks/useCloudBillingQueries", () => ({
  useWalletTopupQuote: (creditCents: number) => ({
    data: (mockQuote.current ?? fivePercentQuote)(creditCents),
    isLoading: false,
  }),
}));

vi.mock("@/components/RedeemCouponForm", () => ({
  RedeemCouponForm: ({
    onRedeemed,
  }: {
    onRedeemed?: (r: unknown) => void;
  }) => (
    <button
      type="button"
      data-testid="redeem"
      onClick={() => onRedeemed?.({ kind: 1, amountCents: 2000 })}
    >
      redeem
    </button>
  ),
}));

const mockProvisionManagedKey = vi.fn(async () => ({ synced: true }));
vi.mock("@/services/controlPlane/onboarding", () => ({
  onboardingService: { provisionManagedKey: () => mockProvisionManagedKey() },
}));

const mockEmit = vi.fn();
vi.mock("@/lib/events", () => ({
  getEventBus: () => ({ emit: mockEmit }),
}));

const mockToastWarning = vi.fn();
vi.mock("sonner", () => ({
  toast: { warning: (message: string) => mockToastWarning(message) },
}));

import { WalletTopupCheckout } from "../WalletTopupCheckout";

// ── Harness ──────────────────────────────────────────────────────────────

function renderPage(overrides: {
  confirmSettlement?: () => Promise<boolean>;
  onDone?: () => void;
} = {}) {
  const onDone = overrides.onDone ?? vi.fn();
  const confirmSettlement =
    overrides.confirmSettlement ?? vi.fn(async () => true);
  render(
    // The amount is the CALLER's now. This component no longer owns a picker —
    // every surface that mounts it already has one, and rendering a second was
    // asking the user to choose the same number twice.
    <WalletTopupCheckout
      amountCents={2500}
      confirmSettlement={confirmSettlement}
      onDone={onDone}
    />,
  );
  return { onDone, confirmSettlement };
}

beforeEach(() => {
  vi.clearAllMocks();
  mockQuote.current = null;
  mockIntentState.current = {
    status: "ready",
    clientSecret: "pi_test_secret",
    topupId: "topup-1",
  };
});

// ── Tests ────────────────────────────────────────────────────────────────

describe("WalletTopupCheckout — the page is ours", () => {
  it("confirms the caller's amount and names the charge, without a second picker", () => {
    renderPage();
    // Our controls, around Stripe's card fields.
    //
    // The headline states the CREDIT ($25.00 — what lands in the balance) and
    // the total; the button names the CHARGE ($26.25 — credit plus the service
    // fee), because it is the last number read before paying and the one that
    // reaches the card statement.
    expect(screen.getByTestId("topup-total-headline")).toHaveTextContent(
      /^Add \$25\.00 of credit/,
    );
    expect(
      screen.getByRole("button", { name: /^Pay \$26\.25$/ }),
    ).toBeInTheDocument();
    expect(screen.getByTestId("payment-element")).toBeInTheDocument();
  });

  /**
   * The "double setup issue", made falsifiable.
   *
   * The caller has ALREADY asked how much credit to buy — the credit band's
   * preset row on the billing page, the amount picker on onboarding's model
   * step — so a grid of the same four amounts here asked the user to decide
   * the same thing twice, the second time in a bigger control.
   *
   * Asserting on the buttons rather than the heading is what makes this a test
   * of the picker's absence: reinstating it under a different heading would be
   * the same defect, and a heading assertion would pass.
   */
  it("renders no amount picker of its own", () => {
    renderPage();
    for (const amount of ["$10.00", "$25.00", "$50.00", "$100.00"]) {
      expect(
        screen.queryByRole("button", { name: new RegExp(`^\\${amount}$`) }),
      ).toBeNull();
    }
  });

  it("puts coupon redemption on the page as a way to pay, not behind a link", () => {
    renderPage();
    // Visible without disclosure: for many early users a code IS the payment,
    // and Stripe's own promo field cannot redeem our grants at all.
    expect(screen.getByTestId("redeem")).toBeVisible();
  });

  it("shows a covered leg rather than hiding it, so a coupon's value stays visible", () => {
    render(
      <WalletTopupCheckout
        amountCents={2500}
        confirmSettlement={vi.fn(async () => false)}
        onDone={vi.fn()}
        legs={[
          {
            label: "Cloud machine",
            detail: "A Reliant Cloud machine.",
            covered: true,
            coveredBy: "coupon applied",
          },
          {
            label: "AI credit",
            detail: "Pays for Reliant's models.",
            covered: false,
          },
        ]}
      />,
    );
    expect(screen.getByText("Cloud machine")).toBeInTheDocument();
    expect(screen.getByText("coupon applied")).toBeInTheDocument();
    expect(screen.getByText("AI credit")).toBeInTheDocument();
  });
});

describe("WalletTopupCheckout — the total, including the service fee, is shown before payment", () => {
  it("leads with the total and names the fee as a service fee", () => {
    renderPage();
    // Before anything is clicked: no payment has been attempted, and the user
    // can already read what their card will be charged and why.
    expect(mockConfirmPayment).not.toHaveBeenCalled();
    expect(screen.getByTestId("topup-total-headline")).toHaveTextContent(
      "Add $25.00 of credit — $26.25 total (includes 5% service fee)",
    );

    const breakdown = screen.getByTestId("topup-cost-breakdown");
    expect(breakdown).toHaveTextContent("Service fee (5%)");
    expect(breakdown).toHaveTextContent("$1.25");
    expect(screen.getByTestId("topup-total-charged")).toHaveTextContent("$26.25");
    // A service fee, not a card surcharge: nothing on the page frames it as
    // payment processing.
    expect(breakdown).not.toHaveTextContent(/processing/i);
    expect(screen.getByTestId("topup-total-headline")).not.toHaveTextContent(/processing/i);
  });

  it("shows the server's total and rate, never ones it computed itself", () => {
    // 40% on $25.00 is a quote no client-side 5% could produce.
    mockQuote.current = (credit) => ({
      creditCents: BigInt(credit),
      feeCents: 999n,
      totalCents: BigInt(credit) + 999n,
      feePercent: 40n,
    });
    renderPage();
    expect(screen.getByTestId("topup-total-headline")).toHaveTextContent(
      "Add $25.00 of credit — $34.99 total (includes 40% service fee)",
    );
    expect(screen.getByRole("button", { name: /^Pay \$34\.99$/ })).toBeInTheDocument();
  });

  it("states only the credit when there is no fee, rather than a $0 fee", () => {
    mockQuote.current = (credit) => ({
      creditCents: BigInt(credit),
      feeCents: 0n,
      totalCents: BigInt(credit),
      feePercent: 0n,
    });
    renderPage();
    expect(screen.getByTestId("topup-total-headline")).toHaveTextContent(
      /^Add \$25\.00 of credit$/,
    );
  });
});

describe("WalletTopupCheckout — what happens after Pay", () => {
  it("does NOT claim success until the server confirms the credit landed", async () => {
    const user = userEvent.setup();
    mockConfirmPayment.mockResolvedValue({
      paymentIntent: { status: "succeeded" },
    });
    // The webhook has not landed yet.
    const confirmSettlement = vi.fn(async () => false);
    const { onDone } = renderPage({ confirmSettlement });

    await user.click(screen.getByRole("button", { name: /^Pay/ }));

    await waitFor(() =>
      expect(screen.getByText(/confirming your payment/i)).toBeVisible(),
    );
    // Stripe said yes; our server has not. Nothing is claimed and the caller
    // is not told the purchase completed.
    expect(onDone).not.toHaveBeenCalled();
    expect(confirmSettlement).toHaveBeenCalled();
  });

  it("reports done once the server agrees", async () => {
    const user = userEvent.setup();
    mockConfirmPayment.mockResolvedValue({
      paymentIntent: { status: "succeeded" },
    });
    const { onDone } = renderPage({
      confirmSettlement: vi.fn(async () => true),
    });

    await user.click(screen.getByRole("button", { name: /^Pay/ }));

    await waitFor(() => expect(onDone).toHaveBeenCalled());
  });

  /**
   * The 3DS case, and the reason it gets its own state.
   *
   * A challenge that fails silently leaves a user certain they paid. So
   * `requires_action` must produce a distinct, explicit message — not the
   * generic decline copy, and above all not the success path.
   */
  it("says explicitly when a 3DS challenge did not complete", async () => {
    const user = userEvent.setup();
    mockConfirmPayment.mockResolvedValue({
      paymentIntent: { status: "requires_action" },
    });
    const { onDone } = renderPage();

    await user.click(screen.getByRole("button", { name: /^Pay/ }));

    await waitFor(() =>
      expect(screen.getByText(/bank needs to verify/i)).toBeVisible(),
    );
    // And it tells the user where they stand on money, which is the actual
    // question: nothing was taken.
    expect(screen.getByText(/nothing has been charged/i)).toBeVisible();
    expect(onDone).not.toHaveBeenCalled();
  });

  it("shows a declined card's own message, and does not report done", async () => {
    const user = userEvent.setup();
    mockConfirmPayment.mockResolvedValue({
      error: { type: "card_error", message: "Your card was declined." },
    });
    const { onDone } = renderPage();

    await user.click(screen.getByRole("button", { name: /^Pay/ }));

    await waitFor(() =>
      expect(screen.getByText("Your card was declined.")).toBeVisible(),
    );
    expect(onDone).not.toHaveBeenCalled();
  });

  it("does not show an integration error's raw message to the user", async () => {
    const user = userEvent.setup();
    mockConfirmPayment.mockResolvedValue({
      error: { type: "api_error", message: "No such payment_intent: pi_x" },
    });
    renderPage();

    await user.click(screen.getByRole("button", { name: /^Pay/ }));

    await waitFor(() =>
      expect(screen.getByText(/couldn't process that payment/i)).toBeVisible(),
    );
    expect(screen.queryByText(/No such payment_intent/)).toBeNull();
  });

  it("treats a redeemed coupon exactly like a payment — server first", async () => {
    const user = userEvent.setup();
    // The redemption reported success but the wallet did not move.
    const confirmSettlement = vi.fn(async () => false);
    const { onDone } = renderPage({ confirmSettlement });

    await user.click(screen.getByTestId("redeem"));

    await waitFor(() => expect(confirmSettlement).toHaveBeenCalled());
    expect(onDone).not.toHaveBeenCalled();
  });
});

describe("WalletTopupCheckout — before the card form can mount", () => {
  it("surfaces an intent failure instead of a blank card area", () => {
    mockIntentState.current = {
      status: "error",
      message: "Top-ups are unavailable right now.",
    } as never;
    renderPage();
    expect(
      screen.getByText("Top-ups are unavailable right now."),
    ).toBeVisible();
  });
});

describe("WalletTopupCheckout — credit landing wakes the chats that ran out", () => {
  async function pay() {
    mockConfirmPayment.mockResolvedValue({ paymentIntent: { status: "succeeded" } });
    await userEvent.click(screen.getByRole("button", { name: /^Pay \$26\.25$/ }));
  }

  it("syncs the Reliant key once the server says a card payment landed", async () => {
    const { onDone } = renderPage();
    expect(mockProvisionManagedKey).not.toHaveBeenCalled();
    await pay();
    await waitFor(() => expect(onDone).toHaveBeenCalled());
    expect(mockProvisionManagedKey).toHaveBeenCalledTimes(1);
    expect(mockEmit).toHaveBeenCalledWith("api-key:saved", { provider: "reliant" });
  });

  it("does not sync while the server has not seen the money", async () => {
    const confirmSettlement = vi.fn(async () => false);
    renderPage({ confirmSettlement });
    await pay();
    await waitFor(() => expect(confirmSettlement).toHaveBeenCalled());
    expect(mockProvisionManagedKey).not.toHaveBeenCalled();
  });

  it("leaves a coupon's sync to the coupon form", async () => {
    const { onDone } = renderPage();
    await userEvent.click(screen.getByTestId("redeem"));
    await waitFor(() => expect(onDone).toHaveBeenCalled());
    expect(mockProvisionManagedKey).not.toHaveBeenCalled();
  });

  it("says to send a message when the sync fails", async () => {
    mockProvisionManagedKey.mockRejectedValueOnce(new Error("control-plane down"));
    renderPage();
    await pay();
    await waitFor(() =>
      expect(mockToastWarning).toHaveBeenCalledWith(expect.stringMatching(/send a message/i)),
    );
  });
});
