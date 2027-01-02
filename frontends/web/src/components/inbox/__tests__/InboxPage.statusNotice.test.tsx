// Copyright (c) 2026 Reliant Labs

/**
 * An Inbox row for an agent's status page notice says what it is and opens its
 * card in the chat, the only place it is approved. It can be denied here.
 */

import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { create } from "@bufbuild/protobuf";

import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { ListInboxResponseSchema } from "@/gen/reliant/v1/inbox_pb";
import { useInboxScopeStore } from "@/hooks/inbox-queries";
import { useProjectStore } from "@/store/projectStore";
import { approvalItem, renderInboxAt } from "./inboxTestUtils";

const deny = vi.hoisted(() => vi.fn());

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
vi.mock("@/lib/toast-manager", () => ({ toast: { notify: vi.fn(), error: vi.fn() } }));

import { InboxPage } from "../InboxPage";

const title = "Publish a status notice on prod";

beforeEach(() => {
  deny.mockReset();
  deny.mockResolvedValue({ success: true });
  useInboxScopeStore.setState({ scope: "all" });
  useProjectStore.setState({ currentProject: null });
  const item = approvalItem({}, "notice");
  if (item.payload.case === "approval") item.payload.value.title = title;
  const items = [item];
  setTransport(
    mockTransport({
      "InboxService.ListInbox": () => create(ListInboxResponseSchema, { items, blockingCount: items.length }),
      "ApprovalService.Deny": (req) => deny(req),
    }),
  );
});

describe("an Inbox row for a status notice", () => {
  it("says what it is, opens the chat and offers no Approve", async () => {
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-approval:notice");

    expect(within(row).getByText(title)).toBeTruthy();
    expect(within(row).getByRole("link", { name: "Open chat" })).toHaveAttribute("href", "/workflows/runs/chat-1");
    expect(within(row).queryByRole("button", { name: /^Approve/ })).toBeNull();
  });

  it("can be denied here", async () => {
    renderInboxAt(<InboxPage />);
    const row = await screen.findByTestId("inbox-item-approval:notice");
    await userEvent.click(within(row).getByRole("button", { name: /^Deny/ }));

    await waitFor(() => expect(deny).toHaveBeenCalled());
    expect(deny.mock.calls[0]?.[0]).toMatchObject({ requestId: "notice" });
  });
});
