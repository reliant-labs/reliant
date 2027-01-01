// Copyright (c) 2026 Reliant Labs

/**
 * Where a task can be put in a lane. A lane is ordered by priority first and
 * position second, and MoveWorkTask places a task only among its equals, so a
 * drop outside its priority's run of tasks lands at that run's nearer end. Pure.
 */

import { WorkPriority, type WorkTask } from "@/gen/reliant/v1/work_pb";

const rank = (priority: WorkPriority) => priority || WorkPriority.NONE;

export interface Slot {
  /** Where the task lands among `others`. */
  index: number;
  beforeTaskId: string;
  afterTaskId: string;
  /** The pointer asked for a place its priority does not allow. */
  held: "" | "below-higher" | "above-lower";
}

/** `others` is the lane without the task being moved, in order; `at` the place asked for. */
export function dropSlot(others: readonly Pick<WorkTask, "id" | "priority">[], priority: WorkPriority, at: number): Slot {
  const own = rank(priority);
  const start = others.filter((task) => rank(task.priority) < own).length;
  const end = start + others.filter((task) => rank(task.priority) === own).length;
  const index = Math.min(Math.max(at, start), end);
  const beforeTaskId = index < end ? others[index]!.id : "";
  const afterTaskId = !beforeTaskId && end > start ? others[end - 1]!.id : "";
  return { index, beforeTaskId, afterTaskId, held: at < index ? "below-higher" : at > index ? "above-lower" : "" };
}

/** The neighbour one step up or down among equals, or null at the end of its run. */
export function step(lane: readonly Pick<WorkTask, "id" | "priority">[], taskId: string, direction: -1 | 1): { beforeTaskId: string; afterTaskId: string } | null {
  const at = lane.findIndex((task) => task.id === taskId);
  const other = lane[at + direction];
  if (at < 0 || !other || rank(other.priority) !== rank(lane[at]!.priority)) return null;
  return direction < 0 ? { beforeTaskId: other.id, afterTaskId: "" } : { beforeTaskId: "", afterTaskId: other.id };
}
