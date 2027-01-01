// Copyright (c) 2026 Reliant Labs

/**
 * The acts that end a wait, the same on Now and on the task page: answer it,
 * take a stopped task yourself, let agents try again, or clear it.
 */

import { useId, useState, type ReactNode, type Ref } from "react";

import Button from "@/components/forge-ui/button";
import Textarea from "@/components/forge-ui/textarea";
import { WorkWaitKind, type WorkWait } from "@/gen/reliant/v1/work_pb";
import { cn } from "@/lib/utils";

import { useFocusOnClose } from "./focus";
import { RowMenu, WriteError } from "./ui";
import { useWorkWrite } from "./writes";

const COUNT_WORDS = ["", "One", "Two", "Three", "Four", "Five"];

/** "Three build attempts failed, so agents have stopped." and the last reason. */
export function attemptsSentence(wait: WorkWait): string {
  const count = wait.failureCount || 3;
  const head = `${COUNT_WORDS[count] ?? count} ${wait.role || "work"} attempt${count === 1 ? "" : "s"} failed, so agents have stopped.`;
  const last = wait.failureReasons[0];
  return last ? `${head} The last one: ${last}` : head;
}

export function WaitActions({
  orgId,
  wait,
  subject,
  layout,
  children,
}: {
  orgId: string;
  wait: WorkWait;
  /** The task's number and title, so each button says which it acts on. */
  subject: string;
  /** `row`: the buttons sit to the right of the text. `stack`: under it. */
  layout: "row" | "stack";
  children: ReactNode;
}) {
  const [answering, setAnswering] = useState(false);
  const [answer, setAnswer] = useState("");
  const { run, error, clearError, busy } = useWorkWrite({
    draft: { gone: `The wait on ${subject} is no longer shown. Your answer was not sent.`, unsent: answering ? answer : "" },
  });
  const fieldId = useId();
  const answerButton = useFocusOnClose<HTMLButtonElement>(answering);

  const send = async () => {
    if (!answer.trim() || busy) return;
    const body = answer.trim();
    const result = await run((m) => m.answerWorkWait({ orgId, waitId: wait.id, body }), {
      gone: `Someone else ended the wait on ${subject} first, so your answer was not sent.`,
      unsent: body,
    });
    if (result.ok) {
      setAnswering(false);
      setAnswer("");
    }
  };
  const clear = () => void run((m) => m.clearWorkWait({ orgId, waitId: wait.id }), { gone: `Someone else had already ended the wait on ${subject}.` });
  const takeOver = () => void run((m) => m.takeOverWorkWait({ orgId, waitId: wait.id }), { gone: `Someone else ended the wait on ${subject} first, so it is not yours.` });

  const small = (label: string, onClick: () => void, variant: "outline" | "ghost" = "outline", ref?: Ref<HTMLButtonElement>) => (
    <Button ref={ref} variant={variant} size="sm" onClick={onClick} disabled={busy} aria-label={`${label}: ${subject}`}>
      {label}
    </Button>
  );

  let actions: ReactNode = null;
  if (wait.kind === WorkWaitKind.PERSON) actions = answering ? null : small("Answer", () => setAnswering(true), "outline", answerButton);
  else if (wait.kind === WorkWaitKind.ATTEMPTS) {
    actions = (
      <>
        {layout === "row" && small("Take it myself", takeOver, "ghost")}
        {small("Let agents try again", clear)}
        {layout === "stack" && small("Take it myself", takeOver, "ghost")}
      </>
    );
  }
  // Ending a wait on a task or a condition by hand is rare: it sits in the row's menu.
  const rare = wait.kind === WorkWaitKind.TASK || wait.kind === WorkWaitKind.CONDITION;

  return (
    <div className="space-y-2">
      <div className={cn(layout === "row" ? "flex flex-col gap-2 sm:flex-row sm:items-start sm:justify-between" : "space-y-3")}>
        {rare ? (
          <div className="flex items-start gap-2">
            <div className="min-w-0 flex-1">{children}</div>
            <RowMenu label={`Wait actions: ${subject}`} disabled={busy} items={[{ label: "Stop waiting", onClick: clear }]} />
          </div>
        ) : (
          <div className="min-w-0 flex-1">{children}</div>
        )}
        {actions && <div className="flex shrink-0 flex-wrap gap-2 max-sm:gap-x-1 max-sm:[&>button]:px-2">{actions}</div>}
      </div>
      {answering && (
        <div className="space-y-2">
          <label htmlFor={fieldId} className="sr-only">
            Your answer to {subject}
          </label>
          <Textarea
            id={fieldId}
            autoFocus
            rows={3}
            placeholder="Write your answer"
            value={answer}
            onChange={(e) => setAnswer(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Escape") {
                e.stopPropagation();
                setAnswering(false);
              } else if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) void send();
            }}
          />
          <div className="flex justify-end gap-2">
            <Button variant="ghost" size="sm" onClick={() => setAnswering(false)}>
              Cancel
            </Button>
            <Button size="sm" onClick={() => void send()} loading={busy} disabled={!answer.trim()}>
              Send answer
            </Button>
          </div>
        </div>
      )}
      <WriteError message={error} onDismiss={clearError} />
    </div>
  );
}
