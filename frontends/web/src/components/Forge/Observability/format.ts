// Copyright (c) 2025 Reliant Labs

/** Number and time formatting shared by every observability view. */

export {
  formatBytes,
  formatCores,
  formatCount,
  formatDuration,
  formatFigure,
  formatPercent,
  formatRate,
  formatValue,
  type ValueUnit,
} from "@reliantlabs/app-core/format-figure";

/** A log or span timestamp: local wall clock to the millisecond, the date only when it is not today. */
export function formatTimestamp(ms: number, now: number = Date.now()): string {
  const date = new Date(ms);
  const time = date.toLocaleTimeString(undefined, {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hour12: false,
  });
  const millis = String(date.getMilliseconds()).padStart(3, "0");
  const sameDay = new Date(now).toDateString() === date.toDateString();
  if (sameDay) return `${time}.${millis}`;
  const day = date.toLocaleDateString(undefined, { month: "short", day: "numeric" });
  return `${day} ${time}.${millis}`;
}

/** A planned moment (when a silence ends): local wall clock to the minute, the date only when it is not today. */
export function formatWhen(ms: number, now: number = Date.now()): string {
  const date = new Date(ms);
  const time = date.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit", hour12: false });
  if (new Date(now).toDateString() === date.toDateString()) return `today ${time}`;
  return `${date.toLocaleDateString(undefined, { month: "short", day: "numeric" })} ${time}`;
}

/** "3m ago", "2h ago", "4d ago" — for events, where the moment matters less than how recent it is. */
export function formatAgo(ms: number, now: number = Date.now()): string {
  const seconds = Math.max(0, Math.round((now - ms) / 1000));
  if (seconds < 60) return `${seconds}s ago`;
  if (seconds < 3600) return `${Math.round(seconds / 60)}m ago`;
  if (seconds < 86_400) return `${Math.round(seconds / 3600)}h ago`;
  return `${Math.round(seconds / 86_400)}d ago`;
}

/** "in 21d", "in 3h" — or "expired" once it has passed. formatAgo's forward twin. */
export function formatIn(ms: number, now: number = Date.now()): string {
  const seconds = Math.round((ms - now) / 1000);
  if (seconds <= 0) return "expired";
  if (seconds < 3600) return `in ${Math.max(1, Math.round(seconds / 60))}m`;
  if (seconds < 86_400) return `in ${Math.round(seconds / 3600)}h`;
  return `in ${Math.round(seconds / 86_400)}d`;
}
