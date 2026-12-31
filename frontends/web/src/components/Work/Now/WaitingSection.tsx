// Copyright (c) 2026 Reliant Labs

/**
 * Waiting on you, with what each wait asks and the act that ends it, and Also
 * waiting: every other waiting task, so a waiting task is never missing from
 * the page. Both read ListWorkTasks, within the scope and filter.
 */

import { Hourglass } from "lucide-react";
import { useEffect, useState, type ReactNode } from "react";

import { SafeMarkdown } from "@/components/Chat/SafeMarkdown";
import Button from "@/components/forge-ui/button";
import Link from "@/components/forge-ui/link";
import Popover from "@/components/forge-ui/popover";
import { WorkPriority, WorkWaitKind, type WorkTask, type WorkWait } from "@/gen/reliant/v1/work_pb";
import { taskPath } from "@/lib/paths";

import { ago, asksUser, dateOf, priorityLabel, taskNumber } from "../shared/model";
import type { Who } from "../shared/people";
import { mainWait, waitSubject } from "../shared/status";
import type { Tasks } from "../shared/tasks";
import { FOCUS_RING, LoadError, Loading, RowList, Section } from "../shared/ui";
import { attemptsSentence, WaitActions } from "../shared/waits";
import { useWorkOrgId } from "../shared/WorkShell";

export function WaitingOnYou({ who, mine, aside }: { who: Who; mine: Tasks; aside?: ReactNode }) {
  const { q, tasks, total } = mine;
  if (q.isPending) return <Loading label="Reading what waits on you" />;
  if (q.isError && !q.data) return <LoadError title="Couldn't read what waits on you" onRetry={() => void q.refetch()} />;
  // With nothing on you, what the others wait on still shows.
  if (tasks.length === 0) return aside ? <div className="px-1">{aside}</div> : null;
  return (
    <Section title="Waiting on you" count={total} aside={aside} testId="work-waiting-mine">
      <RowList>
        {tasks.flatMap((task) => task.openWaits.filter((wait) => asksUser(wait, who.selfId)).map((wait) => <WaitRow key={wait.id} task={task} wait={wait} who={who} />))}
      </RowList>
      {q.hasNextPage && (
        <Button variant="ghost" size="sm" className="mt-2" onClick={() => void q.fetchNextPage()} loading={q.isFetchingNextPage}>
          Show more
        </Button>
      )}
    </Section>
  );
}

function WaitRow({ task, wait, who }: { task: WorkTask; wait: WorkWait; who: Who }) {
  const orgId = useWorkOrgId();
  const when = ago(dateOf(wait.createdAt));
  const attempts = wait.kind === WorkWaitKind.ATTEMPTS;
  const meta = [
    taskNumber(task),
    task.priority === WorkPriority.URGENT ? priorityLabel(task.priority) : "",
    attempts ? `Stopped ${when}` : `Asked by ${who.authorName(wait.createdBy)} ${when}`,
  ].filter(Boolean);
  return (
    <li className="flex gap-3 px-3 py-3 sm:px-4" data-testid={`work-wait-${wait.id}`}>
      <Hourglass className="mt-1 size-4 shrink-0 text-warning" aria-hidden="true" />
      <div className="min-w-0 flex-1">
        <WaitActions orgId={orgId} wait={wait} subject={`${taskNumber(task)} ${task.title}`} layout="row">
          <Link href={taskPath(String(task.number))} className={`block break-words text-ui font-medium text-foreground hover:underline ${FOCUS_RING}`}>
            {task.title}
          </Link>
          <div className="mt-0.5 break-words text-ui text-muted-foreground">
            {attempts ? attemptsSentence(wait) : <SafeMarkdown text={wait.note || "A question for you."} />}
          </div>
          <p className="mt-1 text-meta text-muted-foreground">{meta.join(" · ")}</p>
        </WaitActions>
      </div>
    </li>
  );
}

const INLINE = 3;

/**
 * "Also waiting: T-218 on Priya, …", and the rest in a list. `waiting` is every
 * waiting task; those that ask the reader are listed above, so `total` is the
 * others.
 */
export function AlsoWaiting({ who, waiting, total }: { who: Who; waiting: Tasks; total: number }) {
  const { q, tasks } = waiting;
  const [open, setOpen] = useState(false);
  const others = tasks.filter((task) => !task.openWaits.some((wait) => asksUser(wait, who.selfId)));
  // A page that was mostly the reader's own leaves the line short: read on.
  const short = others.length < Math.min(INLINE, total);
  const { hasNextPage, isFetchingNextPage, fetchNextPage } = q;
  useEffect(() => {
    if (short && hasNextPage && !isFetchingNextPage) void fetchNextPage();
  }, [short, hasNextPage, isFetchingNextPage, fetchNextPage]);
  if (others.length === 0) return null;

  const entry = (task: WorkTask) => (
    <Link href={taskPath(String(task.number))} className={`text-muted-foreground hover:text-foreground hover:underline ${FOCUS_RING}`} title={task.title}>
      <span className="tabular-nums">{taskNumber(task)}</span> on {waitSubject(mainWait(task, who.selfId)!.wait, who)}
    </Link>
  );
  return (
    <p className="flex flex-wrap items-center justify-end gap-x-1 text-meta font-normal text-muted-foreground max-sm:justify-start" data-testid="work-also-waiting">
      <span>Also waiting:</span>
      {others.slice(0, INLINE).map((task, i) => (
        <span key={task.id} className="max-w-64 truncate">
          {entry(task)}
          {i < Math.min(others.length, INLINE) - 1 && ","}
        </span>
      ))}
      {total > INLINE && (
        <Popover
          open={open}
          onOpenChange={setOpen}
          align="right"
          label="Also waiting"
          panelClassName="forge-ui max-h-80 w-80 overflow-y-auto p-2"
          trigger={(props) => (
            <button {...props} type="button" className={`text-primary-ink hover:underline ${FOCUS_RING}`}>
              and {total - INLINE} more
            </button>
          )}
        >
          <ul className="space-y-1">
            {others.map((task) => (
              <li key={task.id} className="break-words">
                {entry(task)}
                <span className="ml-2">{task.title}</span>
              </li>
            ))}
          </ul>
          {q.hasNextPage && (
            <Button variant="ghost" size="sm" onClick={() => void q.fetchNextPage()} loading={q.isFetchingNextPage}>
              Show more
            </Button>
          )}
        </Popover>
      )}
    </p>
  );
}
