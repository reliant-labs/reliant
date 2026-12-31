// Copyright (c) 2026 Reliant Labs

/**
 * "Go through them": the agents' proposals one at a time. Accept moves a task
 * to the first ready lane, Drop to the first dropped lane, Skip leaves it, and
 * every field can be edited before either. Open at `/tasks?review=1`.
 */

import { useEffect, useState } from "react";

import Button from "@/components/forge-ui/button";
import Link from "@/components/forge-ui/link";
import Modal from "@/components/forge-ui/modal";
import { WorkLaneCategory, type WorkTask } from "@/gen/reliant/v1/work_pb";
import { taskPath } from "@/lib/paths";

import { EditableMarkdown, EditableTitle } from "../shared/EditableText";
import { firstLaneOf, taskNumber } from "../shared/model";
import type { Who } from "../shared/people";
import { GoalPicker, PriorityPicker, TagPicker } from "../shared/pickers";
import { useGoals, useLanes, useTags } from "../shared/queries";
import { FOCUS_RING, Loading, TagChips, WriteError } from "../shared/ui";
import { useWorkOrgId } from "../shared/WorkShell";
import { useWorkWrite } from "../shared/writes";
import type { Proposals } from "./proposals";

export function ProposalReview({ proposals, who, onClose }: { proposals: Proposals; who: Who; onClose: () => void }) {
  const orgId = useWorkOrgId();
  const { lanes } = useLanes(orgId);
  const { tasks, q } = proposals;
  const [skipped, setSkipped] = useState<ReadonlySet<string>>(new Set());
  const [currentId, setCurrentId] = useState<string | null>(null);
  const { run, error, clearError, busy } = useWorkWrite();

  const remaining = tasks.filter((task) => !skipped.has(task.id));
  // The one on screen stays on screen while the list is re-read around it.
  const current = remaining.find((task) => task.id === currentId) ?? remaining[0];
  useEffect(() => {
    if (current && current.id !== currentId) setCurrentId(current.id);
  }, [current, currentId]);
  const { hasNextPage, isFetchingNextPage, fetchNextPage } = q;
  const none = remaining.length === 0;
  useEffect(() => {
    if (none && hasNextPage && !isFetchingNextPage) void fetchNextPage();
  }, [none, hasNextPage, isFetchingNextPage, fetchNextPage]);

  const ready = firstLaneOf(lanes, WorkLaneCategory.READY);
  const dropped = firstLaneOf(lanes, WorkLaneCategory.DROPPED);
  const move = (task: WorkTask, laneId: string) => {
    clearError();
    void run((m) => m.moveWorkTask({ orgId, taskId: task.id, expectedVersion: task.version, laneId }));
  };
  const skip = (task: WorkTask) => {
    clearError();
    setSkipped((prev) => new Set(prev).add(task.id));
  };

  return (
    <Modal
      open
      onClose={onClose}
      size="lg"
      className="forge-ui"
      title="Proposed by agents"
      description={current ? `${proposals.total - skipped.size} left to decide` : undefined}
      footer={
        current ? (
          <>
            <Button variant="ghost" onClick={() => skip(current)} disabled={busy}>
              Skip
            </Button>
            <Button variant="outline" onClick={() => dropped && move(current, dropped.id)} disabled={busy || !dropped}>
              Drop
            </Button>
            <Button onClick={() => ready && move(current, ready.id)} loading={busy} disabled={!ready}>
              Accept
            </Button>
          </>
        ) : (
          <Button onClick={onClose}>Close</Button>
        )
      }
    >
      {current ? (
        <Proposal key={current.id} task={current} who={who} />
      ) : q.isPending || hasNextPage ? (
        <Loading label="Reading the proposals" />
      ) : (
        <p className="text-ui text-muted-foreground">
          {skipped.size ? `You have been through all of them. ${skipped.size} skipped, still proposed.` : "Nothing is left to decide."}
        </p>
      )}
      <div className="mt-3">
        <WriteError message={error} onDismiss={clearError} />
      </div>
    </Modal>
  );
}

function Proposal({ task, who }: { task: WorkTask; who: Who }) {
  const orgId = useWorkOrgId();
  const { goals } = useGoals(orgId);
  const { byId: tags } = useTags(orgId);
  const { run, error, clearError } = useWorkWrite();
  const update = (patch: Record<string, unknown>) => void run((m) => m.updateWorkTask({ orgId, taskId: task.id, expectedVersion: task.version, ...patch }));
  return (
    <div className="space-y-4" data-testid="work-proposal">
      <EditableTitle
        label="title"
        value={task.title}
        version={task.version}
        eyebrow={
          <p className="mb-1 text-meta text-muted-foreground">
            <Link href={taskPath(String(task.number))} className={`hover:underline ${FOCUS_RING}`}>
              {taskNumber(task)}
            </Link>{" "}
            · Proposed by {who.authorName(task.createdBy)}
          </p>
        }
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
      <div className="flex flex-wrap items-center gap-x-5 gap-y-2">
        <PriorityPicker value={task.priority} onChange={(priority) => update({ priority })} />
        <GoalPicker goals={goals} value={task.goalId} onChange={(goalId) => update({ goalId })} />
        <TagPicker tags={tags} value={task.tagIds} onChange={(ids) => update({ tagIds: { ids } })}>
          <TagChips ids={task.tagIds} tags={tags} />
        </TagPicker>
      </div>
      <WriteError message={error} onDismiss={clearError} />
    </div>
  );
}
