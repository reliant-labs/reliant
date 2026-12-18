// Copyright (c) 2026 Reliant Labs

/**
 * /forge/p/:project/tests — Tests › Overview: one branch's test health, from
 * control-plane TestsService.GetTestSummary (forge
 * docs/proposals/tests-coverage-flakes.md §3.2).
 *
 * One headline, one chart, then the head of two lists. The headline (a
 * StatStrip) answers, left to right: how much of the code the tests reach
 * (combined coverage of the newest commit report, and each lane behind it),
 * whether the suite is green (the pass rate over the last runs, with its n),
 * what needs triage (flaky and quarantined tests), and how fresh all of it is
 * (the last run). The chart is coverage over the branch's recent commits,
 * combined and per lane, with the releases cut from them marked. Under it,
 * the newest runs and the flakiest tests, each the head of its own page's
 * list (the same reads): the page the group's blended Tests page blends.
 *
 * Honest about its data: a figure with nothing behind it is a dash with the
 * reason, never 0% or 100%; a run still being processed is "Processing";
 * "62%, unit only" says which lanes it merges. A control plane without the
 * service says so, and an empty record names the commands that fill it.
 *
 * The branch is `?branch=` (default: the project's default branch, which the
 * answer names). The last run and the pass rate are over every run: the top
 * bar's environment scope does not narrow them, because CI and local runs
 * carry no environment. Only an environment the reader chose for the Tests
 * pages (`?environment=`, testsScope.tsx) does, and the page then says so.
 */

import { useMemo, type ReactNode } from "react";
import { useSearch } from "@tanstack/react-router";

import Card from "@/components/forge-ui/card";
import Link from "@/components/forge-ui/link";
import Status from "@/components/forge-ui/status";
import { useFlakyTests, useTestRuns, useTests, useTestSummary } from "@/hooks/test-queries";
import type { FlakyFilters, TestRun, TestSummary } from "@/services/controlPlane/tests/types";

import { useForgeConsole } from "../Console/consoleContext";
import ConsoleSection from "../Console/parts/ConsoleSection";
import StatStrip, { type StatCell, type StatDelta } from "../Console/parts/StatStrip";
import { UPlotChart } from "../Observability/charts/UPlotChart";
import { formatAgo, formatWhen } from "../Observability/format";
import { ObsLoadingRows } from "../Observability/ObsStates";
import { runsFiltersOf } from "./runsModel";
import { FlakyListHead, FlakyRow } from "./TestsFlakyPage";
import { RunsTable, type TestsEnvironment } from "./TestsRunsPage";
import { formatDelta, formatPassRate, formatPercent, headlineCoverage, runSourceWords, runVerdict, shortSha, trendChart } from "./testsModel";
import { TestsFrame, useTestsScope, type TestsScope } from "./testsScope";
import { TestsError, TestsNoRunsYet } from "./TestsStates";

const SUBTITLE = "Coverage, pass rate and flaky tests of the project's own test suite, per commit.";

export function TestsOverviewPage() {
  const { href, projectId, roster } = useForgeConsole();
  const resolved = useTestsScope("test runs");
  // A chosen environment follows the reader to Runs and Coverage.
  const carry = "scope" in resolved && resolved.scope.environment ? { environment: resolved.scope.environment } : undefined;
  const search = useSearch({ strict: false }) as { branch?: string };
  return (
    <TestsFrame title="Tests" subtitle={SUBTITLE} testId="console-tests">
      {"blocked" in resolved ? (
        resolved.blocked
      ) : (
        <TestsOverviewView
          scope={resolved.scope}
          branch={search.branch}
          projectId={projectId}
          environments={roster.envs.map((candidate) => ({ name: candidate.name, id: candidate.live?.id }))}
          hrefs={{
            flaky: href({ kind: "tests-flaky" }),
            runs: href({ kind: "tests-runs" }, carry),
            run: (runId) => href({ kind: "tests-run", run: runId }),
            test: (testId) => href({ kind: "tests-flaky-test", test: testId }),
            coverage: href({ kind: "tests-coverage" }, carry),
          }}
        />
      )}
    </TestsFrame>
  );
}

export interface TestsOverviewHrefs {
  flaky: string;
  runs: string;
  run: (runId: string) => string;
  /** A flaky test's own page. */
  test: (testId: string) => string;
  coverage: string;
}

export interface TestsOverviewViewProps {
  scope: TestsScope;
  /** Empty: the project's default branch. */
  branch?: string;
  projectId?: string | null;
  hrefs: TestsOverviewHrefs;
  /** The project's environments: the names of the runs recorded against one. */
  environments?: readonly TestsEnvironment[];
  /** "Now", for relative times (tests pin it). */
  now?: number;
}

const NO_ENVIRONMENTS: readonly TestsEnvironment[] = [];

/** The page below its header, free of the console: what tests and the preview render. */
export function TestsOverviewView({ scope, branch, projectId, hrefs, environments = NO_ENVIRONMENTS, now }: TestsOverviewViewProps) {
  const summary = useTestSummary(scope.project, { branch, environmentId: scope.environmentId });

  if (summary.isLoading) {
    return (
      <Card padding="none">
        <ObsLoadingRows testId="tests-loading" />
      </Card>
    );
  }
  if (summary.error || !summary.data) {
    return <TestsError error={summary.error} subject="this project's tests" onRetry={() => void summary.refetch()} retrying={summary.isFetching} />;
  }
  const data = summary.data;
  if (!data.latest && !data.lastRun) return <TestsNoRunsYet projectId={projectId} branch={branch} />;
  return <Overview summary={data} scope={scope} projectId={projectId} environments={environments} hrefs={hrefs} now={now ?? Date.now()} />;
}

function Overview({
  summary,
  scope,
  projectId,
  environments,
  hrefs,
  now,
}: {
  summary: TestSummary;
  scope: TestsScope;
  projectId?: string | null;
  environments: readonly TestsEnvironment[];
  hrefs: TestsOverviewHrefs;
  now: number;
}) {
  const environment = scope.environment;
  // The project's default branch (the summary's answer when no branch is named): a run on it shows its sha alone.
  const defaultBranch = useTestSummary(scope.project).data?.branch ?? "";
  return (
    <div className="space-y-4" data-testid="tests-overview">
      <p className="text-meta text-ink-muted" data-testid="tests-branch">
        Branch <code className="font-mono text-ink">{summary.branch}</code>
        {summary.latest && (
          <>
            {" "}
            · newest report <code className="font-mono text-ink">{shortSha(summary.latest.gitCommit)}</code>
          </>
        )}
        {environment ? (
          <span data-testid="tests-environment">
            {" "}
            · only runs recorded against <code className="font-mono text-ink">{environment}</code>
          </span>
        ) : (
          " · every run"
        )}
      </p>
      <Headline summary={summary} hrefs={hrefs} now={now} />
      <CoverageTrend summary={summary} />
      <div className="space-y-6 pt-2">
        <LatestRuns scope={scope} defaultBranch={defaultBranch} environments={environments} hrefs={hrefs} now={now} />
        <LatestFlakes project={scope.project} projectId={projectId} defaultBranch={defaultBranch} hrefs={hrefs} now={now} />
      </div>
    </div>
  );
}

/** A drop in coverage this large, in points, is news: the delta takes the danger colour. Smaller moves stay grey. */
export const COVERAGE_DROP_SIGNIFICANT = 1;

/** The coverage delta as a StatStrip shows it: grey unless coverage fell by a point or more. */
export function coverageDelta(delta: number, against: string): StatDelta {
  return {
    text: `${formatDelta(delta)} ${against}`,
    direction: delta > 0 ? "up" : delta < 0 ? "down" : null,
    significant: delta <= -COVERAGE_DROP_SIGNIFICANT,
  };
}

/** The headline cell of the newest run: when, its verdict, and where it came from. */
export function lastRunCell({ run, now, href, tag, testId }: { run: TestRun | null; now: number; href?: string; tag?: ReactNode; testId?: string }): StatCell {
  const verdict = run ? runVerdict(run) : null;
  const ranMs = run ? (run.finishedMs ?? run.createdMs) : null;
  return {
    id: "last-run",
    label: "Last run",
    figure: ranMs !== null ? <span title={formatWhen(ranMs, now)}>{formatAgo(ranMs, now)}</span> : "—",
    detail:
      run && verdict ? (
        <>
          <p className="flex flex-wrap items-center gap-1.5" data-testid={testId}>
            {tag}
            <Status tone={verdict.tone} label={verdict.words} size="sm" />
          </p>
          <p className="truncate">
            {runSourceWords(run)} · {run.lane} · {run.branch || "no branch"} <code className="font-mono">{shortSha(run.gitCommit)}</code>
          </p>
        </>
      ) : (
        <p>No run recorded</p>
      ),
    link: run && href ? { label: "Open run", href } : undefined,
  };
}

function Headline({ summary, hrefs, now }: { summary: TestSummary; hrefs: TestsOverviewHrefs; now: number }) {
  const coverage = headlineCoverage(summary.latest);
  const run = summary.lastRun;
  const cells: StatCell[] = [
    {
      id: "coverage",
      label: "Coverage",
      hint: "combined",
      figure: coverage ? formatPercent(coverage.percent) : "—",
      delta: coverage?.delta != null ? coverageDelta(coverage.delta, "against the base report") : null,
      detail: coverage ? (
        <>
          {coverage.delta === null && <p>no base report to compare</p>}
          <p className="truncate" data-testid="tests-coverage-lanes">
            {coverage.lanes.length === 1
              ? `${coverage.lanes[0]!.lane} only so far`
              : coverage.lanes.map(({ lane, percent }) => `${lane} ${percent.toFixed(1)}`).join(" · ")}
          </p>
        </>
      ) : (
        <p>{summary.latest ? "The newest report has no coverage." : "No report yet: its runs are still being processed."}</p>
      ),
      link: coverage ? { label: "Browse coverage", href: hrefs.coverage } : undefined,
    },
    {
      id: "pass-rate",
      label: "Pass rate",
      figure: summary.passRate === null ? "—" : formatPassRate(summary.passRate),
      detail: <p>{summary.passRateRuns > 0 ? `over the last ${summary.passRateRuns} ${summary.passRateRuns === 1 ? "run" : "runs"}` : "No run judged yet"}</p>,
      link: { label: "See runs", href: hrefs.runs },
    },
    {
      id: "flaky",
      label: "Flaky tests",
      figure: summary.flaky,
      detail: (
        <>
          <p>
            {summary.quarantined} quarantined · {summary.suspected} suspected
          </p>
          {summary.hostFailures30d > 0 && <p>{summary.hostFailures30d} host failures in 30 days, not counted</p>}
        </>
      ),
      link: { label: "Triage", href: hrefs.flaky },
    },
    lastRunCell({ run, now, href: run ? hrefs.run(run.runId) : undefined }),
  ];
  return <StatStrip cells={cells} lead label="Test health" testId="tests-headline" />;
}

/** The Overview's lists: the head of each, the rest one link away. */
export const OVERVIEW_LIST_ROWS = 5;

/** A section's link one level down ("All runs"), quiet beside its heading. */
export const SECTION_LINK = "no-color -mr-2 inline-flex h-7 items-center gap-1 rounded-md px-2 text-meta text-ink-muted hover:bg-ink/5 hover:text-ink";

const EVERY_STATE: FlakyFilters = {};
const NO_SEARCH = {};

function LoadingList({ testId }: { testId: string }) {
  return (
    <Card padding="none">
      <ObsLoadingRows testId={testId} />
    </Card>
  );
}

/** The newest runs: the head of the Runs page's list (the same read, so one cache entry). */
function LatestRuns({ scope, defaultBranch, environments, hrefs, now }: { scope: TestsScope; defaultBranch: string; environments: readonly TestsEnvironment[]; hrefs: TestsOverviewHrefs; now: number }) {
  const list = useTestRuns(scope.project, runsFiltersOf(scope.environmentId, NO_SEARCH));
  const rows = useMemo(() => (list.data?.pages.flatMap((page) => page.runs) ?? []).slice(0, OVERVIEW_LIST_ROWS), [list.data]);
  const envName = useMemo(() => new Map(environments.filter((choice) => choice.id).map((choice) => [choice.id!, choice.name])), [environments]);
  return (
    <ConsoleSection
      title="Latest runs"
      variant="bare"
      testId="tests-latest-runs"
      actions={
        <Link href={hrefs.runs} className={SECTION_LINK}>
          All runs
        </Link>
      }
    >
      {list.isLoading ? (
        <LoadingList testId="tests-latest-runs-loading" />
      ) : list.error && !list.data ? (
        <TestsError error={list.error} subject="this project's test runs" onRetry={() => void list.refetch()} retrying={list.isFetching} testId="tests-latest-runs-error" />
      ) : rows.length === 0 ? (
        <p className="text-ui text-ink-muted">No run recorded yet.</p>
      ) : (
        <RunsTable
          rows={rows}
          envName={envName}
          runHref={(run) => hrefs.run(run.runId)}
          defaultBranch={() => defaultBranch || undefined}
          ariaLabel="Latest test runs"
          now={now}
          hasMore={false}
          loadingMore={false}
          onLoadMore={() => undefined}
          moreError={null}
        />
      )}
    </ConsoleSection>
  );
}

/** The flakiest tests: the head of the Flaky page's All tab (the same read). */
function LatestFlakes({ project, projectId, defaultBranch, hrefs, now }: { project: string; projectId?: string | null; defaultBranch: string; hrefs: TestsOverviewHrefs; now: number }) {
  const list = useFlakyTests(project, EVERY_STATE);
  const rows = useMemo(() => (list.data?.pages.flatMap((page) => page.tests) ?? []).slice(0, OVERVIEW_LIST_ROWS), [list.data]);
  const ids = useMemo(() => rows.map((flake) => flake.test.id), [rows]);
  const reads = useTests(project, ids);
  const topRate = Math.max(...rows.map((flake) => flake.score), 0);
  return (
    <ConsoleSection
      title="Flaky tests"
      variant="bare"
      testId="tests-latest-flaky"
      actions={
        <Link href={hrefs.flaky} className={SECTION_LINK}>
          Triage
        </Link>
      }
    >
      {list.isLoading ? (
        <LoadingList testId="tests-latest-flaky-loading" />
      ) : list.error && !list.data ? (
        <TestsError error={list.error} subject="this project's flaky tests" onRetry={() => void list.refetch()} retrying={list.isFetching} testId="tests-latest-flaky-error" />
      ) : rows.length === 0 ? (
        <p className="text-ui text-ink-muted" data-testid="tests-latest-flaky-none">
          Nothing failed and then passed on the same code in the last 30 days.
        </p>
      ) : (
        <Card padding="none" className="overflow-hidden" data-testid="tests-latest-flaky-list">
          <FlakyListHead />
          <ul aria-label="Flaky tests, by flake rate" className="divide-y divide-border-subtle">
            {rows.map((flake, i) => (
              <FlakyRow
                key={flake.test.id}
                flake={flake}
                detail={reads[i]?.data}
                topRate={topRate}
                href={hrefs.test(flake.test.id)}
                now={now}
                project={project}
                projectId={projectId}
                defaultBranch={defaultBranch || undefined}
              />
            ))}
          </ul>
        </Card>
      )}
    </ConsoleSection>
  );
}

function CoverageTrend({ summary }: { summary: TestSummary }) {
  const chart = useMemo(() => trendChart(summary), [summary]);
  return (
    <ConsoleSection
      title="Coverage over time"
      testId="tests-trend"
      flush
      meta={
        <>
          {chart.timestamps.length} {chart.timestamps.length === 1 ? "commit" : "commits"} on {summary.branch}
          {chart.markers.length > 0 && ` · ${chart.markers.length} ${chart.markers.length === 1 ? "release" : "releases"} marked`}
        </>
      }
    >
      <div className="px-2 pb-2">
        {chart.timestamps.length < 2 ? (
          <p className="px-2 py-12 text-center text-meta text-ink-muted" data-testid="tests-trend-short">
            The trend starts with the second commit that records coverage.
          </p>
        ) : (
          <UPlotChart
            height={220}
            timestamps={chart.timestamps}
            series={chart.series}
            markers={chart.markers}
            unit="percent"
            label={`Coverage of ${summary.branch} over its last ${chart.timestamps.length} commits`}
          />
        )}
      </div>
    </ConsoleSection>
  );
}
