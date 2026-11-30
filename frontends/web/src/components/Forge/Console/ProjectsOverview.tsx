// Copyright (c) 2026 Reliant Labs

/**
 * The Overview of several projects (U6b, owner 2026-11-20): one compact row
 * per project — its health, errors and p95 in prod over the last 24 hours,
 * its last release, its cost this month — and a way into that project alone.
 * It is the console's aggregate page for the Overview (aggregate/registry.ts)
 * and the Home at the top of the Projects page (ProjectsOverview).
 */

import { useMemo } from "react";

import Status from "@/components/forge-ui/status";
import { useApps } from "@/hooks/apps-queries";
import { useProjectCost } from "@/hooks/organization-usage-queries";
import { useObservabilityOrg, usePanelQuery } from "@/hooks/observability-queries";
import type { ObsScope } from "@/services/controlPlane/observability/types";
import type { HostedVerdict } from "@/services/forge/topology";

import { verdictBusy, verdictTone } from "../../Apps/appParts";
import { formatAgo, formatCount, formatDuration } from "../Observability/format";
import { redPanel } from "../Observability/Home/homeModel";
import { AggregatePage, NotCombined, ProjectBreakdown, type BreakdownColumn } from "./aggregate/AggregatePage";
import { Cell, DASH, projectsWord } from "./aggregate/AggregateTable";
import type { AggregatePageProps } from "./aggregate/registry";
import { useSeveralApps, type SeveralApp } from "./severalProjects";

const VERDICT_LABEL: Partial<Record<HostedVerdict, string>> = {
  converged: "Healthy",
  converging: "Deploying",
  diverged: "Unhealthy",
  degraded: "Degraded",
};

const OVERVIEW_PAGE = { kind: "overview" } as const;

/** The Overview of the projects the shell shows, outside the console (the Projects page's Home). */
export function ProjectsOverview() {
  const several = useSeveralApps();
  if (!several) return null;
  return <ProjectsOverviewPage page={OVERVIEW_PAGE} apps={several.apps} mode={several.mode} />;
}

const COLUMNS: readonly BreakdownColumn[] = [
  { header: "Health" },
  { header: "Errors", align: "end" },
  { header: "p95", align: "end" },
  { header: "Last release", track: "minmax(0,1.5fr)" },
  { header: "Cost", align: "end" },
];

/** QueryScope takes at most this many environments, and project_ids at most this many projects. */
const SCOPE_MAX = 50;

/**
 * The environment a project's row reads its health in: prod, else its first.
 * The Overview's totals read the same environments, so they cover exactly the
 * figures the rows show.
 */
export function healthEnvOf<E extends { name: string }>(summary: { envs: readonly E[] } | undefined): E | undefined {
  return summary?.envs.find((env) => env.name === "prod") ?? summary?.envs[0];
}

/**
 * The scope of the Overview's requests, errors and p95 across the projects
 * in scope: ONE read, the same panel the rows run (homeModel redPanel), over
 * the union of the environments the rows read. A chosen several names its
 * projects (QueryScope.project_ids, control-plane#3957); every project reads
 * the org, narrowed by those environments alone. Null until the org and the
 * environments are known, when no project is deployed, or when the scope is
 * larger than one read may name.
 */
export function useOverviewRedScope(apps: readonly SeveralApp[], mode: "many" | "all"): ObsScope | null {
  return useOverviewRedScopeState(apps, mode).scope;
}

export function useOverviewRedScopeState(apps: readonly SeveralApp[], mode: "many" | "all"): { scope: ObsScope | null; status: "loading" | "empty" | "limit" | "ready" } {
  const { apps: summaries, loading } = useApps();
  const org = useObservabilityOrg();
  return useMemo<{ scope: ObsScope | null; status: "loading" | "empty" | "limit" | "ready" }>(() => {
    if (!org.orgId || loading) return { scope: null, status: "loading" };
    const projects = new Set<string>();
    const envIds = new Set<string>();
    for (const project of apps) {
      if (!project.deployed) continue;
      const env = healthEnvOf(summaries.find((summary) => summary.name === project.app));
      if (!env) continue;
      projects.add(project.app);
      envIds.add(env.id);
    }
    if (envIds.size > SCOPE_MAX || projects.size > SCOPE_MAX) return { scope: null, status: "limit" };
    if (envIds.size === 0) return { scope: null, status: "empty" };
    return {
      status: "ready",
      scope: {
        orgId: org.orgId,
        ...(mode === "many" ? { projectIds: [...projects].sort() } : {}),
        envIds: [...envIds].sort(),
        filters: [],
      },
    };
  }, [org.orgId, loading, apps, summaries, mode]);
}

/**
 * The pinned "All projects" row: errors from ONE observability read across
 * the projects (useOverviewRedScope), the backend's, never the rows summed.
 * A percentile is never combined across projects, so p95 is "not combined";
 * cost is not totalled (the rows read each project's own cost).
 */
function OverviewTotals({ apps, mode }: { apps: readonly SeveralApp[]; mode: "many" | "all" }) {
  const scope = useOverviewRedScope(apps, mode);
  const panel = useMemo(() => redPanel("number"), []);
  const red = usePanelQuery(scope, "24h", panel, []);
  const errors = scope ? (red.data?.series.find((series) => series.label === "errors")?.value ?? null) : null;
  return (
    <>
      <Cell value={DASH} />
      <Cell align="end" className="font-semibold" value={errors === null ? DASH : formatCount(errors)} testId="projects-overview-total-errors" />
      <NotCombined why="A percentile cannot be combined across projects: open one for its p95" />
      <Cell value={DASH} />
      <Cell align="end" value={DASH} />
    </>
  );
}

/** The Overview's aggregate page: a row per project in scope. */
export function ProjectsOverviewPage({ page, apps, mode }: AggregatePageProps) {
  const deployed = apps.filter((project) => project.deployed).length;
  return (
    <AggregatePage
      title="Overview"
      mode={mode}
      count={apps.length}
      coverage="in prod over the last 24 hours; cost is this month to date"
      more="One project's page shows its workloads, what needs attention and its recent releases."
      testId="projects-overview"
    >
      <ProjectBreakdown
        projects={apps}
        page={page}
        columns={COLUMNS}
        Cells={OverviewCells}
        accessOf={(project) => (project.deployed ? "ok" : "no-data")}
        rowTestId={(project) => `projects-overview-row-${project.key}`}
        total={<OverviewTotals apps={apps} mode={mode} />}
        totalSub={`${projectsWord(deployed)} deployed`}
        foldLabel={(n) => `${projectsWord(n)} not deployed`}
      />
    </AggregatePage>
  );
}

/**
 * An app's health in prod over the last 24 hours: its prod environment (the
 * verdict, the release live there) and its requests, errors and p95. Shared by
 * the Overview of several projects and a project's Home.
 */
export function useAppHealth(app: string, deployed: boolean) {
  const { apps, loading } = useApps();
  const summary = apps.find((candidate) => candidate.name === app);
  const prod = healthEnvOf(summary);
  const org = useObservabilityOrg();
  const scope = useMemo(
    () => (org.orgId && prod ? { orgId: org.orgId, projectId: app, envIds: [prod.id], filters: [] } : null),
    [org.orgId, prod, app],
  );
  const panel = useMemo(() => redPanel("number"), []);
  const totals = usePanelQuery(deployed ? scope : null, "24h", panel, []);
  const value = (label: string) => totals.data?.series.find((series) => series.label === label)?.value ?? null;
  // The org's environments answered and none is this app's: nothing is deployed, whatever the catalog said.
  const noEnvironments = !loading && !prod;
  return { prod, noEnvironments, requests: value("requests"), errors: value("errors"), p95: value("p95") };
}

export const VERDICT_WORDS = VERDICT_LABEL;

/** A project's cells: health, errors, p95, last release, cost. */
function OverviewCells({ project }: { project: SeveralApp }) {
  const deployed = !!project.deployed;
  const app = project.app;
  const { prod, errors, p95 } = useAppHealth(app, deployed);
  const deployedAt = prod?.deployedAt ? Date.parse(prod.deployedAt) : NaN;
  // GetProjectCost (U6c): hosted compute, database storage and CDN, month to date.
  const org = useObservabilityOrg();
  const cost = useProjectCost(deployed ? org.orgId : null, deployed ? app : null);
  const mtd = cost.data?.monthToDate?.usdNanos;
  const costText = mtd === undefined ? DASH : `$${(Number(mtd) / 1e9).toFixed(2)}`;

  return (
    <>
      <Cell
        value={
          !deployed ? (
            <span className="text-ink-muted">Not deployed</span>
          ) : prod ? (
            <Status tone={verdictTone(prod.verdict)} busy={verdictBusy(prod.verdict)} label={VERDICT_LABEL[prod.verdict] ?? "Unknown"} />
          ) : (
            <span className="text-ink-muted">No data</span>
          )
        }
      />
      <Cell align="end" value={errors === null ? DASH : formatCount(errors)} />
      <Cell align="end" value={p95 === null ? DASH : formatDuration(p95)} />
      <Cell
        value={prod?.release ? <span className="font-mono text-code">{prod.release}</span> : <span className="text-ink-muted">None yet</span>}
        sub={prod?.release && Number.isFinite(deployedAt) ? formatAgo(deployedAt) : undefined}
        title={prod?.release || undefined}
      />
      <Cell align="end" value={costText} />
    </>
  );
}
