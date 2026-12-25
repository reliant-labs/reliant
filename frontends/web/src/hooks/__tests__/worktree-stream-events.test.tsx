/**
 * A workspace changed in one tab, seen from another: the server's
 * `worktree_changes` update arrives on the user stream, and the lists on
 * screen show the change without a reload.
 *
 * Driven from the stream message itself, with the payload the server writes
 * (internal/chatupdates/service_test.go), through the streaming service and
 * the global updates store. worktree-keys.test.tsx covers what happens from
 * `triggerRefetch` on.
 */

import { QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { UserStreamingService, type UserStreamEvent } from "@/api/streaming-grpc";
import { EntityType, UserUpdateType } from "@/gen/reliant/v1/streaming_pb";
import { setTransport } from "@/lib/connect";
import { queryClient } from "@/lib/query-client";
import { mockTransport } from "@/lib/test-utils";
import { useGlobalUpdatesStore } from "@/store/globalUpdatesStore";
import { useWorktreeStore } from "@/store/worktreeStore";
import { worktreeServer } from "@/test/worktreeServer";
import { resetWorktreeStreamInvalidation, useArchivedWorktreeList, useWorktreeList } from "../worktree-queries";

const projectId = "project-1";
const archivedAt = "2026-01-02T00:00:00.000Z";

function wrapper({ children }: { children: ReactNode }) {
  return <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
}

/** The stream delivers one `worktree_changes` update: about a workspace, or, once its row is gone, the project. */
function receive(worktreeId?: string) {
  const service = new UserStreamingService({
    onUpdate: (updates) => useGlobalUpdatesStore.getState().handleUpdate(updates),
    onStatusChange: vi.fn(),
    onSync: vi.fn(),
    onError: vi.fn(),
  });
  const event = {
    event: {
      case: "updates",
      value: {
        latestSequence: 1n,
        updates: [
          {
            id: "uu-1",
            userId: "user-1",
            sequenceNumber: 1n,
            projectId,
            worktreeId,
            updateType: UserUpdateType.REFETCH,
            entityType: worktreeId ? EntityType.WORKTREE : EntityType.PROJECT,
            entityId: worktreeId ?? projectId,
            dataJson: JSON.stringify({ type: "worktree_changes", files_only: false }),
            createdAt: "2026-01-01T00:00:00.000Z",
          },
        ],
      },
    },
  } as unknown as UserStreamEvent;
  act(() => (service as unknown as { handleEvent(e: UserStreamEvent): void }).handleEvent(event));
}

async function openTab() {
  const server = worktreeServer([
    { id: "wt-main", project_id: projectId, is_main: true, name: "main" },
    { id: "wt-live", project_id: projectId, name: "live" },
    { id: "wt-old", project_id: projectId, name: "old", deleted_at: archivedAt },
  ]);
  setTransport(mockTransport(server.handlers));
  const live = renderHook(() => useWorktreeList(projectId), { wrapper });
  const archived = renderHook(() => useArchivedWorktreeList(projectId), { wrapper });
  const shown = () => ({
    live: live.result.current.worktrees.map((w) => w.name),
    archived: archived.result.current.worktrees.map((w) => w.name),
  });
  await waitFor(() => expect(shown()).toEqual({ live: ["main", "live"], archived: ["old"] }));
  return { server, shown };
}

beforeEach(() => {
  useWorktreeStore.getState().reset();
});

afterEach(() => {
  cleanup();
  resetWorktreeStreamInvalidation();
  queryClient.clear();
  setTransport(null);
  useWorktreeStore.getState().reset();
});

describe("a workspace changed in another tab", () => {
  it("is renamed here too", async () => {
    const { server, shown } = await openTab();
    server.update("wt-live", { name: "renamed" });
    receive("wt-live");
    await waitFor(() => expect(shown()).toEqual({ live: ["main", "renamed"], archived: ["old"] }));
  });

  it("moves to the archived list when it was archived", async () => {
    const { server, shown } = await openTab();
    server.update("wt-live", { deleted_at: archivedAt });
    receive("wt-live");
    await waitFor(() => expect(shown()).toEqual({ live: ["main"], archived: ["live", "old"] }));
  });

  it("moves back to the live list when it was brought back", async () => {
    const { server, shown } = await openTab();
    server.update("wt-old", { deleted_at: null });
    receive("wt-old");
    await waitFor(() => expect(shown()).toEqual({ live: ["main", "live", "old"], archived: [] }));
  });

  it("is gone from the archived list when it was removed, though the update names only the project", async () => {
    const { server, shown } = await openTab();
    server.rows.splice(server.rows.findIndex((w) => w.id === "wt-old"), 1);
    receive();
    await waitFor(() => expect(shown()).toEqual({ live: ["main", "live"], archived: [] }));
  });
});
