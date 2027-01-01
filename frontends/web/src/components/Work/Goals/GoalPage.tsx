// Copyright (c) 2026 Reliant Labs

/** One goal (`/tasks/goals/<id>`): its words, attributes, what is inside it and its history. */

import { Code, ConnectError } from "@connectrpc/connect";
import { useParams } from "@tanstack/react-router";
import { Plus, Target } from "lucide-react";
import { useId, useState, type ReactNode } from "react";

import Button from "@/components/forge-ui/button";
import EmptyState from "@/components/forge-ui/empty_state";
import Input from "@/components/forge-ui/input";
import Link from "@/components/forge-ui/link";
import type { WorkGoal } from "@/gen/reliant/v1/work_pb";
import { useGetWorkGoal } from "@/hooks/work-service-hooks_gen";
import { goalPath } from "@/lib/paths";
import { cn } from "@/lib/utils";

import { EditableMarkdown, EditableTitle } from "../shared/EditableText";
import { dueLabel } from "../shared/model";
import { useWho, type Who } from "../shared/people";
import { GoalPicker, PersonPicker, TagPicker } from "../shared/pickers";
import { LIVE, useGoals, useTags, withDescendants } from "../shared/queries";
import { useWorkScope } from "../shared/scope";
import { useWorkSearch } from "../shared/search";
import { FOCUS_RING, LoadError, Loading, TagChips, WriteError } from "../shared/ui";
import { useWorkOrgId, WorkShell } from "../shared/WorkShell";
import { useWorkWrite } from "../shared/writes";
import { Activity } from "../Task/Activity";
import { AddLinkDialog, linkGroups, LinkList } from "../Task/Links";
import { NewTaskDialog } from "../Task/NewTaskDialog";
import { GoalProgress } from "./GoalsPage";
import { GoalTasks } from "./GoalTasks";
import { NewGoalDialog } from "./NewGoalDialog";

export function GoalPage() {
  return (
    <WorkShell area="goals" testId="work-goal">
      <GoalRoute />
    </WorkShell>
  );
}

function GoalRoute() {
  const { goalId = "" } = useParams({ strict: false }) as { goalId?: string };
  return <Goal key={goalId} goalId={goalId} />;
}

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex gap-3">
      <dt className="w-24 shrink-0 pt-0.5 text-ui text-muted-foreground">{label}</dt>
      <dd className="min-w-0 flex-1 text-ui text-foreground">{children}</dd>
    </div>
  );
}

function Goal({ goalId }: { goalId: string }) {
  const orgId = useWorkOrgId();
  const who = useWho(orgId);
  const scope = useWorkScope();
  const { set, text } = useWorkSearch();
  const q = useGetWorkGoal({ orgId, goalId }, { ...LIVE, enabled: !!orgId && !!goalId, meta: { silenceErrorToast: true } });
  const { goals } = useGoals(orgId);
  const goal = q.data?.goal;

  if (q.isError && ConnectError.from(q.error).code === Code.NotFound) {
    return <EmptyState title="No such goal" description="It may have been removed, or it belongs to another organization." />;
  }
  if (q.isPending) return <Loading label="Reading the goal" rows={6} />;
  if (!goal) return <LoadError title="Couldn't read this goal" onRetry={() => void q.refetch()} />;

  const inside = goals.filter((g) => g.parentGoalId === goal.id);
  const adding = text("new");
  const closeDialog = () => set({ new: undefined }, { replace: true });

  return (
    <article className="@container" aria-label={goal.title}>
      <div className="grid grid-rows-[auto_auto_auto] gap-y-8 @4xl:grid-cols-[minmax(0,1fr)_22rem] @4xl:grid-rows-[auto_1fr] @4xl:gap-x-12">
        <div className="min-w-0 space-y-6">
          <EditableTitle
            label="title"
            value={goal.title}
            version={goal.version}
            eyebrow={
              <p className="mb-1 flex items-center gap-1.5 text-ui text-muted-foreground">
                <Target className="size-3.5" aria-hidden="true" /> {goal.closedAt ? "Closed goal" : "Goal"}
                {scope.narrowed && " · across all projects"}
              </p>
            }
            save={(m, title, expectedVersion) => m.updateWorkGoal({ orgId, goalId: goal.id, expectedVersion, title })}
          />
          <EditableMarkdown
            label="description"
            addLabel="Add a description"
            value={goal.description}
            version={goal.version}
            save={(m, description, expectedVersion) => m.updateWorkGoal({ orgId, goalId: goal.id, expectedVersion, description })}
          />
          <EditableMarkdown
            label="definition of done"
            heading="Done when"
            addLabel="Say when it is done"
            value={goal.doneWhen}
            version={goal.version}
            save={(m, doneWhen, expectedVersion) => m.updateWorkGoal({ orgId, goalId: goal.id, expectedVersion, doneWhen })}
          />
        </div>
        <aside aria-label="Goal details" className="min-w-0 @4xl:col-start-2 @4xl:row-span-2 @4xl:row-start-1">
          <GoalAttributes orgId={orgId} goal={goal} goals={goals} links={q.data?.links ?? []} who={who} />
        </aside>
        <div className="min-w-0 space-y-8">
          <section aria-label="Goals inside this one and its tasks" className="space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h2 className="text-section text-foreground">Tasks</h2>
              <div className="flex gap-2">
                <Button variant="ghost" size="sm" leftIcon={<Plus />} onClick={() => set({ new: "goal" })}>
                  New goal inside
                </Button>
                <Button variant="outline" size="sm" leftIcon={<Plus />} onClick={() => set({ new: "task" })}>
                  New task
                </Button>
              </div>
            </div>
            {inside.length > 0 && (
              <ul className="divide-y divide-border-subtle">
                {inside.map((child) => (
                  <li key={child.id} className="flex flex-wrap items-center gap-x-4 gap-y-1 py-2">
                    <Link href={goalPath(child.id)} className={cn("flex min-w-0 flex-1 items-center gap-2 break-words text-ui text-foreground hover:underline", FOCUS_RING)}>
                      <Target className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
                      {child.title}
                    </Link>
                    <GoalProgress goal={child} />
                  </li>
                ))}
              </ul>
            )}
            <GoalTasks orgId={orgId} goalId={goal.id} empty={inside.length ? "No task sits directly in this goal." : "No tasks yet."} />
          </section>
          <Activity orgId={orgId} target={{ goalId: goal.id }} comments={q.data?.comments ?? []} commentCount={q.data?.commentCount ?? 0} who={who} />
        </div>
      </div>
      {adding === "goal" && <NewGoalDialog who={who} parentGoalId={goal.id} onClose={closeDialog} />}
      {adding === "task" && <NewTaskDialog who={who} goalId={goal.id} projectIds={scope.projectIds.length === 1 ? scope.projectIds : undefined} onClose={closeDialog} />}
    </article>
  );
}

function GoalAttributes({ orgId, goal, goals, links, who }: { orgId: string; goal: WorkGoal; goals: WorkGoal[]; links: Parameters<typeof linkGroups>[0]; who: Who }) {
  const { byId: tags } = useTags(orgId);
  const { run, error, clearError, busy } = useWorkWrite();
  const [adding, setAdding] = useState(false);
  const dueId = useId();
  const update = (patch: Record<string, unknown>) => void run((m) => m.updateWorkGoal({ orgId, goalId: goal.id, expectedVersion: goal.version, ...patch }));
  const due = dueLabel(goal.dueOn, !goal.closedAt);

  return (
    <dl className="space-y-4">
      <Row label="Progress">
        <GoalProgress goal={goal} />
      </Row>
      <Row label="Owner">
        <PersonPicker who={who} value={goal.ownerUserId} onChange={(ownerUserId) => update({ ownerUserId })} label="Owner" disabled={busy} />
      </Row>
      <Row label="Due">
        <label htmlFor={dueId} className="sr-only">
          Due date
        </label>
        {/* Keyed by the version, so someone else's date replaces what is shown. */}
        <Input
          key={goal.version}
          id={dueId}
          type="date"
          inputSize="sm"
          defaultValue={goal.dueOn}
          disabled={busy}
          onBlur={(e) => e.target.value !== goal.dueOn && update({ dueOn: e.target.value })}
        />
        {due.late && <p className="mt-0.5 text-meta text-destructive-ink">{due.text}</p>}
      </Row>
      <Row label="Part of">
        <GoalPicker goals={goals} value={goal.parentGoalId} onChange={(parentGoalId) => update({ parentGoalId })} label="Part of" exclude={withDescendants(goals, goal.id)} disabled={busy} />
      </Row>
      <Row label="Tags">
        <TagPicker tags={tags} value={goal.tagIds} onChange={(ids) => update({ tagIds: { ids } })} disabled={busy}>
          <TagChips ids={goal.tagIds} tags={tags} />
        </TagPicker>
      </Row>
      {linkGroups(links).map((group) => (
        <Row key={group.heading} label={group.heading}>
          <LinkList links={group.links} who={who} />
        </Row>
      ))}
      <WriteError message={error} onDismiss={clearError} />
      <div className="flex flex-wrap gap-2">
        <Button variant="ghost" size="sm" leftIcon={<Plus />} onClick={() => setAdding(true)}>
          Add link
        </Button>
        <Button variant="outline" size="sm" onClick={() => update({ closed: !goal.closedAt })} disabled={busy}>
          {goal.closedAt ? "Reopen goal" : "Close goal"}
        </Button>
      </div>
      {adding && <AddLinkDialog orgId={orgId} target={{ goalId: goal.id }} onClose={() => setAdding(false)} />}
    </dl>
  );
}
