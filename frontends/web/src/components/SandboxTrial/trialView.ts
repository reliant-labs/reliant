// Copyright (c) 2026 Reliant Labs

/**
 * What the free sandbox trial is to this person, as the UI needs it.
 *
 * Everything not listed here is "hidden": the trial switched off, a failed or
 * missing rpc (an older control plane), a reason that is not worth telling.
 * Hidden means the app looks and behaves as if there were no trial.
 */

import { timestampDate } from "@bufbuild/protobuf/wkt";

import {
  SandboxTrialState,
  SandboxTrialUnavailableReason,
  type SandboxTrialStatus,
} from "@/gen/controlplane/services/billing/v1/billing_pb";

/** Why a trial cannot be had, in the server's refusal reasons. */
export type TrialRefusal =
  | "sandbox_trial_off"
  | "sandbox_trial_already_used"
  | "sandbox_trial_has_compute"
  | "email_unverified"
  | "sandbox_trial_all_in_use"
  | "sandbox_trial_daily_limit"
  | "sandbox_trial_one_machine";

export interface TrialOffer {
  kind: "offer";
  minutes: number;
  days: number;
  filesKeptDays: number;
  /** Zero when this month's credit is spent: promise none. */
  aiCreditCents: number;
}

export interface TrialActive {
  kind: "active";
  minutesRemaining: number;
  endsAt: Date | null;
  /** An estimate: files go earlier if the hours run out first. */
  filesDeletedAt: Date | null;
  /** The credit granted, not what is left of it. */
  aiCreditCents: number;
}

export type TrialView =
  | { kind: "hidden" }
  | TrialOffer
  | TrialActive
  | { kind: "blocked"; refusal: TrialRefusal };

export const HIDDEN_TRIAL: TrialView = { kind: "hidden" };

// OFF and HAS_COMPUTE are absent on purpose: the first means there is no
// trial, the second that the person has or once had a sandbox, so a trial was
// never on the table for them.
const TOLD_REASONS: Partial<Record<SandboxTrialUnavailableReason, TrialRefusal>> = {
  [SandboxTrialUnavailableReason.ALREADY_USED]: "sandbox_trial_already_used",
  [SandboxTrialUnavailableReason.EMAIL_UNVERIFIED]: "email_unverified",
  [SandboxTrialUnavailableReason.ALL_IN_USE]: "sandbox_trial_all_in_use",
  [SandboxTrialUnavailableReason.DAILY_LIMIT]: "sandbox_trial_daily_limit",
};

export function trialViewOf(status: SandboxTrialStatus | undefined): TrialView {
  switch (status?.state) {
    case SandboxTrialState.AVAILABLE:
      return {
        kind: "offer",
        minutes: Number(status.offerMinutes),
        days: status.offerDays,
        filesKeptDays: status.offerFilesKeptDays,
        aiCreditCents: Number(status.aiCreditCents),
      };
    case SandboxTrialState.ACTIVE:
      return {
        kind: "active",
        minutesRemaining: Number(status.minutesRemaining),
        endsAt: status.endsAt ? timestampDate(status.endsAt) : null,
        filesDeletedAt: status.filesDeletedAt ? timestampDate(status.filesDeletedAt) : null,
        aiCreditCents: Number(status.aiCreditCents),
      };
    case SandboxTrialState.UNAVAILABLE: {
      const refusal = TOLD_REASONS[status.unavailableReason];
      return refusal ? { kind: "blocked", refusal } : HIDDEN_TRIAL;
    }
    default:
      return HIDDEN_TRIAL;
  }
}
