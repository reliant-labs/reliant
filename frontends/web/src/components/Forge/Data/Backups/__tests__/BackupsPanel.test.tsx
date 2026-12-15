// Copyright (c) 2026 Reliant Labs

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { ManagedDatabaseBackupKind, ManagedDatabaseBackupStatus } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";

import { BackupsPanel } from "../BackupsPanel";
import { BackupsSummary } from "../BackupsSummary";
import { useManagedDatabase, type ManagedDatabaseTarget } from "../../useManagedDatabase";

const HOUR = 60 * 60 * 1000;
const DAY = 24 * HOUR;
// Share one clock reading so the first backup is exactly on the window boundary.
const NOW = Date.now();
const ago = (ms: number) => timestampFromMs(NOW - ms);

const backup = (msAgo: number, status = ManagedDatabaseBackupStatus.COMPLETED, kind = ManagedDatabaseBackupKind.SCHEDULED, error = "") => ({
  at: ago(msAgo),
  status,
  kind,
  sizeBytes: status === ManagedDatabaseBackupStatus.COMPLETED ? 52_428_800n : 0n,
  error,
});

const HEALTHY = {
  database: {
    name: "db",
    lastBackup: backup(2 * HOUR),
    nextBackupAt: ago(-22 * HOUR),
    backupRetentionDays: 7,
    effectiveRetentionDays: 7,
    recentBackups: [backup(2 * HOUR), backup(DAY + 2 * HOUR, ManagedDatabaseBackupStatus.FAILED, ManagedDatabaseBackupKind.SCHEDULED, "AccessDenied"), backup(3 * DAY, ManagedDatabaseBackupStatus.COMPLETED, ManagedDatabaseBackupKind.FIRST)],
    earliestRestorableTime: ago(3 * DAY),
    walArchivingHealthy: true,
  },
};

const TARGET: ManagedDatabaseTarget = { orgId: "org-1", project: "shop", environment: "prod", database: "db" };

/** The card's two halves, wired as DatabaseHome wires them. */
function Card() {
  const database = useManagedDatabase(TARGET);
  return (
    <div>
      <BackupsSummary database={database} />
      {database.state === "ready" && database.backups.health !== "inactive" && <BackupsPanel view={database.backups} />}
    </div>
  );
}

let queryClient: QueryClient;
let requests: unknown[];

beforeEach(() => {
  requests = [];
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 0, gcTime: 0 } } });
});

afterEach(() => {
  cleanup();
  queryClient.clear();
});

function renderCard(handler: (req: unknown) => unknown) {
  setTransport(
    mockTransport({
      "DeployService.GetManagedDatabase": (req: unknown) => {
        requests.push(req);
        return handler(req);
      },
    } as never),
  );
  return render(
    <QueryClientProvider client={queryClient}>
      <Card />
    </QueryClientProvider>,
  );
}

describe("a database card's backups", () => {
  it("asks for the database by project, environment and name in the org, and summarises the restorable window", async () => {
    renderCard(() => HEALTHY);
    const summary = await screen.findByTestId("backups-summary");
    expect(summary).toHaveTextContent("You can restore to any moment in the last 3 days");
    expect(summary).toHaveAttribute("data-health", "ok");
    expect(requests[0]).toMatchObject({ orgId: "org-1", project: "shop", environment: "prod", database: "db" });
  });

  it("expands to the retention, next backup, window bar and history", async () => {
    renderCard(() => HEALTHY);
    const toggle = await screen.findByRole("button", { name: "Backup details" });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByTestId("backups-panel-body")).toBeNull();
    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    const body = screen.getByTestId("backups-panel-body");
    expect(body).toHaveTextContent("7 days (3 reached so far)");
    expect(body).toHaveTextContent("in 22 hours");
    expect(within(body).getByText("Healthy")).toBeInTheDocument();
    expect(within(body).getByRole("img", { name: /^You can restore to any moment from .* to now\.$/ })).toBeInTheDocument();
    // Two completed backups are ticks; the failed one is not.
    expect(within(body).getAllByTestId("restore-window-tick")).toHaveLength(2);
    const table = within(body).getByRole("table", { name: "Recent backups" });
    const rows = within(table).getAllByRole("row").slice(1);
    expect(rows.map((row) => row.textContent)).toEqual([
      expect.stringContaining("ScheduledCompleted50 MB"),
      // The failed backup's error is its status's tooltip.
      expect.stringMatching(/ScheduledFailed.*AccessDenied.*—$/),
      expect.stringContaining("FirstCompleted50 MB"),
    ]);
  });

  it("shows what the backups occupy, as Usage lists it", async () => {
    renderCard(() => ({ database: { ...HEALTHY.database, backupBytes: 52_428_800n, backupBytesMeasuredAt: ago(3 * HOUR) } }));
    fireEvent.click(await screen.findByRole("button", { name: "Backup details" }));
    const storage = screen.getByTestId("backup-storage");
    expect(storage).toHaveTextContent("50 MB");
    expect(storage).toHaveTextContent("Database backups in Usage");
    expect(storage.getAttribute("title")).toMatch(/^Measured 3 hours ago/);
  });

  it("says backup storage is not measured yet when the control plane reports no size", async () => {
    renderCard(() => HEALTHY);
    fireEvent.click(await screen.findByRole("button", { name: "Backup details" }));
    expect(screen.getByTestId("backups-panel-body")).toHaveTextContent("Backup storageNot measured yet");
  });

  it("names broken archiving loudly", async () => {
    renderCard(() => ({ database: { ...HEALTHY.database, walArchivingHealthy: false, lastBackupError: "AccessDenied: storage.objects.create" } }));
    const summary = await screen.findByTestId("backups-summary");
    expect(summary).toHaveAttribute("data-health", "not-archiving");
    expect(summary).toHaveTextContent("Not archiving: writes since the last backup (2 hours ago) cannot be recovered");
    expect(summary.getAttribute("title")).toContain("Last error: AccessDenied: storage.objects.create");
    fireEvent.click(screen.getByRole("button", { name: "Backup details" }));
    expect(screen.getByTestId("backups-panel-body")).toHaveTextContent("Not archiving");
    expect(screen.getByRole("img", { name: /to the last backup, / })).toBeInTheDocument();
    expect(screen.getByTestId("restore-window-gap")).toHaveTextContent(/^Nothing written after the last backup, .*, can be recovered until archiving works again\.$/);
  });

  it("shows the history without a window bar from a control plane that predates the window fields", async () => {
    const { earliestRestorableTime: _e, walArchivingHealthy: _w, effectiveRetentionDays: _r, ...old } = HEALTHY.database;
    renderCard(() => ({ database: old }));
    expect(await screen.findByTestId("backups-summary")).toHaveTextContent("Last backup 2 hours ago");
    fireEvent.click(screen.getByRole("button", { name: "Backup details" }));
    expect(screen.queryByTestId("restore-window")).toBeNull();
    expect(screen.getByTestId("restore-window-unreported")).toBeInTheDocument();
    expect(screen.getByTestId("backups-panel-body")).toHaveTextContent("Not reported");
    expect(screen.getByRole("table", { name: "Recent backups" })).toBeInTheDocument();
  });

  it("says a database that is not backed up is not, with nothing to expand into", async () => {
    renderCard(() => ({ database: { name: "db" } }));
    const summary = await screen.findByTestId("backups-summary");
    expect(summary).toHaveTextContent("Not backed up");
    expect(summary.getAttribute("title")).toContain("This environment does not back its databases up");
    expect(screen.queryByRole("button", { name: "Backup details" })).toBeNull();
  });

  it("keeps Coming soon when the control plane has no such rpc", async () => {
    renderCard(() => {
      throw new ConnectError("not implemented", Code.Unimplemented);
    });
    expect(await screen.findByText("Coming soon")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Backup details" })).toBeNull();
  });

  it("says it could not read the backups on any other failure", async () => {
    renderCard(() => {
      throw new ConnectError("upstream unavailable", Code.Unavailable);
    });
    await waitFor(() => expect(screen.getByTestId("backups-summary-error")).toHaveTextContent("Couldn't read backups"));
  });
});
