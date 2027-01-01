// Copyright (c) 2026 Reliant Labs

/**
 * Tasks' words: ids, priorities, lane categories, roles, times and tag names.
 * One place, so every page says a thing the same way. Pure.
 */

import { timestampDate, type Timestamp } from "@bufbuild/protobuf/wkt";

import { WorkClaimRunState, WorkLaneCategory, WorkPriority, WorkWaitKind, type WorkClaim, type WorkLane, type WorkTag, type WorkWait } from "@/gen/reliant/v1/work_pb";

/** A task's short id: `T-214`. */
export function taskNumber(task: { number: bigint }): string {
  return `T-${task.number}`;
}

/** What a `/tasks/<ref>` URL names: a task's number, or its id. */
export function taskRefOf(ref: string): { case: "number"; value: bigint } | { case: "taskId"; value: string } {
  return /^\d+$/.test(ref) ? { case: "number", value: BigInt(ref) } : { case: "taskId", value: ref };
}

export const PRIORITIES: readonly WorkPriority[] = [WorkPriority.URGENT, WorkPriority.HIGH, WorkPriority.MEDIUM, WorkPriority.LOW, WorkPriority.NONE];

const PRIORITY_LABELS: Record<WorkPriority, string> = {
  [WorkPriority.UNSPECIFIED]: "No priority",
  [WorkPriority.URGENT]: "Urgent",
  [WorkPriority.HIGH]: "High",
  [WorkPriority.MEDIUM]: "Medium",
  [WorkPriority.LOW]: "Low",
  [WorkPriority.NONE]: "No priority",
};

export const priorityLabel = (priority: WorkPriority) => PRIORITY_LABELS[priority] ?? "No priority";

export const CATEGORIES: readonly WorkLaneCategory[] = [
  WorkLaneCategory.TRIAGE,
  WorkLaneCategory.READY,
  WorkLaneCategory.IN_PROGRESS,
  WorkLaneCategory.REVIEW,
  WorkLaneCategory.SHIPPING,
  WorkLaneCategory.DONE,
  WorkLaneCategory.DROPPED,
];

/** The categories a task is still open in. */
export const OPEN_CATEGORIES: WorkLaneCategory[] = [
  WorkLaneCategory.TRIAGE,
  WorkLaneCategory.READY,
  WorkLaneCategory.IN_PROGRESS,
  WorkLaneCategory.REVIEW,
  WorkLaneCategory.SHIPPING,
];

const CATEGORY_LABELS: Record<WorkLaneCategory, string> = {
  [WorkLaneCategory.UNSPECIFIED]: "Lane",
  [WorkLaneCategory.TRIAGE]: "Triage",
  [WorkLaneCategory.READY]: "Ready",
  [WorkLaneCategory.IN_PROGRESS]: "In progress",
  [WorkLaneCategory.REVIEW]: "Review",
  [WorkLaneCategory.SHIPPING]: "Shipping",
  [WorkLaneCategory.DONE]: "Done",
  [WorkLaneCategory.DROPPED]: "Dropped",
};

export const categoryLabel = (category: WorkLaneCategory) => CATEGORY_LABELS[category] ?? "Lane";

/** The first lane of a category, in board order. */
export function firstLaneOf(lanes: readonly WorkLane[], category: WorkLaneCategory): WorkLane | undefined {
  return [...lanes].sort((a, b) => a.position - b.position).find((lane) => lane.category === category);
}

/** A role's words: what the holder is doing, and what the history says it did. */
export function roleWords(role: string): { doing: string; being: string; verb: string } {
  switch (role) {
    case "build":
      return { doing: "Building", being: "Being built", verb: "building" };
    case "review":
      return { doing: "Reviewing", being: "Being reviewed", verb: "reviewing" };
    case "fix":
      return { doing: "Fixing", being: "Being fixed", verb: "fixing" };
    case "ship":
      return { doing: "Shipping", being: "Being shipped", verb: "shipping" };
    default: {
      const name = role || "work";
      return { doing: `Working (${name})`, being: `Being worked on (${name})`, verb: `the ${name} role` };
    }
  }
}

/**
 * What the run behind a claim is doing. A claim that doesn't say (a person's,
 * or a run the reader may not read) is shown as going.
 */
export type RunState = "going" | "waiting" | "stopped";

export function runState(claim: Pick<WorkClaim, "runState">): RunState {
  if (claim.runState === WorkClaimRunState.CHAT_WAITING_FOR_INPUT) return "waiting";
  return claim.runState === WorkClaimRunState.STOPPED ? "stopped" : "going";
}

/**
 * Said about the run, never the task: a waiting run's question may be from any
 * of its threads, about something else.
 */
export const RUN_SENTENCE = {
  waiting: "The run is waiting for an answer.",
  stopped: "The run has stopped. It still holds this task.",
} as const;

/** A wait that asks this person: a question or a stopped task, naming them or any member. */
export function asksUser(wait: Pick<WorkWait, "kind" | "onUserId">, userId: string): boolean {
  return (wait.kind === WorkWaitKind.PERSON || wait.kind === WorkWaitKind.ATTEMPTS) && (!wait.onUserId || wait.onUserId === userId);
}

export const dateOf = (ts: Timestamp | undefined): Date | null => (ts ? timestampDate(ts) : null);

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;

const plural = (n: number, one: string) => `${n} ${one}${n === 1 ? "" : "s"}`;

/** How long something has gone on: "12 min", "3 hours", "2 days". */
export function elapsed(since: Date | null, now: number = Date.now()): string {
  if (!since) return "";
  const ms = Math.max(0, now - since.getTime());
  if (ms < HOUR) return `${Math.max(1, Math.floor(ms / MINUTE))} min`;
  if (ms < DAY) return plural(Math.floor(ms / HOUR), "hour");
  return plural(Math.floor(ms / DAY), "day");
}

/** "just now", "4 hours ago", "2 days ago". */
export function ago(since: Date | null, now: number = Date.now()): string {
  if (!since) return "";
  return now - since.getTime() < MINUTE ? "just now" : `${elapsed(since, now)} ago`;
}

const sameDay = (a: Date, b: Date) => a.toDateString() === b.toDateString();

/** A history time: "Today 13:20", "Mon 09:12", "Dec 12, 09:12". */
export function historyTime(at: Date | null, now: number = Date.now()): string {
  if (!at) return "";
  const time = at.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit", hour12: false });
  const today = new Date(now);
  if (sameDay(at, today)) return `Today ${time}`;
  if (now - at.getTime() < 6 * DAY) return `${at.toLocaleDateString(undefined, { weekday: "short" })} ${time}`;
  const year = at.getFullYear() === today.getFullYear() ? undefined : "numeric";
  return `${at.toLocaleDateString(undefined, { month: "short", day: "numeric", year })}, ${time}`;
}

/** A `YYYY-MM-DD` due date as a local day, or null. */
export function dueDate(dueOn: string): Date | null {
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(dueOn);
  return match ? new Date(Number(match[1]), Number(match[2]) - 1, Number(match[3])) : null;
}

/** "Jan 29", and how late it is when it is past and `open`. */
export function dueLabel(dueOn: string, open: boolean, now: number = Date.now()): { text: string; late: boolean } {
  const due = dueDate(dueOn);
  if (!due) return { text: "", late: false };
  const today = new Date(now);
  today.setHours(0, 0, 0, 0);
  const year = due.getFullYear() === today.getFullYear() ? undefined : "numeric";
  const day = due.toLocaleDateString(undefined, { month: "short", day: "numeric", year });
  const days = Math.round((today.getTime() - due.getTime()) / DAY);
  return open && days > 0 ? { text: `${day}, ${plural(days, "day")} late`, late: true } : { text: day, late: false };
}

/** A tag's full name, its parents first: `area/billing`. */
export function tagPath(tags: ReadonlyMap<string, WorkTag>, id: string): string {
  const names: string[] = [];
  const seen = new Set<string>();
  for (let tag = tags.get(id); tag && !seen.has(tag.id); tag = tags.get(tag.parentTagId)) {
    seen.add(tag.id);
    names.unshift(tag.name);
  }
  return names.join("/");
}

/** A pull request link's ref, `owner/name#number`, in its parts; null when it is not one. */
export function parsePullRequestRef(ref: string): { repo: string; number: string } | null {
  const match = /^[^/\s#]+\/([^/\s#]+)#(\d+)$/.exec(ref);
  return match ? { repo: match[1]!, number: match[2]! } : null;
}
