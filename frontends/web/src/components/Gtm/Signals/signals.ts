// Copyright (c) 2026 Reliant Labs

/** The Signals page's vocabulary: sources, statuses, draft kinds and monitor fields. */

import {
  GtmSignalDraftKind,
  GtmSignalMonitorStatus,
  GtmSignalSource,
  GtmSignalStatus,
  type GtmSignal,
  type GtmSignalMonitor,
} from "@/gen/reliant/v1/gtm_signals_pb";

export const SOURCE_LABEL: Record<GtmSignalSource, string> = {
  [GtmSignalSource.UNSPECIFIED]: "Unknown",
  [GtmSignalSource.HN]: "Hacker News",
  [GtmSignalSource.LOBSTERS]: "Lobsters",
  [GtmSignalSource.STACKEXCHANGE]: "Stack Exchange",
  [GtmSignalSource.EMAIL_ALERT]: "Email alert",
  [GtmSignalSource.MANUAL]: "Pasted",
  [GtmSignalSource.PRODUCT]: "Product",
  [GtmSignalSource.INTEGRATION]: "Integration",
};

/** The statuses a person filters the inbox by. */
export const INBOX_STATUSES: { id: GtmSignalStatus; label: string }[] = [
  { id: GtmSignalStatus.NEW, label: "New" },
  { id: GtmSignalStatus.REPLIED, label: "Replied" },
  { id: GtmSignalStatus.DISMISSED, label: "Dismissed" },
];

/** The sources a person filters the inbox by. */
export const INBOX_SOURCES: GtmSignalSource[] = [
  GtmSignalSource.HN,
  GtmSignalSource.LOBSTERS,
  GtmSignalSource.STACKEXCHANGE,
  GtmSignalSource.EMAIL_ALERT,
  GtmSignalSource.MANUAL,
];

export const TALKING_POINTS_LABEL =
  "Talking points — write your own reply; Hacker News asks for no generated text";

/** What heads a signal's draft: talking points (Hacker News) or a reply to adapt. */
export function draftLabel(signal: Pick<GtmSignal, "draftKind">): string {
  return signal.draftKind === GtmSignalDraftKind.TALKING_POINTS
    ? TALKING_POINTS_LABEL
    : "Draft reply — adapt it before you post";
}

/** "0.86" → "86"; unscored is "—". */
export function scoreLabel(score: number | undefined): string {
  return score === undefined ? "—" : String(Math.round(score * 100));
}

/** "3h ago", "2d ago": how old a thread is. */
export function ageLabel(ms: number, now = Date.now()): string {
  if (!ms) return "";
  const mins = Math.max(0, Math.round((now - ms) / 60_000));
  if (mins < 60) return `${mins}m ago`;
  const hours = Math.round(mins / 60);
  if (hours < 48) return `${hours}h ago`;
  return `${Math.round(hours / 24)}d ago`;
}

/** A reply's URL a person gives: https only (UpdateSignal refuses anything else). */
export const isHttpsUrl = (url: string) => /^https:\/\/\S+$/.test(url.trim());

/** The query-list key a monitor's Hacker News queries live under. */
export const HN_KEY = "hn";

export const hnQueries = (monitor: Pick<GtmSignalMonitor, "queries">) =>
  monitor.queries[HN_KEY]?.queries ?? [];

export const MONITOR_STATUS_LABEL: Record<GtmSignalMonitorStatus, string> = {
  [GtmSignalMonitorStatus.UNSPECIFIED]: "Unknown",
  [GtmSignalMonitorStatus.ACTIVE]: "On",
  [GtmSignalMonitorStatus.PAUSED]: "Paused",
};

/** "one\n two \n\n" → ["one", "two"]: one entry per line. */
export const linesOf = (text: string) => [
  ...new Set(
    text
      .split("\n")
      .map((l) => l.trim())
      .filter(Boolean),
  ),
];
