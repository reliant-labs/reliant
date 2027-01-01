// Copyright (c) 2026 Reliant Labs

/**
 * The goals as a tree (`/tasks/goals`): each with how many of its tasks, and
 * of the goals inside it, are done. Opening one shows the goals inside it and
 * its own tasks. What is open and filtered is in the URL.
 */

import { ChevronDown, ChevronRight, CircleCheck, Hourglass, ListFilter, Plus, Target } from "lucide-react";

import type { CSSProperties } from "react";

import Button from "@/components/forge-ui/button";
import EmptyState from "@/components/forge-ui/empty_state";
import Link from "@/components/forge-ui/link";
import Popover from "@/components/forge-ui/popover";
import ProgressBar from "@/components/forge-ui/progress_bar";
import { WorkWaitScope, type WorkGoal } from "@/gen/reliant/v1/work_pb";
import { useListWorkWaits } from "@/hooks/work-service-hooks_gen";
import { goalPath, taskPath } from "@/lib/paths";
import { cn } from "@/lib/utils";

import { PersonAvatar } from "../shared/icons";
import { dueLabel, taskNumber } from "../shared/model";
import { useWho, type Who } from "../shared/people";
import { PersonPicker, TagPicker } from "../shared/pickers";
import { LIVE, useGoals, useTags } from "../shared/queries";
import { useWorkScope } from "../shared/scope";
import { useWorkSearch } from "../shared/search";
import { FOCUS_RING, LoadError, Loading } from "../shared/ui";
import { useWorkOrgId, WorkShell } from "../shared/WorkShell";
import { GoalTasks } from "./GoalTasks";
import { NewGoalDialog } from "./NewGoalDialog";

export function GoalsPage() {
  return (
    <WorkShell area="goals" testId="work-goals">
      <Goals />
    </WorkShell>
  );
}

const NONE_OPEN = "-";

function Goals() {
  const orgId = useWorkOrgId();
  const who = useWho(orgId);
  const { set, text, flag } = useWorkSearch();
  const scope = useWorkScope();
  const tagId = text("taskTag");
  const ownerId = text("owner");
  const { goals, isPending, error, refetch } = useGoals(orgId, { tagId: tagId || undefined });
  const mine = useListWorkWaits({ orgId, scope: WorkWaitScope.MINE, pageSize: 200 }, { ...LIVE, enabled: !!orgId });

  const shown = ownerId ? goals.filter((goal) => goal.ownerUserId === ownerId) : goals;
  const shownIds = new Set(shown.map((goal) => goal.id));
  // A goal whose parent is filtered out stands at the top.
  const parentOf = (goal: WorkGoal) => (shownIds.has(goal.parentGoalId) ? goal.parentGoalId : "");
  const children = new Map<string, WorkGoal[]>();
  for (const goal of shown) children.set(parentOf(goal), [...(children.get(parentOf(goal)) ?? []), goal]);
  const roots = children.get("") ?? [];

  const openText = text("open");
  const open = new Set(
    openText ? openText.split(",").filter((id) => id !== NONE_OPEN) : roots.filter((goal) => children.has(goal.id)).map((goal) => goal.id),
  );
  const toggle = (id: string) => {
    const next = new Set(open);
    if (!next.delete(id)) next.add(id);
    set({ open: [...next].join(",") || NONE_OPEN }, { replace: true });
  };

  const waitingNumbers = (goalId: string, includeInside: boolean): bigint[] => {
    const ids = [goalId];
    if (includeInside) for (let i = 0; i < ids.length; i++) ids.push(...(children.get(ids[i]!) ?? []).map((g) => g.id));
    return [...new Set((mine.data?.waits ?? []).filter((w) => w.task && ids.includes(w.task.goalId)).map((w) => w.task!.number))];
  };

  /** Whether there is anything to open: a goal inside it, or a task. */
  const hasInside = (goal: WorkGoal) => children.has(goal.id) || goal.tasksTotal > 0;

  // An open goal shows the goals inside it, then its own tasks.
  const rows: { goal: WorkGoal; depth: number; tasks?: boolean }[] = [];
  const walk = (parent: string, depth: number) => {
    for (const goal of children.get(parent) ?? []) {
      rows.push({ goal, depth });
      if (!open.has(goal.id) || !hasInside(goal)) continue;
      walk(goal.id, depth + 1);
      rows.push({ goal, depth, tasks: true });
    }
  };
  walk("", 0);

  return (
    <>
      <header className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-title text-foreground">Goals</h1>
          {scope.narrowed && <p className="text-meta text-muted-foreground">Across all projects</p>}
        </div>
        <div className="flex gap-2">
          <GoalFilter who={who} orgId={orgId} />
          <Button leftIcon={<Plus />} onClick={() => set({ new: true })}>
            New goal
          </Button>
        </div>
      </header>

      {isPending ? (
        <Loading label="Reading the goals" rows={6} />
      ) : error && goals.length === 0 ? (
        <LoadError title="Couldn't read the goals" onRetry={() => void refetch()} />
      ) : rows.length === 0 ? (
        tagId || ownerId ? (
          <EmptyState title="No goal matches" description="No goal has this owner and tag." actionLabel="Clear the filter" onAction={() => set({ taskTag: undefined, owner: undefined })} />
        ) : (
          <EmptyState title="No goals yet" description="A goal is an outcome that takes several tasks." actionLabel="New goal" onAction={() => set({ new: true })} />
        )
      ) : (
        <div>
          <div aria-hidden="true" className="flex gap-4 border-b border-border pb-2 pl-10 text-meta text-muted-foreground max-md:hidden">
            <span className="flex-1">Goal</span>
            <span className="w-64">Tasks, with the goals inside it</span>
            <span className="w-44">Due</span>
            <span className="w-28">Owner</span>
          </div>
          <ul aria-label="Goals">
            {rows.map(({ goal, depth, tasks }) =>
              tasks ? (
                <li key={`${goal.id}-tasks`} aria-label={`Tasks of ${goal.title}`} className="pb-1">
                  {/* 36rem: the Tasks, Due and Owner columns with the gaps between them. */}
                  <GoalTasks orgId={orgId} goalId={goal.id} indent={depth * 1.5 + 3.25} statusClassName="sm:w-72 lg:w-[36rem]" />
                </li>
              ) : (
              <GoalRow
                key={goal.id}
                goal={goal}
                depth={depth}
                who={who}
                open={open.has(goal.id)}
                expandable={hasInside(goal)}
                waiting={waitingNumbers(goal.id, !open.has(goal.id))}
                onToggle={() => toggle(goal.id)}
              />
              ),
            )}
          </ul>
        </div>
      )}
      {flag("new") && <NewGoalDialog who={who} onClose={() => set({ new: undefined }, { replace: true })} />}
    </>
  );
}

function GoalFilter({ orgId, who }: { orgId: string; who: Who }) {
  const { set, text } = useWorkSearch();
  const { byId: tags } = useTags(orgId);
  const tagId = text("taskTag");
  const ownerId = text("owner");
  const count = (tagId ? 1 : 0) + (ownerId ? 1 : 0);
  return (
    <Popover
      align="right"
      label="Filter goals"
      panelClassName="forge-ui w-64 space-y-3 p-3"
      trigger={(props) => (
        <Button {...props} variant="outline" leftIcon={<ListFilter />}>
          Filter{count ? ` (${count})` : ""}
        </Button>
      )}
    >
      <PersonPicker who={who} value={ownerId} onChange={(owner) => set({ owner: owner || undefined })} label="Owner" look="field" />
      <TagPicker tags={tags} value={tagId ? [tagId] : []} onChange={(ids) => set({ taskTag: ids[ids.length - 1] })} look="field" />
      {count > 0 && (
        <Button variant="ghost" size="sm" onClick={() => set({ taskTag: undefined, owner: undefined })}>
          Clear
        </Button>
      )}
    </Popover>
  );
}

export function GoalProgress({ goal }: { goal: WorkGoal }) {
  if (goal.tasksTotal === 0) return <span className="text-ui text-muted-foreground">No tasks yet</span>;
  const done = goal.tasksDone === goal.tasksTotal;
  return (
    <span className="flex items-center gap-3">
      <ProgressBar
        value={goal.tasksDone}
        max={goal.tasksTotal}
        size="sm"
        variant={done ? "success" : "default"}
        ariaLabel={`${goal.tasksDone} of ${goal.tasksTotal} tasks done: ${goal.title}`}
        className="w-28 shrink-0"
      />
      <span className="whitespace-nowrap text-ui tabular-nums text-foreground">
        {goal.tasksDone} of {goal.tasksTotal} done
      </span>
    </span>
  );
}

function GoalRow({
  goal,
  depth,
  who,
  open,
  expandable,
  waiting,
  onToggle,
}: {
  goal: WorkGoal;
  depth: number;
  who: Who;
  open: boolean;
  expandable: boolean;
  waiting: bigint[];
  onToggle: () => void;
}) {
  const closed = !!goal.closedAt;
  const due = dueLabel(goal.dueOn, !closed);
  const Icon = closed ? CircleCheck : Target;
  const indent = depth * 1.5;
  return (
    <li className={cn(depth === 0 ? "border-b border-border" : "border-b border-border-subtle")}>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 py-2">
        <div className="flex min-w-0 flex-1 items-center gap-2 max-md:basis-full" style={{ paddingLeft: `${indent}rem` }}>
          {expandable ? (
            <button
              type="button"
              onClick={onToggle}
              aria-expanded={open}
              aria-label={`${open ? "Close" : "Open"} ${goal.title}`}
              className={cn("shrink-0 p-1 text-muted-foreground hover:text-foreground", FOCUS_RING)}
            >
              {open ? <ChevronDown className="size-4" aria-hidden="true" /> : <ChevronRight className="size-4" aria-hidden="true" />}
            </button>
          ) : (
            <span aria-hidden="true" className="size-6 shrink-0" />
          )}
          <Icon className={cn("size-4 shrink-0", closed ? "text-success" : "text-muted-foreground")} aria-label={closed ? "Closed" : undefined} aria-hidden={closed ? undefined : true} />
          <Link href={goalPath(goal.id)} className={cn("min-w-0 break-words text-ui hover:underline", FOCUS_RING, depth === 0 && "font-semibold", closed ? "text-muted-foreground" : "text-foreground")}>
            {goal.title}
          </Link>
          {waiting.length > 0 && (
            <Link href={taskPath(String(waiting[0]))} className={cn("ml-auto flex shrink-0 items-center gap-1.5 text-ui text-foreground hover:underline max-lg:text-meta", FOCUS_RING)}>
              <Hourglass className="size-3.5 text-warning" aria-hidden="true" />
              Waiting on you: {taskNumber({ number: waiting[0]! })}
              {waiting.length > 1 && ` +${waiting.length - 1}`}
            </Link>
          )}
        </div>
        {/* One group under the title on a phone; the table's columns from md. */}
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 max-md:basis-full max-md:pl-[var(--goal-indent)] md:contents" style={{ "--goal-indent": `${indent + 2}rem` } as CSSProperties}>
          <div className="shrink-0 md:w-64">
            <GoalProgress goal={goal} />
          </div>
          <div className={cn("shrink-0 text-ui md:w-44", due.late ? "text-destructive-ink" : "text-foreground", !due.text && "max-md:hidden")}>{due.text}</div>
          <div className="flex shrink-0 items-center gap-2 text-ui text-foreground max-md:ml-auto md:w-28">
            {goal.ownerUserId && (
              <>
                <PersonAvatar name={who.personInitialName(goal.ownerUserId)} />
                <span className="truncate">{who.personName(goal.ownerUserId)}</span>
              </>
            )}
          </div>
        </div>
      </div>
    </li>
  );
}
