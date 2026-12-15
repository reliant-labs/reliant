// Copyright (c) 2025 Reliant Labs

/**
 * An Inbox row for an agent's prod change (a Forge Change card) is approved
 * like the chat's card: the control plane's grant first, asked with the
 * person's own session, then Approve with its id. A refused grant approves
 * nothing and the row says why; any other approval is approved as before.
 */

import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { ListInboxResponseSchema, type InboxItem } from "@/gen/reliant/v1/inbox_pb";
import { ApprovalStatus } from "@/gen/reliant/v1/approval_pb";
import { useInboxScopeStore } from "@/hooks/inbox-queries";
import { useProjectStore } from "@/store/projectStore";
import { approvalItem, renderInboxAt } from "./inboxTestUtils";

const mocks = vi.hoisted(() => ({ calls: [] as string[], approve: vi.fn(), grant: vi.fn(), toastError: vi.fn() }));

vi.mock("@/hooks/useOnboardingQueries", () => ({
  useDaemonList: () => ({ data: [], isPending: false, isError: false }),
  useResumeDaemon: () => ({ mutate: vi.fn(), isPending: false, variables: undefined }),
}));
vi.mock("@/hooks/trigger-queries", () => ({
  useSetTriggerEnabled: () => ({ mutate: vi.fn(), isPending: false }),
  useDeleteTrigger: () => ({ mutate: vi.fn(), isPending: false }),
  useTriggerById: () => undefined,
}));
vi.mock("@/hooks/useGoToBilling", () => ({ useGoToBilling: () => vi.fn() }));
vi.mock("@/hooks/useTitleBarChrome", () => ({
  useTitleBarChrome: () => ({ isElectron: false, trafficLightPadding: "0", dragRegionStyle: {}, noDragRegionStyle: {} }),
}));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: mocks.toastError, info: vi.fn() } }));
vi.mock("@/lib/toast-manager", () => ({ toast: { notify: vi.fn(), error: vi.fn() } }));
// The app has a control plane (cloud): the grant is asked of it.
vi.mock("@/services/controlPlane/config", () => ({ CONTROL_PLANE_API_URL: "https://cp.test", hasControlPlane: true }));

import { InboxPage } from "../InboxPage";

const prodLaunch = { changeId: "chg-1", action: "launch", expectedRevision: 7n, percentBp: 2500, environment: "prod" };

function respond(items: InboxItem[]) {
  setTransport(
    mockTransport({
      "InboxService.ListInbox": () => create(ListInboxResponseSchema, { items, blockingCount: items.length }),
      "ApprovalService.ListApprovalsByChat": () => ({
        approvals: [
          { id: "card", chatId: "chat-1", status: ApprovalStatus.PENDING, title: "Launch?", changeApproval: prodLaunch },
          { id: "plain", chatId: "chat-1", status: ApprovalStatus.PENDING, title: "Deploy to production?" },
        ],
      }),
      "ChangesService.GrantChangeApproval": (req) => {
        mocks.calls.push("grant");
        return mocks.grant(req);
      },
      "ApprovalService.Approve": (req) => {
        mocks.calls.push("approve");
        return mocks.approve(req);
      },
    }),
  );
}

beforeEach(() => {
  mocks.calls = [];
  for (const fn of [mocks.approve, mocks.grant, mocks.toastError]) fn.mockReset();
  mocks.approve.mockResolvedValue({ success: true });
  mocks.grant.mockResolvedValue({ grantId: "grant-1" });
  useInboxScopeStore.setState({ scope: "all" });
  useProjectStore.setState({ currentProject: null });
});

describe("an Inbox row for a Forge Change card", () => {
  it("asks the control plane for the grant, then approves with it", async () => {
    respond([approvalItem({}, "card")]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-approval:card");
    await userEvent.click(within(row).getByRole("button", { name: /^Approve/ }));

    await waitFor(() => expect(mocks.calls).toEqual(["grant", "approve"]));
    expect(mocks.grant.mock.calls[0]?.[0]).toMatchObject({ changeId: "chg-1", action: "launch", expectedRevision: 7n, percentBp: 2500 });
    expect(mocks.approve.mock.calls[0]?.[0]).toMatchObject({ requestId: "card", changeApprovalGrantId: "grant-1" });
  });

  it("a refused grant approves nothing, and the row says why", async () => {
    mocks.grant.mockRejectedValue(new ConnectError("a person must approve from a browser session", Code.PermissionDenied));
    respond([approvalItem({}, "card")]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-approval:card");
    await userEvent.click(within(row).getByRole("button", { name: /^Approve/ }));

    await waitFor(() => expect(mocks.toastError).toHaveBeenCalled());
    expect(mocks.approve).not.toHaveBeenCalled();
    expect(mocks.toastError.mock.calls[0]?.[1]).toMatchObject({ description: expect.stringMatching(/did not grant the launch in prod/) });
  });

  it("an old control plane (Unimplemented): approved anyway, without a grant", async () => {
    mocks.grant.mockRejectedValue(new ConnectError("not implemented", Code.Unimplemented));
    respond([approvalItem({}, "card")]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-approval:card");
    await userEvent.click(within(row).getByRole("button", { name: /^Approve/ }));

    await waitFor(() => expect(mocks.approve).toHaveBeenCalled());
    expect(mocks.approve.mock.calls[0]?.[0]).toMatchObject({ requestId: "card" });
    expect(mocks.approve.mock.calls[0]?.[0]?.changeApprovalGrantId).toBeUndefined();
  });

  it("any other approval is approved as before, with no grant asked", async () => {
    respond([approvalItem({}, "plain")]);
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-approval:plain");
    await userEvent.click(within(row).getByRole("button", { name: /^Approve/ }));

    await waitFor(() => expect(mocks.approve).toHaveBeenCalled());
    expect(mocks.grant).not.toHaveBeenCalled();
  });
});
