// Copyright (c) 2026 Reliant Labs

/**
 * Board and List over the fixture WorkService: a card moves by menu, keyboard
 * or drag, the list is driven from the keyboard, and both keep what is open
 * and filtered in the URL.
 */

import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactElement, ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";

import { WorkLaneCategory, WorkService } from "@/gen/reliant/v1/work_pb";
import { workWorld, type WorkWorld } from "@/fixtures/shop/data/work";
import { workHandlers } from "@/fixtures/shop/handlers/reliant/work";
import { demoNow } from "@/fixtures/shop/shopStory";
import { APP_USER } from "@/fixtures/shop/workspace";
import type { OrgScope } from "@/lib/orgScope";
import { taskPath } from "@/lib/paths";
import { mockTransport, renderWithTransport } from "@/lib/test-utils";
import { resetShellScopeForTests } from "@/lib/urlState/shellScopeStore";
import { useAuthStore } from "@/store/authStore";

import { BoardPage } from "../Board/BoardPage";
import { ListPage } from "../List/ListPage";
import { STALE_MESSAGE } from "../shared/writes";
import { currentSearch, setRoute, visited } from "./router";

const scope = vi.hoisted(() => ({ current: { ready: true, orgId: "org-acme", error: null, retry: () => {} } as OrgScope }));
vi.mock("@/lib/orgScope", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/orgScope")>()),
  useOrgScope: () => scope.current,
}));
vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  ...(await import("./router")).routerMock,
}));
vi.mock("@/hooks/project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/project-queries")>()),
  useProjects: () => ({ projects: [], isLoading: false, failed: false }),
}));
vi.mock("@/hooks/useMediaQuery", () => ({ useMediaQuery: () => true }));
vi.mock("../../Layout/AreaShell", () => ({ AreaShell: ({ children }: { children: ReactNode }) => <div>{children}</div> }));

let world: WorkWorld;

const show = (page: ReactElement) => renderWithTransport(page, { transport: mockTransport(workHandlers(world)) });
const task = (number: number) => world.tasks.find((t) => t.number === BigInt(number))!;
const lane = async (name: string) => screen.findByRole("region", { name });
const numbersIn = (region: HTMLElement) => within(region).queryAllByRole("listitem").map((item) => item.textContent?.match(/T-\d+/)?.[0]);

beforeEach(() => {
  world = workWorld();
  setRoute();
  useAuthStore.setState({ user: { id: APP_USER.id } as never });
  resetShellScopeForTests();
});
afterEach(cleanup);

describe("the board", () => {
  it("shows each lane with its count, finished and empty ones folded until opened", async () => {
    show(<BoardPage />);
    const ready = await lane("Ready");
    const total = world.tasks.filter((t) => t.category === WorkLaneCategory.READY).length;
    await waitFor(() => expect(within(ready).getByRole("heading")).toHaveTextContent(`Ready${total}`));
    await userEvent.click(await screen.findByRole("button", { name: /^Open Done, \d+ tasks$/ }));
    expect(String(currentSearch().fold)).toBe("lane-done");
    expect(screen.getByRole("button", { name: "Done, fold the lane" })).toBeInTheDocument();
  });

  it("moves a card to another lane from its menu", async () => {
    const user = userEvent.setup();
    show(<BoardPage />);
    await user.click(await screen.findByRole("button", { name: "Move T-210" }));
    await user.click(screen.getByRole("menuitem", { name: "Building" }));
    await waitFor(() => expect(task(210).laneId).toBe("lane-building"));
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("T-210 moved to Building."));
  });

  it("reorders among equals with Shift and an arrow, and says when it cannot", async () => {
    const user = userEvent.setup();
    show(<BoardPage />);
    const ready = await lane("Ready");
    await waitFor(() => expect(numbersIn(ready).slice(0, 2)).toEqual(["T-231", "T-210"]));
    const first = within(ready).getByRole("link", { name: task(231).title });
    first.focus();
    await user.keyboard("{Shift>}{ArrowUp}{/Shift}");
    expect(screen.getByRole("status")).toHaveTextContent("T-231 is first among high priority tasks in Ready.");
    await user.keyboard("{Shift>}{ArrowDown}{/Shift}");
    await waitFor(() => expect(numbersIn(ready).slice(0, 2)).toEqual(["T-210", "T-231"]));
    expect(task(231).position).toBeGreaterThan(task(210).position);
  });

  it("walks a card's menu with the arrows, without leaving it for another card", async () => {
    const user = userEvent.setup();
    show(<BoardPage />);
    const menu = await screen.findByRole("button", { name: "Move T-210" });
    menu.focus();
    await user.keyboard("{Enter}");
    const items = await screen.findAllByRole("menuitem", { hidden: false });
    await user.keyboard("{ArrowDown}");
    expect(items).toContain(document.activeElement);
    expect(task(210).laneId).toBe("lane-ready");
  });

  it("keeps focus on the lane when folding it, and when a card moves into a folded one", async () => {
    const user = userEvent.setup();
    show(<BoardPage />);
    (await screen.findByRole("button", { name: /^Open Done, \d+ tasks$/ })).focus();
    await user.keyboard("{Enter}");
    await waitFor(() => expect(screen.getByRole("button", { name: "Done, fold the lane" })).toHaveFocus());
    await user.keyboard("{Enter}");
    await waitFor(() => expect(screen.getByRole("button", { name: /^Open Done, \d+ tasks$/ })).toHaveFocus());

    await user.click(screen.getByRole("button", { name: "Move T-210" }));
    await user.click(screen.getByRole("menuitem", { name: "Dropped" }));
    await waitFor(() => expect(screen.getByRole("button", { name: /^Open Dropped, / })).toHaveFocus());
  });

  it("puts a card back when the move is refused, and says why once", async () => {
    const user = userEvent.setup();
    show(<BoardPage />);
    const ready = await lane("Ready");
    const card = await within(ready).findByRole("link", { name: task(210).title });
    task(210).version += 1;
    card.focus();
    await user.keyboard("{Shift>}{ArrowRight}{/Shift}");
    expect(await screen.findByRole("alert")).toHaveTextContent(STALE_MESSAGE);
    expect(screen.getAllByRole("alert")).toHaveLength(1);
    expect(task(210).laneId).toBe("lane-ready");
    await waitFor(() => expect(within(ready).getByRole("link", { name: task(210).title })).toHaveFocus());
  });

  it("keeps the focus on a card while its move is still being saved", async () => {
    const user = userEvent.setup();
    const handlers = workHandlers(world);
    const key = `${WorkService.typeName}/MoveWorkTask`;
    const answer = handlers[key] as (req: unknown) => unknown;
    let save = () => {};
    handlers[key] = (req: unknown) => new Promise((resolve) => (save = () => resolve(answer(req))));
    renderWithTransport(<BoardPage />, { transport: mockTransport(handlers) });
    (await screen.findByRole("link", { name: task(210).title })).focus();
    await user.keyboard("{Shift>}{ArrowRight}{/Shift}");
    const building = await lane("Building");
    await waitFor(() => expect(within(building).getByRole("link", { name: task(210).title })).toHaveFocus());
    expect(task(210).laneId).toBe("lane-ready");
    // A second press while saving sends nothing: it would name the old version.
    await user.keyboard("{Shift>}{ArrowRight}{/Shift}");
    save();
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("T-210 moved to Building."));
    expect(within(building).getByRole("link", { name: task(210).title })).toHaveFocus();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("puts focus back on the card when a move into a folded lane is refused", async () => {
    const user = userEvent.setup();
    const handlers = workHandlers(world);
    const key = `${WorkService.typeName}/MoveWorkTask`;
    const answer = handlers[key] as (req: unknown) => unknown;
    let reply = () => {};
    handlers[key] = (req: unknown) =>
      new Promise((resolve, reject) => {
        reply = () => {
          try {
            resolve(answer(req));
          } catch (err) {
            reject(err);
          }
        };
      });
    renderWithTransport(<BoardPage />, { transport: mockTransport(handlers) });
    const ready = await lane("Ready");
    (await within(ready).findByRole("link", { name: task(210).title })).focus();
    task(210).version += 1;
    await user.keyboard("{Shift>}{ArrowRight}{/Shift}{Shift>}{ArrowRight}{/Shift}");
    // Building, then nothing while it saves.
    reply();
    await screen.findByRole("alert");
    await waitFor(() => expect(within(ready).getByRole("link", { name: task(210).title })).toHaveFocus());

    await user.click(screen.getByRole("button", { name: "Move T-210" }));
    task(210).version += 1;
    await user.click(screen.getByRole("menuitem", { name: "Dropped" }));
    // The folded lane stands in until the server refuses.
    await waitFor(() => expect(screen.getByRole("button", { name: /^Open Dropped, / })).toHaveFocus());
    await new Promise((resolve) => setTimeout(resolve, 700));
    reply();
    await waitFor(() => expect(within(ready).getByRole("link", { name: task(210).title })).toHaveFocus());
  });

  it("moves a dragged card to the lane it is dropped on", async () => {
    show(<BoardPage />);
    const ready = await lane("Ready");
    const card = (await within(ready).findByRole("link", { name: task(210).title })).closest("li")!;
    const review = await lane("Review");
    await within(review).findByRole("link", { name: task(214).title });
    const dataTransfer = { setData: vi.fn(), effectAllowed: "" };
    fireEvent.dragStart(card, { dataTransfer });
    fireEvent.dragOver(review, { dataTransfer });
    fireEvent.drop(review, { dataTransfer });
    await waitFor(() => expect(task(210).laneId).toBe("lane-review"));
  });
});

it("shows no run as working on a card or a row once it stopped or waits", async () => {
  for (const page of [<BoardPage key="board" />, <ListPage key="list" />]) {
    show(page);
    for (const [number, words] of [["T-239", "Run stopped, task still held"], ["T-241", "Run waiting for an answer"]] as const) {
      const title = task(Number(number.slice(2))).title;
      const item = (await screen.findAllByRole("link", { name: (name) => name.includes(title) }))[0]!.closest("li")!;
      expect(item).toHaveTextContent(words);
      expect(item.textContent).not.toContain("Building");
      expect(item.querySelector(".animate-spin")).toBeNull();
    }
    cleanup();
  }
});

describe("the list", () => {
  it("groups by lane with work in hand first, and puts the first row in the pane", async () => {
    show(<ListPage />);
    const pane = await screen.findByRole("complementary", { name: "Open task" });
    const groups = screen.getAllByRole("region").map((region) => region.getAttribute("aria-label"));
    expect(groups.indexOf("Building")).toBeLessThan(groups.indexOf("Ready"));
    expect(groups.indexOf("Ready")).toBeLessThan(groups.indexOf("Triage"));
    expect(await within(pane).findByRole("heading", { level: 2, name: task(187).title })).toBeInTheDocument();
    expect(currentSearch()).toMatchObject({ task: "187" });
  });

  it("is driven from the keyboard: J chooses, L opens the lane, Enter opens the task", async () => {
    const user = userEvent.setup();
    show(<ListPage />);
    await waitFor(() => expect(currentSearch()).toMatchObject({ task: "187" }));
    await screen.findByRole("heading", { level: 2, name: task(187).title });

    await user.keyboard("j");
    await waitFor(() => expect(currentSearch()).toMatchObject({ task: "239" }));
    await screen.findByRole("heading", { level: 2, name: task(239).title });
    await user.keyboard("k");
    await waitFor(() => expect(currentSearch()).toMatchObject({ task: "187" }));
    await screen.findByRole("button", { name: "Lane: Building" });

    await user.keyboard("l");
    expect(await screen.findByRole("menuitemradio", { name: "Review" })).toBeInTheDocument();
    await user.keyboard("{Escape}");
    (document.activeElement as HTMLElement).blur();
    await user.keyboard("{Enter}");
    expect(visited).toContain(taskPath("187"));
  });

  it("says on a row who is working before what it waits for, unless the wait asks the reader", async () => {
    // The world's times count back from the pack's frozen clock; the page reads
    // the wall clock. Hold it to the same instant, so "12 min" stays 12.
    const clock = vi.spyOn(Date, "now").mockReturnValue(demoNow());
    onTestFinished(() => clock.mockRestore());
    show(<ListPage />);
    const review = await lane("Review");
    const fixing = (await within(review).findByRole("link", { name: /T-214/ })).textContent;
    expect(fixing).toContain("Fixing 12 min");
    expect(fixing).not.toContain("T-210");
    expect((await screen.findByRole("link", { name: /T-187/ })).textContent).toContain("Waiting on You");
  });

  it("opens the row in focus with Enter, and leaves the comment box with Escape", async () => {
    const user = userEvent.setup();
    show(<ListPage />);
    await waitFor(() => expect(currentSearch()).toMatchObject({ task: "187" }));
    const box = await screen.findByRole("textbox", { name: "Write a comment" });
    box.focus();
    await user.keyboard("not yet{Escape}");
    expect(box).not.toHaveFocus();
    expect(box).toHaveValue("not yet");

    screen.getByRole("link", { name: /T-214/ }).focus();
    await user.keyboard("{Enter}");
    expect(visited).toContain(taskPath("214"));
  });

  it("says no task matches a filter, and clears it", async () => {
    setRoute({ search: { assignee: "agent:nobody-has-this" } });
    show(<ListPage />);
    await userEvent.click(await screen.findByRole("button", { name: "Clear the filter" }));
    expect(currentSearch().assignee).toBeUndefined();
  });
});
