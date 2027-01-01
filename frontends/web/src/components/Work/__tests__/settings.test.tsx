// Copyright (c) 2026 Reliant Labs

/**
 * Lanes and tags over the fixture WorkService: every change reaches the
 * server, a lane's tasks move somewhere before it goes, and what the board
 * cannot do without cannot be deleted.
 */

import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { WorkLaneCategory, WorkService } from "@/gen/reliant/v1/work_pb";
import { workWorld, type WorkWorld } from "@/fixtures/shop/data/work";
import { workHandlers } from "@/fixtures/shop/handlers/reliant/work";
import type { OrgScope } from "@/lib/orgScope";
import { mockTransport, renderWithTransport } from "@/lib/test-utils";

import { SettingsPage } from "../Settings/SettingsPage";
import { setRoute } from "./router";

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
const lane = (name: string) => world.lanes.find((l) => l.name === name);
const names = () => [...world.lanes].sort((a, b) => a.position - b.position).map((l) => l.name);
const show = () => renderWithTransport(<SettingsPage />, { transport: mockTransport(workHandlers(world)) });

beforeEach(() => {
  world = workWorld();
  setRoute();
});
afterEach(cleanup);

describe("lanes", () => {
  it("adds, renames and reorders them", async () => {
    const user = userEvent.setup();
    show();
    await user.type(await screen.findByRole("textbox", { name: "New lane name" }), "Design");
    await user.click(screen.getByRole("button", { name: "Add lane" }));
    await waitFor(() => expect(lane("Design")?.category).toBe(WorkLaneCategory.IN_PROGRESS));

    const field = await screen.findByRole("textbox", { name: "Name of the Design lane" });
    await user.clear(field);
    await user.type(field, "Designing{Enter}");
    await waitFor(() => expect(lane("Designing")).toBeDefined());

    await user.click(await screen.findByRole("button", { name: "Move Designing up" }));
    await waitFor(() => expect(names().indexOf("Designing")).toBe(names().indexOf("Dropped") - 1));
  });

  it("says why a name already taken was refused, and keeps what was typed", async () => {
    const user = userEvent.setup();
    show();
    const field = await screen.findByRole("textbox", { name: "Name of the Review lane" });
    await user.clear(field);
    await user.type(field, "Ready{Enter}");
    expect(await screen.findByText("a lane with that name exists")).toBeInTheDocument();
    expect(field).toHaveValue("Ready");
    expect(lane("Review")).toBeDefined();
  });

  it("moves a lane's tasks to the chosen lane when deleting it", async () => {
    const user = userEvent.setup();
    const held = world.tasks.filter((t) => t.laneId === "lane-building").length;
    show();
    await user.click(await screen.findByRole("button", { name: "Delete Building" }));
    const dialog = await screen.findByRole("dialog", { name: "Delete the Building lane?" });
    expect(await within(dialog).findByText(`Move its ${held} tasks to`)).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Lane: Triage" }));
    await user.click(screen.getByRole("menuitemradio", { name: "Ready" }));
    await user.click(within(dialog).getByRole("button", { name: "Delete lane" }));
    await waitFor(() => expect(lane("Building")).toBeUndefined());
    expect(world.tasks.some((t) => t.laneId === "lane-building")).toBe(false);
  });

  it("keeps a keyboard user's place: Enter in a name, and the next row after a delete", async () => {
    const user = userEvent.setup();
    show();
    const field = await screen.findByRole("textbox", { name: "Name of the Review lane" });
    await user.clear(field);
    await user.type(field, "Checking{Enter}");
    await waitFor(() => expect(lane("Checking")).toBeDefined());
    expect(screen.getByRole("textbox", { name: "Name of the Checking lane" })).toHaveFocus();

    screen.getByRole("button", { name: "Delete Building" }).focus();
    await user.keyboard("{Enter}");
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByText(/^Move its/);
    within(dialog).getByRole("button", { name: "Delete lane" }).focus();
    await user.keyboard("{Enter}");
    await waitFor(() => expect(screen.getByRole("textbox", { name: "Name of the Checking lane" })).toHaveFocus());
  });

  it("refuses a name another lane has, but not a change of its own capitals", async () => {
    const user = userEvent.setup();
    show();
    const field = await screen.findByRole("textbox", { name: "Name of the Review lane" });
    await user.clear(field);
    await user.type(field, "REVIEW{Enter}");
    await waitFor(() => expect(lane("REVIEW")).toBeDefined());
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("does not resend a refused name when the field is left, and keeps its error below the rows", async () => {
    const user = userEvent.setup();
    const handlers = workHandlers(world);
    const key = `${WorkService.typeName}/UpdateWorkLane`;
    const answer = handlers[key] as (req: unknown) => unknown;
    let sent = 0;
    handlers[key] = (req: unknown) => {
      sent += 1;
      return answer(req);
    };
    renderWithTransport(<SettingsPage />, { transport: mockTransport(handlers) });
    const field = await screen.findByRole("textbox", { name: "Name of the Review lane" });
    await user.clear(field);
    await user.type(field, "Ready{Enter}");
    const alert = await screen.findByRole("alert");
    // After the rows, so removing it never moves them.
    expect(screen.getByRole("textbox", { name: "Name of the Dropped lane" }).compareDocumentPosition(alert) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Delete Building" }));
    expect(await screen.findByRole("dialog", { name: "Delete the Building lane?" })).toBeInTheDocument();
    expect(sent).toBe(1);
  });

  it("drops a lane's error when the lane is deleted", async () => {
    const user = userEvent.setup();
    show();
    const field = await screen.findByRole("textbox", { name: "Name of the Review lane" });
    await user.clear(field);
    await user.type(field, "Ready{Enter}");
    expect(await screen.findByRole("alert")).toHaveTextContent("a lane with that name exists");
    await user.click(screen.getByRole("button", { name: "Delete Review" }));
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByText(/^Move its/);
    await user.click(within(dialog).getByRole("button", { name: "Delete lane" }));
    await waitFor(() => expect(lane("Review")).toBeUndefined());
    await waitFor(() => expect(screen.queryByRole("alert")).not.toBeInTheDocument());
  });

  it("keeps the only lane of a kind the board needs", async () => {
    show();
    const remove = await screen.findByRole("button", { name: "Delete Ready" });
    expect(remove).toHaveAttribute("aria-disabled", "true");
    await userEvent.click(remove);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Kind of Ready: Ready" })).toBeDisabled();
  });
});

describe("tags", () => {
  it("adds one under another, and deletes it from what carries it", async () => {
    const user = userEvent.setup();
    show();
    await user.click(await screen.findByRole("button", { name: "Under, for the new tag: No parent" }));
    await user.click(screen.getByRole("menuitemradio", { name: "area" }));
    await user.type(screen.getByRole("textbox", { name: "New tag name" }), "returns");
    await user.click(screen.getByRole("button", { name: "Add tag" }));
    const row = await screen.findByRole("listitem", { name: "area/returns" });
    const added = world.tags.find((t) => t.name === "returns")!;
    world.tasks[0]!.tagIds = [added.id];

    await user.click(within(row).getByRole("button", { name: "Delete returns" }));
    await user.click(await screen.findByRole("button", { name: "Delete tag" }));
    await waitFor(() => expect(world.tags.some((t) => t.id === added.id)).toBe(false));
    expect(world.tasks[0]!.tagIds).toEqual([]);
  });
});
