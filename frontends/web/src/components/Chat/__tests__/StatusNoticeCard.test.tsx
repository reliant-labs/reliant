// Copyright (c) 2026 Reliant Labs

/**
 * An agent's status page notice on its card: everything that changes is shown
 * as plain text, the grant is asked for at the click and never before, and
 * without one nothing is approved.
 */

import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClientProvider } from "@tanstack/react-query";
import { create, toJsonString, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";

import {
  GrantStatusNoticeRequestSchema,
  StatusComponentState,
  StatusIncidentImpact,
  StatusIncidentStatus,
  StatusMaintenanceStatus,
  StatusNoticeAction,
} from "@/gen/controlplane/services/status/v1/status_pb";
import { StatusNoticeCardSchema } from "@/gen/reliant/v1/approval_pb";
import { setTransport } from "@/lib/connect";
import { queryClient } from "@/lib/query-client";
import { SurfaceProvider } from "@/lib/surfaceContext";
import { mockTransport } from "@/lib/test-utils";

import { StatusNoticeCard } from "../StatusNoticeCard";

const mocks = vi.hoisted(() => ({ calls: [] as string[], grant: vi.fn(), approve: vi.fn(), deny: vi.fn() }));

vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn(), info: vi.fn() } }));
vi.mock("@/lib/toast-manager", () => ({ toast: { notify: vi.fn(), error: vi.fn() } }));

const at = (iso: string) => timestampFromDate(new Date(iso));
const api = { id: "c_api", name: "API" };
const body = "We are seeing **errors**.\n\nSee [details](https://example.test) <img src=x>";

const publishShown = {
  environmentId: "env-1",
  pageTitle: "Shopfront status",
  pageUrl: "https://status.example.test",
  pagePublic: true,
  title: "API errors",
  impact: StatusIncidentImpact.MAJOR,
  status: StatusIncidentStatus.INVESTIGATING,
  body,
  components: [api],
};

const publish = {
  incidentId: "si_1",
  updateId: "su_2",
  expectedRevision: 4n,
  action: StatusNoticeAction.PUBLISH_UPDATE,
  shown: publishShown,
};

const window_ = {
  title: "Database upgrade",
  components: [api],
  startsAt: at("2026-12-10T12:00:00Z"),
  endsAt: at("2026-12-10T14:00:00Z"),
};

const changeShown = {
  pageTitle: "Shopfront status",
  pagePublic: false,
  maintenanceStatus: StatusMaintenanceStatus.SCHEDULED,
  ...window_,
  after: { ...window_, title: "Database upgrade, part two", silenceAlerts: true },
};

const change = {
  maintenanceId: "sm_1",
  expectedRevision: 2n,
  action: StatusNoticeAction.UPDATE_MAINTENANCE,
  change: { title: "Database upgrade, part two" },
  shown: changeShown,
};

const json = (request: MessageInitShape<typeof GrantStatusNoticeRequestSchema>) =>
  toJsonString(GrantStatusNoticeRequestSchema, create(GrantStatusNoticeRequestSchema, request));

function renderCard(grantRequestJson: string) {
  return render(
    <QueryClientProvider client={queryClient}>
      <SurfaceProvider surface="desktop">
        <StatusNoticeCard
          chatId="chat-1"
          approvalId="a1"
          title="Publish a status notice on prod"
          card={create(StatusNoticeCardSchema, { environment: "prod", grantRequestJson })}
        />
      </SurfaceProvider>
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  queryClient.clear();
  mocks.calls = [];
  for (const fn of [mocks.grant, mocks.approve, mocks.deny]) fn.mockReset();
  mocks.grant.mockResolvedValue({ grantId: "grant-1" });
  mocks.approve.mockResolvedValue({ success: true });
  mocks.deny.mockResolvedValue({ success: true });
  setTransport(
    mockTransport({
      "StatusService.GrantStatusNotice": (req) => {
        mocks.calls.push("grant");
        return mocks.grant(req);
      },
      "ApprovalService.Approve": (req) => {
        mocks.calls.push("approve");
        return mocks.approve(req);
      },
      "ApprovalService.Deny": (req) => mocks.deny(req),
    }),
  );
});

describe("StatusNoticeCard", () => {
  it("shows what becomes public, as plain text, and asks for nothing until the click", () => {
    const { container } = renderCard(json(publish));

    expect(screen.getByText("This text goes on the public status page.")).toBeTruthy();
    for (const shown of ["Shopfront status · Public", "https://status.example.test", "API errors", "Investigating", "Major", "API"]) {
      expect(screen.getByText(shown)).toBeTruthy();
    }
    expect(screen.getByLabelText("Text").textContent).toBe(body);
    expect(container.querySelector("a, img, strong")).toBeNull();
    expect(screen.getByRole("button", { name: "Publish" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Don't publish" })).toBeTruthy();
    expect(mocks.calls).toEqual([]);
  });

  it("gets the grant for exactly what it shows, then approves with it", async () => {
    renderCard(json(publish));
    await userEvent.click(screen.getByRole("button", { name: "Publish" }));

    await waitFor(() => expect(mocks.calls).toEqual(["grant", "approve"]));
    expect(json(mocks.grant.mock.calls[0]![0])).toBe(json(publish));
    expect(mocks.approve.mock.calls[0]![0]).toMatchObject({ requestId: "a1", statusNoticeGrantId: "grant-1" });
  });

  it("stays open and says why when the grant is refused", async () => {
    mocks.grant.mockRejectedValue(new ConnectError("scope status:publish is missing", Code.PermissionDenied));
    renderCard(json(publish));
    await userEvent.click(screen.getByRole("button", { name: "Publish" }));

    expect((await screen.findByRole("alert")).textContent).toBe(
      "This couldn't be approved, so nothing changed: scope status:publish is missing",
    );
    expect(mocks.approve).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "Publish" })).toBeEnabled();
  });

  it("says to have it prepared again when the notice changed", async () => {
    mocks.grant.mockRejectedValue(
      new ConnectError("changed: body", Code.FailedPrecondition, new Headers({ "x-forge-error-reason": "status_notice_changed" })),
    );
    renderCard(json(publish));
    await userEvent.click(screen.getByRole("button", { name: "Publish" }));

    expect((await screen.findByRole("alert")).textContent).toMatch(/ask the agent to prepare it again/);
    expect(mocks.approve).not.toHaveBeenCalled();
  });

  it("declines without a grant", async () => {
    renderCard(json(publish));
    await userEvent.click(screen.getByRole("button", { name: "Don't publish" }));

    await waitFor(() => expect(mocks.deny).toHaveBeenCalled());
    expect(mocks.grant).not.toHaveBeenCalled();
  });

  it("shows a change before and after, and that the page is private", () => {
    renderCard(json(change));

    expect(screen.getByText("Now: Database upgrade")).toBeTruthy();
    expect(screen.getByText("After: Database upgrade, part two")).toBeTruthy();
    expect(screen.getByText("Now: Not silenced")).toBeTruthy();
    expect(screen.getByText("After: Silenced for these components during the window")).toBeTruthy();
    expect(screen.getByText(/The status page is private/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Change" })).toBeTruthy();
  });

  it.each([
    [true, "The maintenance window is cancelled. The public status page won't show it."],
    [false, "The maintenance window is cancelled. The status page won't show it."],
  ])("says what a cancelled window leaves (public page: %s)", (pagePublic, sentence) => {
    renderCard(
      json({ ...change, action: StatusNoticeAction.CANCEL_MAINTENANCE, change: undefined, shown: { ...window_, pagePublic } }),
    );

    expect(screen.getByText(sentence)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Take down" })).toBeTruthy();
  });

  it("ends a window now", () => {
    renderCard(
      json({
        ...change,
        change: { endNow: true },
        shown: { ...changeShown, after: { ...window_, endsAt: undefined, endsNow: true } },
      }),
    );

    expect(screen.getByText(/^After: .* – when you approve$/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "End now" })).toBeTruthy();
  });

  it("names a component state a person set by hand", () => {
    renderCard(
      json({ ...publish, shown: { ...publishShown, components: [{ ...api, overrideState: StatusComponentState.OUTAGE }] } }),
    );

    expect(screen.getByText("The page will also show API as Outage: a person set that by hand.")).toBeTruthy();
  });

  it("can only be declined when this app can't show all of it", async () => {
    renderCard(json(publish).replace('"pageTitle"', '"somethingNew":true,"pageTitle"'));

    expect(screen.getByText(/can't show everything/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Publish" })).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Decline" }));
    await waitFor(() => expect(mocks.deny).toHaveBeenCalled());
  });
});
