// Copyright (c) 2026 Reliant Labs

/**
 * Waiting on you (ListWorkWaits MINE), with what each wait asks and the act
 * that ends it, and Also waiting (OTHERS): every other waiting task, so a
 * waiting task is never missing from the page.
 */

import { Hourglass } from "lucide-react";
import { useState, type ReactNode } from "react";

import { SafeMarkdown } from "@/components/Chat/SafeMarkdown";
import Button from "@/components/forge-ui/button";
import Link from "@/components/forge-ui/link";
import Popover from "@/components/forge-ui/popover";
import { WorkPriority, WorkWaitKind, WorkWaitScope, type WorkWait } from "@/gen/reliant/v1/work_pb";
import { useListWorkWaitsInfinite } from "@/hooks/work-service-hooks_gen";
import { taskPath } from "@/lib/paths";

import { ago, dateOf, priorityLabel, taskNumber } from "../shared/model";
import type { Who } from "../shared/people";
import { LIVE } from "../shared/queries";
import { FOCUS_RING, LoadError, Loading, RowList, Section } from "../shared/ui";
import { attemptsSentence, WaitActions } from "../shared/waits";
import { useWorkOrgId } from "../shared/WorkShell";

const PAGE_SIZE = 20;

export function useWaits(orgId: string, scope: WorkWaitScope) {
  const q = useListWorkWaitsInfinite({ orgId, scope, pageSize: PAGE_SIZE }, { ...LIVE, enabled: !!orgId });
  const waits = q.data?.pages.flatMap((page) => page.waits) ?? [];
  return { q, waits, taskCount: q.data?.pages[0]?.taskCount ?? 0, total: q.data?.pages[0]?.totalCount ?? 0 };
}

export type Waits = ReturnType<typeof useWaits>;

export function WaitingOnYou({ who, mine, aside }: { who: Who; mine: Waits; aside?: ReactNode }) {
  const { q, waits, taskCount } = mine;
  if (q.isPending) return <Loading label="Reading what waits on you" />;
  if (q.isError && !q.data) return <LoadError title="Couldn't read what waits on you" onRetry={() => void q.refetch()} />;
  // With nothing on you, what the others wait on still shows.
  if (waits.length === 0) return aside ? <div className="px-1">{aside}</div> : null;
  return (
    <Section title="Waiting on you" count={taskCount} aside={aside} testId="work-waiting-mine">
      <RowList>
        {waits.map((wait) => (
          <WaitRow key={wait.id} wait={wait} who={who} />
        ))}
      </RowList>
      {q.hasNextPage && (
        <Button variant="ghost" size="sm" className="mt-2" onClick={() => void q.fetchNextPage()} loading={q.isFetchingNextPage}>
          Show more
        </Button>
      )}
    </Section>
  );
}

function WaitRow({ wait, who }: { wait: WorkWait; who: Who }) {
  const orgId = useWorkOrgId();
  const task = wait.task;
  if (!task) return null;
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
        <WaitActions
          orgId={orgId}
          wait={wait}
          subject={`${taskNumber(task)} ${task.title}`}
          layout="row"
        >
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

function waitsOn(wait: WorkWait, who: Who): string {
  if (wait.kind === WorkWaitKind.TASK) return wait.onTask ? taskNumber(wait.onTask) : "another task";
  if (wait.kind === WorkWaitKind.CONDITION) return wait.note;
  return wait.onUserId ? who.personName(wait.onUserId) : "a person";
}

const INLINE = 3;

/** "Also waiting: T-218 on Priya, …", and the rest in a list. */
export function AlsoWaiting({ who, others }: { who: Who; others: Waits }) {
  const { q, waits, total } = others;
  const [open, setOpen] = useState(false);
  if (waits.length === 0) return null;
  const entry = (wait: WorkWait) =>
    wait.task && (
      <Link href={taskPath(String(wait.task.number))} className={`text-muted-foreground hover:text-foreground hover:underline ${FOCUS_RING}`} title={wait.task.title}>
        <span className="tabular-nums">{taskNumber(wait.task)}</span> on {waitsOn(wait, who)}
      </Link>
    );
  return (
    <p className="flex flex-wrap items-center justify-end gap-x-1 text-meta font-normal max-sm:justify-start text-muted-foreground" data-testid="work-also-waiting">
      <span>Also waiting:</span>
      {waits.slice(0, INLINE).map((wait, i) => (
        <span key={wait.id} className="max-w-64 truncate">
          {entry(wait)}
          {i < Math.min(waits.length, INLINE) - 1 && ","}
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
            {waits.map((wait) => (
              <li key={wait.id} className="break-words">
                {entry(wait)}
                <span className="ml-2">{wait.task?.title}</span>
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
