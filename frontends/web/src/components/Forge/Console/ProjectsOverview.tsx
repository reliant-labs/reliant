// Copyright (c) 2026 Reliant Labs

/**
 * The Overview of several projects, as a SCORECARD (owner mockup "A ·
 * Scorecard", 2026-11-30): one row per active project (deployed, tested or
 * released), a pinned "All projects" row of honest totals, the idle projects
 * folded into one disclosure row, and below it the releases and the top
 * errors across them. No figure cards and no hint banner: a row is the way
 * into its project alone.
 *
 * It is the console's aggregate page for the Overview (aggregate/registry.ts)
 * and the Home at the top of the Projects page (ProjectsOverview).
 *
 * Its reads, all existing ones:
 *   - each project's environment status (useApps): health, workloads, the
 *     release live there;
 *   - each deployed project's requests, errors, p95 and p50, and its errors
 *     over time and in the window before (QueryPanel, one project each);
 *   - errors over every project at once (QueryPanel with project_ids): the
 *     total row's, never the rows summed;
 *   - GetTestPortfolio and GetVulnerabilityPortfolio: tests, coverage and
 *     findings per project, with the server's totals;
 *   - GetProjectCost per deployed project, summed for the total row;
 *   - the releases across them (ListReleases with projects) and the top
 *     issues across them (ListIssues with project_ids).
 */

import { useCallback, useMemo, useState } from "react";
import { useNavigate, useParams, useSearch } from "@tanstack/react-router";

import { useApps } from "@/hooks/apps-queries";
import { useProjectCosts } from "@/hooks/organization-usage-queries";
import { useIssues, useObservabilityOrg, usePanelQueries, usePanelQuery, type IssueFilters, type PanelRead } from "@/hooks/observability-queries";
import { useReleasesAcross } from "@/hooks/release-queries";
import { useTestPortfolio } from "@/hooks/test-queries";
import { useVulnerabilityPortfolio } from "@/hooks/vulnerability-queries";
import { cn } from "@/lib/utils";
import type { Issue } from "@/services/controlPlane/observability/issuesTypes";
import type { ObsScope, Panel } from "@/services/controlPlane/observability/types";
import { rangeMs } from "@/services/controlPlane/observability/window";
import type { AppSummary } from "@/services/forge/apps";
import type { ReleaseRecord } from "@/services/forge/releases";
import type { HostedVerdict } from "@/services/forge/topology";

import { formatAgo, formatCount } from "../Observability/format";
import { redPanel } from "../Observability/Home/homeModel";
import { shortVersion } from "../Releases/releaseModel";
import { portfolioProjects, rowsByProject } from "../Tests/portfolioModel";
import { portfolioRowsByProject } from "../Security/vulnPortfolioModel";
import { ProjectMark } from "../../Layout/ProjectMark";
import { drillDownHref, isPlainClick, useDrillDown } from "./aggregate/drillDown";
import type { AggregatePageProps } from "./aggregate/registry";
import { Scorecard, Sparkline } from "./aggregate/Scorecard";
import {
  DEFAULT_SORT,
  displayNames,
  envForRow,
  firstDirection,
  isActive,
  OVERVIEW_WINDOWS,
  scorecardTotals,
  sortRows,
  WINDOW_WORDS,
  type OverviewWindow,
  type ScorecardRow,
  type Sort,
  type SortKey,
} from "./aggregate/scorecardModel";
import { consolePath, orgPath, withSearch, type ConsolePage } from "./paths";
import { useSeveralApps, type SeveralApp } from "./severalProjects";

const VERDICT_LABEL: Partial<Record<HostedVerdict, string>> = {
  converged: "Healthy",
  converging: "Deploying",
  diverged: "Unhealthy",
  degraded: "Degraded",
};

export const VERDICT_WORDS = VERDICT_LABEL;

const OVERVIEW_PAGE = { kind: "overview" } as const;

/** The Overview of the projects the shell shows, outside the console (the Projects page's Home). */
export function ProjectsOverview() {
  const several = useSeveralApps();
  if (!several) return null;
  return <ProjectsOverviewPage page={OVERVIEW_PAGE} apps={several.apps} mode={several.mode} />;
}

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
 * The scope of the Overview's requests and errors across the projects in
 * scope: ONE read over the union of the environments the rows read (`env`
 * in each project; prod, else its first, by default). A chosen several names
 * its projects (QueryScope.project_ids, control-plane#3957); every project
 * reads the org, narrowed by those environments alone. Null until the org and
 * the environments are known, when no project is deployed there, or when the
 * scope is larger than one read may name.
 */
export function useOverviewRedScope(apps: readonly SeveralApp[], mode: "many" | "all", env = "prod"): ObsScope | null {
  return useOverviewRedScopeState(apps, mode, env).scope;
}

/**
 * useOverviewRedScope with why there is no scope: `loading` (the org or the
 * environments have not answered), `empty` (nothing in scope is deployed
 * there), `limit` (more than one read may name), else `ready`.
 */
export function useOverviewRedScopeState(
  apps: readonly SeveralApp[],
  mode: "many" | "all",
  env = "prod",
): { scope: ObsScope | null; status: "loading" | "empty" | "limit" | "ready" } {
  const { apps: summaries, loading } = useApps();
  const org = useObservabilityOrg();
  return useMemo<{ scope: ObsScope | null; status: "loading" | "empty" | "limit" | "ready" }>(() => {
    if (!org.orgId || loading) return { scope: null, status: "loading" };
    const projects = new Set<string>();
    const envIds = new Set<string>();
    for (const project of apps) {
      if (!project.deployed) continue;
      const found = envForRow(summaries.find((summary) => summary.name === project.app)?.envs, env);
      if (!found) continue;
      projects.add(project.app);
      envIds.add(found.id);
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
  }, [org.orgId, loading, apps, summaries, mode, env]);
}

/**
 * An app's health in prod over the last 24 hours: its prod environment (the
 * verdict, the release live there) and its requests, errors and p95. A
 * project's Home reads it.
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

// ── The window and the environment ──────────────────────────────────────────

/**
 * The scorecard's figures: requests, errors, p95 and p50 of server spans
 * (homeModel redPanel's), as one number each.
 */
function scorecardPanel(): Panel {
  const red = redPanel("number");
  return {
    ...red,
    id: "projects-overview-scorecard",
    series: [...red.series, { label: "p50", agg: "quantile", quantile: 0.5, field: "span.duration" }],
  };
}

/** The errors alone, over time: a row's sparkline. */
function errorTrendPanel(): Panel {
  const red = redPanel("line");
  return { ...red, id: "projects-overview-errors", series: red.series.filter((series) => series.label === "errors") };
}

/** The window in the URL (`?range=`): 24h or 7d. Traces are kept 7 days, so no longer window is offered. */
function overviewWindow(range: unknown): OverviewWindow {
  return OVERVIEW_WINDOWS.includes(range as OverviewWindow) ? (range as OverviewWindow) : "24h";
}

/** The environment the rows read (`?env=`, the top bar's scope): prod by default, and for every environment. */
function overviewEnv(env: unknown): string {
  return typeof env === "string" && env !== "" && env !== "all" ? env : "prod";
}

const titleCase = (word: string) => word.charAt(0).toUpperCase() + word.slice(1);

// ── The page ────────────────────────────────────────────────────────────────

/** The Overview's aggregate page: the scorecard of the projects in scope, then their releases and top errors. */
export function ProjectsOverviewPage({ page, apps, mode }: AggregatePageProps) {
  const search = useSearch({ strict: false }) as { range?: string; env?: string };
  const navigate = useNavigate();
  const window = overviewWindow(search.range);
  const env = overviewEnv(search.env);
  const setWindow = useCallback(
    (next: OverviewWindow) => void navigate({ to: ".", search: (prev: Record<string, unknown>) => ({ ...prev, range: next === "24h" ? undefined : next }), replace: true } as never),
    [navigate],
  );
  const [sort, setSort] = useState<Sort>(DEFAULT_SORT);
  const onSort = useCallback((key: SortKey) => setSort((prev) => (prev.key === key ? { key, dir: prev.dir === "asc" ? "desc" : "asc" } : { key, dir: firstDirection(key) })), []);

  const data = useScorecardData(apps, mode, env, window);
  const active = useMemo(() => sortRows(data.rows.filter(isActive), sort), [data.rows, sort]);
  const idle = useMemo(() => data.rows.filter((row) => !isActive(row)).sort((a, b) => a.label.localeCompare(b.label)), [data.rows]);

  const total = `${apps.length} ${apps.length === 1 ? "project" : "projects"}`;
  return (
    <div className="mx-auto min-w-0 max-w-[var(--page-max)]" data-testid="projects-overview">
      <div className="mb-5 flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0">
          <h1 className="text-title text-ink">Overview</h1>
          <p className="mt-1 text-ui text-ink-muted" data-testid="aggregate-scope">
            {active.length} active of {total}. {titleCase(env)} over the last {WINDOW_WORDS[window]}, tests and coverage on each default branch, cost month to date.
          </p>
        </div>
        <WindowControl value={window} onChange={setWindow} />
      </div>
      <Scorecard
        rows={active}
        idle={idle}
        totals={data.totals}
        page={page}
        window={window}
        comparesErrors={window === "24h"}
        sort={sort}
        onSort={onSort}
      />
      <div className="mt-8 grid min-w-0 gap-10 lg:grid-cols-2">
        <ReleasesSection releases={data.releases} apps={apps} names={data.names} />
        <TopErrorsSection issues={data.issues} projectOfEnv={data.projectOfEnv} apps={apps} names={data.names} window={window} />
      </div>
    </div>
  );
}

function WindowControl({ value, onChange }: { value: OverviewWindow; onChange: (next: OverviewWindow) => void }) {
  return (
    <div role="group" aria-label="Window" className="inline-flex h-8 items-center rounded-md border border-border p-0.5" data-testid="overview-window">
      {OVERVIEW_WINDOWS.map((option) => (
        <button
          key={option}
          type="button"
          aria-pressed={value === option}
          onClick={() => onChange(option)}
          className={cn("h-full rounded-md px-3 text-ui transition-colors", value === option ? "bg-ink/5 font-medium text-ink" : "text-ink-muted hover:text-ink")}
        >
          {option}
        </button>
      ))}
    </div>
  );
}

// ── The reads ───────────────────────────────────────────────────────────────

const valueOf = (data: { series: { label: string; value: number | null }[] } | undefined, label: string) =>
  data?.series.find((series) => series.label === label)?.value ?? null;

/** Every read of the page, and the rows and totals made of them. */
function useScorecardData(apps: readonly SeveralApp[], mode: "many" | "all", env: string, window: OverviewWindow) {
  const { apps: summaries } = useApps();
  const org = useObservabilityOrg();
  const names = useMemo(() => displayNames(apps), [apps]);
  const envs = useMemo(() => apps.map((project) => envForRow(summaryOf(summaries, project.app)?.envs, env)), [apps, summaries, env]);

  // Each deployed project's figures in the window, its errors over time, and its errors in the window before.
  const scopes = useMemo(
    () => apps.map((project, i) => (org.orgId && project.deployed && envs[i] ? { orgId: org.orgId, projectId: project.app, envIds: [envs[i]!.id], filters: [] } : null)),
    [apps, envs, org.orgId],
  );
  const figuresPanel = useMemo(scorecardPanel, []);
  const trendPanel = useMemo(errorTrendPanel, []);
  const priorPanel = useMemo(() => ({ ...figuresPanel, id: "projects-overview-prior" }), [figuresPanel]);
  const length = rangeMs(window);
  // Only the deployed projects are read: a read with no scope runs nothing, and several would share one key.
  const { reads, readAt } = useMemo(() => {
    const out: PanelRead[] = [];
    const at = new Map<number, number>();
    scopes.forEach((scope, i) => {
      if (!scope) return;
      at.set(i, out.length);
      out.push({ scope, range: window, panel: figuresPanel });
      out.push({ scope, range: window, panel: trendPanel });
      // The window before is compared for 24 hours only: the week before a week is past what traces keep.
      out.push({ scope, range: window, panel: priorPanel, options: { offsetKey: "prior", offsetMs: () => length, enabled: window === "24h" } });
    });
    return { reads: out, readAt: at };
  }, [scopes, window, figuresPanel, trendPanel, priorPanel, length]);
  const results = usePanelQueries(reads);

  // Errors across every project at once: the total row's.
  const redScope = useOverviewRedScope(apps, mode, env);
  const totalRead = usePanelQuery(redScope, window, figuresPanel, []);

  const portfolioArg = portfolioProjects(apps, mode);
  const tests = useTestPortfolio(portfolioArg);
  const vulns = useVulnerabilityPortfolio(portfolioArg);
  const costed = useMemo(() => apps.flatMap((project, i) => (project.deployed && envs[i] ? [project.app] : [])), [apps, envs]);
  const costList = useProjectCosts(org.orgId, costed);
  const timeline = useReleasesAcross(mode === "all" ? "all" : apps.map((project) => project.app));

  // The environments the rows read, by id: an issue's project.
  const projectOfEnv = useMemo(() => {
    const map = new Map<string, string>();
    apps.forEach((project, i) => {
      if (envs[i]) map.set(envs[i]!.id, project.app);
    });
    return map;
  }, [apps, envs]);
  const issues = useIssues(redScope ? { orgId: redScope.orgId, ...(redScope.projectIds ? { projectIds: redScope.projectIds } : {}), envIds: redScope.envIds } : null, ISSUE_FILTERS[window]);

  const releases = useMemo(() => timeline.data?.pages.flatMap((p) => p.releases) ?? [], [timeline.data]);
  const testRows = useMemo(() => rowsByProject(tests.data), [tests.data]);
  const vulnRows = useMemo(() => portfolioRowsByProject(vulns.data?.projects), [vulns.data]);

  const rows = useMemo<ScorecardRow[]>(
    () =>
      apps.map((project, i) => {
        const at = readAt.get(i);
        const figures = at === undefined ? undefined : results[at]?.data;
        const trend = at === undefined ? undefined : results[at + 1]?.data;
        const prior = at === undefined ? undefined : results[at + 2]?.data;
        const costAt = costed.indexOf(project.app);
        const nanos = costAt < 0 ? undefined : costList[costAt]?.data?.monthToDate?.usdNanos;
        return {
          project,
          label: names.get(project.key) ?? project.name,
          env: envs[i],
          requests: valueOf(figures, "requests"),
          errors: valueOf(figures, "errors"),
          p95: valueOf(figures, "p95"),
          p50: valueOf(figures, "p50"),
          priorErrors: valueOf(prior, "errors"),
          errorTrend: trend?.series[0] ? trend.series[0].values.map((v) => v ?? 0) : null,
          tests: testRows.get(project.app),
          vulns: vulnRows.get(project.app),
          costNanos: nanos === undefined ? null : BigInt(nanos),
          hasReleases: releases.some((release) => release.project === project.app),
        };
      }),
    [apps, readAt, results, costed, costList, names, envs, testRows, vulnRows, releases],
  );

  const totals = useMemo(() => {
    // A portfolio total describes the whole selection only when nothing was left out of it.
    const testTotals = tests.data && !tests.capped && !tests.data.truncated ? tests.data.totals : undefined;
    const vulnTotals = vulns.data && !vulns.capped && !vulns.data.truncated ? vulns.data.totals : undefined;
    const errorsTotal = redScope ? valueOf(totalRead.data, "errors") : null;
    return scorecardTotals({ rows, errorsTotal, testTotals, vulnTotals });
  }, [rows, tests.data, tests.capped, vulns.data, vulns.capped, redScope, totalRead.data]);

  return { rows, totals, releases, issues: issues.data?.pages[0]?.issues, projectOfEnv, names };
}

function summaryOf(summaries: readonly AppSummary[], app: string): AppSummary | undefined {
  return summaries.find((summary) => summary.name === app);
}

/** The top errors' read: the open issues, most events first, over the window. */
const ISSUE_FILTERS: Record<OverviewWindow, IssueFilters> = {
  "24h": { range: "24h", statuses: [], sort: "events", text: "" },
  "7d": { range: "7d", statuses: [], sort: "events", text: "" },
};

// ── Below the table ─────────────────────────────────────────────────────────

const SHOWN = 6;
const RELEASE_DAYS = 30;

/** An "All …" link to another page of the console, the shell's several kept. */
function useConsoleHref() {
  const params = useParams({ strict: false }) as { project?: string };
  const search = useSearch({ strict: false }) as { projects?: string; focus?: string };
  return useCallback(
    (page: ConsolePage) => withSearch(consolePath(params.project ?? "", page), { projects: search.projects, focus: search.focus }),
    [params.project, search.projects, search.focus],
  );
}

function SectionHead({ title, meta, link }: { title: string; meta: string; link?: { label: string; href: string; testId: string } }) {
  const navigate = useNavigate();
  return (
    <div className="flex h-8 items-baseline gap-2.5 border-b border-border">
      <h2 className="text-section text-ink">{title}</h2>
      <span className="text-meta text-ink-muted">{meta}</span>
      {link && (
        <a
          href={link.href}
          onClick={(event) => {
            if (!isPlainClick(event)) return;
            event.preventDefault();
            void navigate({ href: link.href });
          }}
          className="ml-auto text-ui text-primary-ink hover:underline"
          data-testid={link.testId}
        >
          {link.label}
        </a>
      )}
    </div>
  );
}

/** One line of a list below the table: the whole line opens its object in its project alone. */
function ListLine({ project, page, children, testId, label }: { project: SeveralApp | undefined; page: ConsolePage; children: React.ReactNode; testId: string; label: string }) {
  const drillDown = useDrillDown();
  const className = "grid min-h-[52px] min-w-0 items-center gap-3 border-b border-border-subtle py-1.5 text-ui";
  if (!project) {
    return (
      <div className={className} data-testid={testId}>
        {children}
      </div>
    );
  }
  return (
    <a
      href={drillDownHref(project, page)}
      aria-label={label}
      onClick={(event) => {
        if (!isPlainClick(event)) return;
        event.preventDefault();
        drillDown(project, page);
      }}
      className={cn("no-color group transition-colors hover:bg-ink/5 focus:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring", className)}
      data-testid={testId}
    >
      {children}
    </a>
  );
}

function ProjectTag({ name }: { name: string }) {
  return (
    <span className="flex min-w-0 items-center gap-1.5 text-meta text-ink-muted">
      <ProjectMark name={name} />
      <span className="truncate">{name}</span>
    </span>
  );
}

function EmptyLine({ children, testId }: { children: React.ReactNode; testId: string }) {
  return (
    <p className="border-b border-border-subtle py-4 text-ui text-ink-muted" data-testid={testId}>
      {children}
    </p>
  );
}

function ReleasesSection({ releases, apps, names }: { releases: readonly ReleaseRecord[]; apps: readonly SeveralApp[]; names: ReadonlyMap<string, string> }) {
  const href = useConsoleHref();
  const since = Date.now() - RELEASE_DAYS * 86_400_000;
  const recent = releases.filter((release) => release.createdAt && Date.parse(release.createdAt) >= since).slice(0, SHOWN);
  const byApp = new Map(apps.map((project) => [project.app, project]));
  return (
    <section className="min-w-0" data-testid="overview-releases">
      <SectionHead title="Releases" meta={`last ${RELEASE_DAYS} days`} link={{ label: "All releases", href: href({ kind: "releases" }), testId: "overview-releases-all" }} />
      {recent.length === 0 ? (
        <EmptyLine testId="overview-releases-empty">No release cut in the last {RELEASE_DAYS} days.</EmptyLine>
      ) : (
        recent.map((release) => {
          const project = byApp.get(release.project);
          const at = Date.parse(release.createdAt!);
          const detail = [release.subject, release.author, release.branch].filter(Boolean).join(" · ");
          return (
            <ListLine
              key={release.id || `${release.project}/${release.version}`}
              project={project}
              page={{ kind: "release", version: release.version }}
              label={`${release.project}: release ${shortVersion(release.version)}`}
              testId={`overview-release-${release.id || release.version}`}
            >
              <span className="contents">
                <span className="grid min-w-0 grid-cols-[7.5rem_minmax(0,1fr)_auto] items-center gap-3">
                  <ProjectTag name={project ? (names.get(project.key) ?? project.name) : release.project || "(no project)"} />
                  <span className="min-w-0">
                    <span className="block truncate font-mono text-code" title={release.version}>
                      {shortVersion(release.version)}
                      {release.gitTag && release.gitTag !== release.version ? ` · ${release.gitTag}` : ""}
                    </span>
                    <span className="block truncate text-meta text-ink-muted" title={detail || undefined}>
                      {detail || "no commit subject recorded"}
                    </span>
                  </span>
                  <time className="text-meta text-ink-muted" dateTime={release.createdAt} title={new Date(at).toLocaleString()}>
                    {formatAgo(at)}
                  </time>
                </span>
              </span>
            </ListLine>
          );
        })
      )}
    </section>
  );
}

function TopErrorsSection({
  issues,
  projectOfEnv,
  apps,
  names,
  window,
}: {
  issues: readonly Issue[] | undefined;
  projectOfEnv: ReadonlyMap<string, string>;
  apps: readonly SeveralApp[];
  names: ReadonlyMap<string, string>;
  window: OverviewWindow;
}) {
  const shown = (issues ?? []).slice(0, SHOWN);
  const peak = Math.max(0, ...shown.flatMap((issue) => issue.trend.map((point) => point.events)));
  const byApp = new Map(apps.map((project) => [project.app, project]));
  const since = Date.now() - rangeMs(window);
  return (
    <section className="min-w-0" data-testid="overview-top-errors">
      <SectionHead title="Top errors" meta={`${window}, grouped`} link={{ label: "All issues", href: orgPath({ kind: "obs-view", view: "errors" }), testId: "overview-issues-all" }} />
      {issues === undefined ? (
        <EmptyLine testId="overview-top-errors-none">Nothing deployed here reports errors yet.</EmptyLine>
      ) : shown.length === 0 ? (
        <EmptyLine testId="overview-top-errors-empty">No errors in the last {WINDOW_WORDS[window]}.</EmptyLine>
      ) : (
        shown.map((issue) => {
          const app = projectOfEnv.get(issue.envId);
          const project = app ? byApp.get(app) : undefined;
          const fresh = issue.firstSeenMs >= since && !!issue.firstRelease;
          return (
            <ListLine
              key={issue.id}
              project={project}
              page={{ kind: "obs-view", view: "errors" }}
              label={`${app ?? "unknown project"}: ${issue.title}`}
              testId={`overview-issue-${issue.id}`}
            >
              <span className="grid min-w-0 grid-cols-[7.5rem_minmax(0,1fr)_3.25rem_4rem] items-center gap-3">
                <ProjectTag name={project ? (names.get(project.key) ?? project.name) : (app ?? issue.envName)} />
                <span className="min-w-0">
                  <span className="flex min-w-0 items-center gap-1.5">
                    <span className="truncate" title={issue.title}>
                      {issue.title}
                    </span>
                    {fresh && (
                      <span className="shrink-0 rounded-full border border-danger/40 px-1.5 text-meta font-medium leading-4 text-danger-ink" title={`First seen in ${issue.firstRelease}`}>
                        New in {shortVersion(issue.firstRelease)}
                      </span>
                    )}
                  </span>
                  <span className="block truncate font-mono text-meta text-ink-muted" title={issue.culprit || issue.service}>
                    {issue.culprit || issue.service}
                  </span>
                </span>
                <span className="text-right tabular-nums">{formatCount(issue.events)}</span>
                <Sparkline values={issue.trend.map((point) => point.events)} max={peak} height={18} />
              </span>
            </ListLine>
          );
        })
      )}
    </section>
  );
}
