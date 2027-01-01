// Copyright (c) 2026 Reliant Labs

/** What a task is doing now, in one line each: who holds it, what it waits for. */

import { Hourglass, UserRound } from "lucide-react";

import { WorkClaimHolderKind, WorkWaitKind, type WorkTask, type WorkWait } from "@/gen/reliant/v1/work_pb";
import { cn } from "@/lib/utils";

import { RunIcon } from "./icons";
import { asksUser, dateOf, elapsed, roleWords, runState, taskNumber, type RunState } from "./model";
import type { Who } from "./people";

/** The wait to name: the one asking the reader, else the first. */
export function mainWait(task: Pick<WorkTask, "openWaits">, selfId: string): { wait: WorkWait; mine: boolean } | null {
  const asking = task.openWaits.find((wait) => asksUser(wait, selfId));
  if (asking) return { wait: asking, mine: true };
  const first = task.openWaits[0];
  return first ? { wait: first, mine: false } : null;
}

/** What it waits for, in a few words: "you", "Priya", "T-210", or the condition. */
export function waitSubject(wait: WorkWait, who: Who): string {
  if (wait.kind === WorkWaitKind.TASK) return wait.onTask ? taskNumber(wait.onTask) : "another task";
  if (wait.kind === WorkWaitKind.CONDITION) return wait.note;
  if (!wait.onUserId) return "a person";
  return wait.onUserId === who.selfId ? "you" : who.personName(wait.onUserId);
}

/**
 * The claims to speak for a task: those being worked, else those whose run
 * waits, else those whose run stopped.
 */
export function workingWords(task: Pick<WorkTask, "activeClaims">): { state: RunState; doing: string; since: string; person: boolean } | null {
  for (const state of ["going", "waiting", "stopped"] as const) {
    const claims = task.activeClaims.filter((claim) => runState(claim) === state);
    const claim = claims[0];
    if (!claim) continue;
    const doing = [...new Set(claims.map((held) => roleWords(held.role).doing))].join(", ");
    return { state, doing, since: elapsed(dateOf(claim.createdAt)), person: claim.holderKind === WorkClaimHolderKind.PERSON };
  }
  return null;
}

/** In place of "Building · 12 min": a claim's age says nothing about a run that isn't moving. */
export const HELD_WORDS = { waiting: "Run waiting for an answer", stopped: "Run stopped, task still held" } as const;

/** A card's status lines (the board). */
export function StatusLines({ task, who }: { task: WorkTask; who: Who }) {
  const working = workingWords(task);
  const waiting = mainWait(task, who.selfId);
  if (!working && !waiting) return null;
  let waitText = "";
  if (waiting) {
    const { wait, mine } = waiting;
    const failed = wait.kind === WorkWaitKind.ATTEMPTS ? `Failed ${wait.failureCount || 3} times, ` : "";
    waitText = mine ? `${failed}${failed ? "w" : "W"}aiting on you` : `${failed}${failed ? "w" : "W"}aiting on ${waitSubject(wait, who)}`;
  }
  return (
    <div className="space-y-1 text-meta">
      {working && (
        <p className="flex items-center gap-1.5 text-foreground">
          {working.person ? <UserRound className="size-3.5 shrink-0 text-info" aria-hidden="true" /> : <RunIcon state={working.state} />}
          {working.state === "going" ? `${working.doing} · ${working.since}` : HELD_WORDS[working.state]}
        </p>
      )}
      {waiting && (
        <p className={cn("flex items-start gap-1.5", waiting.mine ? "text-foreground" : "text-muted-foreground")}>
          <Hourglass className={cn("mt-px size-3.5 shrink-0", waiting.mine && "text-warning")} aria-hidden="true" />
          <span className="line-clamp-2 min-w-0 break-words">{waitText}</span>
        </p>
      )}
    </div>
  );
}

/**
 * A row's status (the list), one thing only: a wait asking the reader, else the
 * work going on, else the wait.
 */
export function StatusInline({ task, who, className }: { task: WorkTask; who: Who; className?: string }) {
  const waiting = mainWait(task, who.selfId);
  const working = workingWords(task);
  if (working && !waiting?.mine) {
    return (
      <span className={cn("flex shrink-0 items-center gap-1.5 text-meta text-muted-foreground", className)}>
        {!working.person && <RunIcon state={working.state} />}
        {working.state === "going" ? `${working.doing} ${working.since}` : HELD_WORDS[working.state]}
      </span>
    );
  }
  if (!waiting) return null;
  return (
    <span className={cn("flex min-w-0 items-center gap-1.5 text-meta", waiting.mine ? "text-foreground" : "text-muted-foreground", className)}>
      <Hourglass className={cn("size-3.5 shrink-0", waiting.mine && "text-warning")} aria-hidden="true" />
      <span className="sr-only">Waiting on </span>
      <span className="max-w-40 truncate">{waiting.mine ? "You" : waitSubject(waiting.wait, who)}</span>
    </span>
  );
}
