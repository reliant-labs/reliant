// Copyright (c) 2026 Reliant Labs

/**
 * A machine's Drives card shows what each drive reports and no more, says why
 * one cannot be read, and offers root only where it is needed: off, and
 * switched on by the owner alone.
 */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import { GetMachineDrivesResponseSchema } from "@/gen/reliant/v1/daemon_registry_pb";
import { DriveHealthSchema, DriveReadStatus } from "@/gen/reliant/v1/tools_daemon_pb";
import { setTransport } from "@/lib/connect";
import { driveVerdict } from "@/lib/driveHealth";
import { mockTransport } from "@/lib/test-utils";
import { renderInboxAt } from "@/components/inbox/__tests__/inboxTestUtils";

const mocks = vi.hoisted(() => ({ get: vi.fn(), set: vi.fn(), error: vi.fn() }));
vi.mock("sonner", () => ({ toast: { error: mocks.error, success: vi.fn() } }));

import { MachineDrivesCard } from "../MachineDrivesCard";

type Drive = MessageInitShape<typeof DriveHealthSchema>;

const worn: Drive = {
  name: "nvme1n1", model: "SAMSUNG MZQL2960HCJR-00A07", status: DriveReadStatus.OK, percentageUsed: 80,
  availableSpare: 100, availableSpareThreshold: 10, mediaErrors: 0n, criticalWarning: 0, failing: false, bytesWritten: 4_490_000_000_000_000n,
};
const locked: Drive = { name: "nvme1n1", status: DriveReadStatus.NEEDS_ROOT };

const respond = (drives: Drive[], sudoAllowed = false, readWithSudo = sudoAllowed) =>
  mocks.get.mockResolvedValue(
    create(GetMachineDrivesResponseSchema, { sudoAllowed, report: { drives, readAtMs: BigInt(Date.UTC(2026, 11, 26, 6)), sudoAllowed: readWithSudo } }),
  );

beforeEach(() => {
  for (const mock of Object.values(mocks)) mock.mockReset();
  mocks.set.mockResolvedValue({});
  setTransport(
    mockTransport({
      "DaemonRegistryService.GetMachineDrives": (req) => mocks.get(req),
      "DaemonRegistryService.SetMachineDriveSudo": (req) => mocks.set(req),
    }),
  );
});
afterEach(() => setTransport(null));

const sudoSwitch = () => screen.queryByRole("switch", { name: "Read drive health with sudo" });

describe("MachineDrivesCard", () => {
  it("shows a worn drive's figures as they are, and calls it healthy", async () => {
    respond([worn, { name: "sda", status: DriveReadStatus.OK, failing: false }]);
    renderInboxAt(<MachineDrivesCard daemonId="d-1" />);
    const drive = await screen.findByRole("listitem", { name: "nvme1n1" });
    expect(drive).toHaveTextContent("80% of rated life used");
    expect(drive).toHaveTextContent("100% (critical at 10%)");
    expect(drive).toHaveTextContent("Media errors0");
    expect(drive).toHaveTextContent("Critical warningNone");
    expect(within(drive).getByText("Healthy")).toBeInTheDocument();
    const sata = screen.getByRole("listitem", { name: "sda" });
    expect(sata).toHaveTextContent("Media errorsNot reported");
    expect(sudoSwitch()).toBeNull(); // root is not offered where it is not needed
  });

  it("offers root where it is needed, off, with the command it allows", async () => {
    respond([locked]);
    renderInboxAt(<MachineDrivesCard daemonId="d-1" />);
    expect(await screen.findByText("Not readable without root")).toBeInTheDocument();
    expect(sudoSwitch()).toHaveAttribute("aria-checked", "false");
    expect(screen.getByText(/^sudo -n smartctl --json --info --health --attributes/)).toBeInTheDocument();
    expect(mocks.set).not.toHaveBeenCalled();

    respond([locked], true, false);
    await userEvent.click(sudoSwitch()!);
    expect(mocks.set.mock.calls[0]![0]).toMatchObject({ daemonId: "d-1", allowed: true });
    await waitFor(() => expect(sudoSwitch()).toHaveAttribute("aria-checked", "true"));
    expect(await screen.findByText(/picks this up within about two minutes/)).toBeInTheDocument();
  });

  it("stays switchable once it is on and the drives are read", async () => {
    respond([worn], true);
    renderInboxAt(<MachineDrivesCard daemonId="d-1" />);
    await screen.findByRole("listitem", { name: "nvme1n1" });
    await userEvent.click(sudoSwitch()!);
    expect(mocks.set.mock.calls[0]![0]).toMatchObject({ allowed: false });
  });

  it("says a setting that was not saved was not, and shows it as it is", async () => {
    respond([locked]);
    mocks.set.mockRejectedValue(new ConnectError("Only a person signed in can", Code.PermissionDenied));
    renderInboxAt(<MachineDrivesCard daemonId="d-1" />);
    await screen.findByText("Not readable without root");
    await userEvent.click(sudoSwitch()!);
    await waitFor(() => expect(mocks.error).toHaveBeenCalled());
    expect(sudoSwitch()).toHaveAttribute("aria-checked", "false");
  });

  it("is not there for a machine that reported no drives", async () => {
    mocks.get.mockResolvedValue(create(GetMachineDrivesResponseSchema, {}));
    renderInboxAt(<MachineDrivesCard daemonId="d-1" />);
    await waitFor(() => expect(mocks.get).toHaveBeenCalled());
    expect(screen.queryByTestId("machine-drives-card")).toBeNull();
  });
});

describe("driveVerdict", () => {
  it.each<[string, Drive, string]>([
    ["80% used", {}, "Healthy"],
    ["90% used", { percentageUsed: 90 }, "Nearly worn out"],
    ["past its rated life", { percentageUsed: 104 }, "Worn out"],
    ["under half its spare", { availableSpare: 49 }, "Low on spare"],
    ["near a high threshold", { availableSpare: 80, availableSpareThreshold: 70 }, "Low on spare"],
    ["a media error", { mediaErrors: 1n }, "Failing"],
    ["a critical warning", { criticalWarning: 4 }, "Failing"],
    ["its own check fails", { failing: true }, "Failing"],
  ])("%s", (_name, over, label) => {
    expect(driveVerdict(create(DriveHealthSchema, { ...worn, ...over } as Drive)).label).toBe(label);
  });
});
