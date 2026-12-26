// Copyright (c) 2026 Reliant Labs

/** The reviewer picker over GtmService (a mock transport) and a two-person roster. */

import { create } from "@bufbuild/protobuf";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { GtmItemCallerSchema, GtmItemFormat, GtmItemSchema, GtmItemStatus, type UpdateItemRequest } from "@/gen/reliant/v1/gtm_pb";

import { AssignToMe, ItemReviewer, mayRelease } from "../Reviewer";
import { renderGtm, TEST_ORG } from "./gtmHarness";

vi.mock("@/lib/toast-manager", () => ({ toast: { success: vi.fn(), warning: vi.fn(), error: vi.fn() } }));
vi.mock("@/components/Settings/cloud/orgUsage/useMemberNames", () => ({
  useMemberNames: () => ({ names: new Map([["u-alice", "Alice"], ["u-bob", "Bob"]]), state: "complete" }),
}));

afterEach(() => cleanup());

const item = (reviewerUserId: string, status = GtmItemStatus.REVIEW) =>
  create(GtmItemSchema, { id: "i1", orgId: TEST_ORG, title: "Mail", format: GtmItemFormat.EMAIL, status, reviewerUserId, reviewerEnforced: true, revision: 4 });

describe("ItemReviewer", () => {
  it("assigns a member on the revision shown, and takes the reviewer off", async () => {
    const sent: UpdateItemRequest[] = [];
    renderGtm(<ItemReviewer item={item("u-alice")} disabled={false} />, { "GtmService.UpdateItem": (req: unknown) => (sent.push(req as UpdateItemRequest), { item: item("u-alice") }) });
    const select = await screen.findByRole("combobox", { name: "Reviewer" });
    expect(select).toHaveDisplayValue("Alice");
    fireEvent.change(select, { target: { value: "u-bob" } });
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]).toMatchObject({ id: "i1", expectedRevision: 4, reviewerUserId: "u-bob" });
    expect(sent[0].status).toBeUndefined();
    await waitFor(() => expect(select).toBeEnabled());
    fireEvent.change(select, { target: { value: "" } });
    await waitFor(() => expect(sent[1]).toMatchObject({ reviewerUserId: "" }));
  });

  it("names no id for a reviewer who has left", async () => {
    renderGtm(<ItemReviewer item={item("u-gone")} disabled={false} />, {});
    expect(await screen.findByRole("combobox", { name: "Reviewer" })).toHaveDisplayValue("Someone who has left");
    expect(document.body).not.toHaveTextContent("u-gone");
  });

  it("warns that an approved email needs approving again, and is read-only once sent", async () => {
    renderGtm(<ItemReviewer item={item("u-alice", GtmItemStatus.APPROVED)} disabled={false} />, {});
    expect(await screen.findByText("A new reviewer has to approve it again.")).toBeInTheDocument();
    cleanup();
    renderGtm(<ItemReviewer item={item("u-alice", GtmItemStatus.SENT)} disabled={false} />, {});
    expect(await screen.findByText("Alice")).toBeInTheDocument();
    expect(screen.queryByRole("combobox")).toBeNull();
  });
});

const bob = create(GtmItemCallerSchema, { userId: "u-bob", sendsFrom: "bob@example.com" });

describe("AssignToMe", () => {
  it("says whose it is and where it would leave from, then only assigns", async () => {
    const sent: UpdateItemRequest[] = [];
    renderGtm(<AssignToMe item={item("u-alice", GtmItemStatus.APPROVED)} caller={bob} />, {
      "GtmService.UpdateItem": (req: unknown) => (sent.push(req as UpdateItemRequest), { item: item("u-bob") }),
    });
    expect(await screen.findByText(/Alice reviews this email/)).toBeInTheDocument();
    expect(screen.getByText("bob@example.com")).toBeInTheDocument();
    expect(screen.getByTestId("gtm-assign-to-me")).toHaveTextContent("It goes back to review, for you to approve.");
    fireEvent.click(screen.getByRole("button", { name: "Assign to me" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]).toMatchObject({ id: "i1", expectedRevision: 4, reviewerUserId: "u-bob" });
    expect(sent[0].status).toBeUndefined();
  });

  it.each(["", "u-gone"])("reads as no reviewer for %j", async (reviewer) => {
    renderGtm(<AssignToMe item={item(reviewer)} caller={bob} />, {});
    expect(await screen.findByText(/This email has no reviewer/)).toBeInTheDocument();
  });

  it("says why no address can be told", async () => {
    renderGtm(<AssignToMe item={item("u-alice")} caller={create(GtmItemCallerSchema, { userId: "u-bob", sendsFromProblem: "You have no Gmail connected." })} />, {});
    expect(await screen.findByText(/You have no Gmail connected/)).toBeInTheDocument();
  });
});

it("mayRelease: an email is its reviewer's; anything else is anyone's", () => {
  expect(mayRelease(item("u-bob"), bob)).toBe(true);
  expect(mayRelease(item("u-alice"), bob)).toBe(false);
  expect(mayRelease(item(""), bob)).toBe(false);
  expect(mayRelease(create(GtmItemSchema, { format: GtmItemFormat.LONG_POST, reviewerUserId: "u-alice" }), bob)).toBe(true);
});
