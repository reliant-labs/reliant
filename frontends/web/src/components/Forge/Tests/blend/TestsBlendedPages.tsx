// Copyright (c) 2026 Reliant Labs

/**
 * The Tests pages across several apps, BLENDED (dev-docs/design/group-console.md):
 * the one-app pages' layout with every app in scope in it at once, each item
 * tagged with its app (Console/blend AppTag), under the page's app filter
 * (`?only=`). Never a row per app, never "select one project".
 *
 *   tests           the group's headline from ONE GetTestPortfolio read (the
 *                   server's totals: a runs-weighted pass rate with its n,
 *                   coverage per language, flaky counts) and the newest run;
 *                   a Tests card per app with runs (the one-app Overview's
 *                   card, its coverage trend); the latest runs and the flaky
 *                   tests, each one list across the apps.
 *   tests-coverage  the totals per language, then the lowest-covered
 *                   packages and files across the apps, each opening that
 *                   app's coverage tree.
 *   tests-runs      one runs list, newest first, paged by the server
 *                   (ListTestRuns.projects), with the filters it takes.
 *   tests-flaky     one flaky list by flake rate (ListFlakyTests.projects),
 *                   with the state tabs.
 *
 * ONE read over every app wherever the API takes several (the portfolio, the
 * two lists); per app only where none does: each card's summary (its trend)
 * and each app's coverage listing (useFanOut). Every read names only the
 * apps the page shows (useBlendScope's `shown`), and answers are held to
 * them in the browser.
 *
 * Honest about its data, as the one-app pages and the aggregate pages they
 * replace (a portfolio table) were: figures across apps merge runs from
 * every environment, so a reader bound to some environments is refused
 * (PermissionDenied) and the page says so rather than show part of a total;
 * a control plane from before these reads answers Unimplemented (or refuses
 * a list's empty project, InvalidArgument), which is a state, not an error;
 * a read that leaves apps out says so. An app with no runs is one muted
 * line naming it, never an empty state of its own.
 */

import { useCallback, useMemo, type ReactNode } from "react";
import { useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { FlaskConical, Info, Lock } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import DataTable, { type DataTableColumn } from "@/components/forge-ui/data_table";
import Link from "@/components/forge-ui/link";
import Status from "@/components/forge-ui/status";
import { AppScopeProvider } from "@/fixtures/scope";
import { LIST_MAX_PROJECTS, useCoverage, useFlakyTestsAcross, useTestPortfolio, useTestRunsAcross, useTestsAcross } from "@/hooks/test-queries";
import { testsErrorKind } from "@/services/controlPlane/tests/errors";
import type { CoverageNode, CoverageTree, PortfolioCoverage, PortfolioProject, PortfolioTotals, TestDetail, TestFlake, TestPortfolio, TestRun } from "@/services/controlPlane/tests/types";

import { AppTag, BlendHeader, blendTagged, GroupLink, useBlendScope, useFanOut, type BlendScope, type BlendedPageProps } from "../../Console/blend";
import { consolePath, flakyTestPath, testRunPath, testsPath, withSearch, type ConsolePage } from "../../Console/paths";
import type { SeveralApp } from "../../Console/severalProjects";
import { formatAgo, formatWhen } from "../../Observability/format";
import { ObsLoadingRows, StateFrame } from "../../Observability/ObsStates";
import { compactCount } from "../coverageModel";
import { FLAKY_SEARCH_KEYS, FLAKY_STATE_FILTER_LABEL, pickFlakySearch, type FlakySearch } from "../flakyModel";
import { coverageCounts, coverageName, rowsByProject } from "../portfolioModel";
import { activeRunsFilterCount, pickRunsSearch, runsFiltersOf, RUNS_SEARCH_KEYS, type RunsSearch } from "../runsModel";
import { KIND_ICON, Meter } from "../TestsCoveragePage";
import { FlakyListHead, FlakyRow, HostHealth, StateTabs, stateCounts, SummaryStrip } from "../TestsFlakyPage";
import { formatPassRate, formatPercent, runSourceWords, runVerdict, shortSha } from "../testsModel";
import { HEADLINE_LINK, HeadlineCell } from "../TestsOverviewPage";
import { RunsFilters, RunsTable } from "../TestsRunsPage";
import { TestsError } from "../TestsStates";
import { OverviewTestsCard } from "../surfaces/OverviewTests";

/** What records a run, in each app's checkout: the line naming apps without one says it. */
/** Tests need no deploy (CI records runs before any release): every app in scope is on the page. */
const TESTS_BLEND = { needsDeploy: false } as const;

const RECORD_COMMAND = "reliant forge test run && reliant forge test report --upload";

/** The Overview's latest runs, and its flaky tests: the head of each list, the rest one link away. */
const OVERVIEW_RUNS = 8;
const OVERVIEW_FLAKES = 6;
/** The Coverage page's lowest-covered packages and files, across the apps. */
const LOWEST_SHOWN = 20;

const count = (value: number) => value.toLocaleString("en-US");
const plural = (n: number, one: string, many = `${one}s`) => `${count(n)} ${n === 1 ? one : many}`;
const names = (apps: readonly SeveralApp[]) => apps.map((candidate) => candidate.name).join(", ");

// ── Shared ──────────────────────────────────────────────────────────────────

/** The forge apps the page reads: every app it shows, once the org read has said which. Null until then. */
function useShownApps(scope: BlendScope): readonly string[] | null {
  return useMemo(() => (scope.loading ? null : scope.shown.map((candidate) => candidate.app)), [scope.loading, scope.shown]);
}

/** The apps shown, by forge app: what tags a server's item, and holds a list to the apps named. */
function useAppsByName(scope: BlendScope): ReadonlyMap<string, SeveralApp> {
  return useMemo(() => new Map(scope.shown.map((candidate) => [candidate.app, candidate])), [scope.shown]);
}

/**
 * A page of this group: the URL's project segment kept, so the shell's scope
 * (the carried `?group=`, `?projects=`) still shows every app there.
 */
function useGroupPath(scope: BlendScope): (page: ConsolePage) => string {
  const { project } = useParams({ strict: false }) as { project?: string };
  const here = project || scope.all[0]?.app || "";
  return useCallback((page: ConsolePage) => consolePath(here, page), [here]);
}

/** A page's own URL keys, rewritten; every other key (the shell's scope, `?only=`, `?env=`) kept. */
function useOwnSearch<S extends object>(keys: readonly string[]): (next: S) => void {
  const navigate = useNavigate();
  return useCallback(
    (next: S) =>
      void navigate({
        to: ".",
        search: (prev: Record<string, unknown>) => ({ ...Object.fromEntries(Object.entries(prev).filter(([key]) => !keys.includes(key))), ...next }),
        replace: true,
      } as never),
    [keys, navigate]
  );
}

function Section({ title, action, testId, children }: { title: string; action?: ReactNode; testId: string; children: ReactNode }) {
  return (
    <section className="min-w-0 space-y-3" data-testid={testId} aria-label={title}>
      <div className="flex min-h-7 flex-wrap items-center justify-between gap-3">
        <h2 className="text-section text-ink">{title}</h2>
        {action}
      </div>
      {children}
    </section>
  );
}

function Note({ children, testId }: { children: ReactNode; testId: string }) {
  return (
    <p className="flex items-start gap-2 text-meta text-ink-muted" data-testid={testId}>
      <Info className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
      <span className="min-w-0">{children}</span>
    </p>
  );
}

/** The apps with nothing recorded, in ONE muted line: never an empty state per app. */
function NoRunsLine({ apps, what = "No test runs yet" }: { apps: readonly SeveralApp[]; what?: string }) {
  if (apps.length === 0) return null;
  return (
    <Note testId="tests-blended-no-runs">
      {what}: {names(apps)} — run <code className="font-mono text-code">{RECORD_COMMAND}</code> in {apps.length === 1 ? "its checkout" : "each"}.
    </Note>
  );
}

/** No app is shown (every one left out, the header's notes say why), or the scope is still loading. */
function NothingShown({ scope }: { scope: BlendScope }) {
  if (scope.loading) return <LoadingCard testId="tests-blended-loading" />;
  return (
    <p className="text-ui text-ink-muted" data-testid="tests-blended-none-shown">
      No app here has tests to show.
    </p>
  );
}

function LoadingCard({ testId }: { testId: string }) {
  return (
    <Card padding="none">
      <ObsLoadingRows testId={testId} />
    </Card>
  );
}

/** Each shown app's own Tests page, as tags: where a reader goes when a read across apps is not possible here. */
function EachAppsPage({ scope, page }: { scope: BlendScope; page: ConsolePage }) {
  return (
    <span className="flex flex-wrap gap-1.5 pt-1">
      {scope.shown.map((candidate) => (
        <AppTag key={candidate.key} app={candidate} href={consolePath(candidate.app, page)} />
      ))}
    </span>
  );
}

interface PortfolioRead {
  data?: TestPortfolio;
  error: unknown;
  isFetching: boolean;
  refetch: () => unknown;
  capped: boolean;
}

/**
 * The portfolio read's states around what draws from it: loading, the
 * reader's access, an older control plane, a failure, and notes on what the
 * totals leave out.
 */
function PortfolioState({ portfolio, scope, page, subject, children }: { portfolio: PortfolioRead; scope: BlendScope; page: ConsolePage; subject: string; children: (data: TestPortfolio) => ReactNode }) {
  if (portfolio.error && !portfolio.data) {
    const kind = testsErrorKind(portfolio.error);
    if (kind === "denied") {
      return (
        <StateFrame testId="portfolio-denied" icon={<Lock className="h-4 w-4" />} title="Your access is limited to some environments">
          <p>Figures across apps merge test runs from every environment, so they need test access to the whole organization. Each app&apos;s own page shows the runs you can read there:</p>
          <EachAppsPage scope={scope} page={page} />
        </StateFrame>
      );
    }
    if (kind === "not-configured") {
      return (
        <StateFrame testId="portfolio-unavailable" icon={<FlaskConical className="h-4 w-4" />} title="Test figures across apps aren't available here yet">
          <p>This control plane answers each app&apos;s tests on its own:</p>
          <EachAppsPage scope={scope} page={page} />
        </StateFrame>
      );
    }
    return <TestsError error={portfolio.error} subject={subject} onRetry={() => void portfolio.refetch()} retrying={portfolio.isFetching} testId="portfolio-error" />;
  }
  if (!portfolio.data) return <LoadingCard testId="portfolio-loading" />;
  return (
    <>
      {portfolio.capped && <Note testId="portfolio-capped">Only the first 50 of these apps are counted: that is as many as one read covers.</Note>}
      {portfolio.data.truncated && <Note testId="portfolio-truncated">Only the 50 apps with the most recent test runs are counted; other apps are not included in this read.</Note>}
      {children(portfolio.data)}
    </>
  );
}

/** The apps the portfolio has no row for (it left them out): said once, never read as "no runs". */
function NotIncludedLine({ apps }: { apps: readonly SeveralApp[] }) {
  if (apps.length === 0) return null;
  return <Note testId="tests-blended-not-included">Not included in this read: {names(apps)}.</Note>;
}

/** The shown apps by what the portfolio knows of them: with runs, without, and left out of the read. */
function splitByRuns(apps: readonly SeveralApp[], rows: ReadonlyMap<string, PortfolioProject>) {
  const withRuns: SeveralApp[] = [];
  const noRuns: SeveralApp[] = [];
  const notIncluded: SeveralApp[] = [];
  for (const candidate of apps) {
    const row = rows.get(candidate.app);
    if (!row) notIncluded.push(candidate);
    else if (row.hasRuns) withRuns.push(candidate);
    else noRuns.push(candidate);
  }
  return { withRuns, noRuns, notIncluded };
}

interface ListRead {
  data?: unknown;
  error: unknown;
  isFetching: boolean;
  refetch: () => unknown;
  tooMany: boolean;
}

/**
 * A list across apps, around the list: a scope too large for one read, the
 * reader's access, a control plane without lists across apps, a failure,
 * and loading.
 */
function ListState({
  list,
  scope,
  page,
  noun,
  denied,
  children,
}: {
  list: ListRead;
  scope: BlendScope;
  page: ConsolePage;
  noun: string;
  denied: { title: string; body: string };
  children: ReactNode;
}) {
  if (list.tooMany) {
    return <Note testId="tests-blended-too-many">{`One list covers at most ${LIST_MAX_PROJECTS} apps. Narrow the scope to see their ${noun} together.`}</Note>;
  }
  if (list.error && !list.data) {
    const kind = testsErrorKind(list.error);
    if (kind === "denied") {
      return (
        <StateFrame testId="tests-blended-list-denied" icon={<Lock className="h-4 w-4" />} title={denied.title}>
          <p>{denied.body}</p>
          <EachAppsPage scope={scope} page={page} />
        </StateFrame>
      );
    }
    // The first page carries no token, so an InvalidArgument here is a server refusing the empty project of a list across apps.
    if (kind === "not-configured" || kind === "bad-token") {
      return (
        <StateFrame testId="tests-blended-list-unavailable" icon={<FlaskConical className="h-4 w-4" />} title={`Lists of ${noun} across apps aren't available here yet`}>
          <p>{`This control plane lists each app's ${noun} on its own:`}</p>
          <EachAppsPage scope={scope} page={page} />
        </StateFrame>
      );
    }
    return <TestsError error={list.error} subject={`these apps' ${noun}`} onRetry={() => void list.refetch()} retrying={list.isFetching} testId="tests-blended-list-error" />;
  }
  if (!list.data) return <LoadingCard testId="tests-blended-list-loading" />;
  return <>{children}</>;
}

const RUNS_DENIED = {
  title: "You can't read test runs in these apps",
  body: "Your access is limited to environments none of these apps' runs were recorded against. Each app's own page shows the runs you can read there:",
};

const FLAKY_DENIED = {
  title: "Your access is limited to some environments",
  body: "Flakes are judged on runs from every environment, so a list across apps needs test access to the whole organization. Each app's own page shows the tests you can read there:",
};

const NO_ENV_NAMES = new Map<string, string>();

/** The tag of a list's item: its app's chip. */
const tagOf = (apps: ReadonlyMap<string, SeveralApp>) => (project: string) => {
  const candidate = apps.get(project);
  return candidate ? <AppTag app={candidate} /> : null;
};

/** The runs of a read across apps, held to the apps named (an older server may answer more). */
function useHeldRuns(pages: { runs: TestRun[] }[] | undefined, apps: ReadonlyMap<string, SeveralApp>): TestRun[] {
  return useMemo(() => (pages ?? []).flatMap((page) => page.runs).filter((run) => apps.has(run.project)), [pages, apps]);
}

function useHeldFlakes(pages: { tests: TestFlake[] }[] | undefined, apps: ReadonlyMap<string, SeveralApp>): TestFlake[] {
  return useMemo(() => (pages ?? []).flatMap((page) => page.tests).filter((flake) => apps.has(flake.project)), [pages, apps]);
}

/** Each listed test's own record (its recent runs, its events), by `project/testId`: the one-app list's useTests, across apps. */
function useFlakeDetails(flakes: readonly TestFlake[]): ReadonlyMap<string, TestDetail> {
  const refs = useMemo(() => {
    const seen = new Map<string, { project: string; testId: string }>();
    for (const flake of flakes) seen.set(flakeKey(flake), { project: flake.project, testId: flake.test.id });
    return [...seen.values()];
  }, [flakes]);
  const reads = useTestsAcross(refs);
  return useMemo(() => {
    const byKey = new Map<string, TestDetail>();
    refs.forEach((ref, i) => {
      const data = reads[i]?.data;
      if (data) byKey.set(`${ref.project}/${ref.testId}`, data);
    });
    return byKey;
  }, [refs, reads]);
}

const flakeKey = (flake: TestFlake) => `${flake.project}/${flake.test.id}`;

/** The flaky rows across apps, each opening the test in its app; `tagged`: each tagged with its app (blendTagged). */
function FlakyRows({
  rows,
  details,
  apps,
  tagged,
  now,
}: {
  rows: readonly TestFlake[];
  details: ReadonlyMap<string, TestDetail>;
  apps: ReadonlyMap<string, SeveralApp>;
  tagged: boolean;
  now: number;
}) {
  const topRate = Math.max(...rows.map((flake) => flake.score), 0);
  const tag = tagOf(apps);
  return (
    <ul aria-label="Flaky tests across apps, by flake rate" className="divide-y divide-border-subtle">
      {rows.map((flake) => (
        <FlakyRow
          key={flakeKey(flake)}
          flake={flake}
          detail={details.get(flakeKey(flake))}
          topRate={topRate}
          href={flakyTestPath(flake.project, flake.test.id)}
          now={now}
          project={flake.project}
          tag={tagged ? tag(flake.project) : undefined}
        />
      ))}
    </ul>
  );
}

function MoreButton({ hasMore, loading, failed, onLoad, noun, testId }: { hasMore: boolean; loading: boolean; failed: boolean; onLoad: () => void; noun: string; testId: string }) {
  if (!hasMore && !failed) return null;
  return (
    <div className="flex flex-wrap items-center gap-3 border-t border-border-subtle px-4 py-2">
      <Button variant="ghost" size="sm" onClick={onLoad} loading={loading} data-testid={testId}>
        {failed ? `Retry loading more ${noun}` : `Load more ${noun}`}
      </Button>
      {failed && <span className="text-meta text-danger-ink">The next page didn&apos;t load.</span>}
    </div>
  );
}

// ── Tests › Overview ────────────────────────────────────────────────────────

/** Tests across the apps in scope: the group's headline, a card per app, the latest runs and the flaky tests. */
export function TestsBlendedOverviewPage(props: BlendedPageProps) {
  const scope = useBlendScope(props, TESTS_BLEND);
  const shown = useShownApps(scope);
  const portfolio = useTestPortfolio(shown);
  return (
    <div className="min-w-0 space-y-6" data-testid="tests-blended">
      <BlendHeader title="Tests" scope={scope} meta={<span className="text-meta text-ink-muted">each on its default branch</span>} />
      {scope.shown.length === 0 || !shown ? (
        <NothingShown scope={scope} />
      ) : (
        <PortfolioState portfolio={portfolio} scope={scope} page={props.page} subject="these apps' tests">
          {(data) => <OverviewBody data={data} scope={scope} shown={shown} />}
        </PortfolioState>
      )}
    </div>
  );
}

function OverviewBody({ data, scope, shown }: { data: TestPortfolio; scope: BlendScope; shown: readonly string[] }) {
  const rows = useMemo(() => rowsByProject(data), [data]);
  const { withRuns, noRuns, notIncluded } = splitByRuns(scope.shown, rows);
  const apps = useAppsByName(scope);
  const groupPath = useGroupPath(scope);
  // The answer's moment: relative times are measured from it, so they do not move as the page re-renders.
  const now = useMemo(() => (data ? Date.now() : 0), [data]);
  const tagged = blendTagged(scope);
  return (
    <div className="space-y-6">
      <div className="space-y-2">
        <BlendedHeadline totals={data.totals} rows={rows} apps={apps} tagged={tagged} groupPath={groupPath} now={now} />
        <NoRunsLine apps={noRuns} />
        <NotIncludedLine apps={notIncluded} />
      </div>
      {withRuns.length > 0 && (
        <>
          {/* A card per app only across several: one app's card would repeat the headline above. */}
          {tagged && (
            <section className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3" aria-label="Tests per app" data-testid="tests-blended-cards">
              {withRuns.map((candidate) => (
                <AppScopeProvider key={candidate.key} app={candidate.app}>
                  <OverviewTestsCard
                    project={candidate.app}
                    heading={<AppTag app={candidate} />}
                    frame={(card) => (
                      <Card className="min-w-0" data-testid={`tests-blended-card-${candidate.app}`}>
                        {card}
                      </Card>
                    )}
                  />
                </AppScopeProvider>
              ))}
            </section>
          )}
          <LatestRuns shown={shown} scope={scope} apps={apps} groupPath={groupPath} />
          <LatestFlakes shown={shown} scope={scope} apps={apps} groupPath={groupPath} />
        </>
      )}
    </div>
  );
}

/** The newest run across the rows: the one each row's lastRun names, newest first. */
function newestRun(rows: ReadonlyMap<string, PortfolioProject>): TestRun | null {
  let newest: TestRun | null = null;
  const at = (run: TestRun) => run.finishedMs ?? run.startedMs ?? run.createdMs ?? 0;
  for (const row of rows.values()) if (row.lastRun && (!newest || at(row.lastRun) > at(newest))) newest = row.lastRun;
  return newest;
}

/** "Go · statements 79.2%": one (language, granularity) as the server summed it. */
function CoverageLine({ coverage }: { coverage: PortfolioCoverage }) {
  return (
    <span className="block" title={`${coverageCounts(coverage)} statements`}>
      <span className="text-ink-muted">{coverageName(coverage)}</span> <span className="tabular-nums">{formatPercent(coverage.combined.percent)}</span>
    </span>
  );
}

/** The one-app Overview's headline over the group: every figure the server's (PortfolioTotals), the newest run the newest row's. */
function BlendedHeadline({
  totals,
  rows,
  apps,
  tagged,
  groupPath,
  now,
}: {
  totals: PortfolioTotals;
  rows: ReadonlyMap<string, PortfolioProject>;
  apps: ReadonlyMap<string, SeveralApp>;
  tagged: boolean;
  groupPath: (page: ConsolePage) => string;
  now: number;
}) {
  const run = newestRun(rows);
  const runApp = run ? apps.get(run.project) : undefined;
  const verdict = run ? runVerdict(run) : null;
  const ranMs = run ? (run.finishedMs ?? run.createdMs) : null;
  const only = totals.coverage.length === 1 ? totals.coverage[0]! : null;
  return (
    <Card padding="none" data-testid="tests-blended-headline">
      <div className="grid grid-cols-1 divide-y divide-border-subtle sm:grid-cols-2 sm:divide-y-0 lg:grid-cols-4 lg:divide-x">
        <HeadlineCell
          label="Coverage"
          testId="tests-blended-headline-coverage"
          primary={totals.coverage.length <= 1}
          figure={
            totals.coverage.length === 0 ? (
              "—"
            ) : only ? (
              formatPercent(only.combined.percent)
            ) : (
              <span className="block space-y-0.5 text-ui font-medium">
                {totals.coverage.map((coverage) => (
                  <CoverageLine key={`${coverage.lang}/${coverage.granularity}`} coverage={coverage} />
                ))}
              </span>
            )
          }
        >
          {only && (
            <p>
              {coverageName(only)} · {coverageCounts(only)}
            </p>
          )}
          <p>
            {totals.coverage.length === 0 ? "No report has coverage yet" : `${count(totals.projectsWithReport)} of ${plural(totals.projects, "app")} with a report`}
          </p>
          {totals.coverage.length > 0 && (
            <GroupLink href={groupPath({ kind: "tests-coverage" })} className={HEADLINE_LINK}>
              Browse coverage
            </GroupLink>
          )}
        </HeadlineCell>
        <HeadlineCell label="Pass rate" testId="tests-blended-headline-pass-rate" figure={totals.passRate === null ? "—" : formatPassRate(totals.passRate)}>
          <p>{totals.passRateRuns > 0 ? `over the last ${plural(totals.passRateRuns, "run")} across the apps` : "No run judged yet"}</p>
          <GroupLink href={groupPath({ kind: "tests-runs" })} className={HEADLINE_LINK}>
            See runs
          </GroupLink>
        </HeadlineCell>
        <HeadlineCell label="Flaky tests" testId="tests-blended-headline-flaky" figure={count(totals.flaky)}>
          <p>
            {count(totals.quarantined)} quarantined · {count(totals.suspected)} suspected
          </p>
          <GroupLink href={groupPath({ kind: "tests-flaky" })} className={HEADLINE_LINK}>
            Triage
          </GroupLink>
        </HeadlineCell>
        <HeadlineCell
          label="Last run"
          testId="tests-blended-headline-last-run"
          figure={ranMs !== null ? <span title={formatWhen(ranMs, now)}>{formatAgo(ranMs, now)}</span> : "—"}
        >
          {run && verdict ? (
            <>
              <p className="flex flex-wrap items-center gap-1.5">
                {tagged && runApp && <AppTag app={runApp} />}
                <Status tone={verdict.tone} label={verdict.words} size="sm" />
              </p>
              <p>
                {runSourceWords(run)} · {run.lane} · {run.branch || "no branch"} <code className="font-mono">{shortSha(run.gitCommit)}</code>
              </p>
              <Link href={testRunPath(run.project, run.runId)} className={HEADLINE_LINK}>
                Open run
              </Link>
            </>
          ) : (
            <p>No run recorded</p>
          )}
        </HeadlineCell>
      </div>
    </Card>
  );
}

const RAIL_LINK = "no-color -mr-2 inline-flex h-7 items-center gap-1 rounded-md px-2 text-meta text-ink-muted hover:bg-ink/5 hover:text-ink";

/** The newest runs across the apps: the head of the Runs page's list (the same read, so one cache entry). */
function LatestRuns({ shown, scope, apps, groupPath }: { shown: readonly string[]; scope: BlendScope; apps: ReadonlyMap<string, SeveralApp>; groupPath: (page: ConsolePage) => string }) {
  const list = useTestRunsAcross(shown);
  const rows = useHeldRuns(list.data?.pages, apps);
  const now = list.dataUpdatedAt;
  return (
    <Section
      title="Latest runs"
      testId="tests-blended-latest-runs"
      action={
        <GroupLink href={groupPath({ kind: "tests-runs" })} className={RAIL_LINK}>
          All runs
        </GroupLink>
      }
    >
      <ListState list={list} scope={scope} page={{ kind: "tests-runs" }} noun="runs" denied={RUNS_DENIED}>
        {rows.length === 0 ? (
          <p className="text-ui text-ink-muted">No run recorded yet.</p>
        ) : (
          <RunsTable
              rows={rows.slice(0, OVERVIEW_RUNS)}
              envName={NO_ENV_NAMES}
              runHref={(run) => testRunPath(run.project, run.runId)}
              tag={blendTagged(scope) ? (run) => tagOf(apps)(run.project) : undefined}
              ariaLabel="Latest test runs across apps"
              now={now}
              hasMore={false}
              loadingMore={false}
              onLoadMore={() => undefined}
              moreError={null}
            />
        )}
      </ListState>
    </Section>
  );
}

/** The flakiest tests across the apps: the head of the Flaky page's All tab (the same read). */
function LatestFlakes({ shown, scope, apps, groupPath }: { shown: readonly string[]; scope: BlendScope; apps: ReadonlyMap<string, SeveralApp>; groupPath: (page: ConsolePage) => string }) {
  const list = useFlakyTestsAcross(shown);
  const all = useHeldFlakes(list.data?.pages, apps);
  const rows = useMemo(() => all.slice(0, OVERVIEW_FLAKES), [all]);
  const details = useFlakeDetails(rows);
  return (
    <Section
      title="Flaky tests"
      testId="tests-blended-flaky"
      action={
        <GroupLink href={groupPath({ kind: "tests-flaky" })} className={RAIL_LINK}>
          Triage
        </GroupLink>
      }
    >
      <ListState list={list} scope={scope} page={{ kind: "tests-flaky" }} noun="flaky tests" denied={FLAKY_DENIED}>
        {rows.length === 0 ? (
          <p className="text-ui text-ink-muted" data-testid="tests-blended-flaky-none">
            Nothing failed and then passed on the same code in the last 30 days.
          </p>
        ) : (
          <Card padding="none" className="overflow-hidden" data-testid="tests-blended-flaky-list">
            <FlakyListHead />
            <FlakyRows rows={rows} details={details} apps={apps} tagged={blendTagged(scope)} now={list.dataUpdatedAt} />
          </Card>
        )}
      </ListState>
    </Section>
  );
}

// ── Tests › Coverage ────────────────────────────────────────────────────────

/** Coverage across the apps in scope: the totals per language, then the lowest-covered packages and files. */
export function TestsBlendedCoveragePage(props: BlendedPageProps) {
  const scope = useBlendScope(props, TESTS_BLEND);
  const shown = useShownApps(scope);
  const portfolio = useTestPortfolio(shown);
  return (
    <div className="min-w-0 space-y-6" data-testid="tests-coverage-blended">
      <BlendHeader title="Coverage" scope={scope} meta={<span className="text-meta text-ink-muted">the newest report on each app&apos;s default branch, generated code left out</span>} />
      {scope.shown.length === 0 || !shown ? (
        <NothingShown scope={scope} />
      ) : (
        <PortfolioState portfolio={portfolio} scope={scope} page={props.page} subject="these apps' coverage">
          {(data) => <CoverageBody data={data} scope={scope} />}
        </PortfolioState>
      )}
    </div>
  );
}

/** An app with a coverage report, and the commit it was taken at: whose listing the page reads. */
interface ReportApp extends SeveralApp {
  commit: string;
}

function CoverageBody({ data, scope }: { data: TestPortfolio; scope: BlendScope }) {
  const rows = useMemo(() => rowsByProject(data), [data]);
  const reported = useMemo(
    () =>
      scope.shown.flatMap((candidate): ReportApp[] => {
        const commit = rows.get(candidate.app)?.latest?.gitCommit;
        return commit && rows.get(candidate.app)!.coverage.length > 0 ? [{ ...candidate, commit }] : [];
      }),
    [scope.shown, rows]
  );
  const unreported = scope.shown.filter((candidate) => rows.has(candidate.app) && !reported.some((r) => r.key === candidate.key));
  const notIncluded = scope.shown.filter((candidate) => !rows.has(candidate.app));
  const { totals } = data;
  return (
    <div className="space-y-6">
      <div className="space-y-2">
        <Card padding="none" data-testid="tests-coverage-blended-totals">
          <div className="grid grid-cols-1 divide-y divide-border-subtle sm:grid-cols-2 sm:divide-y-0 lg:grid-cols-4 lg:divide-x">
            {totals.coverage.map((coverage) => (
              <HeadlineCell
                key={`${coverage.lang}/${coverage.granularity}`}
                label={coverageName(coverage)}
                testId={`tests-coverage-blended-total-${coverage.lang}-${coverage.granularity}`}
                primary
                figure={formatPercent(coverage.combined.percent)}
              >
                <p>{coverageCounts(coverage)} covered</p>
                <p>across {plural(coverage.projects, "app")}</p>
              </HeadlineCell>
            ))}
            <HeadlineCell label="Apps with a report" testId="tests-coverage-blended-reported" figure={`${count(totals.projectsWithReport)} of ${count(totals.projects)}`} />
          </div>
        </Card>
        <NoRunsLine apps={unreported} what="No coverage report yet" />
        <NotIncludedLine apps={notIncluded} />
      </div>
      {reported.length > 0 && <LowestCovered apps={reported} tagged={blendTagged(scope)} />}
    </div>
  );
}

/** One app's root listing at its newest report: its packages (and the files at its root), each with its figure. */
function useRootCoverage(app: SeveralApp): { tree: CoverageTree | undefined; error: unknown; loading: boolean } {
  const { commit } = app as ReportApp;
  const query = useCoverage(app.app, { target: { gitCommit: commit }, path: "" });
  return { tree: query.data, error: query.error, loading: query.isLoading };
}

type CoverageRow = { app: SeveralApp; node: CoverageNode; percent: number } & Record<string, unknown>;

/**
 * The lowest-covered packages and files across the apps (each app's own listing: no read takes several), each opening its app's tree there;
 * `tagged`: an App column first (blendTagged).
 */
function LowestCovered({ apps, tagged }: { apps: readonly ReportApp[]; tagged: boolean }) {
  const fan = useFanOut(apps, useRootCoverage, { page: { kind: "tests-coverage" } });
  const failed = apps.filter((candidate) => !!fan.results.get(candidate.app)?.error && !fan.results.get(candidate.app)?.tree);
  const ranked = useMemo(() => {
    const out: CoverageRow[] = [];
    for (const candidate of apps) {
      for (const node of fan.results.get(candidate.app)?.tree?.children ?? []) {
        if (node.combined && node.combined.statements > 0) out.push({ app: candidate, node, percent: node.combined.percent });
      }
    }
    return out.sort((a, b) => a.percent - b.percent || b.node.combined!.statements - a.node.combined!.statements || a.node.path.localeCompare(b.node.path));
  }, [apps, fan.results]);
  const loading = apps.some((candidate) => fan.results.get(candidate.app)?.loading !== false);
  const columns: DataTableColumn<CoverageRow>[] = [
    ...(tagged ? [{ key: "app", header: "App", render: (_: unknown, { app }: CoverageRow) => <AppTag app={app} /> } satisfies DataTableColumn<CoverageRow>] : []),
    {
      key: "name",
      header: "Package or file",
      className: "w-full max-w-0",
      render: (_, { node }) => (
        <span className="flex min-w-0 items-center gap-2">
          {KIND_ICON[node.kind]}
          <span className="truncate font-mono text-code text-ink" title={node.path}>
            {node.path}
          </span>
        </span>
      ),
    },
    { key: "statements", header: "Statements", numeric: true, render: (_, { node }) => compactCount(node.combined?.statements ?? 0) },
    { key: "combined", header: "Combined", numeric: true, render: (_, { percent }) => <Meter percent={percent} color="--chart-1" label="Covered by any lane" /> },
  ];
  return (
    <Section title="Lowest coverage" testId="tests-coverage-blended-lowest">
      {fan.probes}
      <p className="text-meta text-ink-muted">
        Packages and files of every app&apos;s newest report, lowest first
        {ranked.length > LOWEST_SHOWN ? `: the ${LOWEST_SHOWN} lowest of ${count(ranked.length)}` : ""}. Each opens its app&apos;s coverage tree.
      </p>
      {failed.length > 0 && <Note testId="tests-coverage-blended-failed">Coverage could not be read for {names(failed)}.</Note>}
      {loading && ranked.length === 0 ? (
        <LoadingCard testId="tests-coverage-blended-loading" />
      ) : (
        <Card padding="none" className="overflow-hidden">
          <DataTable<CoverageRow>
            flush
            stacked
            columns={columns}
            data={ranked.slice(0, LOWEST_SHOWN)}
            getRowKey={({ app, node }) => `${app.app}/${node.path}`}
            getRowHref={({ app, node }) => withSearch(testsPath(app.app, "coverage"), { path: node.path })}
            getRowLabel={({ app, node, percent }) => `${app.name}: ${node.path}, ${formatPercent(percent)} covered`}
            getRowProps={({ app, node }) => ({ "data-testid": "tests-coverage-blended-row", "data-project": app.app, "data-path": node.path })}
            emptyMessage="Nothing in these reports has coverage."
            ariaLabel="Lowest-covered packages and files across apps"
            paginated={false}
          />
        </Card>
      )}
    </Section>
  );
}

// ── Tests › Runs ────────────────────────────────────────────────────────────

/** The Runs filters a list across apps takes: every one but the release and the environment (each one app's). */
function acrossRunsSearch(raw: Record<string, unknown>): RunsSearch {
  const { environment: _environment, release: _release, ...rest } = pickRunsSearch(raw);
  return rest;
}

/** Every app's recorded runs in one list, newest first, tagged, paged by the server. */
export function TestsBlendedRunsPage(props: BlendedPageProps) {
  const scope = useBlendScope(props, TESTS_BLEND);
  const shown = useShownApps(scope);
  const apps = useAppsByName(scope);
  const raw = useSearch({ strict: false }) as Record<string, unknown>;
  const search = useMemo(() => acrossRunsSearch(raw), [raw]);
  const onSearch = useOwnSearch<RunsSearch>(RUNS_SEARCH_KEYS);
  const filters = useMemo(() => runsFiltersOf(undefined, search), [search]);
  const list = useTestRunsAcross(shown, filters);
  const rows = useHeldRuns(list.data?.pages, apps);
  const totalCount = list.data?.pages[0]?.totalCount ?? null;
  const filterCount = activeRunsFilterCount(search);
  return (
    <div className="min-w-0 space-y-4" data-testid="tests-runs-blended">
      <BlendHeader
        title="Runs"
        scope={scope}
        meta={
          <span className="text-meta text-ink-muted" data-testid="tests-runs-blended-count">
            {totalCount === null ? "newest first" : `${plural(totalCount, "run")}, newest first`}
          </span>
        }
      />
      {scope.shown.length === 0 || !shown ? (
        <NothingShown scope={scope} />
      ) : (
        <ListState list={list} scope={scope} page={props.page} noun="runs" denied={RUNS_DENIED}>
          {rows.length === 0 && filterCount === 0 ? (
            <NoRunsLine apps={scope.shown} />
          ) : (
            <div className="space-y-3">
              <RunsFilters search={search} onSearch={onSearch} environments={[]} lanes={rows.map((run) => run.lane)} across />
              {rows.length === 0 ? (
                <StateFrame
                  testId="tests-runs-blended-no-match"
                  icon={null}
                  title="No runs match these filters"
                  actions={
                    <Button variant="outline" size="sm" onClick={() => onSearch({})}>
                      Clear filters
                    </Button>
                  }
                >
                  <p>Other runs exist in these apps.</p>
                </StateFrame>
              ) : (
                <RunsTable
                  rows={rows}
                  envName={NO_ENV_NAMES}
                  runHref={(run) => testRunPath(run.project, run.runId)}
                  tag={blendTagged(scope) ? (run) => tagOf(apps)(run.project) : undefined}
                  ariaLabel="Recorded test runs across apps"
                  now={list.dataUpdatedAt}
                  hasMore={!!list.hasNextPage}
                  loadingMore={list.isFetchingNextPage}
                  onLoadMore={() => void list.fetchNextPage()}
                  moreError={list.isFetchNextPageError ? list.error : null}
                />
              )}
            </div>
          )}
        </ListState>
      )}
    </div>
  );
}

// ── Tests › Flaky tests ─────────────────────────────────────────────────────

const STATE_EMPTY: Record<NonNullable<FlakySearch["state"]>, string> = {
  suspected: "No test in these apps has a single confirmed flake waiting to be acted on.",
  flaky: "No test in these apps flaked on two or more commits in the last 30 days.",
  quarantined: "No test in these apps is quarantined on its default branch.",
  fixed: "No flaky test in these apps has gone 14 days without a flake since its file changed.",
};

const EVERY_STATE = {};

/** Every app's flaky tests in one list, by flake rate, tagged, with the state tabs. */
export function TestsBlendedFlakyPage(props: BlendedPageProps) {
  const scope = useBlendScope(props, TESTS_BLEND);
  const shown = useShownApps(scope);
  const apps = useAppsByName(scope);
  const raw = useSearch({ strict: false }) as Record<string, unknown>;
  const search = useMemo(() => pickFlakySearch(raw), [raw]);
  const onSearch = useOwnSearch<FlakySearch>(FLAKY_SEARCH_KEYS);
  const stateFilter = useMemo(() => (search.state ? { state: search.state } : EVERY_STATE), [search.state]);
  const list = useFlakyTestsAcross(shown, stateFilter);
  // Every state, for the counts line and the tabs (the same read as the list when no tab is chosen).
  const every = useFlakyTestsAcross(shown, EVERY_STATE);
  // The server's counts per state across the apps (the Overview's read).
  const portfolio = useTestPortfolio(shown);
  const rows = useHeldFlakes(list.data?.pages, apps);
  const all = useHeldFlakes(every.data?.pages, apps);
  const listed = useMemo(() => [...all, ...rows], [all, rows]);
  const details = useFlakeDetails(listed);
  const totals = portfolio.data?.totals;
  const now = list.dataUpdatedAt || Date.now();
  return (
    <div className="min-w-0 space-y-5" data-testid="tests-flaky-blended">
      <BlendHeader title="Flaky tests" scope={scope} meta={<span className="text-meta text-ink-muted">failed and then passed on the same code, last 30 days</span>} />
      {scope.shown.length === 0 || !shown ? (
        <NothingShown scope={scope} />
      ) : (
        <ListState list={list} scope={scope} page={props.page} noun="flaky tests" denied={FLAKY_DENIED}>
          <SummaryStrip summary={totals} all={all} details={details} now={now} />
          <StateTabs search={search} onSearch={onSearch} counts={stateCounts(totals, all)} />
          {rows.length === 0 ? (
            search.state ? (
              <StateFrame
                testId="tests-flaky-blended-no-match"
                icon={null}
                title={`No ${FLAKY_STATE_FILTER_LABEL[search.state].toLowerCase()} tests`}
                actions={
                  <Button variant="outline" size="sm" onClick={() => onSearch({})}>
                    Show all
                  </Button>
                }
              >
                <p>{STATE_EMPTY[search.state]}</p>
              </StateFrame>
            ) : (
              <StateFrame testId="tests-flaky-blended-none" icon={null} title="No flaky tests">
                <p>Nothing failed and then passed on the same code in these apps in the last 30 days.</p>
              </StateFrame>
            )
          ) : (
            <Card padding="none" className="overflow-hidden" data-testid="tests-flaky-blended-list">
              <FlakyListHead />
              <FlakyRows rows={rows} details={details} apps={apps} tagged={blendTagged(scope)} now={now} />
              <MoreButton
                hasMore={!!list.hasNextPage}
                loading={list.isFetchingNextPage}
                failed={list.isFetchNextPageError}
                onLoad={() => void list.fetchNextPage()}
                noun="tests"
                testId="tests-flaky-blended-more"
              />
            </Card>
          )}
          <HostHealth loading={false} />
        </ListState>
      )}
    </div>
  );
}
