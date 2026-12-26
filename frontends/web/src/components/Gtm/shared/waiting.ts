// Copyright (c) 2026 Reliant Labs

/**
 * The GTM work waiting on this person, as a closed menu says it: the nav's
 * own GTM number (navConfig/items.tsx), published by whoever reads the counts
 * (ShellNavBody; MobileShell on the phone's screens) for the buttons that
 * open the nav (ShellNavToggle, MobileMenuButton). Suggestions a person may
 * take up are not waiting: they mark their rows only.
 */

import { useEffect } from "react";
import { create } from "zustand";

import type { GetGtmAttentionResponse } from "@/gen/reliant/v1/gtm_attention_pb";

type WaitingCounts = Pick<GetGtmAttentionResponse, "inReview" | "needsResponse" | "sendsInDoubt">;

export const gtmWaitingCount = (c: WaitingCounts): number => c.inReview + c.sendsInDoubt + c.needsResponse;

/** What a menu button says after its own name; "" when nothing waits. */
export function gtmWaitingAnnouncement(counts: WaitingCounts | undefined): string {
  const n = counts ? gtmWaitingCount(counts) : 0;
  return n > 0 ? `${n} GTM ${n === 1 ? "item" : "items"} waiting for you` : "";
}

export const useGtmWaiting = create<{ announcement: string }>(() => ({ announcement: "" }));

export function usePublishGtmWaiting(counts: WaitingCounts | undefined): void {
  const announcement = gtmWaitingAnnouncement(counts);
  useEffect(() => useGtmWaiting.setState({ announcement }), [announcement]);
}
