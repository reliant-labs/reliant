// Copyright (c) 2026 Reliant Labs

/**
 * "This machine runs an old Reliant": what the Machines list, a machine's
 * page and the top bar's machine say, and how to fix it.
 *
 * The server decides whether a machine is outdated (DaemonInfo
 * `update_available`, against `latest_version`, the release channel's latest
 * as the server last read it). Nothing here compares versions: a server that
 * could not read the latest release sends neither field, and then nothing is
 * claimed.
 *
 * How to update depends on how Reliant was installed, which no daemon reports
 * yet. So the advice names what is known (a managed machine is updated by
 * Reliant; on macOS Reliant is the desktop app, also when Homebrew's cask
 * installed it) and, where the channel is unknown, every way that applies to
 * the platform. The server's `latest_version` is one every way named here
 * can install (it waits for the platform's desktop update feed), so the
 * advice never sends someone to a Check for Updates that finds nothing.
 *
 * `brew upgrade --cask reliant` is not advised: the cask is an auto-updating
 * app, and its version lags the release (Homebrew's bump is a separate,
 * reviewed step), so it moves nobody to the latest release.
 */

import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";

/** One way to update, as a command to run. */
export interface UpdateCommand {
  /** Which install this is for, in a few words. */
  label: string;
  command: string;
}

export interface UpdateAdvice {
  /** Commands that update an install of this kind; empty when nothing is to be run. */
  commands: UpdateCommand[];
  /** A sentence for what has no command (the desktop app, a managed machine). */
  note?: string;
}

/** A self-installed CLI updates itself (releases from late 2026 on). */
export const RELIANT_UPDATE_COMMAND = "reliant update";
/** Where any platform's latest release is, for an install nothing else owns. */
export const LATEST_RELEASE_URL = "https://github.com/reliant-labs/reliant/releases/latest";

const DESKTOP_NOTE =
  "The desktop app updates itself, also when installed with Homebrew: Reliant → Check for Updates.";

export interface UpdateTarget {
  platform?: string;
  daemonType?: string;
}

/** How a machine of this platform and kind is updated. */
export function updateAdvice(target: UpdateTarget): UpdateAdvice {
  if (target.daemonType === "managed") {
    return { commands: [], note: "Reliant updates this machine for you: restart it to move to the latest release." };
  }
  if (!target.platform || platformOS(target.platform) === "darwin") {
    // A Mac, or a machine not known here (it is not in the list this page read).
    return {
      commands: [{ label: "Command line only, installed from a release", command: RELIANT_UPDATE_COMMAND }],
      note: DESKTOP_NOTE,
    };
  }
  return {
    commands: [{ label: "Installed from a release", command: RELIANT_UPDATE_COMMAND }],
    note: `Or reinstall from ${LATEST_RELEASE_URL}.`,
  };
}

/** "darwin/arm64" → "darwin": a daemon reports its GOOS, a login its GOOS/GOARCH. */
function platformOS(platform: string): string {
  return platform.split("/")[0];
}

/** "1.9.0" → "v1.9.0"; anything that is not a version is left as it is. */
export function displayVersion(version: string): string {
  return /^\d/.test(version) ? `v${version}` : version;
}

export interface MachineUpdateNotice {
  /** The machine's build, as it reported it. */
  current: string;
  /** The latest release. */
  latest: string;
  /** "Outdated: v1.9.0, latest v1.52.2". */
  summary: string;
  advice: UpdateAdvice;
}

export interface UpdateReporting extends UpdateTarget {
  status: DaemonStatus;
  version?: string;
  latestVersion?: string;
  updateAvailable?: boolean;
}

/**
 * The update notice for a machine, or null when there is nothing to say: it
 * is current, not attached (its build is unknown), or the server does not
 * know the latest release.
 */
export function machineUpdateNotice(d: UpdateReporting): MachineUpdateNotice | null {
  if (d.status !== DaemonStatus.ACTIVE || !d.updateAvailable || !d.latestVersion) return null;
  const latest = displayVersion(d.latestVersion);
  const current = d.version ? displayVersion(d.version) : "";
  return {
    current,
    latest,
    summary: current ? `Outdated: ${current}, latest ${latest}` : `Update available: ${latest}`,
    advice: updateAdvice(d),
  };
}
