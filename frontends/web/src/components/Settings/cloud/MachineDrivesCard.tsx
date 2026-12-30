// Copyright (c) 2026 Reliant Labs

/**
 * The machine detail view's Drives card: each drive's wear and health as the
 * machine's daemon read it, once a day (DaemonRegistryService.GetMachineDrives).
 * A figure the drive does not report is "Not reported", never zero.
 *
 * Reading a drive usually needs root, which Reliant never uses unasked. A
 * machine whose drives cannot be read without it offers its owner a switch,
 * off until they turn it on, and shows the one command it allows. A machine
 * that has reported no drives (a cloud machine, or an older Reliant) shows no
 * card.
 */

import { timestampDate, timestampFromMs } from "@bufbuild/protobuf/wkt";
import { HardDrive } from "lucide-react";
import { toast } from "sonner";

import { DriveReadStatus, type DriveHealth } from "@/gen/reliant/v1/tools_daemon_pb";
import ProgressBar from "@/components/forge-ui/progress_bar";
import ToggleSwitch from "@/components/forge-ui/toggle_switch";
import { useGetMachineDrives, useSetMachineDriveSudo } from "@/hooks/daemon-registry-service-hooks_gen";
import { driveUnreadable, driveVerdict } from "@/lib/driveHealth";
import { formatBytes } from "@/lib/formatBytes";
import { Badge, Card, CardContent, CardHeader, CardTitle } from "./ui";

/** The whole of what the switch allows (internal/machinehealth/drives.go). */
const COMMAND = "sudo -n smartctl --json --info --health --attributes /dev/<drive>";

const day = (ms: bigint) => timestampDate(timestampFromMs(Number(ms))).toLocaleDateString(undefined, { dateStyle: "medium" });

export function MachineDrivesCard({ daemonId }: { daemonId: string }) {
  const { data } = useGetMachineDrives({ daemonId }, { refetchInterval: 60_000 });
  const save = useSetMachineDriveSudo({
    onError: (error) => toast.error("The setting was not saved", { description: error.message }),
  });
  const report = data?.report;
  if (!data || !report || report.drives.length === 0) return null;

  const allowed = save.isPending ? save.variables?.allowed === true : data.sudoAllowed;
  const needsRoot = report.drives.some((d) => d.status === DriveReadStatus.NEEDS_ROOT || d.status === DriveReadStatus.SUDO_REFUSED);

  return (
    <Card className="mt-6" data-testid="machine-drives-card">
      <CardHeader className="flex-row flex-wrap items-center justify-between gap-3">
        <CardTitle className="inline-flex items-center gap-2">
          <HardDrive className="h-4 w-4 text-muted-foreground" aria-hidden="true" /> Drives
        </CardTitle>
        <p className="text-xs text-muted-foreground">
          Read once a day, last on {day(report.readAtMs)}
          {report.lastTrimAtMs > 0n && ` · last trim ${day(report.lastTrimAtMs)}`}
        </p>
      </CardHeader>
      <CardContent>
        <ul className="flex flex-col divide-y divide-border">
          {report.drives.map((drive) => (
            <DriveRow key={drive.name} drive={drive} />
          ))}
        </ul>
        {(needsRoot || data.sudoAllowed || save.isPending) && (
          <div className="mt-4 border-t border-border pt-4">
            <ToggleSwitch
              className="forge-ui"
              checked={allowed}
              disabled={save.isPending}
              onChange={(next) => save.mutate({ daemonId, allowed: next })}
              label="Read drive health with sudo"
              description="Off, Reliant never uses root on this machine. On, it runs one command as root, which only reads, for each drive: once a day, and when Reliant starts there. It works where sudo needs no password for it."
            />
            <p className="mt-2 break-all font-mono text-xs text-muted-foreground">{COMMAND}</p>
            {allowed !== report.sudoAllowed && !save.isPending && (
              <p role="status" className="mt-2 text-ui text-muted-foreground">
                The machine picks this up within about two minutes while it is connected.
              </p>
            )}
          </div>
        )}
      </CardContent>
    </Card>
  );
}

function DriveRow({ drive }: { drive: DriveHealth }) {
  const readable = drive.status === DriveReadStatus.OK;
  const verdict = driveVerdict(drive);
  const used = drive.percentageUsed;
  const figures: [string, string | undefined][] = [
    ["Spare left", drive.availableSpare === undefined ? undefined : `${drive.availableSpare}%${drive.availableSpareThreshold === undefined ? "" : ` (critical at ${drive.availableSpareThreshold}%)`}`],
    ["Media errors", drive.mediaErrors?.toLocaleString()],
    ["Critical warning", drive.criticalWarning === undefined ? undefined : drive.criticalWarning === 0 ? "None" : `0x${drive.criticalWarning.toString(16).padStart(2, "0")}`],
    ["Written", drive.bytesWritten === undefined ? undefined : formatBytes(drive.bytesWritten)],
  ];
  return (
    <li className="flex flex-col gap-2 py-3 first:pt-0 last:pb-0" aria-label={drive.name}>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <span className="font-mono text-sm text-foreground">{drive.name}</span>
        {drive.model && <span className="min-w-0 truncate text-ui text-muted-foreground">{drive.model}</span>}
        <span className="ml-auto">
          {readable ? <Badge label={verdict.label} variant={verdict.variant} /> : <span className="text-ui text-muted-foreground">{driveUnreadable(drive.status)}</span>}
        </span>
      </div>
      {readable && (
        <>
          <div className="flex items-center gap-3">
            <span className="shrink-0 text-ui tabular-nums text-muted-foreground">
              {used === undefined ? "Rated life used: not reported" : `${used}% of rated life used`}
            </span>
            {used !== undefined && (
              <ProgressBar value={Math.min(used, 100)} size="sm" variant={used >= 90 ? "warning" : "default"} ariaLabel={`${drive.name} rated life used`} className="forge-ui flex-1" />
            )}
          </div>
          <dl className="grid grid-cols-2 gap-x-6 gap-y-2 sm:grid-cols-4">
            {figures.map(([label, value]) => (
              <div key={label}>
                <dt className="text-xs text-muted-foreground">{label}</dt>
                <dd className="text-ui tabular-nums text-foreground">{value ?? "Not reported"}</dd>
              </div>
            ))}
          </dl>
        </>
      )}
    </li>
  );
}
