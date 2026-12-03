// @vitest-environment node
// Copyright (c) 2026 Reliant Labs
import { describe, expect, it } from "vitest";
import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { BREW_UPGRADE_COMMAND, machineUpdateNotice, RELIANT_UPDATE_COMMAND, updateAdvice } from "../machineUpdate";

const outdatedMac = {
  status: DaemonStatus.ACTIVE,
  platform: "darwin",
  daemonType: "self_hosted",
  version: "1.9.0",
  latestVersion: "1.52.2",
  updateAvailable: true,
};

describe("machineUpdateNotice", () => {
  it("names the machine's build and the latest release", () => {
    const notice = machineUpdateNotice(outdatedMac);
    expect(notice?.summary).toBe("Outdated: v1.9.0, latest v1.52.2");
    expect(notice?.advice.commands).toEqual([{ label: "Installed with Homebrew", command: BREW_UPGRADE_COMMAND }]);
    expect(BREW_UPGRADE_COMMAND).toBe("brew upgrade --cask reliant");
    expect(notice?.advice.note).toMatch(/desktop app updates itself/);
  });

  it("says nothing unless the server called the machine outdated", () => {
    expect(machineUpdateNotice({ ...outdatedMac, updateAvailable: false })).toBeNull();
    // A server that could not read the latest release sends neither field.
    expect(machineUpdateNotice({ ...outdatedMac, latestVersion: "" })).toBeNull();
    // A machine that is not attached has no build to judge.
    expect(machineUpdateNotice({ ...outdatedMac, status: DaemonStatus.DISCONNECTED })).toBeNull();
  });

  it("still offers the update when the build had no version", () => {
    expect(machineUpdateNotice({ ...outdatedMac, version: "" })?.summary).toBe("Update available: v1.52.2");
  });
});

describe("updateAdvice", () => {
  it("has nothing to run on a managed machine", () => {
    const advice = updateAdvice({ platform: "linux", daemonType: "managed" });
    expect(advice.commands).toEqual([]);
    expect(advice.note).toMatch(/Reliant updates this machine/);
  });

  it("offers reliant update off macOS", () => {
    expect(updateAdvice({ platform: "linux", daemonType: "self_hosted" }).commands).toEqual([
      { label: "Installed from a release", command: RELIANT_UPDATE_COMMAND },
    ]);
  });
});
