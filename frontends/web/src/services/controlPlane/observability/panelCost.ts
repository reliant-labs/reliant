// Copyright (c) 2025 Reliant Labs

/**
 * When a panel's read is costly enough to say so. A panel's answer carries what
 * it cost ClickHouse (QueryPanelResponse.cost); a slow or heavy one is marked on
 * its card and in the panel editor's preview, and is not refreshed on a timer.
 */

import type { PanelReadCost } from "./types";

/** A read this slow is a slow panel: under a quarter of the console's 14s read budget is left for the rest of the page. */
export const SLOW_PANEL_MS = 3_000;

/** A read this heavy (1 GiB) is a heavy panel: it spends the org's hourly read quota, and the shared ClickHouse, fast. */
export const HEAVY_PANEL_BYTES = 1024 ** 3;

/** Why a read is costly: slow, heavy, or both. */
export interface PanelCostVerdict {
  slow: boolean;
  heavy: boolean;
}

/** The verdict on a read, or null when it was neither slow nor heavy (or its cost is unknown). */
export function costVerdict(cost: PanelReadCost | undefined): PanelCostVerdict | null {
  if (!cost) return null;
  const slow = cost.elapsedMs > SLOW_PANEL_MS;
  const heavy = cost.readBytes > HEAVY_PANEL_BYTES;
  return slow || heavy ? { slow, heavy } : null;
}

/** A panel's auto-refresh: none while its last read was costly; it is refreshed on demand instead. */
export function refreshIntervalOf(cost: PanelReadCost | undefined, interval: number | false): number | false {
  return costVerdict(cost) ? false : interval;
}
