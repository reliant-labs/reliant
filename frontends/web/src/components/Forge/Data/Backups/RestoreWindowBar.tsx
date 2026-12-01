// Copyright (c) 2026 Reliant Labs

/**
 * The restorable window as a bar: from the earliest moment a restore reaches
 * to now (or, while archiving is broken, to the last completed backup), with
 * a neutral tick for each base backup inside it. The fill is a data token
 * (--chart-1): blue stays on actions. Geometry is runtime, so it is inline
 * style; everything else is classes.
 *
 * The ticks' hover detail repeats the backup table below, which is the
 * accessible record, so the bar is one image with a sentence for a label
 * and the ticks take no focus.
 */

import Tooltip from "@/components/forge-ui/tooltip";
import { formatAbsoluteTime } from "@/lib/relativeTime";

import { formatBytes } from "../../Observability/format";
import { BACKUP_KIND_LABEL, windowTicks, type BackupsView, type RestoreWindow } from "./backupsModel";

function windowLabel(span: RestoreWindow): string {
  const end = span.latestIsNow ? "now" : `the last backup, ${formatAbsoluteTime(span.latest)}`;
  return `You can restore to any moment from ${formatAbsoluteTime(span.earliest)} to ${end}.`;
}

export function RestoreWindowBar({ view, now = Date.now() }: { view: BackupsView; now?: number }) {
  const span = view.window;
  if (!span) return null;
  const ticks = windowTicks(view);
  // While archiving is broken the bar still runs to now, filled only up to the
  // last backup: the empty tail is the time that cannot be recovered.
  const start = Date.parse(span.earliest);
  const fill = span.latestIsNow ? 1 : Math.min(1, Math.max(0, (Date.parse(span.latest) - start) / Math.max(1, now - start)));
  return (
    <div className="space-y-1.5" data-testid="restore-window">
      <div role="img" aria-label={windowLabel(span)} className="relative h-3 rounded-full bg-surface-sunken">
        <div className="absolute inset-y-0 left-0 rounded-full" style={{ width: `${fill * 100}%`, backgroundColor: "hsl(var(--chart-1) / 0.35)" }} />
        {ticks.map(({ row, position }) => (
          <Tooltip key={row.at} content={`${BACKUP_KIND_LABEL[row.kind]} backup · ${formatAbsoluteTime(row.at)}${row.sizeBytes !== null ? ` · ${formatBytes(row.sizeBytes)}` : ""}`}>
            {(trigger) => (
              // An 8px hover target around a 1px tick, centred on the backup's moment.
              <span ref={trigger.ref} className="absolute inset-y-0 flex w-2 -translate-x-1/2 justify-center" style={{ left: `${position * fill * 100}%` }} data-testid="restore-window-tick">
                <span className="block h-full w-px bg-ink-muted" />
              </span>
            )}
          </Tooltip>
        ))}
      </div>
      <div className="flex justify-between gap-4 text-meta text-ink-muted">
        <span>{formatAbsoluteTime(span.earliest)}</span>
        <span>Now</span>
      </div>
      {!span.latestIsNow && (
        <p className="text-meta text-danger-ink" data-testid="restore-window-gap">
          Nothing written after the last backup, {formatAbsoluteTime(span.latest)}, can be recovered until archiving works again.
        </p>
      )}
    </div>
  );
}
