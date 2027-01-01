// Copyright (c) 2026 Reliant Labs

/**
 * The task page over the fixture WorkService: a change someone else made is
 * never overwritten, private things say only their kind, a pull request shows
 * a status only when there is one, and untrusted text stays text.
 */

import { act, cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { WorkClaimRunState, WorkClaimState, WorkLinkStatus } from "@/gen/reliant/v1/work_pb";
import { workWorld, type WorkWorld } from "@/fixtures/shop/data/work";
import { workHandlers } from "@/fixtures/shop/handlers/reliant/work";
import { mockTransport, renderWithTransport } from "@/lib/test-utils";

import { STALE_MESSAGE } from "../shared/writes";
import { TaskPage } from "../Task/TaskPage";
import { setRoute } from "./router";

vi.mock("@/lib/orgScope", async (importOriginal) => {
  const org = { ready: true, orgId: "org-acme", error: null, retry: () => {} };
  return { ...(await importOriginal<typeof import("@/lib/orgScope")>()), useOrgScope: () => org };
});
vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  ...(await import("./router")).routerMock,
}));
vi.mock("../../Layout/AreaShell", () => ({ AreaShell: ({ children }: { children: ReactNode }) => <div>{children}</div> }));

let world: WorkWorld;
const task = (number: number) => world.tasks.find((t) => t.number === BigInt(number))!;

function show(number: number) {
  setRoute({ params: { taskRef: String(number) } });
  return renderWithTransport(<TaskPage />, { transport: mockTransport(workHandlers(world)) });
}

beforeEach(() => {
  world = workWorld();
});
afterEach(cleanup);

describe("the task page", () => {
  it("reports a change made meanwhile, keeps the draft, and overwrites only on a second save", async () => {
    const user = userEvent.setup();
    show(214);
    await user.click(await screen.findByRole("button", { name: "Edit title" }));
    const field = screen.getByRole("textbox", { name: "title" });
    await user.clear(field);
    await user.type(field, "My new title");

    // Someone else renames it while the reader is typing.
    task(214).title = "Their title";
    task(214).version += 1;

    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText(STALE_MESSAGE)).toBeInTheDocument();
    expect(task(214).title).toBe("Their title");
    expect(screen.getByRole("textbox", { name: "title" })).toHaveValue("My new title");
    expect(await screen.findByText("Their title")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Save mine" }));
    await waitFor(() => expect(task(214).title).toBe("My new title"));
    expect(await screen.findByRole("heading", { level: 1, name: "My new title" })).toBeInTheDocument();
  });

  it("reports a stale lane change instead of moving the task", async () => {
    const user = userEvent.setup();
    show(214);
    await user.click(await screen.findByRole("button", { name: "Lane: Review" }));
    task(214).version += 1;
    await user.click(screen.getByRole("menuitemradio", { name: "Done" }));
    expect(await screen.findByText(STALE_MESSAGE)).toBeInTheDocument();
    expect(task(214).laneId).toBe("lane-review");
  });

  it("shows claims, waits and links as attributes, with a status only where the server has one", async () => {
    world.links.find((l) => l.id === "link-2")!.status = WorkLinkStatus.UNSPECIFIED;
    show(214);
    const details = await screen.findByTestId("work-attributes");
    expect(details).toHaveTextContent("Being fixed by");
    expect(within(details).getByRole("link", { name: /account deletion job/ })).toHaveAttribute("href", "/tasks/210");
    const merged = within(details).getByRole("link", { name: /Show "Deleted account"/ });
    expect(merged.closest("li")).toHaveTextContent("#571 · merged");
    expect(merged).toHaveAttribute("rel", "noopener noreferrer");
    const unknown = within(details).getByRole("link", { name: "Clean old activity rows once" }).closest("li")!;
    expect(unknown).toHaveTextContent("#594");
    expect(unknown).not.toHaveTextContent(/open|draft|closed|merged ·/);
  });

  it("says a wait asking the reader is waiting on them, and no other wait", async () => {
    show(187);
    expect(await within(await screen.findByTestId("work-attributes")).findByText("Waiting on you")).toBeInTheDocument();
    cleanup();
    show(214);
    expect(await screen.findByTestId("work-attributes")).not.toHaveTextContent("Waiting on you");
  });

  it("names an untitled chat by who linked it, and a private one only as private", async () => {
    world.links.find((l) => l.id === "link-4")!.title = "";
    show(214);
    const details = await screen.findByTestId("work-attributes");
    const untitled = await within(details).findByRole("link", { name: /^Chat linked by / });
    expect(untitled.closest("li")).toHaveTextContent(/ago|just now/);
    expect(within(details).getByText("Private chat").closest("li")).not.toHaveTextContent(/linked by|ago/);
  });

  it("does not say a task has no project when it has one the reader may not see", async () => {
    const only = task(218).projects.filter((p) => p.private);
    task(218).projects = only;
    show(218);
    expect(await screen.findByRole("button", { name: "Projects: Private project" })).toBeInTheDocument();
    expect(screen.queryByText("No project")).not.toBeInTheDocument();
  });

  it("says only the kind of a private chat and a private project", async () => {
    show(218);
    expect(await screen.findByText("Private project")).toBeInTheDocument();
    cleanup();
    show(214);
    expect(await screen.findByText("Private chat")).toBeInTheDocument();
    expect(screen.getByText("Private chat").closest("a")).toBeNull();
  });

  it("never follows a URL that is not http(s), and runs no HTML from a title or comment", async () => {
    world.links.push({ ...world.links[0]!, id: "link-bad", title: "Click me", ref: "javascript:alert(1)", url: "javascript:alert(1)", kind: 9 });
    task(214).description = "<img src=x onerror=alert(1)> and [a link](javascript:alert(1))";
    const { container } = show(214);
    const bad = await screen.findByText("Click me");
    expect(bad.closest("a")).toBeNull();
    expect(container.querySelector("img")).toBeNull();
    expect(container.querySelector('a[href^="javascript:"]')).toBeNull();
  });

  it("writes a comment and shows it", async () => {
    const user = userEvent.setup();
    show(214);
    await user.type(await screen.findByRole("textbox", { name: "Write a comment" }), "Looks right to me.");
    await user.click(screen.getByRole("button", { name: "Send" }));
    expect(await screen.findByText("Looks right to me.")).toBeInTheDocument();
    expect(screen.getByRole("textbox", { name: "Write a comment" })).toHaveValue("");
  });

  it("returns focus to the control that opened an editor or a dialog", async () => {
    const user = userEvent.setup();
    show(214);
    (await screen.findByRole("button", { name: "Edit title" })).focus();
    await user.keyboard("{Enter}{Escape}");
    await waitFor(() => expect(screen.getByRole("button", { name: "Edit title" })).toHaveFocus());

    screen.getByRole("button", { name: "Add link" }).focus();
    await user.keyboard("{Enter}");
    await screen.findByRole("dialog");
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.getByRole("button", { name: "Add link" })).toHaveFocus());
  });

  it("says there is no such task for a number the org does not have", async () => {
    show(9999);
    expect(await screen.findByText("No such task")).toBeInTheDocument();
  });

  it("opens a claiming run by its chat, and takes the task off it without stopping it", async () => {
    const user = userEvent.setup();
    const claim = world.claims.find((c) => c.id === "claim-214")!;
    show(214);
    expect(await screen.findByRole("link", { name: "Open run" })).toHaveAttribute("href", expect.stringContaining(`/workflows/runs/${claim.chatId}`));
    await user.click(screen.getByRole("button", { name: /^Actions for PR fixer$/i }));
    const item = screen.getByRole("menuitem", { name: /Take it off this run/ });
    expect(item).toHaveTextContent("The run keeps going");
    await user.click(item);
    await waitFor(() => expect(claim.state).toBe(WorkClaimState.RELEASED));
  });

  it("says a stopped run has stopped and still holds the task, and offers to release it", async () => {
    const user = userEvent.setup();
    const claim = world.claims.find((c) => c.id === "claim-239")!;
    show(239);
    expect(await screen.findByText("The run has stopped. It still holds this task.")).toBeInTheDocument();
    expect(screen.getByText(/^Held for building by task builder$/i)).toBeInTheDocument();
    expect(screen.queryByText(/Being built by/)).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Actions for Task builder$/i })).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Open run" })).toBeInTheDocument();
    expect(screen.getByTestId("work-attributes").querySelector(".animate-spin")).toBeNull();
    await user.click(screen.getByRole("button", { name: "Take it off this run" }));
    await waitFor(() => expect(claim.state).toBe(WorkClaimState.RELEASED));
  });

  it("says the run of a claim waits for an answer, not that the task asked", async () => {
    show(241);
    expect(await screen.findByText("The run is waiting for an answer.")).toBeInTheDocument();
    expect(screen.getByText(/^Held for building by task builder$/i)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Open run" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Answer/ })).not.toBeInTheDocument();
  });

  it("shows a claim that says nothing of its run as work going on", async () => {
    world.claims.find((c) => c.id === "claim-239")!.runState = WorkClaimRunState.UNSPECIFIED;
    show(239);
    expect(await screen.findByText(/^Being built by task builder$/i)).toBeInTheDocument();
    expect(screen.queryByText(/The run (has stopped|is waiting)/)).not.toBeInTheDocument();
  });

  it("still says why when the refused row leaves the page: a claim that had ended", async () => {
    const user = userEvent.setup();
    show(214);
    await user.click(await screen.findByRole("button", { name: /^Actions for PR fixer$/i }));
    world.claims.find((c) => c.id === "claim-214")!.state = WorkClaimState.DONE;
    await user.click(screen.getByRole("menuitem", { name: /Take it off this run/ }));
    expect(await screen.findByRole("alert")).toHaveTextContent("The work on T-214 had already ended, so nothing changed.");
    expect(screen.queryByRole("link", { name: "Open run" })).not.toBeInTheDocument();
  });

  it("preserves an unsent answer when a background refresh removes its wait", async () => {
    const user = userEvent.setup();
    const { queryClient } = show(231);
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

  it("stops waiting on another task from the row's menu", async () => {
    const user = userEvent.setup();
    show(214);
    await user.click(await screen.findByRole("button", { name: /^Wait actions: T-214/ }));
    await user.click(screen.getByRole("menuitem", { name: "Stop waiting" }));
    await waitFor(() => expect(world.waits.find((w) => w.id === "wait-214")!.clearedAt).toBeTruthy());
  });
});
