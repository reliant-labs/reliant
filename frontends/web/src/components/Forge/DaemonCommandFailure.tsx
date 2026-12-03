// Copyright (c) 2026 Reliant Labs

/**
 * What a forge screen says when the machine ANSWERED and forge failed on it
 * (lib/daemonFailure.ts): the machine's own reason, collapsed under Details,
 * instead of "your daemon isn't answering", which sent people to check a
 * connection that was fine.
 *
 * When the reason is that the machine's Reliant is too old for the project's
 * forge pin, it says so first, with the command that updates it.
 */

import { AlertTriangle, ArrowUpCircle } from "lucide-react";

import { UpdateAdviceList } from "@/components/Machines/MachineUpdateNotice";
import { useDaemonStatus } from "@/hooks/useDaemonStatus";
import type { DaemonCommandFailure } from "@/lib/daemonFailure";
import { displayVersion, machineUpdateNotice, updateAdvice } from "@/lib/machineUpdate";

/** The copy, kept as constants so tests and the page cannot drift. */
export const MACHINE_FORGE_TOO_OLD_TITLE = "Your Reliant CLI is too old for this project: update it";
export const FORGE_FAILED_TITLE = "forge failed on your machine";

export function DaemonCommandFailurePanel({ failure, what }: { failure: DaemonCommandFailure; what?: string }) {
  return failure.kind === "machine-forge-too-old" ? (
    <MachineForgeTooOld failure={failure} />
  ) : (
    <Shell icon="failed" title={FORGE_FAILED_TITLE} testId="daemon-command-failed">
      <p className="text-xs text-ink-muted">
        Your machine answered, but forge could not finish{what ? ` reading ${what}` : ""}. Its reason is below; the
        same command will fail the same way until it is fixed.
      </p>
      <Details detail={failure.detail} />
    </Shell>
  );
}

function MachineForgeTooOld({ failure }: { failure: Extract<DaemonCommandFailure, { kind: "machine-forge-too-old" }> }) {
  const { daemons } = useDaemonStatus();
  const machine = failure.daemonId ? daemons.find((d) => d.daemonId === failure.daemonId) : undefined;
  const notice = machine ? machineUpdateNotice(machine) : null;
  const advice = notice?.advice ?? updateAdvice(machine ?? {});
  return (
    <Shell icon="update" title={MACHINE_FORGE_TOO_OLD_TITLE} testId="machine-forge-too-old">
      <p className="text-xs text-ink-muted">
        {failure.machineForge && failure.projectForge ? (
          <>
            The forge on your machine is <span className="font-mono text-ink">{displayVersion(failure.machineForge)}</span>
            , and this project&apos;s forge.yaml wants{" "}
            <span className="font-mono text-ink">{displayVersion(failure.projectForge)}</span>, which your machine could
            not fetch.
          </>
        ) : (
          <>The forge on your machine is older than the one this project&apos;s forge.yaml pins.</>
        )}{" "}
        Updating Reliant brings a newer forge.
        {notice ? ` ${notice.summary}.` : ""}
      </p>
      <UpdateAdviceList advice={advice} />
      <Details detail={failure.detail} />
    </Shell>
  );
}

function Shell({
  icon,
  title,
  testId,
  children,
}: {
  icon: "update" | "failed";
  title: string;
  testId: string;
  children: React.ReactNode;
}) {
  const Icon = icon === "update" ? ArrowUpCircle : AlertTriangle;
  return (
    <div
      role="status"
      data-testid={testId}
      className="flex items-start gap-3 rounded-lg border border-border bg-surface-sunken px-4 py-4"
    >
      <Icon className="mt-0.5 h-4 w-4 shrink-0 text-warning-ink" aria-hidden="true" />
      <div className="min-w-0 flex-1 space-y-2">
        <p className="text-sm text-ink">{title}</p>
        {children}
      </div>
    </div>
  );
}

function Details({ detail }: { detail: string }) {
  if (!detail) return null;
  return (
    <details className="text-xs text-ink-muted" data-testid="daemon-failure-details">
      <summary className="cursor-pointer select-none">Details</summary>
      <pre className="mt-1 max-h-64 overflow-auto whitespace-pre-wrap break-words rounded-md border border-border bg-surface px-3 py-2 font-mono text-xs text-ink-muted">
        {detail}
      </pre>
    </details>
  );
}
