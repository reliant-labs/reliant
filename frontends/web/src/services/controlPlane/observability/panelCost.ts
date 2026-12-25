// Copyright (c) 2025 Reliant Labs

/**
 * When a panel's read is costly enough to say so. A panel's answer carries what
 * it cost ClickHouse (QueryPanelResponse.cost); a slow or heavy one is marked on
 * its card and in the panel editor's preview, and is not refreshed on a timer.
 */

import type { PanelReadCost } from "./types";

/** A read this slow is a slow panel: under a quarter of the console's 14s read budget is left for the rest of the page. */
export const SLOW_PANEL_MS = 3_000;

/**
 * A heavy panel spends the org's hourly read quota, and the shared ClickHouse, fast. Judged on rows first:
 * the console's panels read under 33M rows each, the heaviest dashboards (Speed Insights) ~125M, and nothing
 * between (prod system.query_log, 2026-12-05..19). Rows do not depend on how ClickHouse counts bytes.
 */
export const HEAVY_PANEL_ROWS = 100_000_000;

/**
 * Bytes catch what rows cannot: a panel that reads an ordinary number of rows but looks a map key up on every
 * one (the 2026-12-17 product-errors panels: 25M rows, 4-4.5 GiB, cancelled at 14s). Set high because
 * ClickHouse 26.8.37+ counts a Map subscript as the whole map's uncompressed size (ClickHouse#124553): the
 * same query reports 2.7-6.6x more bytes, up to 35x. Ordinary panels read at most 235 MiB before that change.
 */
export const HEAVY_PANEL_BYTES = 10 * 1024 ** 3;

/** Why a read is costly: slow, heavy, or both. */
export interface PanelCostVerdict {
  slow: boolean;
  heavy: boolean;
}

/** The verdict on a read, or null when it was neither slow nor heavy (or its cost is unknown). */
export function costVerdict(cost: PanelReadCost | undefined): PanelCostVerdict | null {
  if (!cost) return null;
  const slow = cost.elapsedMs > SLOW_PANEL_MS;
  const heavy = cost.readRows > HEAVY_PANEL_ROWS || cost.readBytes > HEAVY_PANEL_BYTES;
  return slow || heavy ? { slow, heavy } : null;
}

/** A panel's auto-refresh: none while its last read was costly; it is refreshed on demand instead. */
export function refreshIntervalOf(cost: PanelReadCost | undefined, interval: number | false): number | false {
  return costVerdict(cost) ? false : interval;
}
