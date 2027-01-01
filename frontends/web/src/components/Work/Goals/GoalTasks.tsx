// Copyright (c) 2026 Reliant Labs

/**
 * A goal's own tasks (direct_goal_only: the goals inside it list theirs), the
 * open ones first and the done ones on request.
 */

import { useState, type CSSProperties } from "react";

import { WorkLaneCategory, type WorkTask } from "@/gen/reliant/v1/work_pb";
import { useListWorkTasksInfinite } from "@/hooks/work-service-hooks_gen";
import { cn } from "@/lib/utils";

import { LaneIcon, RunIcon } from "../shared/icons";
import { OPEN_CATEGORIES } from "../shared/model";
import { LIVE, useLanes } from "../shared/queries";
import { HELD_WORDS, workingWords } from "../shared/status";
import { FOCUS_RING, Loading, TaskTitleLink } from "../shared/ui";

const PAGE_SIZE = 20;

function useGoalTasks(orgId: string, goalId: string, categories: WorkLaneCategory[]) {
  const q = useListWorkTasksInfinite({ orgId, goalId, directGoalOnly: true, categories, pageSize: PAGE_SIZE }, { ...LIVE, enabled: !!orgId });
  return { q, tasks: q.data?.pages.flatMap((page) => page.tasks) ?? [], total: q.data?.pages[0]?.totalCount ?? 0 };
}

export function GoalTasks({
  orgId,
  goalId,
  indent = 0,
  empty,
  statusClassName = "sm:w-72",
}: {
  orgId: string;
  goalId: string;
  indent?: number;
  empty?: string;
  /** How wide each task's status is: the goals tree lines it up under its columns. */
  statusClassName?: string;
}) {
  const { byId: lanes } = useLanes(orgId);
  const open = useGoalTasks(orgId, goalId, OPEN_CATEGORIES);
  const done = useGoalTasks(orgId, goalId, [WorkLaneCategory.DONE]);
  const [showDone, setShowDone] = useState(false);
  // Half the tree's indent on a phone, where the titles need the width.
  const pad = { "--indent": `${indent}rem` } as CSSProperties;
  const padded = "pl-[var(--indent)] max-sm:pl-[calc(var(--indent)/2)]";

  if (open.q.isPending) return <div style={pad} className={padded}><Loading label="Reading this goal's tasks" rows={2} /></div>;
  if (open.q.isError && !open.q.data) {
    return (
      <p role="alert" style={pad} className={cn("py-1 text-ui text-muted-foreground", padded)}>
        Couldn&apos;t read the tasks.{" "}
        <button type="button" onClick={() => void open.q.refetch()} className={cn("text-primary-ink hover:underline", FOCUS_RING)}>
          Try again
        </button>
      </p>
    );
  }

  const status = (task: WorkTask) => {
    const working = workingWords(task);
    if (working) {
      return (
        <>
          <RunIcon state={working.state} />
          {working.state === "going" ? `${working.doing}, ${working.since}` : HELD_WORDS[working.state]}
        </>
      );
    }
    return lanes.get(task.laneId)?.name;
  };

  const rows = [...open.tasks, ...(showDone ? done.tasks : [])];
  return (
    <ul>
      {rows.map((task) => (
        <li key={task.id} style={pad} className={cn("flex items-start gap-2 py-1.5 sm:items-center sm:gap-3", padded)}>
          <LaneIcon category={task.category} decorative={false} className="max-sm:mt-1" />
          <div className="flex min-w-0 flex-1 flex-col gap-x-3 sm:flex-row sm:items-center">
            <TaskTitleLink task={task} className="min-w-0 flex-1" />
            <span className={cn("flex shrink-0 items-center gap-1.5 text-ui text-muted-foreground", statusClassName)}>{status(task)}</span>
          </div>
        </li>
      ))}
      {rows.length === 0 && done.total === 0 && empty && (
        <li style={pad} className={cn("py-1.5 text-ui text-muted-foreground", padded)}>
          {empty}
        </li>
      )}
      {open.q.hasNextPage && (
        <li style={pad} className={padded}>
          <button type="button" onClick={() => void open.q.fetchNextPage()} className={cn("py-1.5 text-ui text-muted-foreground hover:text-foreground", FOCUS_RING)}>
            Show {open.total - open.tasks.length} more open
          </button>
        </li>
      )}
      {done.total > 0 && (
        <li style={pad} className={padded}>
          <button type="button" aria-expanded={showDone} onClick={() => setShowDone(!showDone)} className={cn("py-1.5 text-ui text-muted-foreground hover:text-foreground", FOCUS_RING)}>
            {showDone ? "Hide" : "Show"} {done.total} done
          </button>
        </li>
      )}
      {showDone && done.q.hasNextPage && (
        <li style={pad} className={padded}>
          <button type="button" onClick={() => void done.q.fetchNextPage()} className={cn("py-1.5 text-ui text-muted-foreground hover:text-foreground", FOCUS_RING)}>
            Show more done
          </button>
        </li>
      )}
    </ul>
  );
}
