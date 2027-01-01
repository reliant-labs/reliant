// Copyright (c) 2026 Reliant Labs

/**
 * Everything about a task that is not its words: who is on it now, what it
 * waits on, and its lane, goal, assignee, priority, tags, projects and links.
 * Every change sends the version on screen, so a task that moved on is
 * reported, never overwritten.
 */

import { Hourglass, Plus, UserRound } from "lucide-react";
import { useState, type ReactNode } from "react";

import { SafeMarkdown } from "@/components/Chat/SafeMarkdown";
import Button from "@/components/forge-ui/button";
import DropdownMenu from "@/components/forge-ui/dropdown_menu";
import Link from "@/components/forge-ui/link";
import { externalHref } from "@/components/Gtm/shared/ui";
import { ProjectMark } from "@/components/Layout/ProjectMark";
import {
  WorkClaimHolderKind,
  WorkClaimOutcome,
  WorkLaneCategory,
  WorkSource,
  WorkWaitKind,
  type WorkClaim,
  type WorkLink,
  type WorkTask,
  type WorkWait,
} from "@/gen/reliant/v1/work_pb";
import { useProjects } from "@/hooks/project-queries";
import { runPath, taskPath } from "@/lib/paths";
import { cn } from "@/lib/utils";

import { AgentAvatar, PersonAvatar, RunIcon } from "../shared/icons";
import { ago, asksUser, categoryLabel, dateOf, elapsed, RUN_SENTENCE, roleWords, runState, taskNumber } from "../shared/model";
import type { Who } from "../shared/people";
import { AssigneePicker, GoalPicker, LanePicker, PriorityPicker, ProjectsPicker, TagPicker } from "../shared/pickers";
import { useGoals, useLanes, useTags } from "../shared/queries";
import { FOCUS_RING, RowMenu, TagChips, WriteError } from "../shared/ui";
import { attemptsSentence, WaitActions } from "../shared/waits";
import { useWorkWrite } from "../shared/writes";
import { AddWaitDialog } from "./AddWaitDialog";
import { AddLinkDialog, linkGroups, LinkList } from "./Links";

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex gap-3">
      <dt className="w-24 shrink-0 pt-0.5 text-ui text-muted-foreground">{label}</dt>
      <dd className="min-w-0 flex-1 text-ui text-foreground">{children}</dd>
    </div>
  );
}

const GROUP = "space-y-4 border-border py-4 first:pt-0 [&:not(:first-child)]:border-t";

export function TaskAttributes({ orgId, task, links, who }: { orgId: string; task: WorkTask; links: WorkLink[]; who: Who }) {
  const { lanes } = useLanes(orgId);
  const { goals, byId: goalsById } = useGoals(orgId);
  const { byId: tags } = useTags(orgId);
  const { projects } = useProjects();
  const { run, error, clearError, busy } = useWorkWrite();
  const [adding, setAdding] = useState<"wait" | "link" | null>(null);

  const update = (patch: Record<string, unknown>) => void run((m) => m.updateWorkTask({ orgId, taskId: task.id, expectedVersion: task.version, ...patch }));
  const move = (laneId: string) => void run((m) => m.moveWorkTask({ orgId, taskId: task.id, expectedVersion: task.version, laneId }));

  const goal = goalsById.get(task.goalId);
  const parent = goal ? goalsById.get(goal.parentGoalId) : undefined;
  const visibleProjects = task.projects.filter((project) => !project.private);
  const privateProjects = task.projects.length - visibleProjects.length;
  const claims = task.activeClaims;
  const waits = task.openWaits;
  const groups = linkGroups(links);
  const sourceUrl = externalHref(task.sourceUrl);

  return (
    <div data-testid="work-attributes">
      {(claims.length > 0 || waits.length > 0) && (
        <dl className={GROUP}>
          {claims.length > 0 && (
            <Row label="Now">
              <ul className="space-y-3">
                {claims.map((claim) => (
                  <Claim key={claim.id} orgId={orgId} task={task} claim={claim} who={who} />
                ))}
              </ul>
            </Row>
          )}
          {waits.length > 0 && (
            <Row label="Waits on">
              <ul className="space-y-3">
                {waits.map((wait) => (
                  <Wait key={wait.id} orgId={orgId} task={task} wait={wait} who={who} />
                ))}
              </ul>
            </Row>
          )}
        </dl>
      )}

      <dl className={GROUP}>
        <Row label="Lane">
          <LanePicker lanes={lanes} value={task.laneId} onChange={move} disabled={busy} />
        </Row>
        <Row label="Goal">
          <GoalPicker goals={goals} value={task.goalId} onChange={(goalId) => update({ goalId })} disabled={busy} />
          {parent && <p className="mt-0.5 break-words text-meta text-muted-foreground">Part of: {parent.title}</p>}
        </Row>
        <Row label="Assignee">
          <AssigneePicker who={who} value={task.assignee} onChange={(assignee) => update({ assignee })} disabled={busy} />
        </Row>
        <Row label="Priority">
          <PriorityPicker value={task.priority} onChange={(priority) => update({ priority })} disabled={busy} />
        </Row>
        <Row label="Tags">
          <TagPicker tags={tags} value={task.tagIds} onChange={(ids) => update({ tagIds: { ids } })} disabled={busy}>
            <TagChips ids={task.tagIds} tags={tags} />
          </TagPicker>
        </Row>
        <Row label="Projects">
          <ProjectsPicker projects={projects} value={visibleProjects.map((p) => p.projectId)} hidden={privateProjects} onChange={(ids) => update({ projectIds: { ids } })} disabled={busy}>
            {visibleProjects.map((p) => {
              const name = projects.find((project) => project.id === p.projectId)?.name ?? "A project";
              return (
                <span key={p.projectId} className="inline-flex items-center gap-1.5">
                  <ProjectMark name={name} id={p.projectId} />
                  <span className="break-all">{name}</span>
                </span>
              );
            })}
          </ProjectsPicker>
        </Row>
        <WriteError message={error} onDismiss={clearError} />
      </dl>

      <dl className={GROUP}>
        {groups.map((group) => (
          <Row key={group.heading} label={group.heading}>
            <LinkList links={group.links} who={who} />
          </Row>
        ))}
        {task.source !== WorkSource.RELIANT && task.source !== WorkSource.UNSPECIFIED && (
          <Row label="Lives in">
            {sourceUrl ? (
              <Link href={sourceUrl} target="_blank" rel="noopener noreferrer" className={cn("break-words hover:underline", FOCUS_RING)}>
                {task.sourceRef || (task.source === WorkSource.GITHUB ? "GitHub" : "Linear")}
              </Link>
            ) : (
              <span className="break-words">{task.sourceRef || (task.source === WorkSource.GITHUB ? "GitHub" : "Linear")}</span>
            )}
          </Row>
        )}
        {/* Pulled left by the ghost buttons' own padding, so their words line up with the labels. */}
        <div className="-ml-3 flex flex-wrap gap-2">
          <Button variant="ghost" size="sm" leftIcon={<Plus />} onClick={() => setAdding("link")}>
            Add link
          </Button>
          <Button variant="ghost" size="sm" leftIcon={<Hourglass />} onClick={() => setAdding("wait")}>
            Wait on…
          </Button>
          <ClaimMenu orgId={orgId} task={task} />
        </div>
      </dl>

      {adding === "wait" && <AddWaitDialog orgId={orgId} task={task} who={who} onClose={() => setAdding(null)} />}
      {adding === "link" && <AddLinkDialog orgId={orgId} target={{ taskId: task.id }} onClose={() => setAdding(null)} />}
    </div>
  );
}

/** Start working on it yourself: a claim on a role nobody holds. */
function ClaimMenu({ orgId, task }: { orgId: string; task: WorkTask }) {
  const { run, error, clearError, busy } = useWorkWrite();
  const open = task.category !== WorkLaneCategory.DONE && task.category !== WorkLaneCategory.DROPPED && task.category !== WorkLaneCategory.TRIAGE;
  const taken = new Set(task.activeClaims.map((claim) => claim.role));
  const roles = ["build", "review", "fix", "ship"].filter((role) => !taken.has(role));
  if (!open || task.openWaits.length > 0 || roles.length === 0) return null;
  return (
    <>
      <DropdownMenu
        align="left"
        menuClassName="forge-ui"
        disabled={busy}
        groups={[{ items: roles.map((role) => ({ label: roleWords(role).doing, onClick: () => void run((m) => m.claimWorkTask({ orgId, taskId: task.id, role })) })) }]}
        trigger={(props) => (
          <Button {...props} variant="ghost" size="sm" leftIcon={<UserRound />}>
            Work on it
          </Button>
        )}
      />
      <WriteError message={error} onDismiss={clearError} />
    </>
  );
}

function Claim({ orgId, task, claim, who }: { orgId: string; task: WorkTask; claim: WorkClaim; who: Who }) {
  const { run, error, clearError, busy } = useWorkWrite();
  const person = claim.holderKind === WorkClaimHolderKind.PERSON;
  const mine = person && claim.userId === who.selfId;
  const holder = person ? who.personName(claim.userId) : claim.private ? "a private run" : who.agentName(claim.workflowName);
  const role = roleWords(claim.role);
  const state = runState(claim);
  const finish = (outcome: WorkClaimOutcome) =>
    void run((m) => m.finishWorkClaim({ orgId, claimId: claim.id, outcome }), { gone: `The work on ${taskNumber(task)} had already ended, so nothing changed.` });
  return (
    <li className="flex gap-2">
      {person ? <PersonAvatar name={who.personInitialName(claim.userId)} /> : claim.private ? <AgentAvatar /> : <RunIcon state={state} className="mt-0.5" />}
      <div className="min-w-0 flex-1">
        <p className="break-words font-medium">
          {state === "going" ? role.being : `Held for ${role.verb}`} by {holder === "You" ? "you" : holder}
        </p>
        {state !== "going" && <p className="break-words">{RUN_SENTENCE[state]}</p>}
        <p className="text-muted-foreground">
          {state === "going" ? `For ${elapsed(dateOf(claim.createdAt))}` : `Started ${ago(dateOf(claim.createdAt))}`}
          {!person && !claim.private && claim.chatId && (
            <>
              {" · "}
              <Link href={runPath(claim.chatId)} className={cn("text-primary-ink hover:underline", FOCUS_RING)}>
                Open run
              </Link>
            </>
          )}
        </p>
        {mine && (
          <div className="mt-1 flex flex-wrap gap-2">
            <Button variant="outline" size="xs" onClick={() => finish(WorkClaimOutcome.DONE)} disabled={busy}>
              I&apos;m done
            </Button>
            <Button variant="ghost" size="xs" onClick={() => finish(WorkClaimOutcome.RELEASED)} disabled={busy}>
              Give it back
            </Button>
          </div>
        )}
        {state === "stopped" && !mine && (
          <Button variant="outline" size="xs" className="mt-1" onClick={() => finish(WorkClaimOutcome.RELEASED)} disabled={busy}>
            Take it off this run
          </Button>
        )}
        <WriteError message={error} onDismiss={clearError} />
      </div>
      {!mine && state !== "stopped" && (
        <RowMenu
          label={`Actions for ${holder}`}
          disabled={busy}
          items={[
            {
              label: person ? `Take it off ${holder}` : "Take it off this run",
              hint: person ? undefined : "The run keeps going",
              onClick: () => finish(WorkClaimOutcome.RELEASED),
            },
          ]}
        />
      )}
    </li>
  );
}

function Wait({ orgId, task, wait, who }: { orgId: string; task: WorkTask; wait: WorkWait; who: Who }) {
  const subject = `${taskNumber(task)} ${task.title}`;
  const mine = asksUser(wait, who.selfId);
  let body: ReactNode;
  if (wait.kind === WorkWaitKind.TASK) {
    const other = wait.onTask;
    body = other ? (
      <>
        <Link href={taskPath(String(other.number))} className={cn("break-words hover:underline", FOCUS_RING)}>
          {other.title}
        </Link>
        <p className="text-muted-foreground">
          {taskNumber(other)} · {categoryLabel(other.category)}
        </p>
      </>
    ) : (
      <p>Another task</p>
    );
  } else if (wait.kind === WorkWaitKind.ATTEMPTS) {
    body = (
      <>
        <p className="break-words">{attemptsSentence({ ...wait, failureReasons: [] })}</p>
        {wait.failureReasons.length > 0 && (
          <ul className="mt-1 list-disc space-y-1 pl-4 text-muted-foreground">
            {wait.failureReasons.map((reason, i) => (
              <li key={i} className="break-words">
                {reason}
              </li>
            ))}
          </ul>
        )}
      </>
    );
  } else {
    const asked = !mine && wait.kind === WorkWaitKind.PERSON ? (wait.onUserId ? who.personName(wait.onUserId) : "Any member") : "";
    body = (
      <>
        {asked && <p className="font-medium">{asked}</p>}
        <div className={cn("break-words", asked && "text-muted-foreground")}>
          <SafeMarkdown text={wait.note || "A question to answer."} />
        </div>
      </>
    );
  }
  return (
    <li className="flex gap-2">
      <Hourglass className={cn("mt-0.5 size-3.5 shrink-0", mine ? "text-warning" : "text-muted-foreground")} aria-hidden="true" />
      <div className="min-w-0 flex-1">
        <WaitActions orgId={orgId} wait={wait} subject={subject} layout="stack">
          {mine && <p className="font-medium">Waiting on you</p>}
          {body}
        </WaitActions>
      </div>
    </li>
  );
}
