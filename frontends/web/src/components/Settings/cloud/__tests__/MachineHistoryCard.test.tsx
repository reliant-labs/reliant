// Copyright (c) 2026 Reliant Labs

/**
 * A machine's History card draws a chart for each reading the machine sent and
 * for no other, breaks a line where it reported nothing, shades and lists the
 * alerts, and says which of "nothing reported" and "could not be read" it is.
 */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";

import { GetMachineHistoryResponseSchema, MachineHistoryPointSchema } from "@/gen/reliant/v1/daemon_registry_pb";
import { MachineAlertKind } from "@/gen/reliant/v1/inbox_pb";
import { DiskWriterKind } from "@/gen/reliant/v1/tools_daemon_pb";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { renderInboxAt } from "@/components/inbox/__tests__/inboxTestUtils";

const mocks = vi.hoisted(() => ({ getMachineHistory: vi.fn() }));

vi.mock("@/components/Forge/Observability/charts/UPlotChart", () => ({
  UPlotChart: ({ label, series, bands }: { label: string; series: { label: string }[]; bands: unknown[] }) => (
    <figure aria-label={label} data-series={series.map((s) => s.label).join(",")} data-bands={bands.length} />
  ),
}));

import { historySeries, MachineHistoryCard } from "../MachineHistoryCard";

const NOW = Date.UTC(2026, 11, 26, 3, 30);
const at = (minutesAgo: number) => timestampFromMs(NOW - minutesAgo * 60_000);

beforeEach(() => {
  mocks.getMachineHistory.mockReset();
  setTransport(mockTransport({ "DaemonRegistryService.GetMachineHistory": (req) => mocks.getMachineHistory(req) }));
});
afterEach(() => setTransport(null));

const respond = (value: Parameters<typeof create<typeof GetMachineHistoryResponseSchema>>[1]) =>
  mocks.getMachineHistory.mockResolvedValue(create(GetMachineHistoryResponseSchema, value));

describe("MachineHistoryCard", () => {
  it("draws only what the machine reports: one without pressure has no disk-wait chart", async () => {
    respond({ stepSeconds: 60n, points: [{ at: at(2), cpuBusyRatio: 0.4, memoryUsedRatio: 0, diskUsedRatio: 0.5 }] });
    renderInboxAt(<MachineHistoryCard daemonId="d-1" />);
    expect(await screen.findByLabelText("CPU and memory in use of this machine")).toHaveAttribute("data-series", "CPU,Memory");
    expect(screen.getByLabelText("Disk space in use of this machine")).toBeInTheDocument();
    expect(screen.queryByLabelText("Time spent waiting for the disk of this machine")).toBeNull();
    expect(screen.queryByLabelText("Time per disk request of this machine")).toBeNull();
    expect(screen.queryByRole("list", { name: "Alerts" })).toBeNull();
  });

  it("lists an alert and shades it on the charts it is about", async () => {
    respond({
      stepSeconds: 60n,
      points: [{ at: at(60), diskUsedRatio: 0.5, ioPressure: 0.6, ioFullPressure: 0.28 }],
      alerts: [{ id: "a", kind: MachineAlertKind.DISK_SATURATED, value: 0.06, peak: 0.28, startedAt: at(60), endedAt: at(53) }],
    });
    renderInboxAt(<MachineHistoryCard daemonId="d-1" />);
    const list = await screen.findByRole("list", { name: "Alerts" });
    expect(list).toHaveTextContent("Disk overloaded");
    expect(list).toHaveTextContent("everything waited for the disk 28% of the time at worst · over after 7 min");
    expect(screen.getByLabelText("Time spent waiting for the disk of this machine")).toHaveAttribute("data-bands", "1");
    expect(screen.getByLabelText("Disk space in use of this machine")).toHaveAttribute("data-bands", "0");
  });

  it("names what wrote most during an overloaded disk, and links the chat", async () => {
    respond({
      stepSeconds: 60n,
      points: [{ at: at(60), ioFullPressure: 0.28 }],
      alerts: [
        {
          id: "a",
          kind: MachineAlertKind.DISK_SATURATED,
          peak: 0.28,
          startedAt: at(60),
          writers: [
            { kind: DiskWriterKind.CHAT, chatId: "c-1", chatTitle: "Nightly build", bytes: 53_000_000_000n },
            { kind: DiskWriterKind.CONTAINER, name: "postgres", bytes: 8_200_000_000n },
            { kind: DiskWriterKind.CHAT, bytes: 900n },
          ],
        },
        { id: "b", kind: MachineAlertKind.DISCONNECTED, startedAt: at(90), endedAt: at(80) },
      ],
    });
    renderInboxAt(<MachineHistoryCard daemonId="d-1" />);
    const list = await screen.findByRole("list", { name: "What wrote most to the disk" });
    expect(list).toHaveTextContent("53 GBCommands of Nightly build");
    expect(list).toHaveTextContent("8.2 GBContainer postgres");
    expect(list).toHaveTextContent("900 BCommands of a deleted chat");
    expect(screen.getByRole("link", { name: "Nightly build" })).toHaveAttribute("href", expect.stringContaining("c-1"));
    expect(screen.getAllByRole("list", { name: "What wrote most to the disk" })).toHaveLength(1);
  });

  it("reads a day first, and the range one picks", async () => {
    respond({ stepSeconds: 600n });
    renderInboxAt(<MachineHistoryCard daemonId="d-1" />);
    expect(await screen.findByText("This machine reported nothing in this time.")).toBeInTheDocument();
    expect(mocks.getMachineHistory.mock.calls[0]![0]).toMatchObject({ daemonId: "d-1", rangeSeconds: 86_400n });
    await userEvent.click(screen.getByRole("tab", { name: "7 days" }));
    await vi.waitFor(() => expect(mocks.getMachineHistory.mock.lastCall![0]).toMatchObject({ rangeSeconds: 604_800n }));
  });

  it("does not call a failed read an empty history", async () => {
    mocks.getMachineHistory.mockRejectedValue(new ConnectError("denied", Code.PermissionDenied));
    renderInboxAt(<MachineHistoryCard daemonId="d-1" />);
    expect(await screen.findByText(/could not be read/)).toBeInTheDocument();
    expect(screen.queryByText(/reported nothing/)).toBeNull();
  });
});

describe("historySeries", () => {
  const point = (minutesAgo: number, cpuBusyRatio?: number) => create(MachineHistoryPointSchema, { at: at(minutesAgo), cpuBusyRatio });

  it("breaks the line where the machine reported nothing", () => {
    const history = historySeries([point(10, 0.1), point(9, 0.2), point(3, 0.3)], 60);
    expect(history.values("cpuBusyRatio")).toEqual([0.1, 0.2, null, 0.3]);
    expect(history.timestamps).toHaveLength(4);
  });

  it("knows a reading of zero from one never sent", () => {
    const history = historySeries([point(2, 0), point(1)], 60);
    expect(history.has("cpuBusyRatio")).toBe(true);
    expect(history.has("ioFullPressure")).toBe(false);
  });
});
