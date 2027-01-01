// Copyright (c) 2026 Reliant Labs

/**
 * Tasks, the List (`/tasks/list`): tasks grouped by lane, work in hand first,
 * with the chosen one (`?task=`) beside it. J and K (or the arrows) choose,
 * Enter opens, L, A and C act. On a narrow screen a row opens the task.
 */

import { useNavigate } from "@tanstack/react-router";
import { ChevronDown, ChevronRight } from "lucide-react";
import { useCallback, useEffect, useRef, useState, type MouseEvent } from "react";

import EmptyState from "@/components/forge-ui/empty_state";
import Link from "@/components/forge-ui/link";
import { WorkLaneCategory, type WorkLane } from "@/gen/reliant/v1/work_pb";
import { useMediaQuery } from "@/hooks/useMediaQuery";
import { taskPath, tasksListPath } from "@/lib/paths";
import { cn } from "@/lib/utils";

import { useTaskFilter } from "../shared/filter";
import { AssigneeMark, LaneIcon, PriorityIcon } from "../shared/icons";
import { taskNumber } from "../shared/model";
import { useWho, type Who } from "../shared/people";
import { useLanes } from "../shared/queries";
import { useWorkSearch } from "../shared/search";
import { StatusInline } from "../shared/status";
import { useTasks } from "../shared/tasks";
import { TasksFrame } from "../shared/TasksFrame";
import { FOCUS_RING, LoadError, Loading } from "../shared/ui";
import { useWorkOrgId, WorkShell } from "../shared/WorkShell";
import { paneAct, TaskPane } from "./TaskPane";

const PAGE_SIZE = 10;

/** Work in hand first, then what can be started, then what waits to be accepted. */
const GROUP_ORDER = [
  WorkLaneCategory.IN_PROGRESS,
  WorkLaneCategory.REVIEW,
  WorkLaneCategory.SHIPPING,
  WorkLaneCategory.READY,
  WorkLaneCategory.TRIAGE,
  WorkLaneCategory.DONE,
  WorkLaneCategory.DROPPED,
];

export function ListPage() {
  return (
    <WorkShell testId="work-list" path={tasksListPath()} width="full">
      <List />
    </WorkShell>
  );
}

const rowsIn = (root: HTMLElement | null) => [...(root?.querySelectorAll<HTMLAnchorElement>("a[data-work-row]") ?? [])];

function typing(target: EventTarget | null): boolean {
  return target instanceof HTMLElement && (target.isContentEditable || ["INPUT", "TEXTAREA", "SELECT"].includes(target.tagName));
}

function List() {
  const orgId = useWorkOrgId();
  const who = useWho(orgId);
  const lanes = useLanes(orgId);
  const filter = useTaskFilter();
  const any = useTasks(orgId, {}, { pageSize: 1 });
  const { text, set } = useWorkSearch();
  const navigate = useNavigate();
  const beside = useMediaQuery("(min-width: 1024px)");
  const chosen = text("task");
  const list = useRef<HTMLDivElement>(null);
  const pane = useRef<HTMLElement>(null);
  const flipped = new Set(text("fold").split(",").filter(Boolean));
  const flip = (laneId: string) => {
    const next = new Set(flipped);
    if (!next.delete(laneId)) next.add(laneId);
    set({ fold: [...next].join(",") || undefined }, { replace: true });
  };

  const ordered = [...lanes.lanes].sort((a, b) => GROUP_ORDER.indexOf(a.category) - GROUP_ORDER.indexOf(b.category) || a.position - b.position);

  // With the pane on screen something is in it: the first row, until one is
  // chosen. Each lane says what its first open row is once it has been read,
  // so a lane that answers early doesn't jump ahead of the ones above it.
  const [leads, setLeads] = useState<Record<string, string>>({});
  const onLead = useCallback((laneId: string, number: string) => setLeads((current) => (current[laneId] === number ? current : { ...current, [laneId]: number })), []);
  let first = "";
  for (const lane of ordered) {
    const lead = leads[lane.id];
    if (lead === undefined) break;
    if (lead) {
      first = lead;
      break;
    }
  }
  useEffect(() => {
    if (beside && !chosen && first) set({ task: first }, { replace: true });
  }, [beside, chosen, first, set]);

  useEffect(() => {
    const onKeyDown = (event: globalThis.KeyboardEvent) => {
      if (event.defaultPrevented || event.metaKey || event.ctrlKey || event.altKey || typing(event.target)) return;
      // A dialog or menu has the keyboard.
      if (document.querySelector('[role="dialog"], [role="menu"], [role="listbox"]')) return;
      const direction = event.key === "j" || event.key === "ArrowDown" ? 1 : event.key === "k" || event.key === "ArrowUp" ? -1 : 0;
      if (direction) {
        const rows = rowsIn(list.current);
        if (!rows.length) return;
        event.preventDefault();
        const at = rows.findIndex((row) => row === document.activeElement || (document.activeElement === document.body && row.dataset.workRow === chosen));
        const from = at >= 0 ? at : rows.findIndex((row) => row.dataset.workRow === chosen);
        const next = rows[Math.min(Math.max(from + direction, 0), rows.length - 1)]!;
        next.focus();
        next.scrollIntoView?.({ block: "nearest" });
        if (beside) set({ task: next.dataset.workRow }, { replace: true });
      } else if (event.key === "Enter") {
        // A focused button or link does its own thing.
        const target = event.target as HTMLElement;
        if (chosen && (target === document.body || target.dataset.workRow !== undefined)) {
          event.preventDefault();
          // The row in focus, which Tab can move off the chosen one.
          void navigate({ to: taskPath(target.dataset.workRow ?? chosen) });
        }
      } else if (beside && (event.key === "l" || event.key === "a" || event.key === "c")) {
        event.preventDefault();
        paneAct(pane.current, event.key);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [beside, chosen, navigate, set]);

  return (
    <div className={cn("gap-6", beside && chosen && "grid grid-cols-[minmax(0,1fr)_minmax(20rem,28rem)] xl:grid-cols-[minmax(0,1fr)_minmax(24rem,34rem)]")}>
      <div className="min-w-0 space-y-6">
        <TasksFrame view="list" orgId={orgId} who={who}>
          {lanes.isPending ? (
            <Loading label="Reading the tasks" rows={8} />
          ) : lanes.error && !lanes.lanes.length ? (
            <LoadError title="Couldn't read the tasks" onRetry={() => void lanes.refetch()} />
          ) : any.q.isSuccess && !any.total ? (
            filter.count ? (
              <EmptyState title="No task matches" description="No task matches this filter." actionLabel="Clear the filter" onAction={filter.clear} />
            ) : (
              <EmptyState title="No tasks yet" description="A task is one piece of work, with its own definition of done." actionLabel="New task" onAction={() => set({ new: true })} />
            )
          ) : (
            <div ref={list} className="space-y-3">
              {ordered.map((lane) => (
                <Group
                  key={lane.id}
                  orgId={orgId}
                  lane={lane}
                  who={who}
                  flipped={flipped.has(lane.id)}
                  onFlip={() => flip(lane.id)}
                  chosen={beside ? chosen : ""}
                  onChoose={beside ? (task) => set({ task }, { replace: true }) : undefined}
                  onLead={onLead}
                />
              ))}
            </div>
          )}
        </TasksFrame>
      </div>
      {beside && chosen && <TaskPane orgId={orgId} taskRef={chosen} who={who} paneRef={pane} />}
    </div>
  );
}

function Group({
  orgId,
  lane,
  who,
  flipped,
  onFlip,
  chosen,
  onChoose,
  onLead,
}: {
  orgId: string;
  lane: WorkLane;
  who: Who;
  flipped: boolean;
  onFlip: () => void;
  chosen: string;
  onChoose?: (number: string) => void;
  onLead: (laneId: string, number: string) => void;
}) {
  const finished = lane.category === WorkLaneCategory.DONE || lane.category === WorkLaneCategory.DROPPED;
  const open = finished === flipped;
  const { q, tasks, total } = useTasks(orgId, { laneIds: [lane.id] }, { pageSize: PAGE_SIZE });
  const lead = open && tasks[0] ? String(tasks[0].number) : "";
  const read = !q.isPending;
  useEffect(() => {
    if (read) onLead(lane.id, lead);
  }, [read, lead, lane.id, onLead]);

  const choose = (event: MouseEvent, number: string) => {
    if (!onChoose || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    onChoose(number);
  };

  return (
    <section aria-label={lane.name}>
      <h2>
        <button
          type="button"
          onClick={onFlip}
          disabled={total === 0}
          aria-expanded={total === 0 ? undefined : open}
          className={cn("flex w-full items-center gap-2 rounded-md px-1 py-1 text-left text-ui font-semibold text-foreground", FOCUS_RING)}
        >
          {total === 0 ? <span className="size-4" aria-hidden="true" /> : open ? <ChevronDown className="size-4 text-muted-foreground" aria-hidden="true" /> : <ChevronRight className="size-4 text-muted-foreground" aria-hidden="true" />}
          <LaneIcon category={lane.category} />
          {lane.name}
          <span className="font-normal tabular-nums text-muted-foreground">{total}</span>
        </button>
      </h2>
      {q.isError && !q.data && <LoadError title={`Couldn't read ${lane.name}`} onRetry={() => void q.refetch()} />}
      {open && (
        <ul>
          {tasks.map((task) => {
            const number = String(task.number);
            const current = chosen === number;
            return (
              <li key={task.id}>
                <Link
                  href={taskPath(number)}
                  data-work-row={number}
                  aria-current={current ? "true" : undefined}
                  onClick={(event) => choose(event, number)}
                  className={cn(
                    "flex items-center gap-3 rounded-md border px-3 py-1.5 text-ui text-foreground hover:bg-foreground/5",
                    current ? "border-primary bg-foreground/5" : "border-transparent",
                    FOCUS_RING,
                  )}
                >
                  <PriorityIcon priority={task.priority} />
                  <span className="shrink-0 tabular-nums text-muted-foreground">{taskNumber(task)}</span>
                  {/* On a phone the status sits under the title. */}
                  <span className="flex min-w-0 flex-1 flex-col gap-x-3 sm:flex-row sm:items-center">
                    <span className="min-w-0 flex-1 truncate max-sm:whitespace-normal">{task.title}</span>
                    <StatusInline task={task} who={who} />
                  </span>
                  <span className="flex w-5 shrink-0 justify-end">
                    <AssigneeMark assignee={task.assignee} who={who} />
                  </span>
                </Link>
              </li>
            );
          })}
        </ul>
      )}
      {open && q.hasNextPage && (
        <button type="button" onClick={() => void q.fetchNextPage()} className={cn("px-10 py-1.5 text-ui text-muted-foreground hover:text-foreground", FOCUS_RING)}>
          Show {total - tasks.length} more
        </button>
      )}
    </section>
  );
}
