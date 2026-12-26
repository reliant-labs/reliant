// Copyright (c) 2026 Reliant Labs

/**
 * The machine detail view's History card: what the machine's daemon reported
 * of its CPU, memory and disk over the last hour, day or week, with the
 * stretches in which something was wrong shaded, and those alerts listed
 * (DaemonRegistryService.GetMachineHistory). It is shown for a disconnected
 * machine too: what it did before it went away is what one looks for then.
 *
 * A machine that has reported nothing in the range draws no charts. A daemon
 * that sends no pressure leaves out the disk-wait chart rather than drawing it
 * at zero.
 */

import { lazy, Suspense, useState } from "react";
import { timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";
import { Activity } from "lucide-react";

import type { MachineAlert, MachineAlertWriter, MachineHistoryPoint } from "@/gen/reliant/v1/daemon_registry_pb";
import { MachineAlertKind } from "@/gen/reliant/v1/inbox_pb";
import { DiskWriterKind } from "@/gen/reliant/v1/tools_daemon_pb";
import Link from "@/components/forge-ui/link";
import Tabs from "@/components/forge-ui/tabs";
import type { ChartBand, ChartSeries } from "@/components/Forge/Observability/charts/UPlotChart";
import { useGetMachineHistory } from "@/hooks/daemon-registry-service-hooks_gen";
import { formatBytes } from "@/lib/formatBytes";
import { machineAlertDetail, machineAlertTitle } from "@/lib/machineAlerts";
import { chatPath } from "@/lib/paths";
import { Card, CardContent, CardHeader, CardTitle } from "./ui";

/** The chart library is loaded once there is something to draw. */
const UPlotChart = lazy(() => import("@/components/Forge/Observability/charts/UPlotChart").then((m) => ({ default: m.UPlotChart })));

const CHART_HEIGHT = 140;

const RANGES = [
  { id: "3600", label: "1 hour" },
  { id: "86400", label: "24 hours" },
  { id: "604800", label: "7 days" },
];

type Reading = Exclude<keyof MachineHistoryPoint, "$typeName" | "$unknown" | "at">;

/** The points' times and one value per reading, with a gap where the machine reported nothing. */
export function historySeries(points: MachineHistoryPoint[], stepSeconds: number) {
  const timestamps: number[] = [];
  const rows: (MachineHistoryPoint | null)[] = [];
  for (const point of points) {
    if (!point.at) continue;
    const at = timestampMs(point.at) / 1000;
    const last = timestamps.at(-1);
    if (last !== undefined && at - last > stepSeconds * 2) {
      timestamps.push(last + stepSeconds);
      rows.push(null);
    }
    timestamps.push(at);
    rows.push(point);
  }
  return {
    timestamps,
    values: (reading: Reading) => rows.map((row) => row?.[reading] ?? null),
    has: (reading: Reading) => rows.some((row) => row?.[reading] !== undefined && row !== null),
  };
}

const ms = (at: Timestamp | undefined) => (at ? timestampMs(at) : null);

function bandsOf(alerts: MachineAlert[], kinds: MachineAlertKind[], now: number): ChartBand[] {
  return alerts
    .filter((alert) => kinds.includes(alert.kind))
    .map((alert) => ({
      startSec: (ms(alert.startedAt) ?? now) / 1000,
      endSec: (ms(alert.endedAt) ?? now) / 1000,
      label: machineAlertTitle(alert.kind),
      tone: "warning" as const,
    }));
}

export function MachineHistoryCard({ daemonId }: { daemonId: string }) {
  const [range, setRange] = useState("86400");
  const { data, isError, isPending, dataUpdatedAt } = useGetMachineHistory(
    { daemonId, rangeSeconds: BigInt(range) },
    { refetchInterval: 60_000, placeholderData: (previous) => previous },
  );
  const now = dataUpdatedAt || Date.now();
  const history = historySeries(data?.points ?? [], Number(data?.stepSeconds ?? 60));
  const alerts = data?.alerts ?? [];
  const window = { startSec: now / 1000 - Number(range), endSec: now / 1000 };

  const chart = (title: string, readings: [Reading, string][], unit: "percent" | "ms", kinds: MachineAlertKind[]) => {
    const series: ChartSeries[] = readings.filter(([r]) => history.has(r)).map(([r, label]) => ({ label, values: history.values(r) }));
    if (series.length === 0) return null;
    return (
      <section key={title} aria-label={title} className="min-w-0">
        <h4 className="mb-1 text-ui font-medium text-muted-foreground">{title}</h4>
        <Suspense fallback={<div style={{ height: CHART_HEIGHT }} />}>
          <UPlotChart
            timestamps={history.timestamps}
            series={series}
            unit={unit}
            height={CHART_HEIGHT}
            label={`${title} of this machine`}
            bands={bandsOf(alerts, kinds, now)}
            window={window}
            syncKey={`machine-${daemonId}`}
            annotationSummary={false}
          />
        </Suspense>
      </section>
    );
  };

  return (
    <Card className="mt-6" data-testid="machine-history-card">
      <CardHeader className="flex-row flex-wrap items-center justify-between gap-3">
        <CardTitle className="inline-flex items-center gap-2">
          <Activity className="h-4 w-4 text-muted-foreground" aria-hidden="true" /> History
        </CardTitle>
        <Tabs tabs={RANGES} activeTab={range} onChange={setRange} variant="boxed" ariaLabel="Time range" />
      </CardHeader>
      <CardContent>
        {alerts.length > 0 && (
          <ul aria-label="Alerts" className="mb-4 divide-y divide-border-subtle">
            {alerts.map((alert) => (
              <AlertRow key={alert.id} alert={alert} />
            ))}
          </ul>
        )}
        {history.timestamps.length > 0 ? (
          <div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
            {chart("CPU and memory in use", [["cpuBusyRatio", "CPU"], ["memoryUsedRatio", "Memory"]], "percent", [])}
            {chart("Disk space in use", [["diskUsedRatio", "Fullest volume"]], "percent", [MachineAlertKind.DISK_FULL])}
            {chart(
              "Time spent waiting for the disk",
              [["ioPressure", "Some work waits"], ["ioFullPressure", "All work waits"]],
              "percent",
              [MachineAlertKind.DISK_SATURATED],
            )}
            {chart("Time per disk request", [["diskRequestMs", "Request time"]], "ms", [MachineAlertKind.DISK_SATURATED])}
          </div>
        ) : (
          <p className="text-ui text-muted-foreground">
            {isPending
              ? "Loading…"
              : isError
                ? "The history could not be read. It is tried again in a minute."
                : "This machine reported nothing in this time."}
          </p>
        )}
      </CardContent>
    </Card>
  );
}

function AlertRow({ alert }: { alert: MachineAlert }) {
  const started = ms(alert.startedAt) ?? 0;
  const ended = ms(alert.endedAt);
  const detail = machineAlertDetail(alert, started, ended);
  return (
    <li className="flex flex-wrap items-baseline gap-x-3 gap-y-1 py-2 text-ui">
      <span className={ended === null ? "font-medium text-warning-ink" : "font-medium text-foreground"}>
        {machineAlertTitle(alert.kind)}
      </span>
      {detail && <span className="text-muted-foreground">{detail}</span>}
      <time dateTime={new Date(started).toISOString()} className="ml-auto text-xs tabular-nums text-muted-foreground">
        {new Date(started).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" })}
      </time>
      {alert.writers.length > 0 && (
        <div className="w-full text-muted-foreground">
          <p>Wrote most to the disk, from five minutes before:</p>
          <ul aria-label="What wrote most to the disk" className="mt-1 space-y-0.5">
            {alert.writers.map((writer, i) => (
              <li key={i} className="flex gap-3">
                <span className="w-16 shrink-0 text-right tabular-nums text-foreground">{formatBytes(writer.bytes)}</span>
                <span className="min-w-0 break-words">
                  <Writer writer={writer} />
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}
    </li>
  );
}

function Writer({ writer }: { writer: MachineAlertWriter }) {
  switch (writer.kind) {
    case DiskWriterKind.CHAT:
      if (!writer.chatId) return <>Commands of a deleted chat</>;
      return (
        <>
          Commands of{" "}
          <Link href={chatPath(writer.chatId)} className="text-foreground underline underline-offset-2">
            {writer.chatTitle || "an untitled chat"}
          </Link>
        </>
      );
    case DiskWriterKind.CONTAINER:
      return <>Container {writer.name}</>;
    case DiskWriterKind.SERVICE:
      return <>Service {writer.name}</>;
    case DiskWriterKind.RELIANT:
      return <>Reliant itself, and commands that ended within a minute</>;
    default:
      return <>Something else</>;
  }
}
