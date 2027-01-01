// Copyright (c) 2026 Reliant Labs

/**
 * Tasks, the Board (`/tasks/board`): a column for each lane. A card moves by
 * dragging, from its menu, or with Shift and the arrow keys; within a lane it
 * moves only among tasks of its own priority, which the lane is ordered by.
 * Finished and empty lanes are folded to a strip (`?fold=` flips one).
 */

import { useQueryClient } from "@tanstack/react-query";
import { Ellipsis } from "lucide-react";
import { useCallback, useEffect, useRef, useState, type DragEvent, type KeyboardEvent } from "react";

import DropdownMenu from "@/components/forge-ui/dropdown_menu";
import EmptyState from "@/components/forge-ui/empty_state";
import Link from "@/components/forge-ui/link";
import { WorkLaneCategory, WorkPriority, type WorkLane, type WorkTag, type WorkTask } from "@/gen/reliant/v1/work_pb";
import { workServiceKeys } from "@/hooks/work-service-hooks_gen";
import { taskPath, tasksBoardPath } from "@/lib/paths";
import { cn } from "@/lib/utils";

import { useTaskFilter } from "../shared/filter";
import { followFocus } from "../shared/focus";
import { AssigneeMark, LaneIcon, PriorityIcon } from "../shared/icons";
import { priorityLabel, taskNumber } from "../shared/model";
import { useWho, type Who } from "../shared/people";
import { useLanes, useTags } from "../shared/queries";
import { useWorkSearch } from "../shared/search";
import { StatusLines } from "../shared/status";
import { useTasks } from "../shared/tasks";
import { TasksFrame } from "../shared/TasksFrame";
import { FOCUS_RING, LoadError, Loading, TagChips, WriteError } from "../shared/ui";
import { useWorkOrgId, WorkShell } from "../shared/WorkShell";
import { useWorkWrite } from "../shared/writes";
import { dropSlot, step, type Slot } from "./move";

const PAGE_SIZE = 20;

export function BoardPage() {
  return (
    <WorkShell testId="work-board" path={tasksBoardPath()} width="full">
      <Board />
    </WorkShell>
  );
}

interface Move {
  task: WorkTask;
  lane: WorkLane;
  beforeTaskId: string;
  afterTaskId: string;
}

interface Drag {
  task: WorkTask;
  over: { laneId: string; slot: Slot } | null;
}

function useMoveTask(orgId: string) {
  const client = useQueryClient();
  // A moved card is another element: the card takes focus itself (focusCard).
  const { run, error, clearError } = useWorkWrite({ ownFocus: true });
  const [moving, setMoving] = useState<Move | null>(null);
  const [said, setSaid] = useState("");
  const move = useCallback(
    async (next: Move) => {
      setMoving(next);
      setSaid("");
      const { task, lane, beforeTaskId, afterTaskId } = next;
      const result = await run((m) => m.moveWorkTask({ orgId, taskId: task.id, expectedVersion: task.version, laneId: lane.id, beforeTaskId, afterTaskId }));
      if (result.ok) {
        // Until the lanes are read again the card stays where it was put.
        await client.invalidateQueries({ queryKey: workServiceKeys.all });
        setSaid(`${taskNumber(task)} moved ${task.laneId === lane.id ? "within" : "to"} ${lane.name}.`);
      }
      setMoving(null);
    },
    [client, orgId, run],
  );
  return { move, moving, said, say: setSaid, error, clearError };
}

function Board() {
  const orgId = useWorkOrgId();
  const who = useWho(orgId);
  const lanes = useLanes(orgId);
  const { byId: tags } = useTags(orgId);
  const filter = useTaskFilter();
  const any = useTasks(orgId, {}, { pageSize: 1 });
  const { text, set } = useWorkSearch();
  const mover = useMoveTask(orgId);
  const [drag, setDrag] = useState<Drag | null>(null);
  const board = useRef<HTMLDivElement>(null);
  const flipped = new Set(text("fold").split(",").filter(Boolean));
  const flip = (laneId: string) => {
    const next = new Set(flipped);
    if (!next.delete(laneId)) next.add(laneId);
    set({ fold: [...next].join(",") || undefined }, { replace: true });
  };

  return (
    <TasksFrame view="board" orgId={orgId} who={who}>
      {mover.error && (
        // In view however far down the card was that went back.
        <div className="sticky top-2 z-20 rounded-lg bg-background">
          <WriteError message={mover.error} onDismiss={mover.clearError} />
        </div>
      )}
      <p role="status" className="sr-only">
        {mover.said}
      </p>
      {lanes.isPending ? (
        <Loading label="Reading the board" rows={6} />
      ) : lanes.error && !lanes.lanes.length ? (
        <LoadError title="Couldn't read the board" onRetry={() => void lanes.refetch()} />
      ) : any.q.isSuccess && !any.total && filter.count ? (
        <EmptyState title="No task matches" description="No task matches this filter." actionLabel="Clear the filter" onAction={filter.clear} />
      ) : (
        <div ref={board} className="flex items-stretch gap-2 overflow-x-auto pb-4 max-sm:snap-x max-sm:snap-mandatory">
          {lanes.lanes.map((lane) => (
            <Column
              key={lane.id}
              board={board}
              orgId={orgId}
              lane={lane}
              lanes={lanes.lanes}
              tags={tags}
              who={who}
              flipped={flipped.has(lane.id)}
              onFlip={() => flip(lane.id)}
              drag={drag}
              setDrag={setDrag}
              moving={mover.moving}
              move={mover.move}
              say={mover.say}
            />
          ))}
        </div>
      )}
    </TasksFrame>
  );
}

interface ColumnProps {
  board: React.RefObject<HTMLDivElement | null>;
  orgId: string;
  lane: WorkLane;
  lanes: WorkLane[];
  tags: ReadonlyMap<string, WorkTag>;
  who: Who;
  flipped: boolean;
  onFlip: () => void;
  drag: Drag | null;
  setDrag: React.Dispatch<React.SetStateAction<Drag | null>>;
  moving: Move | null;
  move: (move: Move) => Promise<void>;
  say: (message: string) => void;
}

/** A lane's tasks with the move in flight already applied. */
function withMove(tasks: WorkTask[], laneId: string, moving: Move | null): WorkTask[] {
  if (!moving) return tasks;
  const others = tasks.filter((task) => task.id !== moving.task.id);
  if (moving.lane.id !== laneId) return others;
  const beside = moving.beforeTaskId || moving.afterTaskId;
  const at = others.findIndex((task) => task.id === beside);
  const index = at < 0 ? dropSlot(others, moving.task.priority, others.length).index : moving.beforeTaskId ? at : at + 1;
  return [...others.slice(0, index), moving.task, ...others.slice(index)];
}

const HELD_WORDS: Record<Exclude<Slot["held"], "">, string> = {
  "below-higher": "Higher priority stays above",
  "above-lower": "Lower priority stays below",
};

function Column({ board, orgId, lane, lanes, tags, who, flipped, onFlip, drag, setDrag, moving, move, say }: ColumnProps) {
  const { q, tasks: read, total } = useTasks(orgId, { laneIds: [lane.id] }, { pageSize: PAGE_SIZE });
  const tasks = withMove(read, lane.id, moving);
  const finished = lane.category === WorkLaneCategory.DONE || lane.category === WorkLaneCategory.DROPPED;
  const folded = (finished || (q.isSuccess && total === 0)) !== flipped;
  const over = drag?.over?.laneId === lane.id ? drag.over.slot : null;
  const others = drag ? tasks.filter((task) => task.id !== drag.task.id) : tasks;

  // Folding swaps the lane's button for another: focus follows to the new one.
  const toggle = useRef<HTMLButtonElement>(null);
  const toggled = useRef(false);
  const flipLane = () => {
    toggled.current = true;
    onFlip();
  };
  useEffect(() => {
    if (!toggled.current) return;
    toggled.current = false;
    toggle.current?.focus();
  }, [folded]);

  /** The place the pointer is over, among the lane's other cards. */
  const slotAt = (event: DragEvent<HTMLElement>): Slot => {
    const cards = [...event.currentTarget.querySelectorAll<HTMLElement>("[data-card]")].filter((card) => card.dataset.card !== drag!.task.id);
    const above = cards.filter((card) => {
      const box = card.getBoundingClientRect();
      return event.clientY > box.top + box.height / 2;
    }).length;
    return dropSlot(others, drag!.task.priority, folded ? others.length : above);
  };

  const dragOver = (event: DragEvent<HTMLElement>) => {
    if (!drag) return;
    event.preventDefault();
    const slot = slotAt(event);
    setDrag((current) => current && { ...current, over: { laneId: lane.id, slot } });
  };

  const drop = (event: DragEvent<HTMLElement>) => {
    if (!drag) return;
    event.preventDefault();
    const slot = slotAt(event);
    const task = drag.task;
    setDrag(null);
    const from = tasks.findIndex((candidate) => candidate.id === task.id);
    if (task.laneId === lane.id && (from === slot.index || !(slot.beforeTaskId || slot.afterTaskId))) return;
    void move({ task, lane, beforeTaskId: slot.beforeTaskId, afterTaskId: slot.afterTaskId });
  };

  const indicator = over && (
    <li aria-hidden="true" className="space-y-1">
      <div className="h-0.5 rounded-full bg-primary" />
      {over.held && <p className="text-meta text-muted-foreground">{HELD_WORDS[over.held]}</p>}
    </li>
  );

  if (folded) {
    return (
      <section aria-label={lane.name} data-lane-column={lane.id} onDragOver={dragOver} onDrop={drop} className={cn("flex w-10 shrink-0 flex-col border-t border-border", over && "bg-foreground/5")}>
        <button
          ref={toggle}
          type="button"
          onClick={flipLane}
          aria-expanded={false}
          aria-label={`Open ${lane.name}, ${total} task${total === 1 ? "" : "s"}`}
          className={cn("flex flex-1 flex-col items-center gap-3 rounded-md py-3 hover:bg-foreground/5", FOCUS_RING)}
        >
          <LaneIcon category={lane.category} />
          <span className="text-ui tabular-nums text-muted-foreground">{total}</span>
          <span className="text-ui text-muted-foreground [writing-mode:vertical-rl]">{lane.name}</span>
        </button>
      </section>
    );
  }

  return (
    <section aria-label={lane.name} data-lane-column={lane.id} onDragOver={dragOver} onDrop={drop} className="flex min-w-56 flex-1 flex-col border-t border-border max-sm:w-[82vw] max-sm:flex-none max-sm:snap-start">
      <h2 className="flex items-center gap-2 px-1 py-2 text-ui font-semibold text-foreground">
        <LaneIcon category={lane.category} />
        <button ref={toggle} type="button" onClick={flipLane} aria-expanded aria-label={`${lane.name}, fold the lane`} className={cn("min-w-0 truncate hover:underline", FOCUS_RING)}>
          {lane.name}
        </button>
        <span className="font-normal tabular-nums text-muted-foreground">{total}</span>
      </h2>
      {q.isPending ? (
        <Loading label={`Reading ${lane.name}`} rows={2} />
      ) : q.isError && !q.data ? (
        <LoadError title={`Couldn't read ${lane.name}`} onRetry={() => void q.refetch()} />
      ) : (
        <ul className="flex flex-1 flex-col gap-2">
          {tasks.map((task) => {
            const place = over ? others.indexOf(task) : -1;
            return (
              <Card
                key={task.id}
                board={board}
                task={task}
                lane={lane}
                lanes={lanes}
                tasks={tasks}
                tags={tags}
                who={who}
                busy={moving?.task.id === task.id}
                dragged={drag?.task.id === task.id}
                indicator={over && place === over.index ? indicator : null}
                setDrag={setDrag}
                move={move}
                say={say}
              />
            );
          })}
          {over && over.index >= others.length && indicator}
        </ul>
      )}
      {q.hasNextPage && (
        <button type="button" onClick={() => void q.fetchNextPage()} className={cn("py-2 text-ui text-muted-foreground hover:text-foreground", FOCUS_RING)}>
          Show {total - read.length} more
        </button>
      )}
    </section>
  );
}

interface CardProps {
  board: React.RefObject<HTMLDivElement | null>;
  task: WorkTask;
  lane: WorkLane;
  lanes: WorkLane[];
  tasks: WorkTask[];
  tags: ReadonlyMap<string, WorkTag>;
  who: Who;
  busy: boolean;
  dragged: boolean;
  indicator: React.ReactNode;
  setDrag: React.Dispatch<React.SetStateAction<Drag | null>>;
  move: (move: Move) => Promise<void>;
  say: (message: string) => void;
}

function Card({ board, task, lane, lanes, tasks, tags, who, busy, dragged, indicator, setDrag, move, say }: CardProps) {
  const up = step(tasks, task.id, -1);
  const down = step(tasks, task.id, 1);
  const laneAt = lanes.findIndex((candidate) => candidate.id === lane.id);
  const toLane = (target: WorkLane) => follow(move({ task, lane: target, beforeTaskId: "", afterTaskId: "" }), target.id);
  const within = (neighbour: { beforeTaskId: string; afterTaskId: string }) => follow(move({ task, lane, ...neighbour }), lane.id);
  // Focus goes with the card. One moved into a folded lane, or past what a long
  // one has read, has no element: that lane's button stands in, until the
  // server answers and the card is drawn again (a refused move puts it back).
  const follow = (saved: Promise<void>, laneId: string) => {
    const standIn = () => board.current?.querySelector<HTMLElement>(`[data-lane-column="${laneId}"] button`);
    const find = () => {
      const at = board.current?.querySelector<HTMLElement>(`[data-card="${task.id}"] a`) ?? standIn();
      at?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
      return at;
    };
    followFocus(find);
    // Not if the person has acted since.
    let acted = false;
    const act = () => {
      acted = true;
    };
    const heard = ["keydown", "pointerdown"] as const;
    heard.forEach((type) => document.addEventListener(type, act, true));
    void saved.then(() => {
      heard.forEach((type) => document.removeEventListener(type, act, true));
      followFocus(find, acted ? undefined : standIn);
    });
  };

  /** Arrows walk the cards; with Shift they move the one in hand. */
  const onKeyDown = (event: KeyboardEvent<HTMLElement>) => {
    // Only from the card itself: the menu's keys reach here too, through its portal.
    if (event.target !== event.currentTarget.querySelector("a")) return;
    const vertical = event.key === "ArrowUp" ? -1 : event.key === "ArrowDown" ? 1 : 0;
    const across = event.key === "ArrowLeft" ? -1 : event.key === "ArrowRight" ? 1 : 0;
    if ((!vertical && !across) || event.metaKey || event.ctrlKey || event.altKey) return;
    event.preventDefault();
    if (event.shiftKey) {
      // Still being saved: the card holds the version it had before.
      if (busy) return;
      if (vertical) {
        const neighbour = vertical < 0 ? up : down;
        if (neighbour) within(neighbour);
        else say(`${taskNumber(task)} is ${vertical < 0 ? "first" : "last"} among ${priorityLabel(task.priority).toLowerCase()} priority tasks in ${lane.name}.`);
      } else {
        const target = lanes[laneAt + across];
        if (target) toLane(target);
      }
      return;
    }
    if (vertical) {
      const next = tasks[tasks.findIndex((candidate) => candidate.id === task.id) + vertical];
      if (next) board.current?.querySelector<HTMLElement>(`[data-card="${next.id}"] a`)?.focus();
      return;
    }
    for (let at = laneAt + across; lanes[at]; at += across) {
      const card = board.current?.querySelector<HTMLElement>(`[data-lane="${lanes[at]!.id}"] a`);
      if (card) return card.focus();
    }
  };

  const edge = (direction: string) => `Only tasks of equal priority can be reordered; nothing equal is ${direction}`;

  return (
    <>
      {indicator}
      <li
        data-card={task.id}
        data-lane={lane.id}
        draggable={!busy}
        onDragStart={(event) => {
          event.dataTransfer.effectAllowed = "move";
          event.dataTransfer.setData("text/plain", taskNumber(task));
          setDrag({ task, over: null });
        }}
        onDragEnd={() => setDrag(null)}
        onKeyDown={onKeyDown}
        // A flex gap, not space-y: the menu is positioned, and takes no room.
        className={cn("group relative flex flex-col gap-2 rounded-xl border border-border bg-background p-3 hover:border-foreground/30", (dragged || busy) && "opacity-50")}
      >
        <Link
          href={taskPath(String(task.number))}
          draggable={false}
          aria-keyshortcuts="Shift+ArrowUp Shift+ArrowDown Shift+ArrowLeft Shift+ArrowRight"
          className={cn("block break-words pr-6 text-ui font-medium text-foreground after:absolute after:inset-0", FOCUS_RING)}
        >
          {task.title}
        </Link>
        {/* The tags wrap beside the assignee, which keeps to the first line. */}
        <div className="flex items-start gap-2 text-meta text-muted-foreground">
          <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
            {task.priority !== WorkPriority.NONE && task.priority !== WorkPriority.UNSPECIFIED && <PriorityIcon priority={task.priority} />}
            <span className="tabular-nums">{taskNumber(task)}</span>
            <TagChips ids={task.tagIds} tags={tags} />
          </div>
          <AssigneeMark assignee={task.assignee} who={who} />
        </div>
        <StatusLines task={task} who={who} />
        <span className="absolute right-1.5 top-0 z-10 opacity-0 focus-within:opacity-100 group-hover:opacity-100 touch:opacity-100">
          <DropdownMenu
            align="right"
            menuClassName="forge-ui max-h-80 min-w-56 overflow-y-auto"
            disabled={busy}
            groups={[
              {
                items: [
                  { label: "Move up", disabled: !up, hint: up ? "Shift ↑" : undefined, onClick: () => up && within(up) },
                  { label: "Move down", disabled: !down, hint: down ? "Shift ↓" : undefined, onClick: () => down && within(down) },
                ],
              },
              {
                label: "Move to",
                items: lanes.filter((target) => target.id !== lane.id).map((target) => ({ label: target.name, icon: <LaneIcon category={target.category} />, onClick: () => toLane(target) })),
              },
            ]}
            trigger={(props) => (
              <button
                {...props}
                type="button"
                aria-label={`Move ${taskNumber(task)}`}
                title={!up && !down ? edge("next to it") : "Move"}
                className={cn("rounded-md p-1 text-muted-foreground hover:bg-foreground/10 hover:text-foreground", FOCUS_RING)}
              >
                <Ellipsis className="size-4" aria-hidden="true" />
              </button>
            )}
          />
        </span>
      </li>
    </>
  );
}
