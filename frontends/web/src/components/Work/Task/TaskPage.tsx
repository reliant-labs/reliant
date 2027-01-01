// Copyright (c) 2026 Reliant Labs

/** One task (`/tasks/<number or id>`): its words, its attributes, its history. */

import { Code, ConnectError } from "@connectrpc/connect";
import { useParams } from "@tanstack/react-router";

import EmptyState from "@/components/forge-ui/empty_state";
import { useGetWorkTask } from "@/hooks/work-service-hooks_gen";

import { EditableMarkdown, EditableTitle } from "../shared/EditableText";
import { taskNumber, taskRefOf } from "../shared/model";
import { useWho } from "../shared/people";
import { LIVE } from "../shared/queries";
import { LoadError, Loading } from "../shared/ui";
import { useWorkOrgId, WorkShell } from "../shared/WorkShell";
import { Activity } from "./Activity";
import { TaskAttributes } from "./Attributes";

export function TaskPage() {
  return (
    <WorkShell testId="work-task">
      <TaskRoute />
    </WorkShell>
  );
}

function TaskRoute() {
  const { taskRef = "" } = useParams({ strict: false }) as { taskRef?: string };
  // Keyed by the task, so nothing typed on one is left on the next.
  return <Task key={taskRef} taskRef={taskRef} />;
}

function Task({ taskRef }: { taskRef: string }) {
  const orgId = useWorkOrgId();
  const who = useWho(orgId);
  const q = useGetWorkTask({ orgId, ref: taskRefOf(taskRef) }, { ...LIVE, enabled: !!orgId, meta: { silenceErrorToast: true } });
  const task = q.data?.task;

  if (q.isError && ConnectError.from(q.error).code === Code.NotFound) {
    return <EmptyState title="No such task" description="It may have been removed, or it belongs to another organization." />;
  }
  if (q.isPending) return <Loading label="Reading the task" rows={6} />;
  if (!task) return <LoadError title="Couldn't read this task" onRetry={() => void q.refetch()} />;

  return (
    <article className="@container" aria-label={`${taskNumber(task)} ${task.title}`}>
      <div className="grid grid-rows-[auto_auto_auto] gap-y-8 @4xl:grid-cols-[minmax(0,1fr)_22rem] @4xl:grid-rows-[auto_1fr] @4xl:gap-x-12">
        <div className="min-w-0 space-y-6">
          <EditableTitle
            label="title"
            value={task.title}
            version={task.version}
            eyebrow={<p className="mb-1 text-ui tabular-nums text-muted-foreground">{taskNumber(task)}</p>}
            save={(m, title, expectedVersion) => m.updateWorkTask({ orgId, taskId: task.id, expectedVersion, title })}
          />
          <EditableMarkdown
            label="description"
            addLabel="Add a description"
            value={task.description}
            version={task.version}
            save={(m, description, expectedVersion) => m.updateWorkTask({ orgId, taskId: task.id, expectedVersion, description })}
          />
          <EditableMarkdown
            label="definition of done"
            heading="Done when"
            addLabel="Say when it is done"
            value={task.doneWhen}
            version={task.version}
            save={(m, doneWhen, expectedVersion) => m.updateWorkTask({ orgId, taskId: task.id, expectedVersion, doneWhen })}
          />
        </div>
        <aside aria-label="Task details" className="min-w-0 @4xl:col-start-2 @4xl:row-span-2 @4xl:row-start-1">
          <TaskAttributes orgId={orgId} task={task} links={q.data?.links ?? []} who={who} />
        </aside>
        <div className="min-w-0">
          <Activity orgId={orgId} target={{ taskId: task.id }} comments={q.data?.comments ?? []} commentCount={q.data?.commentCount ?? 0} who={who} />
        </div>
      </div>
    </article>
  );
}
