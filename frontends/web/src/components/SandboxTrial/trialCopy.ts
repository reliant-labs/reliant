// Copyright (c) 2026 Reliant Labs

/** The trial's words: the offer, the live trial and every refusal. */

import { formatPrice } from "@/components/Billing/priceFormat";
import { errorReason } from "@/lib/errorReasons";

import type { TrialActive, TrialOffer, TrialRefusal } from "./trialView";

export const TRIAL_REFUSALS: Record<TrialRefusal, { what: string; next: string }> = {
  sandbox_trial_off: {
    what: "The free sandbox isn't available right now.",
    next: "Use the desktop app, which is free, or buy a sandbox.",
  },
  sandbox_trial_already_used: {
    what: "You've already used your free sandbox.",
    next: "Use the desktop app, which is free, or buy a sandbox.",
  },
  sandbox_trial_has_compute: {
    what: "The free trial is for accounts that haven't had a sandbox before.",
    next: "Use the desktop app, which is free, or choose In the cloud.",
  },
  email_unverified: {
    what: "The free sandbox needs a verified email address.",
    next: "Verify your email first.",
  },
  sandbox_trial_all_in_use: {
    what: "All free sandboxes are in use.",
    next: "Try again later, use the desktop app (free), or buy a sandbox.",
  },
  sandbox_trial_daily_limit: {
    what: "No more free sandboxes today.",
    next: "Try again tomorrow, use the desktop app (free), or buy a sandbox.",
  },
  sandbox_trial_one_machine: {
    what: "The free trial covers one sandbox.",
    next: "Delete it to make another, or buy a sandbox.",
  },
};

export function trialRefusalSentence(refusal: TrialRefusal): string {
  const { what, next } = TRIAL_REFUSALS[refusal];
  return `${what} ${next}`;
}

/**
 * The sentence for a trial refusal met anywhere but the claim (a machine
 * create or wake), or null. Only the trial's own reasons: `email_unverified`
 * is shared with organization invitations.
 */
export function trialErrorSentence(err: unknown): string | null {
  const refusal = trialRefusalOf(err);
  return refusal?.startsWith("sandbox_trial_") ? trialRefusalSentence(refusal) : null;
}

/** The trial refusal a failed claim carries, or null. */
export function trialRefusalOf(err: unknown): TrialRefusal | null {
  const reason = errorReason(err);
  return reason && reason in TRIAL_REFUSALS ? (reason as TrialRefusal) : null;
}

export function formatTrialHours(minutes: number): string {
  const hours = Math.round((Math.max(0, minutes) / 60) * 10) / 10;
  return `${hours} ${hours === 1 ? "hour" : "hours"}`;
}

export function formatTrialDate(date: Date): string {
  return date.toLocaleDateString(undefined, { month: "short", day: "numeric" });
}

function days(count: number): string {
  return `${count} ${count === 1 ? "day" : "days"}`;
}

/** The offer's terms, every number the server's. */
export function trialOfferTerms(offer: TrialOffer): string {
  return (
    `${formatTrialHours(offer.minutes)} on one M sandbox, to use within ${days(offer.days)}. ` +
    `Files are kept about ${days(offer.filesKeptDays)} after it ends. One per person, no card.`
  );
}

export function trialOfferCredit(offer: TrialOffer): string {
  return offer.aiCreditCents > 0
    ? `Includes ${formatPrice(offer.aiCreditCents)} of AI credit, so you don't need an AI account.`
    : "No AI credit is included right now. You'll connect your own AI account.";
}

export function trialTimeLeft(trial: TrialActive): string {
  const left = `${formatTrialHours(trial.minutesRemaining)} left`;
  return trial.endsAt ? `${left}. Ends ${formatTrialDate(trial.endsAt)}.` : `${left}.`;
}

export function trialFilesEstimate(trial: TrialActive): string | null {
  return trial.filesDeletedAt
    ? `Files are deleted around ${formatTrialDate(trial.filesDeletedAt)}, or sooner if your hours run out first.`
    : null;
}
