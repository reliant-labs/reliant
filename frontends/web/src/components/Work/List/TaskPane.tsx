// Copyright (c) 2026 Reliant Labs

/** The open task beside the list: the task page's parts in one column. */

import { Code, ConnectError } from "@connectrpc/connect";
import { useNavigate } from "@tanstack/react-router";

import Button from "@/components/forge-ui/button";
import EmptyState from "@/components/forge-ui/empty_state";
import { useGetWorkTask } from "@/hooks/work-service-hooks_gen";
import { taskPath } from "@/lib/paths";

import { EditableMarkdown, EditableTitle } from "../shared/EditableText";
import { taskNumber, taskRefOf } from "../shared/model";
import type { Who } from "../shared/people";
import { LIVE } from "../shared/queries";
import { LoadError, Loading } from "../shared/ui";
import { Activity } from "../Task/Activity";
import { TaskAttributes } from "../Task/Attributes";

/** The pane's acts: each a button, and a key while nothing is being typed. */
export const PANE_KEYS = { l: "Lane", a: "Assignee", c: "Comment" } as const;

export function paneAct(pane: HTMLElement | null, key: keyof typeof PANE_KEYS) {
  if (!pane) return;
  if (key === "c") {
    pane.querySelector<HTMLElement>("[data-work-comment]")?.focus();
    return;
  }
  const picker = pane.querySelector<HTMLElement>(`[data-testid="work-attributes"] button[aria-label^="${PANE_KEYS[key]}:"]`);
  picker?.scrollIntoView?.({ block: "nearest" });
  picker?.focus();
  picker?.click();
}

export function TaskPane({ orgId, taskRef, who, paneRef }: { orgId: string; taskRef: string; who: Who; paneRef: React.RefObject<HTMLElement | null> }) {
  const navigate = useNavigate();
  const q = useGetWorkTask({ orgId, ref: taskRefOf(taskRef) }, { ...LIVE, enabled: !!orgId, meta: { silenceErrorToast: true } });
  const task = q.data?.task;

  return (
    <aside ref={paneRef} aria-label="Open task" className="sticky top-0 h-[calc(100dvh-4rem)] min-w-0 self-start overflow-y-auto border-l border-border pl-6 pr-1">
      {q.isError && ConnectError.from(q.error).code === Code.NotFound ? (
        <EmptyState title="No such task" description="It may have been removed, or it belongs to another organization." />
      ) : q.isPending ? (
        <Loading label="Reading the task" rows={6} />
      ) : !task ? (
        <LoadError title="Couldn't read this task" onRetry={() => void q.refetch()} />
      ) : (
        // Keyed by the task, so nothing typed on one is left on the next.
        <div key={task.id} className="space-y-6 pb-8">
          <div className="flex flex-wrap items-center gap-2">
            <span className="mr-auto text-ui tabular-nums text-muted-foreground">{taskNumber(task)}</span>
            {(["l", "a", "c"] as const).map((key) => (
              <Button key={key} variant="outline" size="sm" aria-keyshortcuts={key.toUpperCase()} onClick={() => paneAct(paneRef.current, key)}>
                {PANE_KEYS[key] === "Assignee" ? "Assign" : PANE_KEYS[key]}
                <kbd aria-hidden="true" className="ml-2 rounded border border-border px-1 text-meta text-muted-foreground">
                  {key.toUpperCase()}
                </kbd>
              </Button>
            ))}
            <Button variant="outline" size="sm" aria-keyshortcuts="Enter" onClick={() => void navigate({ to: taskPath(String(task.number)) })}>
              Open
              <kbd aria-hidden="true" className="ml-2 rounded border border-border px-1 text-meta text-muted-foreground">
                ↵
              </kbd>
            </Button>
          </div>
          <EditableTitle
            as="h2"
            label="title"
            value={task.title}
            version={task.version}
            save={(m, title, expectedVersion) => m.updateWorkTask({ orgId, taskId: task.id, expectedVersion, title })}
          />
          <TaskAttributes orgId={orgId} task={task} links={q.data?.links ?? []} who={who} />
          <EditableMarkdown
            label="definition of done"
            heading="Done when"
            addLabel="Say when it is done"
            value={task.doneWhen}
            version={task.version}
            save={(m, doneWhen, expectedVersion) => m.updateWorkTask({ orgId, taskId: task.id, expectedVersion, doneWhen })}
          />
          <EditableMarkdown
            label="description"
            heading="Description"
            addLabel="Add a description"
            value={task.description}
            version={task.version}
            save={(m, description, expectedVersion) => m.updateWorkTask({ orgId, taskId: task.id, expectedVersion, description })}
          />
          <Activity orgId={orgId} target={{ taskId: task.id }} comments={q.data?.comments ?? []} commentCount={q.data?.commentCount ?? 0} who={who} />
        </div>
      )}
    </aside>
  );
}
