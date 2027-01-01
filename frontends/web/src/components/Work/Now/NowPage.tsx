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
import { WorkActorKind, WorkClaimHolderKind, WorkLaneCategory, type WorkClaim, type WorkTask } from "@/gen/reliant/v1/work_pb";
import { useListWorkTasksInfinite } from "@/hooks/work-service-hooks_gen";
import { tasksPath } from "@/lib/paths";

import { useTaskFilter, withFilter } from "../shared/filter";
import { AgentAvatar, AssigneeMark, LiveSpinner, PersonAvatar, PriorityIcon } from "../shared/icons";
import { dateOf, elapsed, OPEN_CATEGORIES, roleWords } from "../shared/model";
import { useWho, type Who } from "../shared/people";
import { LIVE, useTags } from "../shared/queries";
import { useWorkScope } from "../shared/scope";
import { useWorkSearch } from "../shared/search";
import { useTasks, type TaskWhere } from "../shared/tasks";
import { TasksFrame } from "../shared/TasksFrame";
import { FOCUS_RING, LoadError, Loading, RowList, Section, TagChips, TaskTitleLink } from "../shared/ui";
import { useWorkOrgId, WorkShell } from "../shared/WorkShell";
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
            <Section title="Being worked on" count={claimed.total} testId="work-claimed">
              <RowList>
                {claimed.tasks.flatMap((task) => task.activeClaims.map((claim) => <ClaimRow key={claim.id} task={task} claim={claim} who={who} />))}
              </RowList>
              {claimed.q.hasNextPage && (
                <Button variant="ghost" size="sm" className="mt-2" onClick={() => void claimed.q.fetchNextPage()} loading={claimed.q.isFetchingNextPage}>
                  Show more
                </Button>
              )}
            </Section>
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

function ClaimRow({ task, claim, who }: { task: WorkTask; claim: WorkClaim; who: Who }) {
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
