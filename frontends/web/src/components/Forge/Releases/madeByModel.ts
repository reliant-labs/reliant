// Copyright (c) 2026 Reliant Labs

/**
 * The "Made by" column's words (MadeBy.tsx): which pull request a commit is,
 * and what one contribution's cost may honestly be called.
 */

import type { ChangeCost } from "@/gen/reliant/v1/change_attribution_pb";

import { formatUsd } from "../Observability/Dashboards/organizationUsageModel";

/**
 * The pull request a commit's subject names, as GitHub writes it: a merge
 * commit's "Merge pull request #12 from …", or a squash merge's trailing
 * "(#12)". The rule forge reads a release's changes with. null: it names none.
 */
export function pullRequestOf(subject: string): number | null {
  const match = /^Merge pull request #([1-9][0-9]{0,8}) from /.exec(subject) ?? /\(#([1-9][0-9]{0,8})\)\s*$/.exec(subject);
  return match ? Number(match[1]) : null;
}

/** A release's recorded repository ("github.com/acme/shop") as GitHub's owner/name; null for any other host. */
export function gitHubRepository(repo: string): string | null {
  return /^github\.com\/([^/\s]+\/[^/\s]+)$/i.exec(repo)?.[1] ?? null;
}

/** A contribution's cost in a few words, and what they leave out in a sentence. */
export function costWords(cost: ChangeCost): { text: string; detail: string } {
  if (cost.usdNanos === undefined) {
    return { text: "cost unknown", detail: "No price is recorded for its model calls (a subscription or a local model has none)." };
  }
  const missing = cost.partial || cost.callsWithoutPrice > 0n;
  const words = [`${missing ? "at least " : ""}${formatUsd(cost.usdNanos)}`];
  const detail = ["What its model calls cost."];
  if (cost.orgPaidOnly) {
    words.push("org-paid");
    detail.push("Only what the organization paid is counted.");
  }
  if (cost.shared) {
    words.push("shared");
    detail.push("The same work opened several pull requests: this is an even share.");
  }
  if (cost.partial) detail.push("Its oldest calls are no longer recorded.");
  if (cost.callsWithoutPrice > 0n) detail.push(`${cost.callsWithoutPrice.toLocaleString("en-US")} of its calls have no known price.`);
  return { text: words.join(", "), detail: detail.join(" ") };
}
