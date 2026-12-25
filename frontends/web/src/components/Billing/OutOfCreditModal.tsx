/**
 * The one interruption this feature is allowed.
 *
 * ── Why a modal here and nowhere else ─────────────────────────────────
 *
 * At a zero balance the next request actually fails. That is a categorically
 * different thing from "running low", which the ambient indicator handles
 * without ever taking the screen: low credit is information, an empty wallet is
 * a stop. Interrupting for the former would train people to dismiss the latter.
 *
 * It fires once per session. A modal that reappears on every render — or every
 * navigation — is one people learn to close without reading, which defeats the
 * only surface allowed to interrupt.
 *
 * ── Why auto-recharge is offered HERE ─────────────────────────────────
 *
 * This is the first moment the offer can be made with EVIDENCE. Onboarding's
 * amount picker had to ask "how much credit do you want?" of someone who had
 * never run a request and had no basis to answer. By now we know what they
 * actually spend, so the offer arrives with their own numbers attached: their
 * observed daily burn, and how long the suggested amount would last them.
 *
 * The rule is armed through the EXISTING server-side auto-recharge
 * (`SetCurrentUserWalletAutoRecharge`), not a reimplementation. That service
 * owns the parts that are easy to get wrong and expensive to get wrong twice —
 * the double-charge guards, the mandatory monthly ceiling, the decline ladder.
 *
 * ── What it never does ────────────────────────────────────────────────
 *
 * Charge anything on its own. Arming a rule and taking money are different
 * acts. "Add credit" opens the embedded top-up checkout HERE, over the work
 * that ran out — the user's own click, their own card — instead of sending
 * them to the billing page and leaving them there. Setting up auto-recharge
 * without a saved card is a settings change, so that one goes to billing,
 * carrying the way back.
 */

import { useState } from "react";
import { AlertCircle, CheckCircle2, Wallet } from "lucide-react";

import { useGoToBilling } from "@/hooks/useGoToBilling";
import { InlineCreditTopup } from "./InlineCreditTopup";

import Modal from "@/components/forge-ui/modal";
// The sizing rule is shared with the billing page's auto-recharge control.
// Two copies would be free to recommend different numbers for one account.
import {
  formatCentsAsDollars,
  suggestRecharge,
} from "@/components/Settings/cloud/billingUtils";
import {
  useSetWalletAutoRecharge,
  useWalletAutoRecharge,
} from "@/hooks/useCloudBillingQueries";
import { cn } from "@/lib/utils";

export interface OutOfCreditModalProps {
  isOpen: boolean;
  onClose: () => void;
  /** Observed daily burn, used to size the offer. Null when unmeasurable. */
  dailySpendUsd: number | null;
}

export function OutOfCreditModal({
  isOpen,
  onClose,
  dailySpendUsd,
}: OutOfCreditModalProps) {
  const autoRechargeQ = useWalletAutoRecharge(isOpen);
  const setAutoRecharge = useSetWalletAutoRecharge();
  const [error, setError] = useState("");

  const suggestion = suggestRecharge(dailySpendUsd);
  const savedCard = autoRechargeQ.data?.paymentMethod;
  const alreadyArmed = autoRechargeQ.data?.autoRecharge?.enabled ?? false;

  const openBilling = useGoToBilling("credit");
  const goToBilling = () => {
    onClose();
    openBilling();
  };
  // "pick" → the offer; "topup" → the embedded checkout; "done" → settled.
  const [stage, setStage] = useState<"pick" | "topup" | "done">("pick");

  const armAutoRecharge = async () => {
    setError("");
    try {
      await setAutoRecharge.mutateAsync({
        enabled: true,
        thresholdCents: suggestion.thresholdCents,
        amountCents: suggestion.amountCents,
        maxPerMonthCents: suggestion.maxPerMonthCents,
      });
      // Arming does not add credit — the rule fires on the NEXT balance check.
      // The user still needs a top-up now, so open it here.
      setStage("topup");
    } catch (err) {
      setError(
        err instanceof Error
          ? err.message.replace(/^\[[a-z_]+\]\s*/i, "")
          : "We couldn't turn on auto-recharge.",
      );
    }
  };

  return (
    <Modal
      open={isOpen}
      onClose={onClose}
      size="md"
      title={
        <span className="flex items-center gap-3">
          <AlertCircle className="h-5 w-5 shrink-0 text-destructive-ink" aria-hidden="true" />
          You&apos;re out of AI credit
        </span>
      }
    >
      <div className="space-y-5 p-1">
        <p className="text-sm text-muted-foreground">
          Your balance is empty, so new requests to Reliant&apos;s models will
          fail until you add credit.
        </p>

        {/* The user's OWN numbers. This is the information the onboarding
            amount-picker could not have had, and it is what makes the offer
            below a recommendation rather than a guess. */}
        {dailySpendUsd !== null && (
          <dl
            className="space-y-1.5 rounded-lg border border-border/60 bg-background px-4 py-3 text-sm"
            data-testid="out-of-credit-usage"
          >
            <div className="flex items-center justify-between">
              <dt className="text-muted-foreground">Your recent usage</dt>
              <dd className="font-medium text-foreground">
                {formatCentsAsDollars(Math.round(dailySpendUsd * 100))}/day
              </dd>
            </div>
            <div className="flex items-center justify-between">
              <dt className="text-muted-foreground">
                {formatCentsAsDollars(suggestion.amountCents)} would last about
              </dt>
              <dd className="font-medium text-foreground">
                {Math.max(
                  Math.floor(suggestion.amountCents / 100 / dailySpendUsd),
                  1,
                )}{" "}
                days
              </dd>
            </div>
          </dl>
        )}

        {stage === "done" ? (
          <div className="flex items-start gap-3 rounded-lg border border-emerald-500/30 bg-emerald-500/5 p-4" role="status">
            <CheckCircle2 className="mt-0.5 h-4 w-4 text-emerald-500" aria-hidden="true" />
            <p className="text-sm text-foreground">Credit added. Your chats that ran out of credit will continue.</p>
          </div>
        ) : stage === "topup" ? (
          <InlineCreditTopup defaultAmountCents={suggestion.amountCents} onDone={() => setStage("done")} />
        ) : (
          <button
            onClick={() => setStage("topup")}
            className="w-full rounded-lg bg-primary px-4 py-2.5 text-sm font-semibold text-primary-foreground transition-colors hover:bg-primary/90"
            data-testid="out-of-credit-topup"
          >
            Add credit
          </button>
        )}

        {/* Auto-recharge: offered, never assumed. It is off unless the user
            presses this, and it is not offered at all when it is already on. */}
        {!alreadyArmed && stage === "pick" && (
          <div className="space-y-2 rounded-lg border border-border p-4">
            <div className="flex items-start gap-2">
              <Wallet
                className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground"
                aria-hidden
              />
              <div className="space-y-1">
                <p className="text-sm font-medium text-foreground">
                  Never run out again
                </p>
                <p className="text-xs text-muted-foreground">
                  {savedCard
                    ? `Top up ${formatCentsAsDollars(suggestion.amountCents)} automatically from your ${savedCard.brand} ···· ${savedCard.last4} when your balance drops below ${formatCentsAsDollars(suggestion.thresholdCents)}. Capped at ${formatCentsAsDollars(suggestion.maxPerMonthCents)} a month — you can change or turn this off any time.`
                    : "Add a card in billing settings to turn on automatic top-ups."}
                </p>
              </div>
            </div>

            {error && (
              <p className="text-xs text-destructive-ink" role="alert">
                {error}
              </p>
            )}

            <button
              onClick={savedCard ? () => void armAutoRecharge() : goToBilling}
              disabled={setAutoRecharge.isPending}
              className={cn(
                "w-full rounded-lg border border-border px-4 py-2 text-sm font-medium transition-colors",
                setAutoRecharge.isPending
                  ? "cursor-not-allowed text-muted-foreground"
                  : "text-foreground hover:bg-accent",
              )}
              data-testid="out-of-credit-autorecharge"
            >
              {setAutoRecharge.isPending
                ? "Turning on…"
                : savedCard
                  ? "Turn on auto-recharge"
                  : "Set up auto-recharge"}
            </button>
          </div>
        )}

        <button
          onClick={onClose}
          className="w-full text-center text-xs text-muted-foreground transition-colors hover:text-foreground"
        >
          {stage === "done" ? "Continue" : "Not now"}
        </button>
      </div>
    </Modal>
  );
}
