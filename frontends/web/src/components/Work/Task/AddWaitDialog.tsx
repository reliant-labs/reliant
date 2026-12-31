// Copyright (c) 2026 Reliant Labs

/** Set a task waiting on another task, a person or a condition. */

import { useId, useState } from "react";

import Button from "@/components/forge-ui/button";
import Input from "@/components/forge-ui/input";
import Modal from "@/components/forge-ui/modal";
import Textarea from "@/components/forge-ui/textarea";
import { WorkWaitKind, type WorkTask } from "@/gen/reliant/v1/work_pb";
import { useGetWorkTask, useListWorkTasks } from "@/hooks/work-service-hooks_gen";
import { cn } from "@/lib/utils";

import { useReturnFocus } from "../shared/focus";
import { taskNumber } from "../shared/model";
import type { Who } from "../shared/people";
import { PersonPicker } from "../shared/pickers";
import { FOCUS_RING, WriteError } from "../shared/ui";
import { useWorkWrite } from "../shared/writes";

const KINDS = [
  { kind: WorkWaitKind.TASK, label: "Another task" },
  { kind: WorkWaitKind.PERSON, label: "A person" },
  { kind: WorkWaitKind.CONDITION, label: "Something else" },
];

export function AddWaitDialog({ orgId, task, who, onClose }: { orgId: string; task: WorkTask; who: Who; onClose: () => void }) {
  const [kind, setKind] = useState(WorkWaitKind.TASK);
  const [onTaskId, setOnTaskId] = useState("");
  const [onUserId, setOnUserId] = useState("");
  const [note, setNote] = useState("");
  const { run, error, clearError, busy } = useWorkWrite();
  useReturnFocus();
  const noteId = useId();
  const ready = kind === WorkWaitKind.TASK ? !!onTaskId : kind === WorkWaitKind.CONDITION ? !!note.trim() : true;

  const add = async () => {
    if (!ready || busy) return;
    const result = await run((m) =>
      m.addWorkWait({
        orgId,
        taskId: task.id,
        kind,
        onTaskId: kind === WorkWaitKind.TASK ? onTaskId : "",
        onUserId: kind === WorkWaitKind.PERSON ? onUserId : "",
        note: kind === WorkWaitKind.TASK ? "" : note.trim(),
      }),
    );
    if (result.ok) onClose();
  };

  return (
    <Modal
      open
      onClose={onClose}
      className="forge-ui"
      title="Wait on"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button onClick={() => void add()} loading={busy} disabled={!ready}>
            Set waiting
          </Button>
        </>
      }
    >
      <div className="space-y-3">
        <fieldset>
          <legend className="sr-only">What it waits on</legend>
          <div className="flex flex-wrap gap-4">
            {KINDS.map((option) => (
              <label key={option.kind} className="flex items-center gap-2 text-ui text-foreground">
                <input type="radio" name="wait-kind" className="accent-primary" checked={kind === option.kind} onChange={() => setKind(option.kind)} />
                {option.label}
              </label>
            ))}
          </div>
        </fieldset>
        {kind === WorkWaitKind.TASK && <TaskSearch orgId={orgId} excludeId={task.id} value={onTaskId} onChange={setOnTaskId} />}
        {kind === WorkWaitKind.PERSON && (
          <div>
            <p className="mb-1 text-ui text-foreground">Who</p>
            <PersonPicker who={who} value={onUserId} onChange={setOnUserId} label="Person" look="field" />
            <p className="mt-1 text-meta text-muted-foreground">With nobody chosen, any member can answer.</p>
          </div>
        )}
        {kind !== WorkWaitKind.TASK && (
          <div>
            <label htmlFor={noteId} className="mb-1 block text-ui text-foreground">
              {kind === WorkWaitKind.PERSON ? "Question (optional)" : "What has to happen first"}
            </label>
            <Textarea id={noteId} rows={3} value={note} onChange={(e) => setNote(e.target.value)} />
          </div>
        )}
        <WriteError message={error} onDismiss={clearError} />
      </div>
    </Modal>
  );
}

/** Find a task by its title, or by its number (`T-210`). */
export function TaskSearch({ orgId, excludeId, value, onChange }: { orgId: string; excludeId: string; value: string; onChange: (taskId: string) => void }) {
  const [text, setText] = useState("");
  const inputId = useId();
  const number = /^\s*(?:t-)?(\d+)\s*$/i.exec(text)?.[1];
  const byNumber = useGetWorkTask(
    { orgId, ref: { case: "number", value: BigInt(number ?? "0") } },
    { enabled: !!orgId && !!number, retry: false, meta: { silenceErrorToast: true } },
  );
  const byTitle = useListWorkTasks({ orgId, search: text.trim(), pageSize: 8 }, { enabled: !!orgId && !number });
  const found = number ? (byNumber.data?.task ? [byNumber.data.task] : []) : (byTitle.data?.tasks ?? []);
  const results = found.filter((task) => task.id !== excludeId);

  return (
    <div>
      <label htmlFor={inputId} className="mb-1 block text-ui text-foreground">
        Find a task by title or number
      </label>
      <Input id={inputId} autoFocus value={text} onChange={(e) => setText(e.target.value)} placeholder="Title or T-123" />
      <fieldset className="mt-2 max-h-56 overflow-y-auto">
        <legend className="sr-only">Tasks found</legend>
        {results.map((task) => (
          <label key={task.id} className={cn("flex cursor-pointer items-baseline gap-2 px-2 py-1.5 text-ui hover:bg-foreground/5", FOCUS_RING, value === task.id && "bg-foreground/10")}>
            <input type="radio" name="wait-task" className="accent-primary" checked={value === task.id} onChange={() => onChange(task.id)} />
            <span className="tabular-nums text-muted-foreground">{taskNumber(task)}</span>
            <span className="min-w-0 break-words text-foreground">{task.title}</span>
          </label>
        ))}
        {results.length === 0 && !byTitle.isFetching && !byNumber.isFetching && <p className="px-2 py-1.5 text-ui text-muted-foreground">No task matches.</p>}
      </fieldset>
    </div>
  );
}
