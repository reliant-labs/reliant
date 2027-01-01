// Copyright (c) 2026 Reliant Labs

/** The nav's Tasks row: only for an org with Tasks, under the Inbox, counting what waits on you. */

import { describe, expect, it } from "vitest";

import { hrefOf, hybridNav, visibleItems, childrenOf, type NavCtx } from "@/components/Layout/sidebar/navConfig";
import { goalsPath, inboxPath, tasksPath } from "@/lib/paths";

const ctx = (over: Partial<NavCtx> = {}): NavCtx => ({
  pathname: inboxPath(),
  search: {},
  mode: "all",
  projectId: null,
  projectName: null,
  app: null,
  console: null,
  page: null,
  orgPage: null,
  ...over,
});

const ids = (context: NavCtx) => visibleItems(hybridNav.items, context).map((item) => item.id);
const tasks = () => hybridNav.items.find((item) => item.id === "tasks")!;

describe("the nav's Tasks row", () => {
  it("is absent without access", () => {
    expect(ids(ctx())).not.toContain("tasks");
    expect(ids(ctx({ features: { tasks: false }, tasksWaiting: 3 }))).not.toContain("tasks");
  });

  it("sits under the Inbox, with Goals inside it", () => {
    const context = ctx({ features: { tasks: true } });
    const list = ids(context);
    expect(list.indexOf("tasks")).toBe(list.indexOf("slot-inbox") + 1);
    expect(hrefOf(tasks(), context)).toBe(tasksPath());
    expect(childrenOf(tasks(), context).map((item) => [item.id, hrefOf(item, context)])).toEqual([["goals", goalsPath()]]);
  });

  it("counts the tasks waiting on you, and shows no number for none", () => {
    const item = tasks();
    if (item.kind !== "group") throw new Error("Tasks is a group");
    expect(item.badge?.(ctx({ tasksWaiting: 2 }))).toEqual({ type: "count", value: 2, label: "tasks waiting on you" });
    expect(item.badge?.(ctx({ tasksWaiting: 0 }))).toBeUndefined();
    expect(item.badge?.(ctx())).toBeUndefined();
  });
});
