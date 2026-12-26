/**
 * Pure formatters + small error helpers for the cloud billing settings
 * section. No React, no fetch — ported from control-plane admin-web's
 * `lib/billing.ts` so the in-app `/settings/billing` dashboard renders the
 * same plan / wallet / usage strings the hosted admin UI does.
 *
 * Wallet balances cross the wire in three field widths (cents / micros /
 * nanos); `nanosFromFields` collapses them onto a single nanos axis so
 * formatting code never has to care which the backend populated.
 */

import { ConnectError, Code } from "@connectrpc/connect";
import { ENTITLEMENT_REASONS, hasErrorReason } from "@/lib/errorReasons";
import type { Plan } from "@/gen/controlplane/controlplane/v1/shared_pb";

export type WalletBalanceState = "healthy" | "low" | "empty";

export const LOW_CREDIT_BALANCE_CENTS = 250;
export const LOW_CREDIT_BALANCE_NANOS =
  BigInt(LOW_CREDIT_BALANCE_CENTS) * BigInt(10_000_000);

// Preset top-up amounts (cents). Stripe's minimum charge is $0.50; these
// mirror the amounts admin-web's WalletBalanceCard offered.
export const TOPUP_PRESETS_CENTS = [1000, 2500, 5000, 10000] as const;

// ── Wallet balance ────────────────────────────────────────────────────

export function nanosFromFields(
  nanos?: bigint | number,
  micros?: bigint | number,
  cents?: bigint | number,
): bigint {
  if (nanos !== undefined && nanos !== 0 && nanos !== BigInt(0)) {
    return typeof nanos === "bigint" ? nanos : BigInt(Math.trunc(nanos));
  }
  if (micros !== undefined && micros !== 0 && micros !== BigInt(0)) {
    const microsValue =
      typeof micros === "bigint" ? micros : BigInt(Math.trunc(micros));
    return microsValue * BigInt(1_000);
  }
  const centsValue =
    typeof cents === "bigint" ? cents : BigInt(Math.trunc(Number(cents ?? 0)));
  return centsValue * BigInt(10_000_000);
}

export function formatCurrencyFromNanos(nanos?: bigint | number): string {
  if (nanos === undefined) return "$0.00";
  const nanosValue =
    typeof nanos === "bigint" ? nanos : BigInt(Math.trunc(nanos));
  const rounded = Number(nanosValue) / 1_000_000_000;
  return `$${rounded.toFixed(2)}`;
}

export function formatCurrencyFromWalletFields(
  nanos?: bigint | number,
  micros?: bigint | number,
  cents?: bigint | number,
): string {
  return formatCurrencyFromNanos(nanosFromFields(nanos, micros, cents));
}

/**
 * The balance at or below which credit reads "low". A free sandbox trial's
 * credit is smaller than the usual line, which would warn after the first
 * message, so it warns at a fifth of what it was given.
 */
export function lowCreditBalanceNanos(trialCreditCents = 0): bigint {
  if (trialCreditCents <= 0) return LOW_CREDIT_BALANCE_NANOS;
  const fifth = (BigInt(Math.round(trialCreditCents)) * BigInt(10_000_000)) / BigInt(5);
  return fifth < LOW_CREDIT_BALANCE_NANOS ? fifth : LOW_CREDIT_BALANCE_NANOS;
}

export function getWalletBalanceState(
  balanceNanos: bigint,
  trialCreditCents = 0,
): WalletBalanceState {
  if (balanceNanos <= BigInt(0)) return "empty";
  if (balanceNanos <= lowCreditBalanceNanos(trialCreditCents)) return "low";
  return "healthy";
}

export function getWalletWarning(
  state: WalletBalanceState,
): { title: string; message: string } | null {
  if (state === "healthy") return null;
  return state === "empty"
    ? {
        title: "Credits required",
        message:
          "Your wallet is empty. New AI requests can fail until you add credits.",
      }
    : {
        title: "Low credit balance",
        message:
          "Your remaining credits are running low. Add funds now to avoid interrupted AI requests.",
      };
}

// ── Compute plan presentation ─────────────────────────────────────────
//
// EVERY VALUE HERE COMES FROM THE SERVER. This file used to carry three
// hardcoded tables — a per-plan-id monthly price, a per-plan-id overage rate,
// and an allowlist that both filtered and ordered the plan grid — which meant
// the price a user read was a second, independent declaration of what a plan
// costs, reconciled with what Stripe charges by nothing at all. The catalog
// (control-plane/internal/plansconfig) now carries price_cents, display_order
// and the overage rate, and ListPlans serves them.
//
// What stays here is FORMATTING: currency symbols, rounding minutes into
// hours, labelling sizes. What left is data. If you find yourself adding a
// `Record<string, number>` keyed by plan id to this file, that is the defect
// this change removed — see __tests__/billingUtils.price.test.ts, which reads
// this source and fails on exactly that shape.

/**
 * `monthlyPriceCents` when the server priced nothing. Distinct from 0, which
 * would render as "$0.00" — a plan we cannot price must be shown as
 * unavailable, never as free. A withheld price is recoverable; a confidently
 * wrong one next to a pay button is not.
 */
export const COMPUTE_PLAN_UNPRICED = null;

export interface PlanDisplay {
  allowedSizes: string[];
  monthlyPriceCents: number | null;
  /** Native running hours at the plan's declared machine size. */
  machineIncludedHours: number;
}

/** The wire fields this module reads. Narrow on purpose. */
type PlanPricing = Pick<Plan, "priceCents" | "displayOrder" | "structuredLimits">;

export function derivePlanDisplay(
  plan?: PlanPricing | null,
): PlanDisplay {
  const limits = plan?.structuredLimits;
  return {
    allowedSizes: limits?.allowedDaemonSizes ?? [],
    machineIncludedHours: Number(limits?.machineIncludedHours ?? 0),
    monthlyPriceCents:
      plan && plan.priceCents > 0n
        ? Number(plan.priceCents)
        : COMPUTE_PLAN_UNPRICED,
  };
}

/**
 * Does this plan belong in the purchase grid?
 *
 * Membership is a SERVER fact: a plan the catalog priced is one a user can
 * buy. The previous hardcoded allowlist meant a plan added to the catalog
 * stayed invisible until someone edited the frontend — so the newest tier was
 * always the one nobody could buy.
 */
export function isPurchasableComputePlan(plan: PlanPricing): boolean {
  return plan.priceCents > 0n;
}

/**
 * Is this a compute plan at all, priced or not?
 *
 * Deliberately separate from `isPurchasableComputePlan`, which additionally
 * requires a price. The pair lets a caller tell "this environment sells no
 * compute" from "compute plans exist but arrived unpriced, so none of them can
 * be offered" — two facts that otherwise collapse into one empty grid and one
 * misleading "not configured" message.
 *
 * Keyed on the catalog's product id, which is a server fact, rather than on a
 * plan-id prefix: an id-shaped rule is the same client-side allowlist that
 * previously made every newly added plan invisible until someone edited the
 * frontend.
 */
export function isComputePlan(plan: { productId: string }): boolean {
  return plan.productId === COMPUTE_PRODUCT_ID;
}

/**
 * A compute plan that SHOULD have a price and does not — the stale-catalog
 * symptom, and the only thing the "Plan pricing unavailable … restart the
 * control plane" message should ever be counted from.
 *
 * There is no deliberately unpriced compute plan. The catalog used to carry
 * one — `plan_compute_free`, a free trial never sold through checkout — and
 * this predicate carved it out. That plan is retired: control-plane no longer
 * lists it, and its catalog test forbids a compute plan without a Stripe price.
 * So every compute plan that arrives with no amount is the real defect, e.g. a
 * plansync that ran before the catalog gained `price_cents`.
 */
export function isUnpricedComputePlan(
  plan: PlanPricing & { productId: string },
): boolean {
  return isComputePlan(plan) && !isPurchasableComputePlan(plan);
}

/** The catalog's product id for machine compute (control-plane plans.yaml). */
const COMPUTE_PRODUCT_ID = "prod_compute";

/**
 * Order the plan grid by the catalog's `display_order`. Ties and unset orders
 * fall back to price, so a catalog that forgets the field still renders in a
 * sensible order rather than in whatever order the database returned rows.
 */
export function sortPlansForDisplay<T extends PlanPricing>(plans: T[]): T[] {
  return [...plans].sort(
    (a, b) =>
      a.displayOrder - b.displayOrder || Number(a.priceCents - b.priceCents),
  );
}

// ── Machine sizes ─────────────────────────────────────────────────────
//
// Plan and machine size are ONE axis: `PlanLimits.allowed_daemon_sizes` is the
// whole rule, and it is what the backend's `checkDaemonSizeAllowed` enforces.
// Two surfaces ask about it — the purchase grid ("which sizes does this plan
// buy me?") and the create-machine modal ("which may I pick?") — so the rule
// is answered here once instead of being re-derived at each and drifting.
//
// Everything below reads a plan PAYLOAD. Nothing keys off a plan id, for the
// same reason the price tables above had to go: an id-keyed rule is a second
// declaration of something the server already decided.

/**
 * The sizes this client can render, smallest first. Ordering only — it is not
 * an allowlist: a size the catalog offers but this list omits is dropped
 * rather than shown unlabelled, and a size in this list that no plan offers is
 * never presented.
 */
export const DAEMON_SIZE_ORDER = [
  // A size missing from this list is dropped by `offeredDaemonSizes`, so
  // leaving one out does not omit the tier gracefully — it makes a priced,
  // purchasable machine silently unbuyable, with nothing on screen to say why.
  // Which sizes are OFFERED is still the catalog's decision; this list only
  // bounds what the client can label.
  "s1",
  "s2",
  "m",
  "l",
  "xl",
  "2xl",
  "3xl",
] as const;

export type DaemonSizeName = (typeof DAEMON_SIZE_ORDER)[number];

/** The wire fields the size helpers read. */
type PlanSizes = Pick<Plan, "displayOrder" | "priceCents" | "structuredLimits">;

function allowedSizeSet(plan?: PlanSizes | null): Set<string> {
  return new Set(
    (plan?.structuredLimits?.allowedDaemonSizes ?? []).map((s) =>
      s.toLowerCase(),
    ),
  );
}

/**
 * May a machine of this size run on this plan?
 *
 * Fails CLOSED on an absent plan or absent limits. A permissive default here
 * would offer a size the server then refuses at `CreateDaemon` — the user
 * picks, pays attention, and is told no afterwards.
 */
export function isSizeAllowedByPlan(
  plan: PlanSizes | null | undefined,
  size: DaemonSizeName,
): boolean {
  return allowedSizeSet(plan).has(size.toLowerCase());
}

/** Every plan in the catalog that can run this size. */
export function plansAllowingSize<T extends PlanSizes>(
  plans: T[],
  size: DaemonSizeName,
): T[] {
  return plans.filter((p) => isSizeAllowedByPlan(p, size));
}

/**
 * The cheapest plan that can run this size — the answer to "what do I have to
 * buy for an L machine?", which is the question that makes plan and size a
 * single choice rather than two.
 */
export function smallestPlanAllowingSize<T extends PlanSizes>(
  plans: T[],
  size: DaemonSizeName,
): T | undefined {
  return sortPlansForDisplay(plansAllowingSize(plans, size))[0];
}

/**
 * The sizes worth offering at all: the union of what the catalog's plans
 * allow, in size order. A catalog that stops selling XL stops offering XL with
 * no frontend change, and a size name this client cannot label is dropped
 * rather than rendered raw.
 */
export function offeredDaemonSizes(plans: PlanSizes[]): DaemonSizeName[] {
  const offered = new Set<string>();
  for (const plan of plans) {
    for (const size of allowedSizeSet(plan)) offered.add(size);
  }
  return DAEMON_SIZE_ORDER.filter((size) => offered.has(size));
}

const SIZE_DISPLAY_LABELS: Record<string, string> = {
  s1: "S1",
  s2: "S2",
  m: "M",
  l: "L",
  xl: "XL",
  "2xl": "2XL",
  "3xl": "3XL",
};

export function formatSizeLabel(size: string): string {
  return SIZE_DISPLAY_LABELS[size.toLowerCase()] ?? size;
}

/**
 * A plan's customer-facing name: the machine size it sells ("M"), as the
 * price list names it — not the catalog's product name ("Compute M"). Falls
 * back to the catalog name with any "Compute " prefix dropped when the plan
 * names no size this client can label.
 */
export function planDisplayName(plan: { name: string; structuredLimits?: { machineSize?: string } }): string {
  const size = plan.structuredLimits?.machineSize;
  if (size && SIZE_DISPLAY_LABELS[size.toLowerCase()]) return SIZE_DISPLAY_LABELS[size.toLowerCase()];
  return (plan.name ?? "").replace(/^Compute\s+/i, "");
}

export function formatAllowedSizes(sizes: string[]): string {
  if (sizes.length === 0) return "—";
  const labeled = sizes
    .map((s) => SIZE_DISPLAY_LABELS[s.toLowerCase()])
    .filter((label): label is string => !!label);
  // "All sizes" only when the plan genuinely allows every size this client can
  // label. A count hardcoded to one ladder's length would make a smaller plan
  // claim it ran everything the day a rung is added.
  if (labeled.length === DAEMON_SIZE_ORDER.length) return "All sizes";
  return labeled.join(", ");
}

/**
 * Did this subscription's plan detail fail to reach us?
 *
 * The screenshot's `— / — / 0 h` state: the row ARRIVED and was unusable, and
 * it rendered at full confidence next to a purchase button. Zero and unknown
 * had been collapsed, and the collapse resolved toward the alarming reading.
 *
 * The signature is both facts absent TOGETHER — no sizes and no included
 * hours — which is what a row written before the catalog gained these columns
 * looks like. A plan that genuinely includes no hours still lists the sizes it
 * may run, so requiring both keeps a real zero-hour plan out of the degraded
 * branch — and that matters, because the degraded branch disables the overage
 * control.
 *
 * Absence of a plan entirely is NOT this state. That is the true empty, and it
 * gets "pick a plan" rather than advice about restarting the control plane.
 */
export function isPlanDetailUnavailable(plan?: PlanPricing | null): boolean {
  if (!plan) return false;
  const d = derivePlanDisplay(plan);
  return (
    d.allowedSizes.length === 0 &&
    d.machineIncludedHours === 0
  );
}

// ── Credit runway ─────────────────────────────────────────────────────
//
// The single most useful thing you can tell someone holding a depleting
// balance, and the thing the page most conspicuously did not say. It is also
// an ESTIMATE ABOUT MONEY, so the rules that WITHHOLD it are load-bearing:
// every branch below that returns null is a number a user would otherwise
// have quoted back at us.

/**
 * Days of observed spend below which no estimate is offered. A one- or
 * two-day window swings wildly — one heavy afternoon halves the reported
 * runway — and the balance above the line already answers the primary
 * question without it.
 */
export const MIN_RUNWAY_SAMPLE_DAYS = 3;

/** Past this, the number is arithmetic rather than information. */
const RUNWAY_CAP_DAYS = 90;

// spendSampleDays USED TO LIVE HERE, and its deletion is the fix, not tidying.
//
// It counted distinct `entry.periodStart` values to get the burn rate's
// denominator. GetLLMSpend has never populated that field and structurally
// cannot: entries are aggregated per (key, model) across the whole requested
// range, so no per-day row exists to attach a period to. The function
// therefore returned 0 for every real response, the runway was suppressed for
// every user, and the suite reported the feature working because its fixture
// synthesized a shape the wire does not carry.
//
// The count now arrives as GetLLMSpendResponse.sample_days, computed by the
// only party that sees per-request timestamps. Reinstating a client-side
// derivation would silently restore the bug, so there is deliberately no
// function here to reach for.

/**
 * Whole days of credit remaining at the observed rate, or null when we should
 * not say. Null is a real answer here and callers must render nothing for it —
 * not "—", not "~0 days".
 */
export function estimateCreditRunwayDays(
  balanceNanos: bigint,
  spendUsd: number,
  sampleDays: number,
): number | null {
  if (balanceNanos <= BigInt(0)) return null;
  if (sampleDays < MIN_RUNWAY_SAMPLE_DAYS) return null;
  if (!(spendUsd > 0)) return null;

  const perDay = spendUsd / sampleDays;
  const days = Math.floor(Number(balanceNanos) / 1_000_000_000 / perDay);
  // Under a day, flooring gives 0 — which reads as a measured value rather
  // than as "about to run out". The low-balance warning speaks instead.
  return days >= 1 ? days : null;
}

export function formatRunway(days: number): string {
  if (days >= RUNWAY_CAP_DAYS) return `~${RUNWAY_CAP_DAYS}+ days at recent use`;
  return `~${days} ${days === 1 ? "day" : "days"} at recent use`;
}

// ── Automatic top-ups ─────────────────────────────────────────────────

/**
 * What to suggest recharging, and the ceiling to pair it with.
 *
 * Derived from OBSERVED SPEND rather than fixed, because the right amount for
 * someone burning $2/day and someone burning $40/day are not the same number.
 * The target is roughly a fortnight of their actual usage, rounded to a whole
 * preset-sized figure so the suggestion reads as a considered amount rather
 * than an arithmetic result like "$27.43".
 *
 * The ceiling is 4x the recharge amount: enough headroom that a normal month
 * never silently stops, low enough that a runaway cannot drain a card. It is
 * MANDATORY server-side — there is no uncapped state for a charger that fires
 * with nobody watching — so it is chosen here rather than left blank.
 *
 * Lives here, beside the other money formatters, because TWO surfaces offer
 * this rule: the out-of-credit modal and the billing page's control. Two
 * copies of the sizing logic would be free to recommend different numbers for
 * the same account, and a user who saw $25 in one place and $30 in the other
 * would have no way to tell which was the real suggestion.
 */
export function suggestRecharge(dailySpendUsd: number | null): {
  amountCents: number;
  maxPerMonthCents: number;
  thresholdCents: number;
} {
  const fortnightCents = dailySpendUsd
    ? Math.round(dailySpendUsd * 14 * 100)
    : 0;
  // Round up to the nearest $5, floor $10, cap $100. The cap is not a judgement
  // about what anyone can afford — it is a limit on what we will suggest
  // unprompted for an automatic charge.
  const rounded = Math.ceil(fortnightCents / 500) * 500;
  const amountCents = Math.min(Math.max(rounded, 1000), 10000);
  return {
    amountCents,
    maxPerMonthCents: amountCents * 4,
    // Recharge when about three days remain, so the refill lands before the
    // balance actually hits zero rather than after.
    thresholdCents: dailySpendUsd
      ? Math.max(Math.round(dailySpendUsd * 3 * 100), 500)
      : 500,
  };
}

// ── Compute capacity ──────────────────────────────────────────────────

export type ComputeCapacityState =
  | "under"
  | "near"
  | "spent"
  | "overage";

export interface ComputeCapacity {
  /** Fill of the INCLUDED segment, 0–100. Never overflows its own segment. */
  usedPct: number;
  /** Fill of the overage segment past the boundary, 0–100. */
  overagePct: number;
  state: ComputeCapacityState;
}

/** Fraction of the included allowance at which the bar starts warning. */
const NEAR_CEILING_FRACTION = 0.8;

/**
 * Compute's shape: hours used against a ceiling, and how far past it.
 *
 * The overage is a SEPARATE segment beyond the boundary rather than more fill
 * in the same bar — letting used minutes overflow the included segment erases
 * the boundary the whole band exists to make legible.
 */
export function deriveComputeCapacity({
  used,
  included,
  overage,
}: {
  /** All three in one unit — the server's small-daemon-seconds. */
  used: number;
  included: number;
  overage: number;
}): ComputeCapacity {
  if (included <= 0) {
    return {
      usedPct: 0,
      overagePct: overage > 0 ? 100 : 0,
      state: overage > 0 ? "overage" : "spent",
    };
  }

  const usedPct = Math.min((used / included) * 100, 100);
  const overagePct = Math.min((overage / included) * 100, 100);

  const state: ComputeCapacityState =
    overage > 0
      ? "overage"
      : used >= included
        ? "spent"
        : used >= included * NEAR_CEILING_FRACTION
          ? "near"
          : "under";

  return { usedPct, overagePct, state };
}

// ── Dates / invoices ──────────────────────────────────────────────────

interface TimestampLike {
  seconds: bigint | number;
}

export function formatTimestampDate(ts?: TimestampLike): string {
  if (!ts) return "—";
  return new Date(Number(ts.seconds) * 1000).toLocaleDateString("en-US", {
    year: "numeric",
    month: "short",
    day: "numeric",
  });
}

export function formatCentsAsDollars(cents: number | bigint): string {
  return `$${(Number(cents) / 100).toFixed(2)}`;
}

export type InvoiceStatus = "Paid" | "Pending" | "Failed";

export function normalizeInvoiceStatus(status: string): InvoiceStatus {
  const normalized = status.toLowerCase();
  if (normalized === "paid") return "Paid";
  if (["open", "pending", "draft"].includes(normalized)) return "Pending";
  return "Failed";
}

// ── Error helpers ─────────────────────────────────────────────────────

// The global upgradeInterceptor (api/upgradeInterceptor.ts) already opens the
// BillingEmailRequiredModal / UpgradeRequiredModal for these two backend
// signals and re-throws. Call sites use this to avoid ALSO rendering a raw
// inline error banner underneath the modal.
export function isBackendModalError(err: unknown): boolean {
  if (!(err instanceof ConnectError)) return false;
  if (err.code === Code.InvalidArgument && hasErrorReason(err, "billing_email_missing")) {
    return true;
  }
  if (err.code === Code.ResourceExhausted && hasErrorReason(err, ENTITLEMENT_REASONS)) return true;
  return false;
}

export function formatBillingError(err: unknown, fallback: string): string {
  if (err instanceof ConnectError) return err.rawMessage || err.message;
  if (err instanceof Error) return err.message;
  return fallback;
}
