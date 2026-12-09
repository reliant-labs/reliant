// Copyright (c) 2026 Reliant Labs

/** A database's restored copies: their states, adopting, keeping longer, and a typed-name discard. */

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import {
  DatabaseRestoreSchema,
  DatabaseRestoreState,
  type DiscardRestoredDatabaseRequest,
  type ExtendRestoredDatabaseRequest,
} from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { setTransport } from "@/lib/connect";
import { mockTransport, type MockHandlers } from "@/lib/test-utils";

import { RestoredCopies } from "../RestoredCopies";
import { restoredCopiesOf } from "../restoreModel";

const HOUR = 60 * 60 * 1000;
const DAY = 24 * HOUR;
const NOW = Date.now();

const SNIPPET = 'forge.ManagedDatabase {\n    name = "shop-restore-1"\n}\n';

const RESTORES = [
  create(DatabaseRestoreSchema, {
    id: "r-ready",
    sourceDatabase: "shop",
    targetDatabase: "shop-restore-1",
    state: DatabaseRestoreState.READY,
    pointInTime: timestampFromMs(NOW - DAY),
    createdAt: timestampFromMs(NOW - HOUR),
    readyAt: timestampFromMs(NOW - HOUR),
    expiresAt: timestampFromMs(NOW + 13 * DAY + 20 * HOUR),
    latestExpiresAt: timestampFromMs(NOW + 59 * DAY),
    adoptSnippet: SNIPPET,
  }),
  create(DatabaseRestoreSchema, {
    id: "r-restoring",
    sourceDatabase: "shop",
    targetDatabase: "shop-restore-2",
    state: DatabaseRestoreState.RESTORING,
    createdAt: timestampFromMs(NOW - 60_000),
  }),
  create(DatabaseRestoreSchema, {
    id: "r-failed",
    sourceDatabase: "shop",
    targetDatabase: "shop-restore-3",
    state: DatabaseRestoreState.FAILED,
    failureReason: "no backup of shop covers 2026-11-01T00:00:00Z",
    createdAt: timestampFromMs(NOW - 2 * DAY),
  }),
];

const extendCalls: ExtendRestoredDatabaseRequest[] = [];
const discardCalls: DiscardRestoredDatabaseRequest[] = [];
let queryClient: QueryClient;

function renderCopies(authority: "admin" | "member" = "admin") {
  setTransport(
    mockTransport({
      "DeployService.ExtendRestoredDatabase": (req: unknown) => {
        extendCalls.push(req as ExtendRestoredDatabaseRequest);
        return { restore: { id: "r-ready" } };
      },
      "DeployService.DiscardRestoredDatabase": (req: unknown) => {
        discardCalls.push(req as DiscardRestoredDatabaseRequest);
        return { restore: { id: (req as DiscardRestoredDatabaseRequest).id, state: DatabaseRestoreState.DISCARDED } };
      },
    } as MockHandlers),
  );
  return render(
    <QueryClientProvider client={queryClient}>
      <RestoredCopies copies={restoredCopiesOf(RESTORES, "shop")} orgId="org-1" environment="prod" environmentId="env-prod" authority={authority} now={NOW} />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  extendCalls.length = 0;
  discardCalls.length = 0;
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } });
});

afterEach(() => {
  cleanup();
  setTransport(null);
});

describe("restored copies", () => {
  it("lists each copy with its state, the moment it holds, and when an unadopted one goes", () => {
    renderCopies();
    const ready = screen.getByTestId("restored-copy-shop-restore-1");
    expect(ready).toHaveAttribute("data-state", "ready");
    expect(ready).toHaveTextContent("Ready");
    expect(ready).toHaveTextContent("Restored to");
    expect(within(ready).getByTestId("restored-copy-expires")).toHaveTextContent("discarded in 13 days unless adopted");

    const restoring = screen.getByTestId("restored-copy-shop-restore-2");
    expect(restoring).toHaveTextContent("Restoring");
    expect(restoring).toHaveTextContent("Restored to the latest point");
    expect(within(restoring).queryByTestId("restored-copy-extend")).toBeNull();
    expect(within(restoring).queryByTestId("restored-copy-adopt-toggle")).toBeNull();

    const failed = screen.getByTestId("restored-copy-shop-restore-3");
    expect(within(failed).getByTestId("restored-copy-failure")).toHaveTextContent("no backup of shop covers");
    expect(within(failed).getByTestId("restored-copy-discard")).toBeEnabled();
  });

  it("shows the exact forge commands that adopt a ready copy, and the declaration they write", () => {
    renderCopies();
    const ready = screen.getByTestId("restored-copy-shop-restore-1");
    fireEvent.click(within(ready).getByTestId("restored-copy-adopt-toggle"));
    expect(within(ready).getByTestId("restored-copy-adopt-command")).toHaveTextContent("forge db restore prod --adopt shop-restore-1");
    expect(within(ready).getByTestId("restored-copy-repoint-command")).toHaveTextContent("forge db restore prod --adopt shop-restore-1 --repoint");
    expect(within(ready).getByTestId("restored-copy-snippet").querySelector("pre")?.textContent).toBe(SNIPPET);
  });

  it("keeps a ready copy 14 more days", async () => {
    renderCopies();
    fireEvent.click(screen.getByTestId("restored-copy-extend"));
    await waitFor(() => expect(extendCalls).toHaveLength(1));
    expect(extendCalls[0]).toMatchObject({ orgId: "org-1", id: "r-ready" });
  });

  it("discards only once the copy's name is typed back, sending it as confirm_name", async () => {
    renderCopies();
    fireEvent.click(within(screen.getByTestId("restored-copy-shop-restore-1")).getByTestId("restored-copy-discard"));
    const dialog = await screen.findByTestId("discard-dialog");
    expect(dialog).toHaveTextContent("shop, the database it was restored from, is not touched.");
    const proceed = screen.getByTestId("discard-proceed");
    expect(proceed).toBeDisabled();
    fireEvent.change(screen.getByTestId("discard-confirm-input"), { target: { value: "shop-restore" } });
    expect(proceed).toBeDisabled();
    fireEvent.change(screen.getByTestId("discard-confirm-input"), { target: { value: "shop-restore-1" } });
    fireEvent.click(proceed);
    await waitFor(() => expect(screen.queryByTestId("discard-dialog")).toBeNull());
    expect(discardCalls).toHaveLength(1);
    expect(discardCalls[0]).toMatchObject({ orgId: "org-1", id: "r-ready", confirmName: "shop-restore-1" });
  });

  it("turns keeping and discarding off for a member, saying who can", () => {
    renderCopies("member");
    const ready = screen.getByTestId("restored-copy-shop-restore-1");
    expect(within(ready).getByTestId("restored-copy-extend")).toBeDisabled();
    expect(within(ready).getByTestId("restored-copy-discard")).toBeDisabled();
    expect(within(ready).getByTestId("restored-copy-discard")).toHaveAttribute("title", "Keeping or discarding a restored copy needs an org owner or admin.");
  });
});
