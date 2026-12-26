// Copyright (c) 2026 Reliant Labs

/** A machine alert's Inbox row: which machine, what is wrong, how bad, and a way to the machine. */

import { create } from "@bufbuild/protobuf";
import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { InboxCategory, InboxItemKind, InboxItemSchema, MachineAlertKind } from "@/gen/reliant/v1/inbox_pb";
import { lasted, machineAlertDetail, machineAlertTitle } from "@/lib/machineAlerts";
import { machineSettingsPath } from "@/lib/paths";

import { InboxItem } from "../InboxItem";
import { renderInboxAt } from "./inboxTestUtils";

const START = Date.UTC(2026, 11, 26, 3, 0);
const MINUTE = 60_000;

function alertItem(value: Record<string, unknown>) {
  return create(InboxItemSchema, {
    kind: InboxItemKind.MACHINE_ALERT,
    category: InboxCategory.ALERT,
    itemId: "machine_alert:a-1",
    waitingSince: new Date(START).toISOString(),
    payload: { case: "machineAlert", value: { daemonId: "d-1", daemonName: "cicd", ...value } },
  });
}

describe("a machine alert's row", () => {
  it("names the machine, says what was wrong and for how long, and opens the machine", async () => {
    const item = alertItem({
      kind: MachineAlertKind.DISK_SATURATED,
      value: 0.06,
      peak: 0.28,
      endedAt: new Date(START + 7 * MINUTE).toISOString(),
    });
    renderInboxAt(<ul><InboxItem item={item} showProject={false} onDismiss={() => {}} /></ul>);
    const row = await screen.findByTestId("inbox-item-machine_alert:a-1");
    expect(row).toHaveTextContent("cicd");
    expect(row).toHaveTextContent("Disk overloaded · everything waited for the disk 28% of the time at worst · over after 7 min");
    expect(within(row).getByRole("link", { name: "Open machine" })).toHaveAttribute("href", machineSettingsPath("d-1"));
  });

  it("says only that a machine is disconnected while it is", async () => {
    renderInboxAt(<ul><InboxItem item={alertItem({ kind: MachineAlertKind.DISCONNECTED })} showProject={false} onDismiss={() => {}} /></ul>);
    const row = await screen.findByTestId("inbox-item-machine_alert:a-1");
    expect(row).toHaveTextContent("Machine disconnected");
    expect(row).not.toHaveTextContent("over after");
  });
});

describe("the alert's words", () => {
  const full = { kind: MachineAlertKind.DISK_FULL, value: 0.93, peak: 0.96, volume: "build caches & docker" };

  it("gives a full disk's newest reading while it lasts, its worst once over", () => {
    expect(machineAlertDetail(full, START, null)).toBe("93% used (build caches & docker)");
    expect(machineAlertDetail(full, START, START + 90 * MINUTE)).toBe("96% used (build caches & docker) · over after 1 h 30 min");
    expect(machineAlertDetail({ ...full, volume: "" }, START, null)).toBe("93% used");
  });

  it.each([
    [MachineAlertKind.DRIVE_ERRORS, 1, "Drive errors", "nvme1n1: 1 read or write error"],
    [MachineAlertKind.DRIVE_ERRORS, 12, "Drive errors", "nvme1n1: 12 read or write errors"],
    [MachineAlertKind.DRIVE_FAULT, 0, "Drive failing", "nvme1n1 reports that it is failing"],
    [MachineAlertKind.DRIVE_SPARE_LOW, 0.55, "Drive low on spare", "nvme1n1: 45% of its spare left"],
    [MachineAlertKind.DRIVE_WORN, 0.9, "Drive nearly worn out", "nvme1n1: 90% of its rated life used"],
    [MachineAlertKind.DRIVE_WORN_OUT, 1.04, "Drive worn out", "nvme1n1: 104% of its rated life used"],
  ])("names the drive (kind %i at %d)", (kind, value, title, detail) => {
    expect(machineAlertTitle(kind)).toBe(title);
    expect(machineAlertDetail({ kind, value, peak: value, volume: "nvme1n1" }, START, null)).toBe(detail);
  });

  it("has a title for a kind this build does not know", () => {
    expect(machineAlertTitle(99 as MachineAlertKind)).toBe("Machine problem");
  });

  it.each([
    [10_000, "1 min"],
    [59 * MINUTE, "59 min"],
    [120 * MINUTE, "2 h"],
    [47 * 60 * MINUTE, "47 h"],
    [72 * 60 * MINUTE, "3 days"],
  ])("%d ms is %s", (length, words) => {
    expect(lasted(START, START + length)).toBe(words);
  });
});
