// Copyright (c) 2026 Reliant Labs

/**
 * What the Trace tab says about a GetChatTrace answer, in words: why it is
 * partial, and what one model call (or the totals) cost on which basis.
 * Pure, so the rules (reported and estimated never added, an unknown cost
 * never $0) are tested without rendering.
 */

import {
  ChatTracePartialReason,
  type ChatModelCall,
  type ChatTraceTotals,
} from "@/gen/reliant/v1/chat_trace_pb";

import { formatUsd } from "@/components/Forge/Observability/genai/genaiTrace";

/** One PARTIAL reason, as a person reads it. */
export function partialReasonText(reason: ChatTracePartialReason): string {
  switch (reason) {
    case ChatTracePartialReason.TRACE_EXPIRED:
      return "Steps older than seven days are gone: the span store keeps seven days. Model calls are still listed.";
    case ChatTracePartialReason.SPANS_UNAVAILABLE:
      return "Steps could not be read: this deployment has no span store, or it could not be reached. Model calls are still listed.";
    case ChatTracePartialReason.SPANS_TRUNCATED:
      return "More steps matched than one answer carries: the oldest are shown.";
    case ChatTracePartialReason.SPANS_MISSING:
      return "Model calls were recorded but no steps were found for this chat: its spans were not exported or not kept.";
    case ChatTracePartialReason.CALLS_EXPIRED:
      return "Model calls older than ninety days are gone: per-call usage is kept ninety days.";
    case ChatTracePartialReason.CALLS_TRUNCATED:
      return "More model calls matched than one answer carries: the oldest are shown.";
    default:
      // A reason this build does not know (a newer server): still say something is missing.
      return "Part of this trace is missing.";
  }
}

/** Billionths of a US dollar as dollars. */
export function usdOfNanos(nanos: bigint): number {
  return Number(nanos) / 1e9;
}

export interface CostLabel {
  text: string;
  /** Why the figure is what it is: the cost basis in words. */
  title: string;
  /** The figure is a dollar amount (not "unpriced" or "unknown"). */
  priced: boolean;
}

/**
 * One model call's cost, labelled with its basis. Unset is unknown, never $0;
 * an estimate says so; a subscription or local call is unpriced.
 */
export function callCostLabel(call: Pick<ChatModelCall, "costUsdNanos" | "costBasis">): CostLabel {
  if (call.costUsdNanos === undefined) {
    if (call.costBasis === "unpriced") {
      return { text: "unpriced", title: "A subscription or local model: tokens only, no per-call price", priced: false };
    }
    return {
      text: "cost unknown",
      title: "No cost was recorded for this call: it predates cost recording, or another person paid for it",
      priced: false,
    };
  }
  const usd = formatUsd(usdOfNanos(call.costUsdNanos));
  switch (call.costBasis) {
    case "reported":
      return { text: usd, title: "Reported: the gateway priced this call", priced: true };
    case "estimated":
      return { text: `${usd} est.`, title: "Estimated from the model's list price on the call's date", priced: true };
    case "unpriced":
      return { text: "unpriced", title: "A subscription or local model: tokens only, no per-call price", priced: false };
    default:
      return { text: usd, title: "The cost basis of this call was not recorded", priced: true };
  }
}

export interface TotalCostLine {
  key: "reported" | "estimated" | "unpriced" | "unknown";
  label: string;
  /** A dollar amount, or empty for the count-only lines. */
  amount: string;
  calls: number;
}

/**
 * The totals' cost, one line per basis. Reported and estimated are never
 * added together; each line says how many calls it covers.
 */
export function totalCostLines(t: ChatTraceTotals): TotalCostLine[] {
  const lines: TotalCostLine[] = [];
  if (t.reportedCalls > 0n) {
    lines.push({ key: "reported", label: "Reported", amount: formatUsd(usdOfNanos(t.reportedCostUsdNanos)), calls: Number(t.reportedCalls) });
  }
  if (t.estimatedCalls > 0n) {
    lines.push({ key: "estimated", label: "Estimated", amount: `${formatUsd(usdOfNanos(t.estimatedCostUsdNanos))} est.`, calls: Number(t.estimatedCalls) });
  }
  if (t.unpricedCalls > 0n) {
    lines.push({ key: "unpriced", label: "Unpriced", amount: "", calls: Number(t.unpricedCalls) });
  }
  if (t.unknownCostCalls > 0n) {
    lines.push({ key: "unknown", label: "Cost unknown", amount: "", calls: Number(t.unknownCostCalls) });
  }
  return lines;
}
