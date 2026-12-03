// Copyright (c) 2026 Reliant Labs

/**
 * "This machine runs an old Reliant, and here is how to update it": on a
 * machine's page, and wherever a failure is explained by the machine being
 * too old (DaemonCommandFailure). What is outdated is the server's call
 * (lib/machineUpdate.ts); this only presents it.
 */

import { ArrowUpCircle } from "lucide-react";

import { CommandLine } from "@/components/ForgeShell/RunFromTerminal";
import { machineUpdateNotice, type UpdateAdvice, type UpdateReporting } from "@/lib/machineUpdate";

/** The ways to update, each with a copyable command, then what has none. */
export function UpdateAdviceList({ advice }: { advice: UpdateAdvice }) {
  return (
    <div className="space-y-2" data-testid="update-advice">
      {advice.commands.map((entry) => (
        <div key={entry.command} className="space-y-1">
          <span className="text-meta text-muted-foreground">{entry.label}</span>
          <CommandLine command={entry.command} />
        </div>
      ))}
      {advice.note && <p className="text-meta text-muted-foreground">{advice.note}</p>}
    </div>
  );
}

export function MachineUpdateNotice({ daemon }: { daemon: UpdateReporting }) {
  const notice = machineUpdateNotice(daemon);
  if (!notice) return null;
  return (
    <section
      data-testid="machine-update-notice"
      aria-label="Update available"
      className="mb-4 flex items-start gap-3 rounded-xl border border-border bg-card px-4 py-3"
    >
      <ArrowUpCircle className="mt-0.5 size-4 shrink-0 text-warning-ink" aria-hidden="true" />
      <div className="min-w-0 flex-1 space-y-2">
        <p className="text-ui font-medium text-foreground">{notice.summary}</p>
        <p className="text-ui text-muted-foreground">
          This machine runs an older Reliant than the latest release, so it misses fixes and may not open
          projects that need a newer forge.{notice.advice.commands.length > 0 ? " Update it:" : ""}
        </p>
        <UpdateAdviceList advice={notice.advice} />
      </div>
    </section>
  );
}
