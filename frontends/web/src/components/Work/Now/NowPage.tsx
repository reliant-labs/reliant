// Copyright (c) 2026 Reliant Labs

/**
 * Tasks, the Now view (`/tasks`): what waits on you, what agents proposed,
 * what is being worked on and what can be started, within the shell's scope
 * and the filter.
 */

import { CircleDashed, UserRound } from "lucide-react";

import Button from "@/components/forge-ui/button";
import EmptyState from "@/components/forge-ui/empty_state";
import Link from "@/components/forge-ui/link";
import { WorkActorKind, WorkClaimHolderKind, WorkClaimOutcome, WorkLaneCategory, type WorkClaim, type WorkTask } from "@/gen/reliant/v1/work_pb";
import { useListWorkTasksInfinite } from "@/hooks/work-service-hooks_gen";
import { runPath, tasksPath } from "@/lib/paths";

import { useTaskFilter, withFilter } from "../shared/filter";
import { AgentAvatar, AssigneeMark, PersonAvatar, PriorityIcon, RunIcon } from "../shared/icons";
import { dateOf, elapsed, OPEN_CATEGORIES, RUN_SENTENCE, roleWords, runState, taskNumber, type RunState } from "../shared/model";
import { useWho, type Who } from "../shared/people";
import { LIVE, useTags } from "../shared/queries";
import { useWorkScope } from "../shared/scope";
import { useWorkSearch } from "../shared/search";
import { useTasks, type TaskWhere } from "../shared/tasks";
import { TasksFrame } from "../shared/TasksFrame";
import { FOCUS_RING, LoadError, Loading, RowList, Section, TagChips, TaskTitleLink, WriteError } from "../shared/ui";
import { useWorkOrgId, WorkShell } from "../shared/WorkShell";
import { useWorkWrite } from "../shared/writes";
import { ProposalReview } from "./ProposalReview";
import { AlsoWaiting, WaitingOnYou } from "./WaitingSection";

export function NowPage() {
  return (
    <WorkShell testId="work-now">
      <Now />
    </WorkShell>
  );
}

const READY_PAGE = 5;
const PAGE = 20;
const PROPOSED: TaskWhere = { categories: [WorkLaneCategory.TRIAGE], createdByKind: WorkActorKind.AGENT };

/**
 * How many tasks matching `where` are outside the projects in view. The filter
 * is left out of both counts: this is about the scope alone.
 */
function useElsewhere(orgId: string, where: TaskWhere, enabled: boolean): number {
  const here = useTasks(orgId, where, { pageSize: 1, enabled, unfiltered: true });
  const everywhere = useListWorkTasksInfinite({ orgId, ...where, pageSize: 1 }, { ...LIVE, enabled: !!orgId && enabled });
  const total = everywhere.data?.pages[0]?.totalCount ?? 0;
  return here.q.data && total > here.total ? total - here.total : 0;
}

/** What asks something of the reader outside the projects in view, so none is missed. */
function Elsewhere({ orgId, selfId, projects }: { orgId: string; selfId: string; projects: number }) {
  const { filter } = useTaskFilter();
  const waiting = useElsewhere(orgId, { waitingOnUserId: selfId, categories: OPEN_CATEGORIES }, !!selfId);
  const proposed = useElsewhere(orgId, PROPOSED, true);
  const found = [waiting ? `${waiting} more waiting on you` : "", proposed ? `${proposed} proposed by agents` : ""].filter(Boolean);
  if (!found.length) return null;
  return (
    <p className="px-1 text-meta text-muted-foreground" data-testid="work-elsewhere">
      {found.join(" and ")} outside {projects === 1 ? "this project" : "these projects"}.{" "}
      {/* The lens and focus would narrow it again: they are dropped. */}
      <Link href={`${withFilter(tasksPath(), filter)}${withFilter("", filter) ? "&" : "?"}projects=all`} dropSearch={["group", "tag", "focus"]} className={`text-primary-ink hover:underline ${FOCUS_RING}`}>
        Show all projects
      </Link>
    </p>
  );
}

function Now() {
  const orgId = useWorkOrgId();
  const who = useWho(orgId);
  const { flag, set } = useWorkSearch();
  const scope = useWorkScope();
  const filter = useTaskFilter();
  const reviewing = flag("review");
  const selfId = who.selfId;

  const mine = useTasks(orgId, { waitingOnUserId: selfId, categories: OPEN_CATEGORIES }, { pageSize: PAGE, enabled: !!selfId });
  const waiting = useTasks(orgId, { waiting: true, categories: OPEN_CATEGORIES }, { pageSize: PAGE, enabled: !!selfId });
  const proposals = useTasks(orgId, PROPOSED, { pageSize: 25 });
  const claimed = useTasks(orgId, { claimed: true }, { pageSize: PAGE });
  const ready = useTasks(orgId, { categories: [WorkLaneCategory.READY], waiting: false, claimed: false }, { pageSize: READY_PAGE });

  const where = !scope.narrowed ? "" : scope.projectIds.length === 1 ? "this project" : "these projects";
  const otherTotal = Math.max(0, waiting.total - mine.total);
  const settled = [mine.q, waiting.q, proposals.q, claimed.q, ready.q].every((q) => q.isSuccess);
  const empty = settled && !mine.total && !waiting.total && !proposals.total && !claimed.total && !ready.total;

  return (
    <TasksFrame view="now" orgId={orgId} who={who}>
      {scope.narrowed && <Elsewhere orgId={orgId} selfId={selfId} projects={scope.projectIds.length} />}
      {empty ? (
        filter.count ? (
          <EmptyState title="No task matches" description="Nothing that needs doing matches this filter." actionLabel="Clear the filter" onAction={filter.clear} />
        ) : (
          <EmptyState
            title={where ? `Nothing needs you in ${where}` : "Nothing needs you right now"}
            description={`Nothing ${where ? `in ${where} ` : ""}is waiting, proposed, being worked on or ready to start.`}
            actionLabel="New task"
            onAction={() => set({ new: true })}
          />
        )
      ) : (
        <>
          <WaitingOnYou who={who} mine={mine} aside={otherTotal > 0 ? <AlsoWaiting who={who} waiting={waiting} total={otherTotal} /> : undefined} />

          {proposals.q.isError && !proposals.q.data ? (
            <LoadError title="Couldn't read the proposals" onRetry={() => void proposals.q.refetch()} />
          ) : proposals.total > 0 ? (
            <Section title="Proposed by agents" count={proposals.total} hint="Nobody works on these until you accept them" testId="work-proposed">
              <div className="flex flex-col gap-3 rounded-xl border border-border px-3 py-2 sm:flex-row sm:items-center sm:px-4">
                <div className="flex min-w-0 flex-1 items-center gap-3 text-ui text-foreground">
                  <CircleDashed className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                  <span className="min-w-0 break-words">
                    {proposals.tasks[0]?.title}
                    {proposals.total > 1 && `, and ${proposals.total - 1} more`}
                  </span>
                </div>
                <Button variant="outline" size="sm" onClick={() => set({ review: true })}>
                  Go through them
                </Button>
              </div>
            </Section>
          ) : null}

          {claimed.q.isPending ? (
            <Loading label="Reading what is being worked on" />
          ) : claimed.q.isError && !claimed.q.data ? (
            <LoadError title="Couldn't read what is being worked on" onRetry={() => void claimed.q.refetch()} />
          ) : claimed.total > 0 ? (
            <Claimed
              orgId={orgId}
              who={who}
              tasks={claimed.tasks}
              total={claimed.total}
              hasMore={claimed.q.hasNextPage}
              loadingMore={claimed.q.isFetchingNextPage}
              onMore={() => void claimed.q.fetchNextPage()}
            />
          ) : null}

          {ready.q.isPending ? (
            <Loading label="Reading what is ready to start" />
          ) : ready.q.isError && !ready.q.data ? (
            <LoadError title="Couldn't read what is ready to start" onRetry={() => void ready.q.refetch()} />
          ) : ready.total > 0 ? (
            <Ready
              orgId={orgId}
              who={who}
              tasks={ready.tasks}
              total={ready.total}
              hasMore={ready.q.hasNextPage}
              loadingMore={ready.q.isFetchingNextPage}
              onMore={() => void ready.q.fetchNextPage()}
            />
          ) : null}
        </>
      )}

      {reviewing && <ProposalReview proposals={proposals} who={who} onClose={() => set({ review: undefined }, { replace: true })} />}
    </TasksFrame>
  );
}

/**
 * The claimed tasks, those whose run isn't moving apart from those being worked
 * on. The server can't page them by run state, so the split and its counts are
 * of the rows read so far.
 */
function Claimed({
  orgId,
  who,
  tasks,
  total,
  hasMore,
  loadingMore,
  onMore,
}: {
  orgId: string;
  who: Who;
  tasks: WorkTask[];
  total: number;
  hasMore: boolean;
  loadingMore: boolean;
  onMore: () => void;
}) {
  const claims = tasks.flatMap((task) => task.activeClaims.map((claim) => ({ task, claim })));
  const going = claims.filter(({ claim }) => runState(claim) === "going");
  const held = claims.filter(({ claim }) => runState(claim) !== "going");
  const heldOnly = tasks.filter((task) => task.activeClaims.every((claim) => runState(claim) !== "going")).length;
  const rows = (list: typeof claims) => (
    <RowList>
      {list.map(({ task, claim }) => (
        <ClaimRow key={claim.id} orgId={orgId} task={task} claim={claim} who={who} />
      ))}
    </RowList>
  );
  return (
    <>
      {held.length > 0 && (
        <Section title="Stopped or waiting" count={new Set(held.map(({ task }) => task.id)).size} testId="work-held">
          {rows(held)}
        </Section>
      )}
      {(going.length > 0 || hasMore) && (
        <Section title="Being worked on" count={total - heldOnly} testId="work-claimed">
          {going.length > 0 && rows(going)}
          {hasMore && (
            <Button variant="ghost" size="sm" className="mt-2" onClick={onMore} loading={loadingMore}>
              Show more
            </Button>
          )}
        </Section>
      )}
    </>
  );
}

const HELD_DOING: Record<Exclude<RunState, "going">, string> = { waiting: "Waiting", stopped: "Stopped" };

function ClaimRow({ orgId, task, claim, who }: { orgId: string; task: WorkTask; claim: WorkClaim; who: Who }) {
  const person = claim.holderKind === WorkClaimHolderKind.PERSON;
  const holder = person ? who.personName(claim.userId) : claim.private ? "Private run" : who.agentName(claim.workflowName);
  const role = roleWords(claim.role);
  const state = runState(claim);
  return (
    <li className="px-3 py-2 sm:px-4">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 sm:flex-nowrap">
        {person ? <UserRound className="size-3.5 shrink-0 text-info" aria-hidden="true" /> : <RunIcon state={state} />}
        <TaskTitleLink task={task} className="min-w-0 flex-1 max-sm:basis-[calc(100%-2rem)]" />
        <div className="flex shrink-0 items-center gap-3 text-ui text-foreground max-sm:ml-6 max-sm:text-meta">
          <span className="sm:w-20">{state === "going" ? role.doing : HELD_DOING[state]}</span>
          <span className="flex min-w-0 items-center gap-2 sm:w-36">
            {person ? <PersonAvatar name={who.personInitialName(claim.userId)} /> : <AgentAvatar />}
            <span className="truncate">{holder}</span>
          </span>
          {/* Not for a held run: beside "Stopped" the claim's age reads as since when. */}
          <span className="text-right tabular-nums text-muted-foreground sm:w-16">{state === "going" && elapsed(dateOf(claim.createdAt))}</span>
        </div>
      </div>
      {state !== "going" && <HeldRun orgId={orgId} task={task} claim={claim} state={state} />}
    </li>
  );
}

/** Under a claim whose run isn't moving: why, and the ways on. */
function HeldRun({ orgId, task, claim, state }: { orgId: string; task: WorkTask; claim: WorkClaim; state: Exclude<RunState, "going"> }) {
  const { run, error, clearError, busy } = useWorkWrite();
  const release = () =>
    void run((m) => m.finishWorkClaim({ orgId, claimId: claim.id, outcome: WorkClaimOutcome.RELEASED }), {
      gone: `The work on ${taskNumber(task)} had already ended, so nothing changed.`,
    });
  return (
    <div className="ml-6 mt-1 space-y-1">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-meta text-muted-foreground">
        <p className="min-w-0 break-words">{RUN_SENTENCE[state]}</p>
        {!claim.private && claim.chatId && (
          <Link href={runPath(claim.chatId)} className={`text-primary-ink hover:underline ${FOCUS_RING}`} aria-label={`Open run for ${taskNumber(task)}`}>
            Open run
          </Link>
        )}
        {state === "stopped" && (
          <Button variant="outline" size="xs" onClick={release} disabled={busy} aria-label={`Take it off this run: ${taskNumber(task)}`}>
            Take it off this run
          </Button>
        )}
      </div>
      <WriteError message={error} onDismiss={clearError} />
    </div>
  );
}

function Ready({
  orgId,
  who,
  tasks,
  total,
  hasMore,
  loadingMore,
  onMore,
}: {
  orgId: string;
  who: Who;
  tasks: WorkTask[];
  total: number;
  hasMore: boolean;
  loadingMore: boolean;
  onMore: () => void;
}) {
  const { byId: tags } = useTags(orgId);
  return (
    <Section title="Ready to start" count={total} hint="Highest priority first" testId="work-ready">
      <RowList>
        {tasks.map((task) => (
          <li key={task.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2 sm:flex-nowrap sm:px-4">
            <PriorityIcon priority={task.priority} />
            <TaskTitleLink task={task} className="min-w-0 flex-1" />
            <div className="flex shrink-0 items-center gap-3 max-sm:ml-6 max-sm:basis-full">
              <span className="flex gap-1">
                <TagChips ids={task.tagIds} tags={tags} />
              </span>
              <AssigneeMark assignee={task.assignee} who={who} />
            </div>
          </li>
        ))}
      </RowList>
      {hasMore && (
        <Button variant="ghost" size="sm" className="mt-2" onClick={onMore} loading={loadingMore}>
          Show more ({total - tasks.length} left)
        </Button>
      )}
    </Section>
  );
}
