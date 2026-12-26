// Copyright (c) 2026 Reliant Labs
import type { CommandUsage } from "@/gen/reliant/v1/run_pb";
import { formatBytes } from "@/lib/formatBytes";
import { formatDuration } from "./runSections";

/** "0.4s", then "12s", "3m 5s": a command's CPU time is often under a second. */
function cpuTime(ms: number): string {
  return ms < 10_000 ? `${(ms / 1000).toFixed(1)}s` : formatDuration(ms);
}

/** The figures that are known, in one line; empty when none is. */
export function commandUsageText(usage: CommandUsage | undefined): string {
  if (!usage) return "";
  return [
    usage.cpuMs !== undefined && `${cpuTime(Number(usage.cpuMs))} CPU`,
    usage.peakMemoryBytes !== undefined && `${formatBytes(usage.peakMemoryBytes)} peak memory`,
    usage.writtenBytes !== undefined && `${formatBytes(usage.writtenBytes)} written`,
  ].filter(Boolean).join(" · ");
}

/** What the run's commands used together, with what the figures leave out. */
export function RunCommandUsage({ usage }: { usage: CommandUsage | undefined }) {
  const text = commandUsageText(usage);
  if (!text) return null;
  return (
    <div className="mb-2 text-sm" data-testid="run-command-usage">
      <p className="text-foreground">Commands used {text}</p>
      <details className="text-xs text-muted-foreground">
        <summary className="cursor-pointer">What these figures cover</summary>
        <ul className="mt-1 list-disc space-y-0.5 pl-4">
          <li>Written: bytes written to files, also to files deleted before they reached the disk, so the disk may have written less. Processes that kept running after their command ended, and containers, are not counted.</li>
          <li>Peak memory: the most one command held at once, including files it had cached.</li>
          <li>Background commands count in this total once they end, not under a step.</li>
        </ul>
      </details>
    </div>
  );
}
