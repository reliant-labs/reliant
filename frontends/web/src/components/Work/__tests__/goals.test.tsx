// Copyright (c) 2026 Reliant Labs

/**
 * The goals pages over the fixture WorkService: the tree opens to a goal's own
 * tasks, and a new goal or task lands inside the goal it was made from.
 */

import { screen, waitFor, within, cleanup } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactElement, ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { workWorld, type WorkWorld } from "@/fixtures/shop/data/work";
import { workHandlers } from "@/fixtures/shop/handlers/reliant/work";
import type { OrgScope } from "@/lib/orgScope";
import { mockTransport, renderWithTransport } from "@/lib/test-utils";

import { GoalPage } from "../Goals/GoalPage";
import { GoalsPage } from "../Goals/GoalsPage";
import { currentSearch, setRoute } from "./router";

const scope = vi.hoisted(() => ({ current: { ready: true, orgId: "org-acme", error: null, retry: () => {} } as OrgScope }));
vi.mock("@/lib/orgScope", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/orgScope")>()),
  useOrgScope: () => scope.current,
}));
vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  ...(await import("./router")).routerMock,
}));
vi.mock("../../Layout/AreaShell", () => ({ AreaShell: ({ children }: { children: ReactNode }) => <div>{children}</div> }));

let world: WorkWorld;

const show = (page: ReactElement) => renderWithTransport(page, { transport: mockTransport(workHandlers(world)) });
const goal = (id: string) => world.goals.find((g) => g.id === id)!;

beforeEach(() => {
  world = workWorld();
  setRoute();
});
afterEach(cleanup);

describe("the goals page", () => {
  it("opens a top goal to the goals inside it, and keeps what is open in the URL", async () => {
    show(<GoalsPage />);
    const tree = await screen.findByRole("list", { name: "Goals" });
    expect(within(tree).getByRole("link", { name: goal("goal-delete").title })).toBeInTheDocument();
    expect(within(tree).queryByRole("link", { name: goal("goal-logs").title })).not.toBeInTheDocument();

    await userEvent.click(within(tree).getByRole("button", { name: `Open ${goal("goal-delete").title}` }));
    expect(await within(tree).findByRole("link", { name: goal("goal-logs").title })).toBeInTheDocument();
    expect(String(currentSearch().open).split(",")).toContain("goal-delete");
  });

  it("shows an open goal's own tasks, not those of the goals inside it", async () => {
    setRoute({ search: { open: "goal-trust,goal-delete,goal-logs" } });
    show(<GoalsPage />);
    const own = await screen.findByRole("listitem", { name: `Tasks of ${goal("goal-logs").title}` });
    expect(await within(own).findByRole("link", { name: /T-214/ })).toBeInTheDocument();
    const above = screen.getByRole("listitem", { name: `Tasks of ${goal("goal-delete").title}` });
    expect(within(above).queryByRole("link", { name: /T-214/ })).not.toBeInTheDocument();
  });

  it("offers nothing to open on a goal with neither goals nor tasks", async () => {
    show(<GoalsPage />);
    const tree = await screen.findByRole("list", { name: "Goals" });
    const title = goal("goal-region").title;
    expect(within(tree).getByRole("link", { name: title })).toBeInTheDocument();
    expect(within(tree).queryByRole("button", { name: `Open ${title}` })).not.toBeInTheDocument();
  });
});

describe("a goal's page", () => {
  it("makes a new goal inside this one", async () => {
    setRoute({ params: { goalId: "goal-delete" }, search: { new: "goal" } });
    show(<GoalPage />);
    const dialog = await screen.findByRole("dialog", { name: "New goal" });
    expect(screen.queryByRole("dialog", { name: "New task" })).not.toBeInTheDocument();
    await userEvent.type(within(dialog).getByLabelText("Title"), "Backups forget too");
    await userEvent.click(within(dialog).getByRole("button", { name: "Create goal" }));
    await waitFor(() => expect(world.goals.find((g) => g.title === "Backups forget too")?.parentGoalId).toBe("goal-delete"));
  });

  it("makes a new task in this goal", async () => {
    setRoute({ params: { goalId: "goal-logs" }, search: { new: "task" } });
    show(<GoalPage />);
    const dialog = await screen.findByRole("dialog", { name: "New task" });
    await userEvent.type(within(dialog).getByLabelText("Title"), "Trim the search index");
    await userEvent.click(within(dialog).getByRole("button", { name: "Create task" }));
    await waitFor(() => expect(world.tasks.find((t) => t.title === "Trim the search index")?.goalId).toBe("goal-logs"));
  });

  it("closes a goal", async () => {
    setRoute({ params: { goalId: "goal-delete" } });
    show(<GoalPage />);
    await userEvent.click(await screen.findByRole("button", { name: "Close goal" }));
    expect(await screen.findByRole("button", { name: "Reopen goal" })).toBeInTheDocument();
    expect(goal("goal-delete").closedAt).toBeTruthy();
  });
});
