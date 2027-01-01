// Copyright (c) 2026 Reliant Labs

/**
 * Tasks' marks: a lane's category, a priority, who is on it. Each is named for
 * a screen reader, unless the words beside it already say it (`decorative`).
 */

import { Bot, CirclePause, MessageCircleQuestion } from "lucide-react";

import { WorkAssigneeKind, WorkLaneCategory, WorkPriority, type WorkAssignee } from "@/gen/reliant/v1/work_pb";
import { cn } from "@/lib/utils";

import { categoryLabel, priorityLabel, type RunState } from "./model";
import type { Who } from "./people";

const named = (label: string, decorative: boolean) =>
  decorative ? ({ "aria-hidden": true } as const) : ({ role: "img", "aria-label": label } as const);

/** A ring that fills as the work moves along: dashed, empty, a third, two thirds, up, ticked, crossed. */
export function LaneIcon({ category, decorative = true, className }: { category: WorkLaneCategory; decorative?: boolean; className?: string }) {
  return (
    <svg
      {...named(categoryLabel(category), decorative)}
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.6}
      strokeLinecap="round"
      strokeLinejoin="round"
      className={cn("size-3.5 shrink-0", category === WorkLaneCategory.DONE ? "text-success" : "text-muted-foreground", className)}
    >
      <circle cx="8" cy="8" r="6.2" strokeDasharray={category === WorkLaneCategory.TRIAGE ? "2.4 2.47" : undefined} />
      {category === WorkLaneCategory.IN_PROGRESS && <path d="M8 8V4.6A3.4 3.4 0 0 1 10.9 9.7Z" fill="currentColor" stroke="none" />}
      {category === WorkLaneCategory.REVIEW && <path d="M8 8V4.6A3.4 3.4 0 1 1 5.1 9.7Z" fill="currentColor" stroke="none" />}
      {category === WorkLaneCategory.SHIPPING && <path d="M8 11V5.4M5.6 7.6 8 5.2l2.4 2.4" />}
      {category === WorkLaneCategory.DONE && <path d="m5.4 8.2 1.8 1.8 3.5-3.8" />}
      {category === WorkLaneCategory.DROPPED && <path d="m6 6 4 4m0-4-4 4" />}
    </svg>
  );
}

const BARS: Partial<Record<WorkPriority, number>> = { [WorkPriority.HIGH]: 3, [WorkPriority.MEDIUM]: 2, [WorkPriority.LOW]: 1 };

/** Urgent is a red mark; high, medium and low are three, two and one bar; none draws nothing but keeps its place. */
export function PriorityIcon({ priority, decorative = false, className }: { priority: WorkPriority; decorative?: boolean; className?: string }) {
  const classes = cn("size-3.5 shrink-0", className);
  if (priority === WorkPriority.URGENT) {
    return (
      <svg {...named("Urgent", decorative)} viewBox="0 0 16 16" className={cn(classes, "text-destructive")}>
        <rect x="1" y="1" width="14" height="14" rx="4" fill="currentColor" />
        <path d="M8 4.4v4.2" className="stroke-background" strokeWidth="1.9" strokeLinecap="round" />
        <circle cx="8" cy="11.4" r="1.1" className="fill-background" />
      </svg>
    );
  }
  const bars = BARS[priority];
  if (!bars) return <span className={classes} {...named(priorityLabel(priority), decorative)} />;
  return (
    <svg {...named(`${priorityLabel(priority)} priority`, decorative)} viewBox="0 0 16 16" className={cn(classes, "text-foreground")}>
      {[0, 1, 2].map((i) => (
        <rect key={i} x={1.5 + i * 4.8} y={10 - i * 4} width="3.4" height={4 + i * 4} rx="1" fill="currentColor" opacity={i < bars ? 0.8 : 0.22} />
      ))}
    </svg>
  );
}

/** Work going on now: a turning arc (still for a reader who asked for less motion). */
export function RunIcon({ state, className }: { state: RunState; className?: string }) {
  if (state === "going") return <LiveSpinner className={className} />;
  const Icon = state === "waiting" ? MessageCircleQuestion : CirclePause;
  return <Icon className={cn("size-3.5 shrink-0 text-muted-foreground", className)} aria-hidden="true" />;
}

export function LiveSpinner({ label, className }: { label?: string; className?: string }) {
  return (
    <svg
      {...named(label ?? "", !label)}
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.8}
      strokeLinecap="round"
      className={cn("size-3.5 shrink-0 animate-spin text-info [animation-duration:1.6s] motion-reduce:animate-none", className)}
    >
      <path d="M14 8a6 6 0 1 1-4.2-5.7" />
    </svg>
  );
}

export function PersonAvatar({ name, className }: { name: string; className?: string }) {
  return (
    <span aria-hidden="true" className={cn("inline-flex size-5 shrink-0 items-center justify-center rounded-full bg-foreground/10 text-meta font-semibold leading-none text-foreground", className)}>
      {name.trim().charAt(0).toUpperCase() || "?"}
    </span>
  );
}

export function AgentAvatar({ className }: { className?: string }) {
  return (
    <span aria-hidden="true" className={cn("inline-flex size-5 shrink-0 items-center justify-center rounded-md bg-foreground/10 text-muted-foreground", className)}>
      <Bot className="size-3.5" />
    </span>
  );
}

/** An assignee as its mark alone, named for a screen reader and on hover. */
export function AssigneeMark({ assignee, who }: { assignee: WorkAssignee | undefined; who: Who }) {
  if (assignee?.kind === WorkAssigneeKind.PERSON) {
    const label = `Assigned to ${who.personName(assignee.id)}`;
    return (
      <span role="img" aria-label={label} title={label} className="inline-flex">
        <PersonAvatar name={who.personInitialName(assignee.id)} />
      </span>
    );
  }
  if (assignee?.kind === WorkAssigneeKind.AGENT) {
    const label = `Assigned to ${who.agentName(assignee.id)}`;
    return (
      <span role="img" aria-label={label} title={label} className="inline-flex">
        <AgentAvatar />
      </span>
    );
  }
  return <span aria-hidden="true" className="inline-block size-5 shrink-0" />;
}
