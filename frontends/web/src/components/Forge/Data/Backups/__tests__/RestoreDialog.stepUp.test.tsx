// Copyright (c) 2026 Reliant Labs

/**
 * Restoring a database from its card, end to end through the real panel,
 * dialog and step-up gate: only the RPCs are fakes. The control plane asks
 * for a step-up before EVERY restore (purpose DATABASE_RESTORE), refusing
 * the first attempt with FailedPrecondition `step_up_required`; the dialog
 * gets a code, confirms it, and sends the restore again.
 */

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { timestampDate, timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import userEvent from "@testing-library/user-event";

import {
  DatabaseRestoreState,
  ManagedDatabaseBackupKind,
  ManagedDatabaseBackupStatus,
  type ManagedDatabase,
  type RestoreManagedDatabaseRequest,
} from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { StepUpPurpose, type BeginStepUpRequest, type CompleteStepUpRequest } from "@/gen/controlplane/services/secret_store/v1/secret_store_pb";
import { setTransport } from "@/lib/connect";
import { mockTransport, type MockHandlers } from "@/lib/test-utils";

import { BackupsPanel, type BackupsRestoreContext } from "../BackupsPanel";
import { backupsView } from "../backupsModel";
import { toLocalInputValue } from "../restoreModel";

const authority = vi.hoisted(() => ({ current: "admin" as "admin" | "member" | "unknown" }));
vi.mock("../../../orgAuthority", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../../orgAuthority")>()),
  useOrgAuthority: () => authority.current,
}));

const HOUR = 60 * 60 * 1000;
const DAY = 24 * HOUR;
const NOW = Date.now();
const ago = (ms: number) => timestampFromMs(NOW - ms);

const DB = {
  name: "shop",
  environmentId: "env-prod",
  storageGibBound: 20,
  lastBackup: { at: ago(2 * HOUR), status: ManagedDatabaseBackupStatus.COMPLETED, kind: ManagedDatabaseBackupKind.SCHEDULED, sizeBytes: 50n },
  recentBackups: [{ at: ago(2 * HOUR), status: ManagedDatabaseBackupStatus.COMPLETED, kind: ManagedDatabaseBackupKind.SCHEDULED, sizeBytes: 50n }],
  earliestRestorableTime: ago(3 * DAY),
  walArchivingHealthy: true,
  effectiveRetentionDays: 7,
  backupRetentionDays: 7,
} as unknown as ManagedDatabase;

const CONTEXT: BackupsRestoreContext = {
  orgId: "org-1",
  project: "shop",
  environment: "prod",
  environmentId: "env-prod",
  database: "shop",
  storageGib: 20,
  siblings: ["shop", "analytics"],
};

const restoreCalls: RestoreManagedDatabaseRequest[] = [];
const beginCalls: BeginStepUpRequest[] = [];
const completeCalls: CompleteStepUpRequest[] = [];
let queryClient: QueryClient;

function stepUpRequired(): ConnectError {
  return new ConnectError("restoring a database needs a step-up", Code.FailedPrecondition, new Headers({ "x-forge-error-reason": "step_up_required" }));
}

function accepted(req: RestoreManagedDatabaseRequest) {
  return {
    restore: {
      id: "r-1",
      environmentId: "env-prod",
      sourceDatabase: req.sourceDatabase,
      targetDatabase: req.targetDatabase,
      pointInTime: req.pointInTime,
      state: DatabaseRestoreState.REQUESTED,
      createdAt: timestampFromMs(NOW),
    },
  };
}

function renderPanel(handlers: MockHandlers) {
  setTransport(mockTransport(handlers));
  return render(
    <QueryClientProvider client={queryClient}>
      <BackupsPanel view={backupsView(DB, NOW)} restore={CONTEXT} />
    </QueryClientProvider>,
  );
}

/** A control plane that lists no restores and asks for a step-up before the first restore. */
function steppingUp(): MockHandlers {
  let granted = false;
  return {
    "DeployService.ListDatabaseRestores": () => ({ restores: [] }),
    "DeployService.RestoreManagedDatabase": (req: unknown) => {
      restoreCalls.push(req as RestoreManagedDatabaseRequest);
      if (!granted) throw stepUpRequired();
      return accepted(req as RestoreManagedDatabaseRequest);
    },
    "SecretStoreService.BeginStepUp": (req: unknown) => {
      beginCalls.push(req as BeginStepUpRequest);
      return { sentTo: "a***@acme.dev", expiresAt: timestampFromMs(Date.now() + 10 * 60_000) };
    },
    "SecretStoreService.CompleteStepUp": (req: unknown) => {
      completeCalls.push(req as CompleteStepUpRequest);
      granted = true;
      return { validUntil: timestampFromMs(Date.now() + 15 * 60_000) };
    },
  } as MockHandlers;
}

beforeEach(() => {
  authority.current = "admin";
  restoreCalls.length = 0;
  beginCalls.length = 0;
  completeCalls.length = 0;
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } });
});

afterEach(() => {
  cleanup();
  queryClient.clear();
  setTransport(null);
});

describe("restoring a database", () => {
  it("confirms a restore through the code form before retrying the unchanged request", async () => {
    const user = userEvent.setup();
    renderPanel(steppingUp());
    await user.click(await screen.findByTestId("restore-open"));

    const dialog = await screen.findByTestId("restore-dialog");
    expect(within(dialog).getByTestId("restore-separate")).toHaveTextContent("your app keeps using it until you adopt the copy");
    const name = (within(dialog).getByTestId("restore-name") as HTMLInputElement).value;
    expect(name).toMatch(/^shop-restore-\d{12}$/);
    await user.click(screen.getByTestId("restore-submit"));

    expect(await screen.findByTestId("step-up-intro")).toHaveTextContent("Restoring or discarding a database needs a one-time code");
    expect(screen.getByTestId("restore-dialog")).toHaveClass("hidden");
    expect(restoreCalls).toHaveLength(1);
    await user.click(screen.getByTestId("step-up-send"));
    await screen.findByTestId("step-up-sent");
    expect(beginCalls[0]).toMatchObject({ environmentId: "env-prod", purpose: StepUpPurpose.DATABASE_RESTORE });

    // Exercise the external submit button's association with the code form,
    // waiting for each user interaction and its React effects to settle.
    expect(screen.getByTestId("step-up-confirm")).toBeDisabled();
    await user.type(screen.getByTestId("step-up-code"), "ABCDE-FGHIJ");
    expect(screen.getByTestId("step-up-confirm")).toBeEnabled();
    expect(completeCalls).toHaveLength(0);
    expect(restoreCalls).toHaveLength(1);
    await user.click(screen.getByTestId("step-up-confirm"));

    expect(await screen.findByTestId("restore-sent")).toHaveTextContent(`${name} is being restored from shop`);
    expect(completeCalls).toHaveLength(1);
    expect(completeCalls[0]).toMatchObject({ environmentId: "env-prod", purpose: StepUpPurpose.DATABASE_RESTORE, code: "ABCDE-FGHIJ" });
    expect(restoreCalls).toHaveLength(2);
    expect(restoreCalls[1]).toEqual(restoreCalls[0]);
    expect(restoreCalls[1]).toMatchObject({ orgId: "org-1", project: "shop", environment: "prod", sourceDatabase: "shop", targetDatabase: name });
    expect(restoreCalls[1]!.pointInTime).toBeUndefined();
  });

  it("sends a picked moment as UTC, and the name the user typed", async () => {
    renderPanel({
      "DeployService.ListDatabaseRestores": () => ({ restores: [] }),
      "DeployService.RestoreManagedDatabase": (req: unknown) => {
        restoreCalls.push(req as RestoreManagedDatabaseRequest);
        return accepted(req as RestoreManagedDatabaseRequest);
      },
    } as MockHandlers);
    fireEvent.click(await screen.findByTestId("restore-open"));
    fireEvent.click(within(await screen.findByTestId("restore-point-time")).getByRole("radio"));
    const at = Math.floor((NOW - DAY) / 60_000) * 60_000;
    fireEvent.change(screen.getByTestId("restore-time"), { target: { value: toLocalInputValue(at) } });
    fireEvent.change(screen.getByTestId("restore-name"), { target: { value: "shop-before-migration" } });
    fireEvent.click(screen.getByTestId("restore-submit"));

    await screen.findByTestId("restore-sent");
    expect(restoreCalls[0]!.targetDatabase).toBe("shop-before-migration");
    expect(timestampDate(restoreCalls[0]!.pointInTime!).getTime()).toBe(at);
  });

  it("refuses, before sending, a moment outside the window and a name the environment already has", async () => {
    renderPanel({ "DeployService.ListDatabaseRestores": () => ({ restores: [] }) } as MockHandlers);
    fireEvent.click(await screen.findByTestId("restore-open"));
    fireEvent.click(within(await screen.findByTestId("restore-point-time")).getByRole("radio"));
    fireEvent.change(screen.getByTestId("restore-time"), { target: { value: toLocalInputValue(NOW - 5 * DAY) } });
    expect(screen.getByTestId("restore-point")).toHaveTextContent("before the oldest moment you can restore to");
    expect(screen.getByTestId("restore-submit")).toBeDisabled();

    fireEvent.click(within(screen.getByTestId("restore-point-latest")).getByRole("radio"));
    fireEvent.change(screen.getByTestId("restore-name"), { target: { value: "analytics" } });
    expect(screen.getByTestId("restore-dialog")).toHaveTextContent("analytics is already a database in this environment.");
    expect(screen.getByTestId("restore-submit")).toBeDisabled();
  });

  it("shows a refusal verbatim", async () => {
    renderPanel({
      "DeployService.ListDatabaseRestores": () => ({ restores: [] }),
      "DeployService.RestoreManagedDatabase": () => {
        throw new ConnectError("restoring managed databases is switched off on this platform", Code.FailedPrecondition, new Headers({ "x-forge-error-reason": "restores_disabled" }));
      },
    } as MockHandlers);
    fireEvent.click(await screen.findByTestId("restore-open"));
    fireEvent.click(await screen.findByTestId("restore-submit"));
    expect(await screen.findByTestId("restore-error")).toHaveTextContent("restoring managed databases is switched off on this platform");
    expect(screen.queryByTestId("step-up")).toBeNull();
  });
});

describe("the Restore button", () => {
  it("is not offered by a control plane without restores", async () => {
    renderPanel({});
    expect(await screen.findByRole("button", { name: "Backup details" })).toBeInTheDocument();
    // Give the list its (Unimplemented) answer.
    await waitFor(() => expect(queryClient.isFetching()).toBe(0));
    expect(screen.queryByTestId("restore-open")).toBeNull();
    expect(screen.queryByTestId("restored-copies")).toBeNull();
  });

  it("is off for a member, saying who can", async () => {
    authority.current = "member";
    renderPanel({ "DeployService.ListDatabaseRestores": () => ({ restores: [] }) } as MockHandlers);
    expect(await screen.findByTestId("restore-open")).toBeDisabled();
    expect(screen.getByTestId("restore-unavailable")).toHaveTextContent("Restoring a database needs an org owner or admin.");
  });
});
