// Copyright (c) 2026 Reliant Labs

/**
 * DEV-ONLY proving harness for machine alerts. NOT a product surface.
 *
 * The real Inbox rows (InboxItem) and the machine page's real History card,
 * and Drives card, over the shop fixture pack plus an overlay: a build server
 * whose disk stood still twice in one evening, whose cache volume is nearly
 * full and one of whose two drives is worn, one that stopped reporting, and
 * one whose drives cannot be read without root. Mock data only.
 *
 *   /machine-monitor-preview              light
 *   …?dark=1&scheme=pure-black            dark
 */

import { useEffect, useMemo } from "react";
import { useSearch } from "@tanstack/react-router";
import { create } from "@bufbuild/protobuf";
import { timestampDate, timestampFromMs } from "@bufbuild/protobuf/wkt";

import { DaemonRegistryService, GetMachineDrivesResponseSchema, GetMachineHistoryResponseSchema } from "@/gen/reliant/v1/daemon_registry_pb";
import { DiskWriterKind, DriveReadStatus } from "@/gen/reliant/v1/tools_daemon_pb";
import { InboxCategory, InboxItemKind, InboxItemSchema, MachineAlertKind, type InboxItem as InboxItemData } from "@/gen/reliant/v1/inbox_pb";
import { MachineDrivesCard } from "@/components/Settings/cloud/MachineDrivesCard";
import { MachineHistoryCard } from "@/components/Settings/cloud/MachineHistoryCard";
import { answering } from "@/fixtures/overlay";
import { FixturePreview } from "@/fixtures/preview";
import { SHOP_SERVE, shopPack } from "@/fixtures/shop";
import { machineHistory } from "@/fixtures/shop/machineHistory";

import { InboxItem } from "../InboxItem";

const SHOP = shopPack();
const MINUTE = 60_000;
const HOUR = 60 * MINUTE;

/** The two times the build server's disk held everything up: how long ago, and how badly. */
const STALLS = [
  { ago: 8 * HOUR, peak: 0.28 },
  { ago: 11 * HOUR, peak: 0.25 },
];
const STALL_MS = 7 * MINUTE;
const FULL_AGO = 3 * HOUR;
const WRITERS = [
  { kind: DiskWriterKind.CHAT, chatId: "c-1", chatTitle: "Rebuild the search index", bytes: 61_300_000_000n },
  { kind: DiskWriterKind.CONTAINER, name: "checkout-postgres", bytes: 18_400_000_000n },
  { kind: DiskWriterKind.RELIANT, bytes: 7_900_000_000n },
  { kind: DiskWriterKind.SERVICE, name: "docker", bytes: 2_100_000_000n },
];
const CACHES = "build caches & docker";

/** build-1's two drives, read with sudo; any other machine's, which its owner has not allowed. */
function drives(daemonId: string, now: number) {
  const readAtMs = BigInt(now - 5 * HOUR);
  if (daemonId !== "d-1") {
    const locked = ["nvme0n1", "nvme1n1"].map((name) => ({ name, status: DriveReadStatus.NEEDS_ROOT }));
    return create(GetMachineDrivesResponseSchema, { report: { drives: locked, readAtMs } });
  }
  const drive = (name: string, percentageUsed: number, petabytes: number) => ({
    name,
    model: "EXAMPLE NVMe 960GB",
    status: DriveReadStatus.OK,
    percentageUsed,
    availableSpare: 100,
    availableSpareThreshold: 10,
    mediaErrors: 0n,
    criticalWarning: 0,
    failing: false,
    bytesWritten: BigInt(petabytes * 1e15),
  });
  return create(GetMachineDrivesResponseSchema, {
    sudoAllowed: true,
    report: { drives: [drive("nvme0n1", 18, 1.02), drive("nvme1n1", 80, 4.49)], readAtMs, sudoAllowed: true, lastTrimAtMs: BigInt(now - 124 * HOUR) },
  });
}

function overlay(now: number) {
  const { getMachineDrives, getMachineHistory } = DaemonRegistryService.method;
  return answering("machine-monitor", [getMachineDrives, getMachineHistory], (method, request) => {
    if (method === getMachineDrives) return drives((request as { daemonId: string }).daemonId, now);
    const range = Number((request as { rangeSeconds: bigint }).rangeSeconds) || 86_400;
    const history = machineHistory(range, true, now);
    const stepMs = Number(history.stepSeconds) * 1000;
    const stalls = STALLS.filter((stall) => stall.ago < range * 1000);
    for (const point of history.points) {
      const at = timestampDate(point.at!).getTime();
      point.diskUsedRatio = 0.93 - Math.max(0, now - at) / (400 * HOUR);
      const stall = stalls.find((s) => at + stepMs > now - s.ago && at < now - s.ago + STALL_MS);
      if (!stall) continue;
      Object.assign(point, { ioFullPressure: stall.peak, ioPressure: stall.peak * 2.4, diskBusyRatio: 1, diskRequestMs: stall.peak * 900 });
    }
    return create(GetMachineHistoryResponseSchema, {
      stepSeconds: history.stepSeconds,
      points: history.points,
      alerts: [
        { id: "full", kind: MachineAlertKind.DISK_FULL, value: 0.93, peak: 0.93, volume: CACHES, startedAt: timestampFromMs(now - FULL_AGO) },
        ...stalls.map((stall) => ({
          id: `stall-${stall.ago}`,
          kind: MachineAlertKind.DISK_SATURATED,
          value: 0.06,
          peak: stall.peak,
          startedAt: timestampFromMs(now - stall.ago),
          endedAt: timestampFromMs(now - stall.ago + STALL_MS),
          writers: WRITERS,
        })),
      ],
    });
  });
}

function items(now: number): InboxItemData[] {
  const iso = (ms: number) => new Date(ms).toISOString();
  const alert = (id: string, since: number, value: Record<string, unknown>) =>
    create(InboxItemSchema, {
      kind: InboxItemKind.MACHINE_ALERT,
      category: InboxCategory.ALERT,
      itemId: `machine_alert:${id}`,
      waitingSince: iso(since),
      payload: { case: "machineAlert", value },
    });
  return [
    alert("gone", now - 6 * MINUTE, { daemonId: "d-2", daemonName: "build-2", kind: MachineAlertKind.DISCONNECTED }),
    alert("full", now - FULL_AGO, { daemonId: "d-1", daemonName: "build-1", kind: MachineAlertKind.DISK_FULL, value: 0.93, peak: 0.93, volume: CACHES }),
    alert("busy", now - STALLS[0]!.ago, {
      daemonId: "d-1",
      daemonName: "build-1",
      kind: MachineAlertKind.DISK_SATURATED,
      value: 0.06,
      peak: STALLS[0]!.peak,
      endedAt: iso(now - STALLS[0]!.ago + STALL_MS),
    }),
  ];
}

type PreviewSearch = { dark?: string; scheme?: string };

export default function MachineMonitorPreview() {
  const search = useSearch({ strict: false }) as PreviewSearch;
  const dark = !!search.dark && search.dark !== "0";
  const scheme = search.scheme ?? "reliant";
  // One clock read per mount: the fixtures are relative to it.
  const now = useMemo(() => Date.now(), []);
  const fixtures = useMemo(() => overlay(now), [now]);
  const rows = useMemo(() => items(now), [now]);

  useEffect(() => {
    document.documentElement.classList.toggle("dark", dark);
    document.documentElement.setAttribute("data-color-scheme", scheme);
  }, [dark, scheme]);

  return (
    <FixturePreview pack={SHOP} overlay={fixtures} serve={SHOP_SERVE}>
      <div className="min-h-screen bg-background p-6 text-foreground">
        <div className="mx-auto max-w-5xl">
          <h1 className="mb-3 text-title">Inbox</h1>
          <h2 className="mb-2 text-section">Machine problems</h2>
          <ul className="divide-y divide-border-subtle" data-testid="machine-monitor-preview">
            {rows.map((item) => (
              <InboxItem key={item.itemId} item={item} showProject={false} onDismiss={() => {}} />
            ))}
          </ul>
          <h1 className="mb-3 mt-10 text-title">build-1</h1>
          <MachineHistoryCard daemonId="d-1" />
          <MachineDrivesCard daemonId="d-1" />
          <h1 className="mb-3 mt-10 text-title">build-2</h1>
          <MachineDrivesCard daemonId="d-2" />
        </div>
      </div>
    </FixturePreview>
  );
}
