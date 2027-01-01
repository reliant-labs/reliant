// Copyright (c) 2026 Reliant Labs

/** New goal, at the top or inside another. Open at `?new=1`. */

import { useNavigate } from "@tanstack/react-router";
import { useId, useState } from "react";

import Button from "@/components/forge-ui/button";
import Input from "@/components/forge-ui/input";
import Modal from "@/components/forge-ui/modal";
import Textarea from "@/components/forge-ui/textarea";
import { goalPath } from "@/lib/paths";

import { useReturnFocus } from "../shared/focus";
import type { Who } from "../shared/people";
import { GoalPicker, PersonPicker, TagPicker } from "../shared/pickers";
import { useGoals, useTags } from "../shared/queries";
import { Field, TagChips, WriteError } from "../shared/ui";
import { useWorkOrgId } from "../shared/WorkShell";
import { useWorkWrite } from "../shared/writes";

export function NewGoalDialog({ who, parentGoalId = "", onClose }: { who: Who; parentGoalId?: string; onClose: () => void }) {
  const orgId = useWorkOrgId();
  const navigate = useNavigate();
  const { goals } = useGoals(orgId);
  const { byId: tags } = useTags(orgId);
  const { run, error, clearError, busy } = useWorkWrite();
  useReturnFocus();
  const [title, setTitle] = useState("");
  const [doneWhen, setDoneWhen] = useState("");
  const [ownerUserId, setOwnerUserId] = useState(who.selfId);
  const [dueOn, setDueOn] = useState("");
  const [parent, setParent] = useState(parentGoalId);
  const [tagIds, setTagIds] = useState<string[]>([]);
  const titleId = useId();
  const doneId = useId();
  const dueId = useId();

  const create = async () => {
    if (!title.trim() || busy) return;
    const result = await run((m) => m.createWorkGoal({ orgId, title: title.trim(), doneWhen, ownerUserId, dueOn, parentGoalId: parent, tagIds }));
    if (result.ok && result.value.goal) void navigate({ to: goalPath(result.value.goal.id) });
  };

  return (
    <Modal
      open
      onClose={onClose}
      size="lg"
      className="forge-ui"
      title="New goal"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button onClick={() => void create()} loading={busy} disabled={!title.trim()}>
            Create goal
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
      >
        <div>
          <label htmlFor={titleId} className="mb-1 block text-ui text-foreground">
            Title
          </label>
          <Input id={titleId} autoFocus value={title} onChange={(e) => setTitle(e.target.value)} placeholder="An outcome that takes several tasks" />
        </div>
        <div>
          <label htmlFor={doneId} className="mb-1 block text-ui text-foreground">
            Done when
          </label>
          <Textarea id={doneId} rows={3} value={doneWhen} onChange={(e) => setDoneWhen(e.target.value)} />
        </div>
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Owner">
            <PersonPicker who={who} value={ownerUserId} onChange={setOwnerUserId} label="Owner" look="field" />
          </Field>
          <div>
            <label htmlFor={dueId} className="mb-1 block text-ui text-foreground">
              Due date (optional)
            </label>
            <Input id={dueId} type="date" value={dueOn} onChange={(e) => setDueOn(e.target.value)} />
          </div>
          <Field label="Part of">
            <GoalPicker goals={goals} value={parent} onChange={setParent} label="Part of" look="field" />
          </Field>
          <Field label="Tags">
            <TagPicker tags={tags} value={tagIds} onChange={setTagIds} look="field">
              <TagChips ids={tagIds} tags={tags} />
            </TagPicker>
          </Field>
        </div>
        <button type="submit" className="sr-only" tabIndex={-1} aria-hidden="true">
          Create goal
        </button>
        <WriteError message={error} onDismiss={clearError} />
      </form>
    </Modal>
  );
}
