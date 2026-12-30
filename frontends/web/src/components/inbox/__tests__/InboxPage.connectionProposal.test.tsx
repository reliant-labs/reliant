// Copyright (c) 2025 Reliant Labs

/**
 * An agent's connection proposal is connected from its Inbox row, with the
 * chat's own card: making the connection approves it, closing the dialog
 * leaves the row, and a proposal that cannot be read still offers its chat.
 */

import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { create } from "@bufbuild/protobuf";

import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { InboxApprovalSchema, ListInboxResponseSchema } from "@/gen/reliant/v1/inbox_pb";
import { ApprovalStatus, ApprovalType, ConnectionProposalScope } from "@/gen/reliant/v1/approval_pb";
import { useInboxScopeStore } from "@/hooks/inbox-queries";
import { useProjectStore } from "@/store/projectStore";
import { approvalItem, renderInboxAt } from "./inboxTestUtils";

const mocks = vi.hoisted(() => ({ approve: vi.fn(), deny: vi.fn() }));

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
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn(), info: vi.fn() } }));
vi.mock("@/hooks/useOrgs", () => ({ useActiveOrg: () => ({ orgs: [] }) }));
vi.mock("@/hooks/connection-queries", () => ({ useIntegrations: () => ({ data: [] }) }));
// The connection dialog, reduced to the two ways it ends.
vi.mock("@/components/workflow/connections/ConnectIntegrationDialog", () => ({
  ConnectIntegrationDialog: (props: { target: unknown; onConnected?: (c: { id: string }) => void; onClose: () => void }) =>
    props.target ? (
      <div role="dialog">
        <button
          onClick={() => {
            props.onConnected?.({ id: "conn-1" });
            props.onClose();
          }}
        >
          Finish sign-in
        </button>
        <button onClick={props.onClose}>Close dialog</button>
      </div>
    ) : null,
}));

import { InboxPage } from "../InboxPage";

const title = [
  "The agent asks you to connect Linear.",
  "Reason: Open follow-up issues.",
  "",
  "Technical details",
  "Operation: propose_connection",
  "Integration: linear",
].join("\n");

function respond({ readable }: { readable: boolean }) {
  setTransport(
    mockTransport({
      "InboxService.ListInbox": () =>
        create(ListInboxResponseSchema, {
          items: [
            approvalItem({
              payload: {
                case: "approval",
                value: create(InboxApprovalSchema, { approvalId: "card", approvalType: ApprovalType.TOOL_CALL, title }),
              },
            }),
          ],
          blockingCount: 1,
        }),
      "ApprovalService.ListApprovalsByChat": () => ({
        approvals: readable
          ? [
              {
                id: "card",
                chatId: "chat-1",
                status: ApprovalStatus.PENDING,
                title,
                connectionProposal: {
                  integrationId: "linear",
                  integrationName: "Linear",
                  scope: ConnectionProposalScope.PERSONAL,
                  reason: "Open follow-up issues.",
                },
              },
            ]
          : [],
      }),
      "ApprovalService.Approve": (req) => mocks.approve(req),
      "ApprovalService.Deny": (req) => mocks.deny(req),
    }),
  );
}

beforeEach(() => {
  mocks.approve.mockReset().mockResolvedValue({ success: true });
  mocks.deny.mockReset().mockResolvedValue({ success: true });
  useInboxScopeStore.setState({ scope: "all" });
  useProjectStore.setState({ currentProject: null });
});

describe("an Inbox row for a connection proposal", () => {
  it("connects from the row, and stays when the dialog is closed first", async () => {
    respond({ readable: true });
    renderInboxAt(<InboxPage />);
    const user = userEvent.setup();

    await user.click(await screen.findByRole("button", { name: "Connect Linear…" }));
    await user.click(screen.getByRole("button", { name: "Close dialog" }));
    expect(mocks.deny).not.toHaveBeenCalled();
    expect(mocks.approve).not.toHaveBeenCalled();

    await user.click(screen.getByRole("button", { name: "Connect Linear…" }));
    await user.click(screen.getByRole("button", { name: "Finish sign-in" }));
    await waitFor(() =>
      expect(mocks.approve).toHaveBeenCalledWith(expect.objectContaining({ requestId: "card", connectionId: "conn-1" })),
    );
    expect(mocks.deny).not.toHaveBeenCalled();
  });

  it("declines from the row", async () => {
    respond({ readable: true });
    renderInboxAt(<InboxPage />);
    await userEvent.setup().click(await screen.findByRole("button", { name: "Decline connecting Linear" }));
    await waitFor(() => expect(mocks.deny).toHaveBeenCalledTimes(1));
    expect(mocks.approve).not.toHaveBeenCalled();
  });

  it("offers its chat when the proposal cannot be read", async () => {
    respond({ readable: false });
    renderInboxAt(<InboxPage />);
    expect(await screen.findByText(/could not load this request here/)).toBeTruthy();
    expect(screen.getByRole("link", { name: "Open chat" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: /^Connect/ })).toBeNull();
  });
});
