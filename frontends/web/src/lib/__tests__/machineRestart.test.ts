import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { DaemonInfoSchema, DaemonStatus, type DaemonInfo } from "@/gen/reliant/v1/daemon_registry_pb";
import { DaemonUpgradeState, DaemonUpgradeStatusSchema } from "@/gen/reliant/v1/tools_daemon_pb";
import { chatMachineNotice } from "../chatMachineNotice";
import { classifyDaemonWait } from "../daemon-wait";
import { machineRestart, restartBackByDetail } from "../machineRestart";

const NOW = 1_800_000_000_000;

function draining(state: DaemonUpgradeState, deadlineMs: number, status = DaemonStatus.ACTIVE): DaemonInfo {
  return create(DaemonInfoSchema, {
    daemonId: "d-1",
    hostname: "ovh-build-1",
    status,
    upgrade: create(DaemonUpgradeStatusSchema, { state, deadlineUnixMs: BigInt(deadlineMs) }),
  });
}

describe("machineRestart", () => {
  it("reads a connected machine draining for a restart, with its deadline", () => {
    expect(machineRestart(draining(DaemonUpgradeState.UPDATING, NOW + 60_000))).toEqual({ backBy: NOW + 60_000 });
    expect(machineRestart(draining(DaemonUpgradeState.DRAINED, NOW + 60_000))).toEqual({ backBy: NOW + 60_000 });
    expect(machineRestart(draining(DaemonUpgradeState.UPDATING, 0))).toEqual({ backBy: null });
  });

  it("is not a restart when nothing is draining, or the machine is not connected", () => {
    expect(machineRestart(draining(DaemonUpgradeState.STAGED, NOW))).toBeNull();
    expect(machineRestart(draining(DaemonUpgradeState.AWAITING_OWNER, NOW))).toBeNull();
    expect(machineRestart(draining(DaemonUpgradeState.UPDATING, NOW, DaemonStatus.DISCONNECTED))).toBeNull();
    expect(machineRestart(create(DaemonInfoSchema, { status: DaemonStatus.ACTIVE }))).toBeNull();
    expect(machineRestart(undefined)).toBeNull();
  });

  it("promises an end: the deadline while it is ahead, a moment once it has passed", () => {
    expect(restartBackByDetail({ backBy: NOW + 60_000 }, NOW)).toMatch(/^Running work finishes first; back by .+ at the latest\.$/);
    expect(restartBackByDetail({ backBy: NOW - 1 }, NOW)).toBe("Running work finishes first; it should be back in a moment.");
    expect(restartBackByDetail({ backBy: null }, NOW)).toBe("Running work finishes first; it should be back in a moment.");
  });
});

// ovh-build-1, 2026-12-10: a run held on a draining machine read "Waiting for
// your machine". It says the machine is restarting, and when it is back.
describe("a chat held on a restarting machine", () => {
  const daemon = draining(DaemonUpgradeState.UPDATING, NOW + 7 * 60_000);

  it("says so in the transcript, for the run or the queued message", () => {
    expect(chatMachineNotice({ daemon, messageUnanswered: false, runWaitingForMachine: true, now: NOW })).toMatchObject({
      kind: "restarting",
      title: "Your machine is restarting — the run continues when it's back",
      offerStart: false,
      offerRetry: false,
    });
    expect(chatMachineNotice({ daemon, messageUnanswered: true, runWaitingForMachine: true, now: NOW })?.title).toBe(
      "Your machine is restarting — your message will send when it's back",
    );
  });

  it("stays quiet while the run is not waiting on the machine", () => {
    expect(chatMachineNotice({ daemon, messageUnanswered: false, runHeld: "run", now: NOW })).toBeNull();
  });

  it("is a restart, not a disconnect, to every machine wait", () => {
    const state = classifyDaemonWait({ daemon, elapsedMs: 90_000, isCloud: false, now: NOW });
    expect(state).toMatchObject({ tone: "waiting", title: "Your machine is restarting", shouldRetry: true, showManage: false });
    expect(state.detail).toMatch(/back by/);
  });
});
