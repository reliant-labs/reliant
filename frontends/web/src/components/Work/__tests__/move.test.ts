// Copyright (c) 2026 Reliant Labs

/** A lane is ordered by priority first, so a task is placed only among its equals. */

import { describe, expect, it } from "vitest";

import { WorkPriority } from "@/gen/reliant/v1/work_pb";

import { dropSlot, step } from "../Board/move";

const lane = [
  { id: "u1", priority: WorkPriority.URGENT },
  { id: "h1", priority: WorkPriority.HIGH },
  { id: "h2", priority: WorkPriority.HIGH },
  { id: "l1", priority: WorkPriority.LOW },
];

describe("where a task lands", () => {
  it("goes before the equal it was dropped above, or after the last one", () => {
    expect(dropSlot(lane, WorkPriority.HIGH, 2)).toEqual({ index: 2, beforeTaskId: "h2", afterTaskId: "", held: "" });
    expect(dropSlot(lane, WorkPriority.HIGH, 3)).toEqual({ index: 3, beforeTaskId: "", afterTaskId: "h2", held: "" });
  });

  it("is held at its own priority's end, and says which way it was held", () => {
    expect(dropSlot(lane, WorkPriority.HIGH, 0)).toMatchObject({ index: 1, beforeTaskId: "h1", held: "below-higher" });
    expect(dropSlot(lane, WorkPriority.HIGH, 4)).toMatchObject({ index: 3, afterTaskId: "h2", held: "above-lower" });
  });

  it("names no neighbour when the lane has no equal", () => {
    expect(dropSlot(lane, WorkPriority.MEDIUM, 0)).toMatchObject({ index: 3, beforeTaskId: "", afterTaskId: "" });
    expect(dropSlot([], WorkPriority.NONE, 0)).toMatchObject({ index: 0, beforeTaskId: "", afterTaskId: "" });
  });

  it("steps up and down only among equals", () => {
    expect(step(lane, "h1", 1)).toEqual({ beforeTaskId: "", afterTaskId: "h2" });
    expect(step(lane, "h2", -1)).toEqual({ beforeTaskId: "h1", afterTaskId: "" });
    expect(step(lane, "h1", -1)).toBeNull();
    expect(step(lane, "h2", 1)).toBeNull();
    expect(step(lane, "l1", 1)).toBeNull();
  });
});
