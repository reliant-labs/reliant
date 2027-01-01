// Copyright (c) 2026 Reliant Labs

/**
 * New task. Open at `?new=1`. A person's task goes to the first ready lane
 * unless they choose another. What was typed survives a failed save.
 */

import { useNavigate } from "@tanstack/react-router";
import { useId, useState } from "react";

import Button from "@/components/forge-ui/button";
import Input from "@/components/forge-ui/input";
import Modal from "@/components/forge-ui/modal";
import Textarea from "@/components/forge-ui/textarea";
import { WorkAssigneeKind, WorkLaneCategory, WorkPriority } from "@/gen/reliant/v1/work_pb";
import { useProjects } from "@/hooks/project-queries";
import { taskPath } from "@/lib/paths";

import { useReturnFocus } from "../shared/focus";
import { firstLaneOf } from "../shared/model";
import type { Who } from "../shared/people";
import { AssigneePicker, GoalPicker, LanePicker, PriorityPicker, ProjectsPicker, TagPicker, type AssigneeValue } from "../shared/pickers";
import { useGoals, useLanes, useTags } from "../shared/queries";
import { Field, TagChips, WriteError } from "../shared/ui";
import { useWorkOrgId } from "../shared/WorkShell";
import { useWorkWrite } from "../shared/writes";

export function NewTaskDialog({
  who,
  goalId: initialGoal = "",
  laneId: initialLane = "",
  projectIds: initialProjects,
  onClose,
}: {
  who: Who;
  goalId?: string;
  laneId?: string;
  /** The project the shell is in. */
  projectIds?: string[];
  onClose: () => void;
}) {
  const orgId = useWorkOrgId();
  const navigate = useNavigate();
  const { lanes, isPending: lanesPending } = useLanes(orgId);
  const { goals } = useGoals(orgId);
  const { byId: tags } = useTags(orgId);
  const { projects } = useProjects();
  const { run, error, clearError, busy } = useWorkWrite();
  useReturnFocus();

  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const [doneWhen, setDoneWhen] = useState("");
  const [laneId, setLaneId] = useState(initialLane);
  const [priority, setPriority] = useState(WorkPriority.NONE);
  const [goalId, setGoalId] = useState(initialGoal);
  const [assignee, setAssignee] = useState<AssigneeValue>({ kind: WorkAssigneeKind.UNSPECIFIED, id: "" });
  const [tagIds, setTagIds] = useState<string[]>([]);
  const [projectIds, setProjectIds] = useState<string[]>(initialProjects ?? []);
  const titleId = useId();
  const descriptionId = useId();
  const doneId = useId();

  const lane = laneId || firstLaneOf(lanes, WorkLaneCategory.READY)?.id || "";

  const create = async () => {
    // Before the lanes are read the task would default to triage.
    if (!title.trim() || busy || lanesPending) return;
    const result = await run((m) =>
      m.createWorkTask({
        orgId,
        title: title.trim(),
        description,
        doneWhen,
        laneId: lane,
        priority,
        goalId,
        assignee: assignee.kind === WorkAssigneeKind.UNSPECIFIED ? undefined : assignee,
        tagIds,
        projectIds,
      }),
    );
    if (result.ok && result.value.task) void navigate({ to: taskPath(String(result.value.task.number)) });
  };

  return (
    <Modal
      open
      onClose={onClose}
      size="lg"
      className="forge-ui"
      title="New task"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button onClick={() => void create()} loading={busy} disabled={!title.trim() || lanesPending}>
            Create task
          </Button>
        </>
      }
    >
      <form
        className="space-y-4"
        onSubmit={(e) => {
          e.preventDefault();
          void create();
        }}
        onKeyDown={(e) => {
          if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) void create();
        }}
      >
        <div>
          <label htmlFor={titleId} className="mb-1 block text-ui text-foreground">
            Title
          </label>
          <Input id={titleId} autoFocus value={title} onChange={(e) => setTitle(e.target.value)} placeholder="One result someone can check" />
        </div>
        <div>
          <label htmlFor={descriptionId} className="mb-1 block text-ui text-foreground">
            Description
          </label>
          <Textarea id={descriptionId} rows={4} value={description} onChange={(e) => setDescription(e.target.value)} />
        </div>
        <div>
          <label htmlFor={doneId} className="mb-1 block text-ui text-foreground">
            Done when
          </label>
          <Textarea id={doneId} rows={3} value={doneWhen} onChange={(e) => setDoneWhen(e.target.value)} />
        </div>
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Lane">
            <LanePicker lanes={lanes} value={lane} onChange={setLaneId} look="field" />
          </Field>
          <Field label="Priority">
            <PriorityPicker value={priority} onChange={setPriority} look="field" />
          </Field>
          <Field label="Assignee">
            <AssigneePicker who={who} value={assignee} onChange={setAssignee} look="field" />
          </Field>
          <Field label="Goal">
            <GoalPicker goals={goals} value={goalId} onChange={setGoalId} look="field" />
          </Field>
          <Field label="Tags">
            <TagPicker tags={tags} value={tagIds} onChange={setTagIds} look="field">
              <TagChips ids={tagIds} tags={tags} />
            </TagPicker>
          </Field>
          <Field label="Projects">
            <ProjectsPicker projects={projects} value={projectIds} onChange={setProjectIds} look="field" />
          </Field>
        </div>
        <button type="submit" className="sr-only" tabIndex={-1} aria-hidden="true">
          Create task
        </button>
        <WriteError message={error} onDismiss={clearError} />
      </form>
    </Modal>
  );
}
