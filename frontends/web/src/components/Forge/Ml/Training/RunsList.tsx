// Copyright (c) 2026 Reliant Labs

/**
 * Training (`/forge/ml/runs`): every run, clickable (02-views §3.1). The
 * header strip answers "what is running and what is it costing"; the table
 * answers how far each run is, which is unhealthy and which is best on its
 * experiment's objective; the leaderboard ranks experiments. Rows open the
 * run; a mini-Gantt segment opens that phase attempt; checked rows compare.
 * Each row names what ran it (TrainJob, JobSet, RayJob, RayCluster), and
 * the list filters by it; a Ray run's steps read "not collected".
 */

import { useMemo, useState } from "react";

import Link from "@/components/forge-ui/link";
import { FilterBar, FilterChip, FilterMenu, FilterSearch } from "@/components/forge-ui/filter_bar";
import { MlRunState, MlSubjectKind, type MlExperiment, type MlRun } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";

import { MlFrame, MlRead } from "../MlParts";
import {
  fmtAgo,
  fmtCompact,
  fmtDuration,
  fmtGpuHours,
  fmtPct,
  fmtStep,
  fmtUsd,
  has,
  KpiStrip,
  MlLink,
  MlTable,
  mlHref,
  num,
  orNotCollected,
  Panel,
  Sparkline,
  SubjectLink,
  tsMs,
  useCompareTray,
  useMl,
  useMlSearch,
  type MlColumn,
} from "../kit";
import { CostPair, RunState } from "./parts";
import { attemptNoun, filterRuns, isRayRun, runGoodput, groupRuns, leaderboard, listKpis, miniGantt, RAY_NOT_COLLECTED, rayUntracked, rayVersionOf, runOrchestrator, runOrchestrators } from "./trainingModel";

/** A run's URL segment: its name. */
export const runHref = (run: Pick<MlRun, "name" | "id">, search?: Parameters<typeof mlHref>[2]) => mlHref("runs", [run.name || run.id], search);

export function RunsList() {
  const runs = useMl("listMlRuns", {});
  const experiments = useMl("listMlExperiments", {});
  const exps = experiments.data?.kind === "ok" ? experiments.data.data.experiments : [];
  return (
    <MlFrame view="runs" title="Training">
      <MlRead query={runs} what="training runs">
        {(data) => <RunsListBody runs={data.runs} experiments={exps} />}
      </MlRead>
    </MlFrame>
  );
}

function RunsListBody({ runs, experiments }: { runs: readonly MlRun[]; experiments: readonly MlExperiment[] }) {
  const [now] = useState(() => Date.now());
  const [search, setSearch] = useMlSearch();
  const tray = useCompareTray();
  const picked = tray.runs.map((r) => r.id);
  const kpis = useMemo(() => listKpis(runs, now), [runs, now]);
  const shown = useMemo(() => filterRuns(runs, search.filter, search.q, search.orchestrator), [runs, search.filter, search.q, search.orchestrator]);
  const orchestrators = useMemo(() => orchestratorOptions(runs), [runs]);
  const groups = useMemo(() => groupRuns(shown, experiments, search.group), [shown, experiments, search.group]);
  const toggle = (id: string) => {
    const run = runs.find((r) => r.id === id);
    if (run) tray.toggle({ id: run.id, name: run.name });
  };
  const columns = useRunColumns(picked, toggle, now, tray.full);
  const board = leaderboard(experiments, runs);

  return (
    <div className="space-y-4">
      <KpiStrip
        testId="ml-runs-kpis"
        items={[
          { label: "Active runs", value: kpis.activeRuns, sub: kpis.queuedRuns ? `${kpis.queuedRuns} queued` : "none queued", hero: true },
          { label: "GPUs in use", value: kpis.gpusInUse, sub: "held by running attempts" },
          { label: "Goodput (active)", value: orNotCollected(kpis.goodput, fmtPct), sub: "productive share of GPU time" },
          { label: "Last 24h", value: fmtGpuHours(kpis.gpuHours24h), sub: has(kpis.usd24h) ? fmtUsd(kpis.usd24h) : "$ not collected: no price sheet" },
          { label: "Failures · 7d", value: kpis.failures7d, tone: kpis.failures7d ? "warning" : undefined, sub: `${kpis.restarts7d} restarts` },
        ]}
      />

      <FilterBar
        label="Filter training runs"
        active={(search.filter ? 1 : 0) + (search.q ? 1 : 0) + (search.orchestrator ? 1 : 0)}
        onClear={() => setSearch({ filter: undefined, q: undefined, orchestrator: undefined })}
        testId="ml-runs-filters"
        trailing={
          <>
            <FilterChip on={search.group === "experiment"} onClick={() => setSearch({ group: search.group === "experiment" ? undefined : "experiment" })} testId="ml-runs-group">
              Group by experiment
            </FilterChip>
          </>
        }
      >
        <FilterMenu
          label="Experiment"
          value={search.filter}
          options={experiments.map((e) => ({ value: e.id, label: e.name, count: runs.filter((r) => r.experimentId === e.id).length }))}
          onChange={(v) => setSearch({ filter: v })}
          testId="ml-runs-experiment"
        />
        {(orchestrators.length > 1 || search.orchestrator) && (
          <FilterMenu label="Orchestrator" value={search.orchestrator} options={orchestrators} onChange={(v) => setSearch({ orchestrator: v })} testId="ml-runs-orchestrator" />
        )}
        <FilterSearch value={search.q ?? ""} onChange={(v) => setSearch({ q: v || undefined })} placeholder="Search name, owner, tag, lr=2e-5" testId="ml-runs-search" />
      </FilterBar>

      {groups.map((g) => (
        <Panel key={g.key} title={g.label || "Runs"} note={`${g.runs.length} run${g.runs.length === 1 ? "" : "s"}`} flush testId={`ml-runs-group-${g.key}`}>
          <MlTable columns={columns} rows={g.runs} rowKey={(r) => r.id} rowHref={(r) => runHref(r)} testId="ml-runs" empty={<p className="py-3 text-meta text-ink-muted">No run matches.</p>} />
        </Panel>
      ))}

      <Panel title="Experiments" note="ranked by each experiment's objective" flush testId="ml-experiments">
        <MlTable
          rows={board}
          rowKey={(r) => r.experiment.id}
          rowHref={(r) => mlHref("runs", [], { filter: r.experiment.id, group: "experiment" })}
          columns={[
            { key: "name", header: "Experiment", render: (r) => <SubjectLink subject={{ kind: MlSubjectKind.EXPERIMENT, id: r.experiment.id, label: r.experiment.name }} /> },
            { key: "owner", header: "Owner", render: (r) => <span className="text-ink-muted">{r.experiment.owner}</span> },
            { key: "runs", header: "Runs", numeric: true, render: (r) => `${r.runs}${r.experiment.activeRuns ? ` (${r.experiment.activeRuns} active)` : ""}` },
            {
              key: "best",
              header: "Best run",
              render: (r) => (r.best ? <MlLink href={runHref(r.best)}>{r.best.name}</MlLink> : <span className="text-ink-muted">—</span>),
            },
            {
              key: "objective",
              header: "Objective",
              numeric: true,
              render: (r) =>
                has(r.experiment.bestObjective) ? (
                  <span>
                    <span className="text-ink-muted">{r.experiment.objectiveKey} </span>
                    {r.experiment.bestObjective.toFixed(3)}
                  </span>
                ) : (
                  <span className="text-ink-muted">not tracked</span>
                ),
            },
            { key: "cost", header: "GPU-h · $", numeric: true, render: (r) => <CostPair cost={r.experiment.cost} /> },
            { key: "last", header: "Last activity", numeric: true, render: (r) => <span className="text-ink-muted">{num(r.experiment.activeRuns) ? "now" : fmtAgo(tsMs(r.experiment.lastActivityAt), now)}</span> },
          ]}
        />
      </Panel>
    </div>
  );
}

function useRunColumns(picked: readonly string[], toggle: (id: string) => void, now: number, full: boolean): MlColumn<MlRun>[] {
  return [
    {
      key: "pick",
      header: <span className="sr-only">Select to compare</span>,
      width: "32px",
      render: (r) => (
        <input
          type="checkbox"
          aria-label={`Compare ${r.name}`}
          checked={picked.includes(r.id)}
          disabled={full && !picked.includes(r.id)}
          title={full && !picked.includes(r.id) ? "The tray holds 4 runs" : "Add to the compare tray"}
          onChange={() => toggle(r.id)}
          className="h-3.5 w-3.5 accent-primary"
          data-testid={`ml-runs-pick-${r.name}`}
        />
      ),
    },
    {
      key: "run",
      header: "Run",
      sort: (r) => r.name,
      render: (r) => (
        <div className="flex flex-col py-0.5 leading-tight">
          <MlLink href={runHref(r)} className="font-medium">
            {r.name}
          </MlLink>
          <span className="text-meta text-ink-muted">
            {[r.owner, fmtAgo(tsMs(r.createdAt), now).replace(" ago", "")].filter(Boolean).join(" · ")}
            {r.sweepId ? ` · ${r.sweepId} t${r.trial}` : ""}
            {r.launchedVia === "observed" ? " · observed" : ""}
          </span>
        </div>
      ),
    },
    {
      key: "orchestrator",
      header: "Orchestrator",
      sort: (r) => runOrchestrator(r),
      render: (r) => (
        <div className="flex flex-col leading-tight" data-testid={`ml-runs-orchestrator-${r.name}`}>
          <span className="text-ink">{runOrchestrator(r) || <span className="text-ink-muted">—</span>}</span>
          {rayVersionOf(r) && <span className="text-meta text-ink-muted">Ray {rayVersionOf(r)}</span>}
        </div>
      ),
    },
    {
      key: "state",
      header: "State",
      sort: (r) => r.state,
      render: (r) => (
        <div className="flex flex-col leading-tight">
          <RunState run={r} compact />
          {r.restarts > 0 && (
            <span className="text-meta text-ink-muted" title={`${r.restarts} restarts, ${r.preemptions} preemptions`}>
              {r.restarts} restart{r.restarts === 1 ? "" : "s"}
              {r.preemptions ? ` · ${r.preemptions} preempted` : ""}
            </span>
          )}
        </div>
      ),
    },
    { key: "phases", header: "Phases", render: (r) => <MiniGantt run={r} now={now} /> },
    {
      key: "step",
      header: "Step",
      numeric: true,
      sort: (r) => num(r.step) / Math.max(1, num(r.totalSteps)),
      render: (r) =>
        num(r.totalSteps) > 0 ? (
          <div className="flex flex-col leading-tight">
            <span>
              {fmtStep(r.step)}
              <span className="text-ink-muted">/{fmtStep(r.totalSteps)}</span>
            </span>
            <span className="text-meta text-ink-muted">
              {r.currentPhaseKey}
              {num(r.tokensSeen) > 0 ? ` · ${fmtCompact(r.tokensSeen)} tok` : ""}
            </span>
          </div>
        ) : rayUntracked(r) ? (
          <span className="text-ink-muted" title={`Steps: ${RAY_NOT_COLLECTED}`}>
            not collected
          </span>
        ) : (
          <span className="text-ink-muted" title="Observed job: no step reported">
            —
          </span>
        ),
    },
    { key: "eta", header: "ETA", numeric: true, sort: (r) => r.etaSeconds ?? Infinity, render: (r) => (r.etaSeconds !== undefined ? fmtDuration(r.etaSeconds) : <span className="text-ink-muted">—</span>) },
    {
      key: "gpus",
      header: "GPUs",
      numeric: true,
      sort: (r) => r.accelerators,
      render: (r) =>
        isRayRun(r) && !r.accelerators ? (
          r.state === MlRunState.QUEUED ? (
            <span className="text-ink-muted" title="Known once a Ray cluster starts">
              —
            </span>
          ) : (
            <span className="text-ink-muted" title="The Ray cluster requests no GPUs">
              none
            </span>
          )
        ) : (
          <span title={r.acceleratorProduct}>
            {r.accelerators}×{shortProduct(r.acceleratorProduct)}
          </span>
        ),
    },
    { key: "goodput", header: "Goodput", numeric: true, sort: (r) => (has(runGoodput(r)) ? r.goodput : -1), render: (r) => (has(runGoodput(r)) ? fmtPct(r.goodput) : <NotCollected />) },
    {
      key: "cost",
      header: "Cost",
      numeric: true,
      sort: (r) => r.cost?.usd ?? 0,
      render: (r) =>
        r.cost ? (
          <div className="flex flex-col leading-tight">
            <span>{r.cost.priced ? fmtUsd(r.cost.usd) : "unpriced"}</span>
            <span className="text-meta text-ink-muted">{fmtGpuHours(r.cost.gpuHours)}</span>
          </div>
        ) : (
          <NotCollected />
        ),
    },
    {
      key: "objective",
      header: "Objective",
      numeric: true,
      sort: (r) => r.summary[r.objectiveKey] ?? Infinity,
      render: (r) => {
        const v = r.summary[r.objectiveKey];
        return (
          <span className="inline-flex items-center justify-end gap-2">
            <Sparkline values={r.objective?.y ?? []} width={40} height={18} />
            <span className="w-10 text-right">{has(v) ? v.toFixed(3) : "—"}</span>
          </span>
        );
      },
    },
  ];
}

/** The list's orchestrator filter: every orchestrator a run came from, with its run count, most runs first. */
function orchestratorOptions(runs: readonly MlRun[]): { value: string; label: string; count: number }[] {
  const counts = new Map<string, number>();
  for (const r of runs) for (const o of runOrchestrators(r)) counts.set(o, (counts.get(o) ?? 0) + 1);
  return [...counts.entries()].sort(([a, x], [b, y]) => y - x || a.localeCompare(b)).map(([value, count]) => ({ value, label: value, count }));
}

const shortProduct = (p: string) => (p.includes("H100") ? "H100" : p.includes("A100") ? "A100" : p.includes("L4") ? "L4" : p === "nvidia.com/gpu" || !p ? "GPU" : p);

/** A figure the cluster does not report (an observed run has no cost or goodput). */
const NotCollected = () => <span className="text-ink-muted">not collected</span>;

/** Phases as a strip over the run's lifetime, one segment per attempt (each a link to it), a ✕ where one failed. */
function MiniGantt({ run, now }: { run: MlRun; now: number }) {
  const segs = miniGantt(run, now);
  const noun = attemptNoun(run);
  if (!segs.length) return <span className="text-meta text-ink-muted">not started</span>;
  return (
    <div className="relative h-4 w-32" data-testid={`ml-mini-gantt-${run.name}`}>
      <div className="absolute inset-x-0 top-1/2 h-px bg-border-subtle" aria-hidden="true" />
      {segs.map((s) => (
        <Link
          key={`${s.phaseKey}-${s.n}`}
          href={mlHref("runs", [run.name, "phases", s.phaseKey], { attempt: s.n })}
          className="no-color absolute inset-y-0.5 rounded-sm hover:outline hover:outline-1 hover:outline-ink"
          style={{
            left: `${s.left * 100}%`,
            width: `max(3px, ${s.width * 100}%)`,
            background: s.queued
              ? "repeating-linear-gradient(135deg, transparent 0 3px, hsl(var(--card) / 0.6) 3px 5px), hsl(var(--muted-foreground) / 0.35)"
              : `hsl(var(--chart-${(s.phaseIndex % 6) + 1}) / ${s.running ? 1 : 0.7})`,
          }}
          title={`${s.phaseKey} ${noun} ${s.n}: ${s.queued ? "queued" : s.endLabel}`}
          onClick={(e) => e.stopPropagation()}
        >
          {s.failed && (
            <span className="absolute -right-1 -top-1.5 text-meta font-bold leading-none text-danger-ink" aria-hidden="true">
              ✕
            </span>
          )}
        </Link>
      ))}
    </div>
  );
}
