// Copyright (c) 2026 Reliant Labs

/**
 * The Now page over the fixture WorkService: every ready task is somewhere on
 * it, counts come from total_count, and each act changes what the server holds.
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { act, cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { WorkClaimState, WorkLaneCategory } from "@/gen/reliant/v1/work_pb";
import { workWorld, type WorkWorld } from "@/fixtures/shop/data/work";
import { workHandlers } from "@/fixtures/shop/handlers/reliant/work";
import { APP_USER, PROJECT_IDS } from "@/fixtures/shop/workspace";
import type { OrgScope } from "@/lib/orgScope";
import { homePath } from "@/lib/paths";
import { mockTransport, renderWithTransport, type MockHandlers } from "@/lib/test-utils";
import { resetShellScopeForTests, useShellScopeStore } from "@/lib/urlState/shellScopeStore";
import { useAuthStore } from "@/store/authStore";

import { NowPage } from "../Now/NowPage";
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
const reading = vi.hoisted(() => ({ projects: false }));
// The area chrome needs the app's shell; the page is what is under test.
vi.mock("@/hooks/project-queries", async (importOriginal) => {
  const { PROJECT_IDS: ids } = await import("@/fixtures/shop/workspace");
  const projects = [
    { id: ids.shop, name: "shop" },
    { id: ids.docs, name: "docs" },
  ];
  return {
    ...(await importOriginal<typeof import("@/hooks/project-queries")>()),
    useProjects: () => ({ projects: reading.projects ? [] : projects, isLoading: reading.projects, failed: false }),
  };
});
vi.mock("../../Layout/AreaShell", () => ({ AreaShell: ({ children }: { children: ReactNode }) => <div>{children}</div> }));

let world: WorkWorld;
let asked: string[];

function show(overrides: MockHandlers = {}) {
  const handlers = workHandlers(world);
  const recorded = Object.fromEntries(
    Object.entries(handlers).map(([key, handler]) => [
      key,
      (req: unknown) => {
        asked.push(key.split("/")[1]!);
        return (handler as (r: unknown) => unknown)(req);
      },
    ]),
  );
  return renderWithTransport(<NowPage />, { transport: mockTransport({ ...recorded, ...overrides }) });
}

const task = (number: number) => world.tasks.find((t) => t.number === BigInt(number))!;

beforeEach(() => {
  world = workWorld();
  asked = [];
  setRoute();
  useAuthStore.setState({ user: { id: APP_USER.id } as never });
  resetShellScopeForTests();
  reading.projects = false;
});
afterEach(() => {
  cleanup();
  scope.current = { ready: true, orgId: "org-acme", error: null, retry: () => {} };
});

describe("the Now page", () => {
  it("is the app's not-found page for an org without Tasks, and reads nothing", async () => {
    scope.current = { ready: true, orgId: "org-other", error: null, retry: () => {} };
    show();
    expect(await screen.findByText(`not found: ${homePath()}`)).toBeInTheDocument();
    expect(asked).toEqual(["GetWorkAccess"]);
  });

  it("is the not-found page when the gate cannot be read", async () => {
    show({ "reliant.v1.WorkService/GetWorkAccess": { error: new ConnectError("nope", Code.NotFound) } });
    expect(await screen.findByText(`not found: ${homePath()}`)).toBeInTheDocument();
  });

  it("lists what waits on the reader, and counts the tasks", async () => {
    show();
    const mine = await screen.findByTestId("work-waiting-mine");
    expect(within(mine).getByRole("heading")).toHaveTextContent("Waiting on you2");
    expect(within(mine).getByText(/Three build attempts failed/)).toBeInTheDocument();
    expect(within(mine).getByText(/Who pays for the rest of the month/)).toBeInTheDocument();
    // What others wait on is named too, so a waiting task never leaves the page.
    const also = within(mine).getByTestId("work-also-waiting");
    for (const number of ["T-214", "T-218", "T-229"]) expect(also).toHaveTextContent(number);
  });

  it("keeps every ready task on the page: claimed under Being worked on, waiting under the waits", async () => {
    // A ready task someone works on, and a ready task that waits.
    task(233).laneId = "lane-ready";
    task(233).category = WorkLaneCategory.READY;
    show();
    const claimed = await screen.findByTestId("work-claimed");
    const ready = await screen.findByTestId("work-ready");
    expect(within(claimed).getByRole("link", { name: /T-233/ })).toBeInTheDocument();
    expect(within(ready).queryByRole("link", { name: /T-233/ })).not.toBeInTheDocument();
    // T-231 is ready and waits on the reader: listed there, not offered as ready.
    expect(within(await screen.findByTestId("work-waiting-mine")).getByText("Let a store pay for its staff's seats")).toBeInTheDocument();
    expect(within(ready).queryByRole("link", { name: /T-231/ })).not.toBeInTheDocument();
  });

  it("counts ready tasks from total_count and reads one page", async () => {
    show();
    const ready = await screen.findByTestId("work-ready");
    const total = world.tasks.filter(
      (t) => t.category === WorkLaneCategory.READY && !world.waits.some((w) => w.taskId === t.id) && !world.claims.some((c) => c.taskId === t.id),
    ).length;
    expect(total).toBeGreaterThan(5);
    expect(within(ready).getByRole("heading")).toHaveTextContent(`Ready to start${total}`);
    expect(within(ready).getAllByRole("listitem")).toHaveLength(5);
    expect(within(ready).getByRole("button", { name: `Show more (${total - 5} left)` })).toBeInTheDocument();
  });

  it("keeps a run that stopped or waits out of Being worked on, and says which is which", async () => {
    show();
    const held = await screen.findByTestId("work-held");
    const claimed = screen.getByTestId("work-claimed");
    expect(within(held).getByRole("heading")).toHaveTextContent("Stopped or waiting2");
    const claimedTasks = new Set(world.claims.map((c) => c.taskId)).size;
    expect(within(claimed).getByRole("heading")).toHaveTextContent(`Being worked on${claimedTasks - 2}`);

    const row = (number: string) => within(held).getByRole("link", { name: new RegExp(`^${number}`) }).closest("li")!;
    for (const number of ["T-239", "T-241"]) expect(within(claimed).queryByRole("link", { name: new RegExp(`^${number}`) })).not.toBeInTheDocument();
    expect(row("T-239")).toHaveTextContent("Stopped");
    expect(row("T-239")).toHaveTextContent("The run has stopped. It still holds this task.");
    expect(row("T-239").querySelector(".animate-spin")).toBeNull();
    // About the run: this task asked nothing, and what waits on the reader is unchanged.
    expect(row("T-241")).toHaveTextContent("The run is waiting for an answer.");
    expect(within(row("T-241")).getByRole("link", { name: "Open run for T-241" })).toBeInTheDocument();
    expect(within(row("T-241")).queryByRole("button", { name: /Take it off/ })).not.toBeInTheDocument();
    expect(within(screen.getByTestId("work-waiting-mine")).getByRole("heading")).toHaveTextContent("Waiting on you2");
  });

  it.each([239, 241])("counts only loaded tasks when paginating held runs like T-%i", async (number) => {
    const user = userEvent.setup();
    const template = task(number);
    const claim = world.claims.find((c) => c.taskId === template.id)!;
    world.tasks = Array.from({ length: 21 }, (_, i) => ({ ...template, id: `paged-task-${i}`, number: BigInt(1000 + i) }));
    world.claims = world.tasks.map((t, i) => ({ ...claim, id: `paged-claim-${i}`, taskId: t.id }));
    world.waits = [];
    show();

    const held = await screen.findByTestId("work-held");
    expect(within(held).getByRole("heading")).toHaveTextContent("Stopped or waiting20");
    expect(within(held).getByText("Counts cover loaded tasks")).toBeInTheDocument();
    const working = screen.getByTestId("work-claimed");
    expect(within(working).getByRole("heading")).toHaveTextContent("Being worked on0");
    expect(within(working).queryByRole("listitem")).not.toBeInTheDocument();
    expect(within(working).getByText("Counts cover loaded tasks")).toBeInTheDocument();
    await user.click(within(working).getByRole("button", { name: "Show more" }));

    await waitFor(() => expect(within(held).getByRole("heading")).toHaveTextContent("Stopped or waiting21"));
    expect(screen.queryByTestId("work-claimed")).not.toBeInTheDocument();
    expect(screen.queryByText("Counts cover loaded tasks")).not.toBeInTheDocument();
  });

  it("counts distinct tasks in each run-state section, including tasks with both states", async () => {
    const t = task(239);
    const held = world.claims.find((c) => c.taskId === t.id)!;
    const working = world.claims.find((c) => c.taskId === "task-214")!;
    world.tasks = [t];
    world.waits = [];
    world.claims = [held, { ...working, id: "working-one", taskId: t.id }, { ...working, id: "working-two", taskId: t.id }];
    show();

    const section = await screen.findByTestId("work-claimed");
    expect(within(section).getByRole("heading")).toHaveTextContent("Being worked on1");
    expect(within(section).getAllByRole("listitem")).toHaveLength(2);
    expect(within(screen.getByTestId("work-held")).getByRole("heading")).toHaveTextContent("Stopped or waiting1");
  });

  it("releases a task from a stopped run where it is listed", async () => {
    const user = userEvent.setup();
    show();
    await user.click(await screen.findByRole("button", { name: "Take it off this run: T-239" }));
    await waitFor(() => expect(world.claims.find((c) => c.id === "claim-239")!.state).toBe(WorkClaimState.RELEASED));
    await waitFor(() => expect(within(screen.getByTestId("work-held")).queryByRole("link", { name: /^T-239/ })).not.toBeInTheDocument());
  });

  it("names a private run only as private", async () => {
    show();
    const claimed = await screen.findByTestId("work-claimed");
    const row = within(claimed).getByRole("link", { name: /T-226/ }).closest("li")!;
    expect(row).toHaveTextContent("Private run");
    expect(row).not.toHaveTextContent(/review agent|Pr Review/i);
  });

  it("answers a wait, which writes the comment and clears it", async () => {
    const user = userEvent.setup();
    show();
    await user.click(await screen.findByRole("button", { name: /^Answer: T-231/ }));
    await user.type(screen.getByRole("textbox", { name: /Your answer/ }), "The store pays.");
    await user.click(screen.getByRole("button", { name: "Send answer" }));
    await waitFor(() => expect(screen.getByTestId("work-waiting-mine")).not.toHaveTextContent("Who pays"));
    expect(world.comments.some((c) => c.taskId === "task-231" && c.body === "The store pays.")).toBe(true);
    expect(world.waits.find((w) => w.id === "wait-231")!.clearedAt).toBeDefined();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("keeps a typed answer on the page when someone else ended the wait first", async () => {
    const user = userEvent.setup();
    show();
    await user.click(await screen.findByRole("button", { name: /^Answer: T-231/ }));
    await user.type(screen.getByRole("textbox", { name: /Your answer/ }), "The store pays.");
    const wait = world.waits.find((w) => w.id === "wait-231")!;
    wait.clearedAt = wait.createdAt;
    await user.click(screen.getByRole("button", { name: "Send answer" }));
    const notice = await screen.findByRole("alert");
    expect(notice).toHaveTextContent("Someone else ended the wait on T-231");
    expect(notice).toHaveTextContent("The store pays.");
    expect(screen.queryByRole("textbox", { name: /Your answer/ })).not.toBeInTheDocument();
    await user.click(within(notice).getByRole("button", { name: "Dismiss" }));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("preserves an unsent answer when a background refresh removes its wait", async () => {
    const user = userEvent.setup();
    const { queryClient } = show();
    await user.click(await screen.findByRole("button", { name: /^Answer: T-231/ }));
    await user.type(screen.getByRole("textbox", { name: /Your answer/ }), "The store pays.");
    const wait = world.waits.find((w) => w.id === "wait-231")!;
    wait.clearedAt = wait.createdAt;
    await act(async () => { await queryClient.refetchQueries({ type: "active" }); });
    await waitFor(() => expect(screen.queryByRole("textbox", { name: /Your answer/ })).not.toBeInTheDocument());
    const notice = await screen.findByRole("alert");
    expect(notice).toHaveTextContent("Your answer was not sent.");
    expect(notice).toHaveTextContent("The store pays.");
    expect(world.comments.some((c) => c.body === "The store pays.")).toBe(false);
  });

  it("keeps a keyboard user's place when an answer is cancelled, and when an act removes its row", async () => {
    const user = userEvent.setup();
    show();
    (await screen.findByRole("button", { name: /^Answer: T-231/ })).focus();
    await user.keyboard("{Enter}typed{Escape}");
    await waitFor(() => expect(screen.getByRole("button", { name: /^Answer: T-231/ })).toHaveFocus());

    screen.getByRole("button", { name: /^Let agents try again: T-187/ }).focus();
    await user.keyboard("{Enter}");
    await waitFor(() => expect(screen.queryByRole("button", { name: /^Let agents try again/ })).not.toBeInTheDocument());
    await waitFor(() => expect(document.activeElement).not.toBe(document.body));
  });

  it("moves focus to the next row when an act removes one, and to the previous one if it was last", async () => {
    const user = userEvent.setup();
    const titleOf = (number: number) => world.tasks.find((t) => t.number === BigInt(number))!.title;

    show();
    (await screen.findByRole("button", { name: /^Let agents try again: T-187/ })).focus();
    await user.keyboard("{Enter}");
    await waitFor(() => expect(screen.getByRole("link", { name: titleOf(231) })).toHaveFocus());

    cleanup();
    world = workWorld();
    show();
    (await screen.findByRole("button", { name: /^Answer: T-231/ })).focus();
    await user.keyboard("{Enter}The store pays.{Control>}{Enter}{/Control}");
    await waitFor(() => expect(screen.getByRole("link", { name: titleOf(187) })).toHaveFocus());
  });

  it("takes a stopped task, and lets agents try another again", async () => {
    const user = userEvent.setup();
    show();
    await user.click(await screen.findByRole("button", { name: /^Take it myself: T-187/ }));
    await waitFor(() => expect(world.waits.find((w) => w.id === "wait-187")!.clearedAt).toBeDefined());
    expect(task(187).assignee?.id).toBeTruthy();
    expect(world.claims.some((c) => c.taskId === "task-187" && c.role === "build")).toBe(true);
  });

  it("goes through the proposals: accept moves to the first ready lane, drop to the dropped one", async () => {
    const user = userEvent.setup();
    show();
    await user.click(await screen.findByRole("button", { name: "Go through them" }));
    expect(currentSearch()).toEqual({ review: true });
    const dialog = await screen.findByRole("dialog", { name: "Proposed by agents" });
    expect(await within(dialog).findByRole("heading", { name: /Order history on the account page/ })).toBeInTheDocument();

    await user.click(within(dialog).getByRole("button", { name: "Accept" }));
    await waitFor(() => expect(task(262).laneId).toBe("lane-ready"));
    expect(await within(dialog).findByRole("heading", { name: /Try the payment provider/ })).toBeInTheDocument();

    await user.click(within(dialog).getByRole("button", { name: "Drop" }));
    await waitFor(() => expect(task(261).laneId).toBe("lane-dropped"));
  });

  it("says nothing needs you when there is nothing, with no empty sections", async () => {
    world = { ...world, tasks: [], waits: [], claims: [] };
    show();
    expect(await screen.findByText("Nothing needs you right now")).toBeInTheDocument();
    for (const id of ["work-waiting-mine", "work-proposed", "work-claimed", "work-ready"]) expect(screen.queryByTestId(id)).not.toBeInTheDocument();
  });

  it("says a section could not be read and offers to try again", async () => {
    const list = workHandlers(world)["reliant.v1.WorkService/ListWorkTasks"] as (req: { claimed?: boolean }) => unknown;
    show({
      "reliant.v1.WorkService/ListWorkTasks": ((req: { claimed?: boolean }) => {
        if (req.claimed) throw new ConnectError("boom", Code.Internal);
        return list(req);
      }) as never,
    });
    expect(await screen.findByText("Couldn't read what is being worked on")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Try again/ })).toBeInTheDocument();
  });

  it("keeps what was typed for a new task when the write fails", async () => {
    const user = userEvent.setup();
    setRoute({ search: { new: 1 } });
    show({ "reliant.v1.WorkService/CreateWorkTask": { error: new ConnectError("the lane is gone", Code.FailedPrecondition) } });
    const dialog = await screen.findByRole("dialog", { name: "New task" });
    await user.type(within(dialog).getByRole("textbox", { name: "Title" }), "Fix the cart");
    await user.click(within(dialog).getByRole("button", { name: "Create task" }));
    expect(await within(dialog).findByText("the lane is gone")).toBeInTheDocument();
    expect(within(dialog).getByRole("textbox", { name: "Title" })).toHaveValue("Fix the cart");
  });

  it("shows only the project's tasks inside a project, and says what waits elsewhere", async () => {
    useShellScopeStore.setState({ published: { scope: { mode: "one", projectId: PROJECT_IDS.docs }, focus: null } });
    show();
    // T-214 names docs; nothing of docs waits on the reader, two tasks elsewhere do,
    // and agents proposed tasks elsewhere too.
    await waitFor(() => expect(screen.getByTestId("work-elsewhere")).toHaveTextContent(/^2 more waiting on you and \d+ proposed by agents outside this project\./));
    expect(screen.getByRole("link", { name: "Show all projects" })).toHaveAttribute("href", expect.stringContaining("projects=all"));
    expect(screen.queryByTestId("work-waiting-mine")).not.toBeInTheDocument();
    const claimed = await screen.findByTestId("work-claimed");
    expect(within(claimed).getByRole("link", { name: /T-214/ })).toBeInTheDocument();
    expect(within(claimed).queryByRole("link", { name: /T-239/ })).not.toBeInTheDocument();
  });

  it("intersects a retained project filter with shell scope, including scope changes", async () => {
    setRoute({ search: { taskProject: PROJECT_IDS.shop } });
    useShellScopeStore.setState({ published: { scope: { mode: "one", projectId: PROJECT_IDS.docs }, focus: null } });
    show();
    expect(await screen.findByText("No task matches")).toBeInTheDocument();
    expect(screen.queryByTestId("work-ready")).not.toBeInTheDocument();
    await act(async () => {
      useShellScopeStore.setState({ published: { scope: { mode: "one", projectId: PROJECT_IDS.shop }, focus: null } });
    });
    expect(await screen.findByTestId("work-ready")).toBeInTheDocument();
    await act(async () => {
      useShellScopeStore.setState({ published: { scope: { mode: "one", projectId: PROJECT_IDS.docs }, focus: null } });
    });
    expect(await screen.findByText("No task matches")).toBeInTheDocument();
    expect(screen.queryByTestId("work-ready")).not.toBeInTheDocument();
  });

  it("says what agents proposed outside the project, and doesn't say nothing is proposed anywhere", async () => {
    // One proposal, in docs; shop has nothing at all.
    const proposal = world.tasks.find((t) => t.category === WorkLaneCategory.TRIAGE)!;
    proposal.projects = world.tasks.find((t) => t.projects.some((p) => p.projectId === PROJECT_IDS.docs))!.projects.filter((p) => p.projectId === PROJECT_IDS.docs);
    world.tasks = [proposal];
    world.waits = [];
    world.claims = [];
    useShellScopeStore.setState({ published: { scope: { mode: "one", projectId: PROJECT_IDS.shop }, focus: null } });
    show();
    expect(await screen.findByText("Nothing needs you in this project")).toBeInTheDocument();
    const notice = await screen.findByTestId("work-elsewhere");
    expect(notice).toHaveTextContent("1 proposed by agents outside this project.");
    expect(within(notice).getByRole("link", { name: "Show all projects" })).toBeInTheDocument();
  });

  it("stays quiet about an answer the reader cancelled, when its wait is then ended", async () => {
    const user = userEvent.setup();
    const { queryClient } = show();
    await user.click(await screen.findByRole("button", { name: /^Answer: T-231/ }));
    await user.type(screen.getByRole("textbox", { name: /Your answer/ }), "Never mind this.");
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    const wait = world.waits.find((w) => w.id === "wait-231")!;
    wait.clearedAt = wait.createdAt;
    await act(async () => { await queryClient.refetchQueries({ type: "active" }); });
    await waitFor(() => expect(screen.queryByRole("button", { name: /^Answer: T-231/ })).not.toBeInTheDocument());
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("waits for the person's projects before saying a filtered scope has nothing", async () => {
    reading.projects = true;
    setRoute({ search: { taskProject: PROJECT_IDS.shop } });
    useShellScopeStore.setState({ published: { scope: { mode: "one", projectId: PROJECT_IDS.shop }, focus: null } });
    show();
    await new Promise((resolve) => setTimeout(resolve, 300));
    expect(screen.queryByText("No task matches")).not.toBeInTheDocument();
  });

  it("narrows every section by the filter in the URL", async () => {
    setRoute({ search: { assignee: `person:${APP_USER.id}` } });
    show();
    const mine = await screen.findByTestId("work-waiting-mine");
    expect(within(mine).getByRole("link", { name: "Let a store pay for its staff's seats" })).toBeInTheDocument();
    expect(screen.queryByTestId("work-claimed")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Filter (1)" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "List" })).toHaveAttribute("href", expect.stringContaining("assignee=person"));
  });
});
