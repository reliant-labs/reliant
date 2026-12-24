// Copyright (c) 2025 Reliant Labs

/**
 * The Inbox data layer: the badge selects its counts from the list query, both refetch on focus once INBOX_STALE_MS old (failure kinds emit no user update), dismissing
 * takes the row out at once, and the user updates that change what is waiting
 * mark both stale.
 */

import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, renderHook, screen, waitFor } from "@testing-library/react";
import { MlRemediationAction } from "@/components/inbox/MlRemediationAction";

const approveMl = vi.hoisted(() => vi.fn());
vi.mock("@/services/controlPlane/ml/remediationApi", () => ({ approveMlRemediation: approveMl }));
import { QueryClient, QueryClientProvider, focusManager } from "@tanstack/react-query";
import { create } from "@bufbuild/protobuf";

import {
  InboxItemKind,
  InboxItemSchema,
  ListInboxResponseSchema,
} from "@/gen/reliant/v1/inbox_pb";
import { UserUpdateType } from "@/gen/reliant/v1/streaming_pb";

import { setTransport } from "@/lib/connect";
import { beginSessionTransition, resetSessionOwnerForTests, setSessionOwner } from "@/lib/auth/sessionOwner";
import { mockTransport } from "@/lib/test-utils";
import { serviceHandlers } from "@/test/serviceTransport";
import { inboxServiceKeys } from "../inbox-service-hooks_gen";

// InboxService is reached through its generated hooks, so it answers at the
// transport.
const listInbox = vi.fn();
const dismissInboxItem = vi.fn();
const restoreInboxItem = vi.fn();

import {
  INBOX_STALE_MS,
  inboxInvalidatingUpdate,
  useDismissInboxItems,
  useInbox,
  useInboxCounts,
  useRestoreInboxItems,
} from "../inbox-queries";

function wrapperFor(queryClient: QueryClient) {
  return ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
  );
}

function newClient() {
  return new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
}

const failing = create(InboxItemSchema, {
  kind: InboxItemKind.AUTOMATION_LAUNCH_FAILED,
  itemId: "automation_launch_failed:evt-1",
  triggerId: "trg-1",
  triggerName: "Nightly",
  payload: { case: "automationLaunchFailed", value: { reason: "no machine", eventId: "evt-1" } },
});

beforeEach(() => {
  resetSessionOwnerForTests();
  setSessionOwner("user-a");
  approveMl.mockReset();
  listInbox.mockReset();
  dismissInboxItem.mockReset();
  restoreInboxItem.mockReset();
  setTransport(
    mockTransport(
      serviceHandlers("InboxService", {
        listInbox: (req) => listInbox(req),
        dismissInboxItem: (req) => dismissInboxItem(req),
        restoreInboxItem: (req) => restoreInboxItem(req),
      }),
    ),
  );
});

afterEach(() => setTransport(null));

it("retains approved commands after ListInbox omits the proposal, until Done", async () => {
  const item = create(InboxItemSchema, {
    itemId: "ml_remediation:acme:a",
    kind: InboxItemKind.ML_REMEDIATION,
    payload: { case: "mlRemediation", value: { orgId: "acme", actionId: "a" } },
  });
  listInbox.mockResolvedValue(create(ListInboxResponseSchema, { items: [item] }));
  const commands = ["kubectl --context prod cordon node-1", "kubectl --context prod get nodes"];
  approveMl.mockResolvedValue({ commands });
  const client = newClient();
  function List() {
    const inbox = useInbox();
    return <>{inbox.data?.items.map((entry) => entry.payload.case === "mlRemediation" && (
      <MlRemediationAction key={entry.itemId} itemId={entry.itemId} proposal={entry.payload.value} />
    ))}</>;
  }
  const view = render(<List />, { wrapper: wrapperFor(client) });
  fireEvent.click(await screen.findByRole("button", { name: "Approve" }));
  await screen.findByTestId("ml-remediation-commands");
  listInbox.mockResolvedValue(create(ListInboxResponseSchema));
  await act(() => client.invalidateQueries({ queryKey: inboxServiceKeys.listInbox.all }));
  expect(listInbox).toHaveBeenCalledTimes(2);
  for (const command of commands) expect(screen.getByText(command)).toBeTruthy();
  // Returning to the Inbox also recreates the row, without losing the result.
  view.unmount();
  render(<List />, { wrapper: wrapperFor(client) });
  for (const command of commands) expect(await screen.findByText(command)).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Done" }));
  await waitFor(() => expect(screen.queryByTestId("ml-remediation-commands")).toBeNull());
});

it.each(["user-b", null, "user-a"])("discards a late approval after a session transition to %s", async (nextUser) => {
  const item = create(InboxItemSchema, {
    itemId: "ml_remediation:acme:a",
    kind: InboxItemKind.ML_REMEDIATION,
    payload: { case: "mlRemediation", value: { orgId: "acme", actionId: "a", reason: "A's private reason" } },
  });
  listInbox.mockResolvedValue(create(ListInboxResponseSchema, { items: [item] }));
  let resolveApproval!: (result: { commands: string[] }) => void;
  const approval = new Promise<{ commands: string[] }>((resolve) => { resolveApproval = resolve; });
  approveMl.mockReturnValue(approval);
  const client = newClient();
  const wrapper = wrapperFor(client);
  const view = render(
    item.payload.case === "mlRemediation" && <MlRemediationAction itemId={item.itemId} proposal={item.payload.value} />,
    { wrapper },
  );
  fireEvent.click(screen.getByRole("button", { name: "Approve" }));
  expect(approveMl).toHaveBeenCalledWith("acme", "a");
  view.unmount();
  beginSessionTransition();
  client.clear();
  setSessionOwner(nextUser);
  listInbox.mockResolvedValue(create(ListInboxResponseSchema));
  const inbox = renderHook(() => useInbox(), { wrapper });
  await waitFor(() => expect(inbox.result.current.isSuccess).toBe(true));
  await act(async () => {
    resolveApproval({ commands: ["kubectl --context private cordon node-1"] });
    await approval;
  });
  // No retained proposal, reason or commands may be published into the new session.
  expect(client.getQueryData(["approved-ml-remediations"])).toEqual({});
  expect(inbox.result.current.data?.items).toEqual([]);
});

describe("useInboxCounts", () => {
  it("reads the counts from the list query, so the badge and the list are one request", async () => {
    listInbox.mockResolvedValue(
      create(ListInboxResponseSchema, { items: [failing], blockingCount: 3, hasInformational: true }),
    );
    const queryClient = newClient();
    const wrapper = wrapperFor(queryClient);
    const { result } = renderHook(() => ({ counts: useInboxCounts(), list: useInbox() }), { wrapper });
    await waitFor(() => expect(result.current.counts.data).toEqual({ blockingCount: 3, hasInformational: true, hasHousekeeping: false, hasMlRemediation: false }));
    expect(result.current.list.data?.items).toHaveLength(1);
    expect(listInbox).toHaveBeenCalledTimes(1);
    expect(listInbox.mock.calls[0]![0].limit).toBeUndefined();
    expect(listInbox.mock.calls[0]![0].projectId).toBeUndefined();
  });

  it("counts what blocks an agent in every project, and the dot only in the scope", async () => {
    listInbox.mockResolvedValue(
      create(ListInboxResponseSchema, { blockingCount: 1, otherProjectsCount: 5, otherProjectsBlockingCount: 2, hasInformational: false }),
    );
    const { result } = renderHook(() => useInboxCounts("proj-1"), { wrapper: wrapperFor(newClient()) });
    await waitFor(() => expect(result.current.data?.blockingCount).toBe(3));
    expect(result.current.data?.hasInformational).toBe(false);
    expect(listInbox).toHaveBeenCalledTimes(1);
  });

  it("scopes the read to a project, under the project's list key", async () => {
    listInbox.mockResolvedValue(create(ListInboxResponseSchema, { blockingCount: 1 }));
    const queryClient = newClient();
    const { result } = renderHook(() => useInboxCounts("proj-1"), { wrapper: wrapperFor(queryClient) });
    await waitFor(() => expect(result.current.data?.blockingCount).toBe(1));
    expect(listInbox.mock.calls[0]![0]).toMatchObject({ projectId: "proj-1" });
    expect(queryClient.getQueryData(inboxServiceKeys.listInbox({ projectId: "proj-1" }))).toBeDefined();
    expect(queryClient.getQueryData(inboxServiceKeys.listInbox({}))).toBeUndefined();
  });
});

describe("useInbox", () => {
  it("lists items, and refetches on window focus only once the read is INBOX_STALE_MS old", async () => {
    listInbox.mockResolvedValue(create(ListInboxResponseSchema, { items: [failing], hasInformational: true }));
    const queryClient = newClient();
    const { result } = renderHook(() => useInbox(), { wrapper: wrapperFor(queryClient) });
    await waitFor(() => expect(result.current.data?.items).toHaveLength(1));
    expect(listInbox.mock.calls[0]![0].limit).toBeUndefined();

    // A focus right after a read reuses it: a tab switch is not a ListInbox.
    act(() => {
      focusManager.setFocused(false);
      focusManager.setFocused(true);
    });
    await act(async () => {});
    expect(listInbox).toHaveBeenCalledTimes(1);

    // Once INBOX_STALE_MS old, the next focus reads it again (the automation
    // failure kinds arrive no other way).
    vi.useFakeTimers({ toFake: ["Date"] });
    try {
      vi.setSystemTime(Date.now() + INBOX_STALE_MS + 1);
      act(() => {
        focusManager.setFocused(false);
        focusManager.setFocused(true);
      });
      await waitFor(() => expect(listInbox).toHaveBeenCalledTimes(2));
    } finally {
      vi.useRealTimers();
      focusManager.setFocused(undefined);
    }
  });
});

describe("useDismissInboxItems", () => {
  it("calls the RPC and removes the rows from every cached scope immediately", async () => {
    listInbox.mockResolvedValue(create(ListInboxResponseSchema, { items: [failing], hasInformational: true }));
    let resolveDismiss: () => void = () => {};
    dismissInboxItem.mockImplementation(() => new Promise<void>((resolve) => (resolveDismiss = resolve)));
    const queryClient = newClient();
    const wrapper = wrapperFor(queryClient);

    const list = renderHook(() => useInbox(), { wrapper });
    const scoped = renderHook(() => useInbox("proj-1"), { wrapper });
    await waitFor(() => expect(list.result.current.data?.items).toHaveLength(1));
    await waitFor(() => expect(scoped.result.current.data?.items).toHaveLength(1));

    const dismiss = renderHook(() => useDismissInboxItems(), { wrapper });
    act(() => dismiss.result.current.mutate({ itemIds: ["automation_launch_failed:evt-1"] }));

    await waitFor(() => expect(list.result.current.data?.items).toHaveLength(0));
    expect(scoped.result.current.data?.items).toHaveLength(0);
    expect(dismissInboxItem.mock.calls[0]![0]).toMatchObject({ itemIds: ["automation_launch_failed:evt-1"] });
    resolveDismiss();
  });

  it("puts every scope back when the RPC fails", async () => {
    listInbox.mockResolvedValue(create(ListInboxResponseSchema, { items: [failing], hasInformational: true }));
    dismissInboxItem.mockRejectedValue(new Error("nope"));
    const queryClient = newClient();
    // Keep the refetch after settle from masking the rollback.
    listInbox.mockResolvedValueOnce(create(ListInboxResponseSchema, { items: [failing] }));
    const wrapper = wrapperFor(queryClient);
    const list = renderHook(() => useInbox(), { wrapper });
    await waitFor(() => expect(list.result.current.data?.items).toHaveLength(1));

    const dismiss = renderHook(() => useDismissInboxItems(), { wrapper });
    act(() => dismiss.result.current.mutate({ itemIds: ["automation_launch_failed:evt-1"] }));
    await waitFor(() => expect(dismiss.result.current.isError).toBe(true));
    expect(list.result.current.data?.items).toHaveLength(1);
  });
});

describe("useRestoreInboxItems", () => {
  it("calls Restore with the ids and refetches", async () => {
    restoreInboxItem.mockResolvedValue({});
    const queryClient = newClient();
    queryClient.setQueryData(inboxServiceKeys.listInbox({}), create(ListInboxResponseSchema, {}));
    const restore = renderHook(() => useRestoreInboxItems(), { wrapper: wrapperFor(queryClient) });
    act(() => restore.result.current.mutate({ itemIds: ["approval:a-1"] }));
    await waitFor(() => expect(restore.result.current.isSuccess).toBe(true));
    expect(restoreInboxItem.mock.calls[0]![0]).toMatchObject({ itemIds: ["approval:a-1"] });
    expect(queryClient.getQueryState(inboxServiceKeys.listInbox({}))?.isInvalidated).toBe(true);
  });
});

describe("inboxInvalidatingUpdate", () => {
  it.each([
    [UserUpdateType.CHAT_ACTIVITY_CHANGED, true],
    [UserUpdateType.CHAT_STATE_CHANGE, true],
    [UserUpdateType.CHAT_TITLE_CHANGED, false],
    [UserUpdateType.CHAT_CREATED, false],
  ])("update %s → %s", (type, expected) => {
    expect(inboxInvalidatingUpdate(type)).toBe(expected);
  });

  it("an inbox refetch (an async question asked or answered) invalidates; other refetches do not", () => {
    expect(inboxInvalidatingUpdate(UserUpdateType.REFETCH, { type: "inbox" })).toBe(true);
    expect(inboxInvalidatingUpdate(UserUpdateType.REFETCH, JSON.stringify({ type: "inbox" }))).toBe(true);
    expect(inboxInvalidatingUpdate(UserUpdateType.REFETCH, { type: "daemons" })).toBe(false);
    expect(inboxInvalidatingUpdate(UserUpdateType.REFETCH)).toBe(false);
  });
});
