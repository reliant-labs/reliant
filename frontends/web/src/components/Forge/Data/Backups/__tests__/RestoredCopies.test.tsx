// Copyright (c) 2026 Reliant Labs

/** A database's restored copies: their states, adopting, keeping longer, and a typed-name discard. */

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  DatabaseRestoreSchema,
  DatabaseRestoreState,
  type DiscardRestoredDatabaseRequest,
  type ExtendRestoredDatabaseRequest,
} from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { StepUpPurpose, type BeginStepUpRequest, type CompleteStepUpRequest } from "@/gen/controlplane/services/secret_store/v1/secret_store_pb";
import { setTransport } from "@/lib/connect";
import { mockTransport, type MockHandlers } from "@/lib/test-utils";

import { RestoredCopies } from "../RestoredCopies";
import { restoredCopiesOf } from "../restoreModel";

const HOUR = 60 * 60 * 1000;
const DAY = 24 * HOUR;
const NOW = Date.UTC(2026, 10, 20, 12);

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
const beginCalls: BeginStepUpRequest[] = [];
const completeCalls: CompleteStepUpRequest[] = [];
let queryClient: QueryClient;

function steppingUp(verificationFails = false): MockHandlers {
  let granted = false;
  return {
    "DeployService.DiscardRestoredDatabase": (req: unknown) => {
      discardCalls.push(req as DiscardRestoredDatabaseRequest);
      if (!granted) {
        throw new ConnectError("discard needs a step-up", Code.FailedPrecondition, new Headers({ "x-forge-error-reason": "step_up_required" }));
      }
      return { restore: { id: "r-ready", state: DatabaseRestoreState.DISCARDED } };
    },
    "SecretStoreService.BeginStepUp": (req: unknown) => {
      beginCalls.push(req as BeginStepUpRequest);
      return { sentTo: "a***@acme.dev", expiresAt: timestampFromMs(NOW + 10 * 60_000) };
    },
    "SecretStoreService.CompleteStepUp": (req: unknown) => {
      completeCalls.push(req as CompleteStepUpRequest);
      if (verificationFails) throw new ConnectError("code not accepted", Code.PermissionDenied);
      granted = true;
      return { validUntil: timestampFromMs(NOW + 15 * 60_000) };
    },
  } as MockHandlers;
}

async function startDiscardStepUp() {
  fireEvent.click(within(screen.getByTestId("restored-copy-shop-restore-1")).getByTestId("restored-copy-discard"));
  fireEvent.change(screen.getByTestId("discard-confirm-input"), { target: { value: "shop-restore-1" } });
  fireEvent.click(screen.getByTestId("discard-proceed"));
  expect(await screen.findByTestId("step-up-intro")).toHaveTextContent("Restoring or discarding a database needs a one-time code");
  expect(screen.getByTestId("discard-dialog")).toHaveClass("hidden");
  expect(discardCalls).toHaveLength(1);
  expect(discardCalls[0]).toMatchObject({ orgId: "org-1", id: "r-ready", confirmName: "shop-restore-1" });
}

async function sendCode() {
  fireEvent.click(screen.getByTestId("step-up-send"));
  await screen.findByTestId("step-up-sent");
  expect(beginCalls).toHaveLength(1);
  expect(beginCalls[0]).toMatchObject({ environmentId: "env-prod", purpose: StepUpPurpose.DATABASE_RESTORE });
}

async function confirmCode() {
  const input = screen.getByTestId("step-up-code");
  fireEvent.change(input, { target: { value: "ABCDE-FGHIJ" } });
  await waitFor(() => expect(screen.getByTestId("step-up-confirm")).toBeEnabled());
  // Submit the form itself rather than relying on jsdom's implicit
  // activation of an external submit button.
  fireEvent.submit(input.closest("form")!);
}

function expectConfirmationScope() {
  expect(completeCalls).toHaveLength(1);
  expect(completeCalls[0]).toMatchObject({ environmentId: "env-prod", purpose: StepUpPurpose.DATABASE_RESTORE, code: "ABCDE-FGHIJ" });
}

function renderCopies(authority: "admin" | "member" = "admin", handlers: MockHandlers = {}) {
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
      ...handlers,
    } as MockHandlers),
  );
  return render(
    <QueryClientProvider client={queryClient}>
      <RestoredCopies copies={restoredCopiesOf(RESTORES, "shop")} orgId="org-1" environment="prod" environmentId="env-prod" authority={authority} now={NOW} />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  // Every reading of React's scheduler clock is 50ms on, so it yields after
  // each task, as on a loaded host: a commit's effects then run in a later
  // task than the commit. The step-up code field once cleared itself in such
  // an effect and wiped the code typed in between (control-plane#5339).
  let t = 0;
  vi.spyOn(performance, "now").mockImplementation(() => (t += 50));
  vi.spyOn(Date, "now").mockReturnValue(NOW);
  extendCalls.length = 0;
  discardCalls.length = 0;
  beginCalls.length = 0;
  completeCalls.length = 0;
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } });
});

afterEach(() => {
  cleanup();
  queryClient.clear();
  vi.restoreAllMocks();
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

  it("offers a manual declaration, not unsupported CLI adoption commands", () => {
    renderCopies();
    const ready = screen.getByTestId("restored-copy-shop-restore-1");
    fireEvent.click(within(ready).getByTestId("restored-copy-adopt-toggle"));
    const instructions = within(ready).getByTestId("restored-copy-adopt");
    expect(instructions).toHaveTextContent("Add this to main.k by hand");
    expect(instructions).toHaveTextContent("Keep references to shop unchanged");
    expect(instructions).toHaveTextContent("update them to shop-restore-1 to switch the app");
    expect(instructions).toHaveTextContent("Nothing changes until you deploy");
    expect(instructions).not.toHaveTextContent("forge db restore");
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

  it("does not retry a refused discard when step-up is cancelled", async () => {
    renderCopies("admin", steppingUp());
    await startDiscardStepUp();
    await sendCode();
    fireEvent.click(screen.getByTestId("step-up-cancel"));
    await waitFor(() => expect(screen.queryByTestId("step-up-sent")).toBeNull());
    expect(screen.getByTestId("discard-dialog")).not.toHaveClass("hidden");
    expect(discardCalls).toHaveLength(1);
    expect(completeCalls).toHaveLength(0);
    expect(screen.queryByTestId("discard-error")).toBeNull();
  });

  it("does not retry a refused discard after failed verification", async () => {
    renderCopies("admin", steppingUp(true));
    await startDiscardStepUp();
    await sendCode();
    const input = screen.getByTestId("step-up-code");
    fireEvent.change(input, { target: { value: "ABCDE-FGHIJ" } });
    await waitFor(() => expect(screen.getByTestId("step-up-confirm")).toBeEnabled());
    // Exercise verification through the form's submit event rather than
    // relying on jsdom's implicit activation of an external submit button.
    fireEvent.submit(input.closest("form")!);
    expect(await screen.findByTestId("step-up-invalid")).toHaveTextContent("That code was not accepted");
    expectConfirmationScope();
    expect(discardCalls).toHaveLength(1);
    expect(screen.getByTestId("discard-dialog")).toHaveClass("hidden");
    fireEvent.click(screen.getByTestId("step-up-cancel"));
    await waitFor(() => expect(screen.queryByTestId("step-up-invalid")).toBeNull());
    expect(discardCalls).toHaveLength(1);
  });

  it("retries exactly the confirmed discard once after DATABASE_RESTORE verification", async () => {
    renderCopies("admin", steppingUp());
    await startDiscardStepUp();
    await sendCode();
    await confirmCode();
    // Verification then the retried discard: two round trips before the dialog closes.
    await waitFor(() => expect(completeCalls).toHaveLength(1));
    await waitFor(() => expect(screen.queryByTestId("discard-dialog")).toBeNull(), { timeout: 5000 });
    expectConfirmationScope();
    expect(discardCalls).toHaveLength(2);
    expect(discardCalls[1]).toEqual(discardCalls[0]);
    expect(discardCalls[1]).toMatchObject({ orgId: "org-1", id: "r-ready", confirmName: "shop-restore-1" });
  });

  it("turns keeping and discarding off for a member, saying who can", () => {
    renderCopies("member");
    const ready = screen.getByTestId("restored-copy-shop-restore-1");
    expect(within(ready).getByTestId("restored-copy-extend")).toBeDisabled();
    expect(within(ready).getByTestId("restored-copy-discard")).toBeDisabled();
    expect(within(ready).getByTestId("restored-copy-discard")).toHaveAttribute("title", "Keeping or discarding a restored copy needs an org owner or admin.");
  });
});
