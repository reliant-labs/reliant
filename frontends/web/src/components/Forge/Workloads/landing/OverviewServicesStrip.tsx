// Copyright (c) 2026 Reliant Labs

/**
 * The Overview's SERVICES strip (U6e, owner: "one live view: Services"): one
 * compact chip per thing the app runs — its status, ready of desired, and
 * its requests per second — each opening its page under Services (the
 * database's opens Data). The full live view (CPU, memory, instances, charts)
 * is the Services page's; this is the glance that leads there.
 *
 * Read from useAppLiveState, the hook the Services page reads, so the two
 * never disagree.
 */

import { ArrowRight } from "lucide-react";

import Link from "@/components/forge-ui/link";
import Status from "@/components/forge-ui/status";
import { cn } from "@/lib/utils";
import type { RangePreset } from "@/services/controlPlane/observability/window";

import type { LiveStateRow } from "../../LiveState/liveStateModel";
import { useAppLiveState } from "../../LiveState/useAppLiveState";
import { formatRate } from "../../Observability/format";
import { runOfRow, runsToCompletion } from "../../Services/servicesModel";
import { jobFailurePhrase } from "../plainHealth";
import { RunWhen } from "../workloadParts";

export interface ServicesStripLinks {
  services: string;
  service: (name: string, env: string) => string;
  /** The database's home (Data), scoped to its environment. Absent: the database opens under Services like the rest. */
  data?: (env: string) => string;
}

export function OverviewServicesStrip({ app, env, range, links }: { app: string; env: string; range: RangePreset; links: ServicesStripLinks }) {
  const live = useAppLiveState(app, env, range);
  const loading = live.envsLoading || (live.listed.isLoading && !live.listed.data);
  const showEnv = live.scopedEnv === null;
  const rows = live.rows;
  return (
    <section className="min-w-0 space-y-3" data-testid="overview-services-strip">
      <div className="flex min-h-7 items-center justify-between gap-3">
        <h2 className="min-w-0 text-section text-ink">
          Services
          {!loading && (
            <span className="ml-2 text-meta font-normal text-ink-muted">
              {rows.length}
              {live.attention > 0 ? ` · ${live.attention} need${live.attention === 1 ? "s" : ""} attention` : ""}
            </span>
          )}
        </h2>
        <Link href={links.services} className="no-color -mr-2 inline-flex h-7 items-center gap-1 rounded-md px-2 text-meta text-ink-muted hover:bg-ink/5 hover:text-ink">
          All services
          <ArrowRight className="h-3 w-3" aria-hidden="true" />
        </Link>
      </div>
      {loading ? (
        <div className="h-12 animate-pulse rounded-lg bg-ink/5 motion-reduce:animate-none" aria-label="Loading services" />
      ) : rows.length === 0 ? (
        <p className="text-ui text-ink-muted">Nothing has reported yet. Services appear once Reliant sees their pods.</p>
      ) : (
        <ServiceChips
          rows={rows}
          showEnv={showEnv}
          hrefOf={(row) => (row.type === "database" && links.data ? links.data(row.envName) : links.service(row.name, row.envName))}
        />
      )}
    </section>
  );
}

const TONE_FIRST: Record<string, number> = { danger: 0, warning: 1 };

/**
 * The strip's chips (console revamp U6): a grid of borderless cells, each its
 * status dot, its name and its figures, the troubled ones first. Status is
 * the dot alone (a crash-looping service leads with a red one), never a
 * coloured border; a border on every chip was a box per item.
 */
export function ServiceChips({ rows, showEnv, hrefOf }: { rows: readonly LiveStateRow[]; showEnv: boolean; hrefOf: (row: LiveStateRow) => string }) {
  const ordered = [...rows].sort((a, b) => (TONE_FIRST[a.tone] ?? 2) - (TONE_FIRST[b.tone] ?? 2));
  return (
    <ul className="-mx-2 grid grid-cols-[repeat(auto-fill,minmax(14rem,1fr))] gap-x-4" data-testid="overview-strip-chips">
      {ordered.map((row) => {
        const health = row.type === "workload" ? row.health : undefined;
        // A Job or CronJob shows when it last ran, never ready of desired: it has no replica claim.
        const job = runsToCompletion(row);
        const run = runOfRow(row);
        const why = run?.result === "failed" ? jobFailurePhrase(run.reason) : row.type === "workload" && row.tone !== "success" ? row.workload.healthReason : "";
        return (
          <li key={row.key} className="min-w-0">
            <Link
              href={hrefOf(row)}
              className="no-color flex h-8 min-w-0 items-center gap-2 rounded-md px-2 text-ui text-ink transition-colors hover:bg-ink/5"
              title={`${row.name} (${row.kindLabel}): ${row.statusNote ?? row.status}${why ? `. ${why}` : ""}`}
              data-testid={`overview-strip-${row.key}`}
              data-tone={row.tone}
            >
              {row.statusNote ? <span className="size-2 shrink-0 rounded-full border border-ink-muted" aria-label={row.statusNote} role="img" /> : <Status tone={row.tone} label={row.status} hideLabel />}
              <span className="min-w-0 truncate font-medium">{row.name}</span>
              {showEnv && <span className="shrink-0 text-meta text-ink-muted">{row.envName}</span>}
              <span className="ml-auto flex shrink-0 items-baseline gap-2 text-meta tabular-nums text-ink-muted">
                {row.type === "workload" && !job && <span className={cn(row.short && "text-warning-ink")}>{row.ready}</span>}
                {run && <RunWhen run={run} />}
                {health && health.requestRate > 0 && <span>{formatRate(health.requestRate)}</span>}
              </span>
            </Link>
          </li>
        );
      })}
    </ul>
  );
}
