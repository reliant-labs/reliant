// Copyright (c) 2026 Reliant Labs

/**
 * Tasks, the Now view (`/tasks`): what waits on you, what agents proposed,
 * what is being worked on and what can be started. No filter: half the page
 * could not honour one.
 */

import { CircleDashed, Plus, UserRound } from "lucide-react";

import Button from "@/components/forge-ui/button";
import EmptyState from "@/components/forge-ui/empty_state";
import { WorkClaimHolderKind, WorkLaneCategory, WorkWaitScope, type WorkClaim, type WorkTask } from "@/gen/reliant/v1/work_pb";
import { useListWorkClaimsInfinite, useListWorkTasksInfinite } from "@/hooks/work-service-hooks_gen";

import { NewTaskDialog } from "../Task/NewTaskDialog";
import { AgentAvatar, AssigneeMark, LiveSpinner, PersonAvatar, PriorityIcon } from "../shared/icons";
import { dateOf, elapsed, roleWords } from "../shared/model";
import { useWho, type Who } from "../shared/people";
import { LIVE, useTags } from "../shared/queries";
import { useWorkSearch } from "../shared/search";
import { LoadError, Loading, RowList, Section, TagChips, TaskTitleLink } from "../shared/ui";
import { useWorkOrgId, WorkShell } from "../shared/WorkShell";
import { ProposalReview } from "./ProposalReview";
import { useProposals } from "./proposals";
import { AlsoWaiting, useWaits, WaitingOnYou } from "./WaitingSection";

export function NowPage() {
  return (
    <WorkShell testId="work-now">
      <Now />
    </WorkShell>
  );
}

const READY_PAGE = 5;

function Now() {
  const orgId = useWorkOrgId();
  const who = useWho(orgId);
  const { flag, set } = useWorkSearch();
  const creating = flag("new");
  const reviewing = flag("review");

  const mine = useWaits(orgId, WorkWaitScope.MINE);
  const others = useWaits(orgId, WorkWaitScope.OTHERS);
  const proposals = useProposals(orgId);
  const claims = useListWorkClaimsInfinite({ orgId, pageSize: 20 }, { ...LIVE, enabled: !!orgId });
  const ready = useListWorkTasksInfinite(
    { orgId, categories: [WorkLaneCategory.READY], waiting: false, claimed: false, pageSize: READY_PAGE },
    { ...LIVE, enabled: !!orgId },
  );

  const claimRows = claims.data?.pages.flatMap((page) => page.claims) ?? [];
  const claimTotal = claims.data?.pages[0]?.totalCount ?? 0;
  const readyRows = ready.data?.pages.flatMap((page) => page.tasks) ?? [];
  const readyTotal = ready.data?.pages[0]?.totalCount ?? 0;

  const settled = [mine.q, others.q, proposals.q, claims, ready].every((q) => q.isSuccess);
  const empty = settled && !mine.total && !others.total && !proposals.total && !claimTotal && !readyTotal;

  return (
    <>
      <header className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="text-title text-foreground">Tasks</h1>
        <Button leftIcon={<Plus />} onClick={() => set({ new: true })}>
          New task
        </Button>
      </header>

      {empty ? (
        <EmptyState
          title="Nothing needs you right now"
          description="Nothing is waiting, proposed, being worked on or ready to start."
          actionLabel="New task"
          onAction={() => set({ new: true })}
        />
      ) : (
        <>
          <WaitingOnYou who={who} mine={mine} aside={others.total > 0 ? <AlsoWaiting who={who} others={others} /> : undefined} />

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

          {claims.isPending ? (
            <Loading label="Reading what is being worked on" />
          ) : claims.isError && !claims.data ? (
            <LoadError title="Couldn't read what is being worked on" onRetry={() => void claims.refetch()} />
          ) : claimTotal > 0 ? (
            <Section title="Being worked on" count={claimTotal} testId="work-claimed">
              <RowList>
                {claimRows.map((claim) => (
                  <ClaimRow key={claim.id} claim={claim} who={who} />
                ))}
              </RowList>
              {claims.hasNextPage && (
                <Button variant="ghost" size="sm" className="mt-2" onClick={() => void claims.fetchNextPage()} loading={claims.isFetchingNextPage}>
                  Show more
                </Button>
              )}
            </Section>
          ) : null}

          {ready.isPending ? (
            <Loading label="Reading what is ready to start" />
          ) : ready.isError && !ready.data ? (
            <LoadError title="Couldn't read what is ready to start" onRetry={() => void ready.refetch()} />
          ) : readyTotal > 0 ? (
            <Ready
              orgId={orgId}
              who={who}
              tasks={readyRows}
              total={readyTotal}
              hasMore={ready.hasNextPage}
              loadingMore={ready.isFetchingNextPage}
              onMore={() => void ready.fetchNextPage()}
            />
          ) : null}
        </>
      )}

      {reviewing && <ProposalReview proposals={proposals} who={who} onClose={() => set({ review: undefined }, { replace: true })} />}
      {creating && <NewTaskDialog who={who} onClose={() => set({ new: undefined }, { replace: true })} />}
    </>
  );
}

function ClaimRow({ claim, who }: { claim: WorkClaim; who: Who }) {
  const task = claim.task;
  if (!task) return null;
  const person = claim.holderKind === WorkClaimHolderKind.PERSON;
  const holder = person ? who.personName(claim.userId) : claim.private ? "Private run" : who.agentName(claim.workflowName);
  const role = roleWords(claim.role);
  return (
    <li className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2 sm:flex-nowrap sm:px-4">
      {person ? <UserRound className="size-3.5 shrink-0 text-info" aria-hidden="true" /> : <LiveSpinner />}
      <TaskTitleLink task={task} className="min-w-0 flex-1 max-sm:basis-[calc(100%-2rem)]" />
      <div className="flex shrink-0 items-center gap-3 text-ui text-foreground max-sm:ml-6 max-sm:text-meta">
        <span className="sm:w-20">{role.doing}</span>
        <span className="flex min-w-0 items-center gap-2 sm:w-36">
          {person ? <PersonAvatar name={who.personInitialName(claim.userId)} /> : <AgentAvatar />}
          <span className="truncate">{holder}</span>
        </span>
        <span className="text-right tabular-nums text-muted-foreground sm:w-16">{elapsed(dateOf(claim.createdAt))}</span>
      </div>
    </li>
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
