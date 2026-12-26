/**
 * `/m/settings` → "Billing" section.
 *
 * Simple cards for plan, wallet balance, and a usage summary — NOT the
 * desktop `BillingSection`'s four-tab dashboard (Overview / Plans / Invoices
 * / Usage). Omitted deliberately: the usage bar chart, the invoice table,
 * and the plan-comparison grid all assume a wide viewport and are read-only
 * lookups a user can do from desktop; a phone's job here is "am I about to
 * run out of credits" and "can I upgrade," not full account admin.
 *
 * Reuses the same `useComputeSubscription` / `useWalletOverview` /
 * `useComputeUsage` hooks and `billingUtils` formatters as desktop
 * `billing.tsx`, so a balance or plan name never disagrees between the two
 * surfaces.
 *
 * "Upgrade" mounts `ComputeSubscriptionCheckout` in place rather than redirecting to
 * a hosted Stripe URL. Mobile here is mobile WEB — the same React app at
 * `/m/settings`, on the same registered origin — so embedded checkout needs no
 * mobile-specific work at all; it is the narrowest container, not a different
 * integration. The redirect was also the worst version of this flow on a
 * phone, where returning to a backgrounded tab is least reliable.
 *
 * App hosting is the organization's agreement (consent, budget, checkout), and
 * a phone can start it: the screen mounts desktop's `UsageBillingPanel`, the
 * card the hosting tab leads with, so the consent and the rates it discloses
 * are one component, not a phone copy that drifts. `/settings/billing?tab=hosting`
 * opens here scrolled to it (lib/mobileRedirect.ts), and a link naming another
 * org asks before acting, as desktop's BillingOrgGate does.
 *
 * This whole screen only renders when `hasControlPlane` (see
 * `MobileSettingsScreen`'s row list) — billing has no meaning without a
 * control-plane backend.
 */

import { TrialStatusCard } from "@/components/SandboxTrial/TrialStatusCard";
import { useSandboxTrial, useTrialCredit } from "@/components/SandboxTrial/useSandboxTrial";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Cpu, Wallet } from "lucide-react";
import { UsageBillingPanel } from "@/components/Settings/cloud/usage/UsageBillingPanel";
import { OrgSwitchGate } from "@/components/Orgs/OrgSwitchGate";
import { hoursReference, hoursSizes, measuredMachineUsage, remainingHeadline } from "@/components/Billing/daemonUsage";
import { exactUsageDisplay } from "@/components/Billing/exactMachineUsage";
import {
  useComputeSubscription,
  useComputeUsage,
  usePlans,
  useWalletOverview,
} from "../../hooks/useCloudBillingQueries";
import {
  ComputeSubscriptionCheckout,
  type ComputePlanOption,
} from "../Billing/ComputeSubscriptionCheckout";
import { LinkIdentityModal } from "../Billing/LinkIdentityModal";
import {
  derivePlanDisplay,
  isPurchasableComputePlan,
  sortPlansForDisplay,
  formatAllowedSizes,
  planDisplayName,
  formatCurrencyFromWalletFields,
  getWalletBalanceState,
  getWalletWarning,
  nanosFromFields,
  // The two-band derivations, shared with desktop so a phone and a laptop can
  // never disagree about whether a plan's detail loaded.
  isPlanDetailUnavailable,
} from "../Settings/cloud/billingUtils";
import { MobileSettingsSectionHeader } from "./MobileSettingsSectionHeader";
import { formatPrice } from "@/components/Billing/priceFormat";
import { settingsPath } from "@/lib/paths";

function Card({ children }: { children: React.ReactNode }) {
  return (
    <div className="overflow-hidden rounded-lg elevation-1">
      <div className="p-4">{children}</div>
    </div>
  );
}

/**
 * The two products, as two SHAPES — the same distinction desktop makes, at a
 * phone's width.
 *
 * Credit is a filled, borderless reservoir; compute is a bordered contract.
 * They differ by container, by primary number (dollars remaining vs hours used
 * of hours included) and by time axis, not by colour: the styling contract
 * permits no invented palette, and a colour split would not survive a theme
 * change anyway. Two identically-drawn cards are exactly as monotone here as
 * they were on desktop, and the smaller screen leaves less room for the copy
 * that would otherwise disambiguate them.
 */
function Band({
  id,
  title,
  icon: Icon,
  variant,
  children,
}: {
  id: string;
  title: string;
  icon: typeof Wallet;
  variant: "reservoir" | "contract";
  children: React.ReactNode;
}) {
  return (
    <section
      aria-labelledby={id}
      // The shape is DECLARED, not merely styled.
      //
      // "Distinguish the two products by shape rather than colour" is the
      // design decision this screen exists to carry, and a test can only pin a
      // class string — which pins styling, breaks on every visual tweak, and
      // still would not say WHICH product got which treatment. Naming the
      // choice makes it a contract: swapping both bands to one container is
      // then a detectable regression rather than an invisible one.
      data-band-shape={variant}
      className={
        variant === "reservoir"
          ? "rounded-2xl bg-muted/40 p-4"
          : "rounded-lg border border-border bg-card p-4"
      }
    >
      <div className="mb-2 flex items-center gap-2">
        <Icon className="h-4 w-4 text-muted-foreground" />
        <h3
          id={id}
          className="text-meta font-semibold text-muted-foreground"
        >
          {title}
        </h3>
      </div>
      {children}
    </section>
  );
}

export interface MobileBillingScreenProps {
  onBack: () => void;
  backLabel?: string;
  /** Open scrolled to the App hosting card (`?tab=hosting`). */
  focusHosting?: boolean;
  /** The org a hosting link was for (`?org=`); another org is asked about first. */
  hostingOrgId?: string;
  /** Drops `?org=` once the person stays in, or has switched to, an org. */
  onDismissHostingOrg?: () => void;
}

export function MobileBillingScreen({ onBack, backLabel, focusHosting = false, hostingOrgId, onDismissHostingOrg }: MobileBillingScreenProps) {
  const subQ = useComputeSubscription();
  const walletQ = useWalletOverview();
  const usageQ = useComputeUsage("current");
  const plansQ = usePlans();
  // Asked with the page's own reads, so the trial card is not a late arrival.
  useSandboxTrial();
  // Which plan the user is buying, or null when no checkout is open. This
  // screen only ever buys compute, so a plan id says that where the old
  // request union did not.
  const [checkoutPlanId, setCheckoutPlanId] = useState<string | null>(null);
  // Bumped by a successful identity link so the checkout remounts and retries.
  const [linkAttempt, setLinkAttempt] = useState(0);

  const subscription = subQ.data?.subscription ?? null;
  const wallet = walletQ.data?.overview?.wallet ?? null;
  const { creditCents: trialCreditCents } = useTrialCredit({
    enabled:
      !!wallet &&
      getWalletBalanceState(
        nanosFromFields(wallet.balanceUsdNanos, wallet.balanceUsdMicros, wallet.balanceCents),
      ) === "low",
  });
  const usage = usageQ.data ?? null;

  const walletUi = useMemo(() => {
    const nanos = nanosFromFields(
      wallet?.balanceUsdNanos,
      wallet?.balanceUsdMicros,
      wallet?.balanceCents,
    );
    const state = getWalletBalanceState(nanos, trialCreditCents);
    return {
      balance: formatCurrencyFromWalletFields(
        wallet?.balanceUsdNanos,
        wallet?.balanceUsdMicros,
        wallet?.balanceCents,
      ),
      warning: getWalletWarning(state),
    };
  }, [wallet, trialCreditCents]);

  const planUi = useMemo(() => {
    const plan = subscription?.plan;
    return {
      // null, not "No compute plan": absence is a different state from a plan
      // whose detail failed to load, and the two get different copy.
      planName: plan ? planDisplayName(plan) : null,
      includedHours: Number(plan?.structuredLimits?.machineIncludedHours ?? 0n),
      // The screenshot's `0 h` state. On a phone a bare zero is MORE alarming,
      // not less — there is no surrounding detail to contradict it.
      detailUnavailable: isPlanDetailUnavailable(plan),
    };
  }, [subscription]);

  const usageUi = useMemo(() => {
    // Hours at the plan's own size, the unit the plan was sold in.
    const reference = hoursReference(
      plansQ.data?.daemonPricing,
      hoursSizes(subscription?.plan?.structuredLimits?.allowedDaemonSizes),
      usage ?? undefined,
    );
    const exact = exactUsageDisplay(usage ?? undefined, reference);
    // A stubbed or unmeasurable period answers 200 with zeros, so
    // "ran nothing" and "we didn't measure" arrive identical. Rendering the
    // second as "0.0 h used" told a user they had consumed nothing while the
    // daemon start gate was refusing them against real metered usage — and a
    // phone has no surrounding detail to contradict it. `usageMeasured` is
    // false by default, so an older server is read as unknown, not as zero.
    const measured = measuredMachineUsage(usage ?? undefined) && !!exact;
    return {
      measured,
      // The same headline as desktop, from the same server fields. Null when
      // unmeasured, never "0.0 … left".
      headline: measured ? remainingHeadline(usage ?? undefined, reference) : null,
      includedLabel: exact?.includedLabel ?? "Unavailable",
      usedLabel: exact?.usedLabel ? `${exact.usedLabel} used` : "Unavailable",
      capacity: exact?.capacity ?? { usedPct: 0, overagePct: 0, state: "unknown" },
    };
  }, [usage, plansQ.data?.daemonPricing, subscription]);

  // Every plan the catalog sells, in the catalog's own order. This screen
  // used to take the FIRST of these and buy it on one tap — a purchase
  // decision made for the user, who saw no alternative and (originally) no
  // price at all. A phone is a smaller screen, not a reason to remove the
  // choice; the plans are a short list and each one fits on a row.
  //
  // Which plans exist, what they cost and what order they come in are all
  // server facts (price_cents, display_order), not a client allowlist.
  const purchasablePlans = sortPlansForDisplay(
    (plansQ.data?.plans ?? []).filter(isPurchasableComputePlan),
  );

  // The panel reports done only after the SERVER confirmed the purchase (or
  // after the dev no-Stripe path completed it outright), never off Stripe's
  // in-page onComplete. So refetching here is safe: there is something to
  // fetch.
  const handleCheckoutDone = useCallback(() => {
    setCheckoutPlanId(null);
    void subQ.refetch();
    void walletQ.refetch();
  }, [subQ, walletQ]);

  /**
   * The purchasable catalog in the checkout's shape, labelled by plan name —
   * this screen lists the catalog directly rather than choosing by size.
   */
  const planOptions: ComputePlanOption[] = useMemo(
    () =>
      purchasablePlans.flatMap((plan) => {
        const d = derivePlanDisplay(plan);
        if (d.monthlyPriceCents === null) return [];
        return [
          {
            planId: plan.id,
            label: planDisplayName(plan),
            monthlyPriceCents: d.monthlyPriceCents,
          },
        ];
      }),
    [purchasablePlans],
  );

  /**
   * Has the plan the user just bought actually landed, per the SERVER?
   *
   * Compares against the plan being PURCHASED rather than merely asking
   * whether a subscription exists: most buyers here are SWITCHING plans and
   * already have one, so a presence check would report success immediately and
   * skip the wait for the webhook entirely.
   */
  const computeHasLanded = useCallback(async () => {
    if (!checkoutPlanId) return false;
    try {
      const { data } = await subQ.refetch();
      return data?.subscription?.plan?.id === checkoutPlanId;
    } catch {
      return false;
    }
  }, [subQ, checkoutPlanId]);

  const loading = subQ.isLoading || walletQ.isLoading || usageQ.isLoading;

  // A hosting link lands on the hosting card once the screen has drawn it,
  // once per arrival: the person scrolling away is not undone by a refetch.
  const hostingRef = useRef<HTMLElement>(null);
  const scrolledToHosting = useRef(false);
  useEffect(() => {
    if (!focusHosting || loading || scrolledToHosting.current) return;
    scrolledToHosting.current = true;
    hostingRef.current?.scrollIntoView?.({ block: "start" });
  }, [focusHosting, loading]);

  return (
    <div className="flex h-full min-h-0 flex-col">
      <MobileSettingsSectionHeader title="Billing" onBack={onBack} backLabel={backLabel} />

      <div className="min-h-0 flex-1 overflow-y-auto p-4">
        {loading ? (
          <p className="text-ui text-muted-foreground">Loading billing…</p>
        ) : (
          <div className="space-y-4">
            {checkoutPlanId && (
              <Card>
                {/* The same checkout desktop and onboarding mount — one
                    compute purchase experience, not three that drift. */}
                <ComputeSubscriptionCheckout
                  key={`compute:${linkAttempt}`}
                  plans={planOptions}
                  selectedPlanId={checkoutPlanId}
                  onSelectPlan={(option) => setCheckoutPlanId(option.planId)}
                  confirmSettlement={computeHasLanded}
                  onDone={handleCheckoutDone}
                  renderIdentityRequired={(message) => (
                    // "Open Settings on desktop" was the old advice because
                    // this screen had no way to link an identity. It has one
                    // now — the same modal every other surface uses — so the
                    // phone is no longer a dead end.
                    <LinkIdentityModal
                      message={message}
                      returnTo={settingsPath("billing")}
                      onLinked={() => setLinkAttempt((n) => n + 1)}
                      onDismiss={() => undefined}
                    />
                  )}
                />
                <button
                  type="button"
                  onClick={() => setCheckoutPlanId(null)}
                  className="mt-3 min-h-[44px] w-full text-ui text-muted-foreground"
                >
                  Cancel
                </button>
              </Card>
            )}

            <TrialStatusCard />

            {/* AI credit: a meter that drains. */}
            <Band
              id="m-credit-band"
              title="AI credit"
              icon={Wallet}
              variant="reservoir"
            >
              <p className="text-2xl font-semibold text-foreground">
                {walletUi.balance}
              </p>
              <p className="mt-0.5 text-meta text-muted-foreground">
                credit remaining
              </p>
              {walletUi.warning && (
                // Semantic `warning` tokens, not a hardcoded amber pair. The
                // literal `amber-500` here was a brand colour by another name:
                // it ignored the theme and needed a `dark:` twin to stay legible.
                <div className="mt-3 rounded-md border border-warning/30 bg-warning/10 px-3 py-2 text-meta text-warning-ink">
                  <p className="font-semibold">{walletUi.warning.title}</p>
                  <p>{walletUi.warning.message}</p>
                </div>
              )}
            </Band>

            {/* Compute: a capacity with a ceiling. */}
            <Band
              id="m-compute-band"
              title="Compute"
              icon={Cpu}
              variant="contract"
            >
              <p className="text-lg font-semibold text-foreground">
                {planUi.planName ?? "No compute plan"}
              </p>
              {planUi.planName === null ? (
                <p className="mt-1 text-meta text-muted-foreground">
                  Machines run on a plan — pick one below to get started.
                </p>
              ) : planUi.detailUnavailable ? (
                // ONE line, not a confident `0 h`. Naming the cause is what
                // stops someone auditing config that is already correct.
                <p className="mt-2 text-meta text-muted-foreground">
                  Plan details are unavailable — the control plane may not have
                  restarted since the plan catalog changed.
                </p>
              ) : !usageUi.measured ? (
                // The allowance is a plan fact and survives; only the metered
                // half is withheld, and it is withheld by SAYING so. A blank
                // where hours-used belongs reads as zero, which is the exact
                // reading this branch exists to prevent. No bar either — an
                // empty track is the same claim in another form.
                <div className="mt-3 text-meta text-muted-foreground">
                  <p>Usage unavailable for this period.</p>
                  {planUi.includedHours > 0 && (
                    <p className="mt-0.5">
                      Your plan includes {planUi.includedHours} h.
                    </p>
                  )}
                </div>
              ) : (
                <div className="mt-3">
                  {usageUi.headline && (
                    <p
                      className="mb-1.5 text-ui font-semibold text-foreground"
                      data-testid="mobile-sdh-headline"
                    >
                      {usageUi.headline}
                    </p>
                  )}
                  <div className="flex items-center justify-between text-meta">
                    <span className="text-muted-foreground">
                      {usageUi.usedLabel}
                    </span>
                    <span className="text-muted-foreground">
                      {usageUi.includedLabel}
                    </span>
                  </div>
                  {/* `bg-primary/10` track, not `bg-muted` — in dark mode
                      `--surface-raised` resolves to `--muted`, so a `bg-muted`
                      track vanishes into the surface around it. */}
                  <div className="mt-1.5 h-2 rounded-full bg-primary/10">
                    <div
                      className={
                        "h-2 rounded-full " +
                        (usageUi.capacity.state === "under"
                          ? "bg-primary"
                          : "bg-warning")
                      }
                      style={{ width: `${usageUi.capacity.usedPct}%` }}
                    />
                  </div>
                </div>
              )}
              {purchasablePlans.length > 0 && !checkoutPlanId && (
                <div className="mt-4 space-y-2">
                  <p className="text-meta font-medium text-muted-foreground">
                    {subscription ? "Switch plan" : "Choose a plan"}
                  </p>
                  {purchasablePlans.map((plan) => {
                    const d = derivePlanDisplay(plan);
                    const isCurrent = subscription?.plan?.id === plan.id;
                    return (
                      <button
                        key={plan.id}
                        type="button"
                        disabled={isCurrent}
                        onClick={() => setCheckoutPlanId(plan.id)}
                        className="flex min-h-[44px] w-full items-center justify-between gap-3 rounded-lg border border-border px-3 py-2 text-left active:opacity-80 disabled:opacity-60"
                      >
                        <span className="min-w-0">
                          <span className="block truncate text-ui font-medium text-foreground">
                            {planDisplayName(plan)}
                          </span>
                          <span className="block text-meta text-muted-foreground">
                            {/* Sizes are the reason to pick one plan over
                                another, so they are on the row rather than a
                                tap away on desktop. */}
                            {formatAllowedSizes(d.allowedSizes)}
                          </span>
                        </span>
                        <span className="shrink-0 text-ui font-semibold text-foreground">
                          {isCurrent
                            ? "Current"
                            : `${formatPrice(d.monthlyPriceCents ?? 0)}/mo`}
                        </span>
                      </button>
                    );
                  })}
                  <p className="pt-1 text-center text-meta text-muted-foreground">
                    {/* Says what now happens — payment opens on this screen and
                        never leaves it. The previous copy promised a round trip
                        ("you'll come back here"), which stopped being true when
                        the redirect went away. Deliberately names no payment
                        methods: which ones appear depends on the browser and on
                        domain registration, so Stripe's own form is the only
                        honest place that list can come from. */}
                    Pay securely with Stripe, right here.
                  </p>
                </div>
              )}
            </Band>

            {/* App hosting: the organization's agreement. Its own card (the
                desktop one), so no Band around it. */}
            <section ref={hostingRef} aria-label="Reliant Cloud" data-testid="mobile-hosting-billing" className="scroll-mt-4">
              <OrgSwitchGate
                requestedOrgId={hostingOrgId}
                onDismiss={onDismissHostingOrg ?? (() => undefined)}
                subject="billing link"
                testIdPrefix="billing-org"
              >
                <UsageBillingPanel />
              </OrgSwitchGate>
            </section>

            <p className="text-center text-meta text-muted-foreground">
              For invoices, usage charts, and plan comparisons, use desktop.
            </p>
          </div>
        )}
      </div>
    </div>
  );
}
