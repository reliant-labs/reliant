// Copyright (c) 2026 Reliant Labs

/**
 * Tests › Overview and Tests › Coverage across several projects: the
 * console's aggregate pages for `tests` and `tests-coverage`
 * (Console/aggregate/registry.ts). Both read ONE GetTestPortfolio answer
 * (hooks/test-queries.ts useTestPortfolio): a row per project on its default
 * branch, and the server's totals across them, which the pinned "All
 * projects" row shows as they are (portfolioModel.ts). Nothing is summed or
 * averaged here.
 *
 * Where they differ from one project's page, the subtitle says what one
 * project's page shows: a branch picker and the coverage trend (Overview),
 * the package and file tree (Coverage).
 *
 * The reader's access decides the page. Figures across projects merge runs
 * from every environment, so a person or token bound to some environments is
 * refused (PermissionDenied), and the page says so instead of showing part of
 * a total; one project's own page still reads what they may see. A control
 * plane from before GetTestPortfolio answers Unimplemented: totals across
 * projects are not available there, which is a state, not an error.
 */

import { createContext, useContext, useMemo, type ReactNode } from "react";
import { FlaskConical, Info, Lock } from "lucide-react";

import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Status from "@/components/forge-ui/status";
import { useTestPortfolio } from "@/hooks/test-queries";
import { testsErrorKind } from "@/services/controlPlane/tests/errors";
import type { PortfolioCoverage, PortfolioProject, PortfolioTotals, TestPortfolio } from "@/services/controlPlane/tests/types";

import { AggregatePage, ProjectBreakdown, type BreakdownColumn, type ProjectAccess } from "../Console/aggregate/AggregatePage";
import { Cell, DASH, projectsWord } from "../Console/aggregate/AggregateTable";
import type { AggregatePageProps } from "../Console/aggregate/registry";
import type { SeveralApp } from "../Console/severalProjects";
import { formatAgo, formatWhen } from "../Observability/format";
import { StateFrame } from "../Observability/ObsStates";
import {
  coverageColumns,
  coverageCounts,
  coverageKey,
  coverageName,
  languageName,
  portfolioProjects,
  rankByCoverage,
  rowsByProject,
} from "./portfolioModel";
import { formatPassRate, formatPercent, runVerdict, shortSha } from "./testsModel";
import { TestsError } from "./TestsStates";

/** What a row's cells read: the portfolio's rows, and the Coverage page's columns. */
interface PortfolioView {
  rows: ReadonlyMap<string, PortfolioProject>;
  columns: readonly PortfolioCoverage[];
  now: number;
}

const PortfolioContext = createContext<PortfolioView>({ rows: new Map(), columns: [], now: 0 });

/** Only an explicit hasRuns=false row establishes that a project has no runs. */
function accessOfRow(rows: ReadonlyMap<string, PortfolioProject>) {
  return (project: SeveralApp): ProjectAccess => {
    const row = rows.get(project.app);
    return row ? (row.hasRuns ? "ok" : "no-data") : "not-included";
  };
}

const NO_COLUMNS: readonly PortfolioCoverage[] = [];

const dash = DASH;
const count = (n: number) => n.toLocaleString("en-US");

/** When a run happened: finished, else started, else recorded. */
const ranAt = (row: PortfolioProject): number | null => row.lastRun?.finishedMs ?? row.lastRun?.startedMs ?? row.lastRun?.createdMs ?? null;

// ── Tests › Overview ────────────────────────────────────────────────────────

function testsColumns(rows: ReadonlyMap<string, PortfolioProject>): BreakdownColumn[] {
  return [
    { header: "Branch" },
    { header: "Pass rate", align: "end", sortValue: (project) => rows.get(project.app)?.passRate ?? null },
    { header: "Latest result", track: "minmax(0,1.2fr)" },
    { header: "Flaky", align: "end", track: "minmax(0,0.7fr)", sortValue: (project) => rows.get(project.app)?.flaky ?? null },
    { header: "Coverage", track: "minmax(0,1.5fr)" },
    { header: "Last run", align: "end", sortValue: (project) => { const row = rows.get(project.app); return row ? ranAt(row) : null; } },
  ];
}

/** Which rows fold: a project with no runs, or one the read left out. */
const foldLabelTests = (n: number) => `${projectsWord(n)} with no test runs`;

/** The aggregate Tests › Overview: health of every project in scope on its default branch. */
export function TestsAggregatePage({ page, apps, mode }: AggregatePageProps) {
  const portfolio = useTestPortfolio(portfolioProjects(apps, mode));
  const data = portfolio.data;
  const view = usePortfolioView(data, NO_COLUMNS);
  const columns = useMemo(() => testsColumns(view.rows), [view.rows]);
  return (
    <AggregatePage
      title="Tests"
      mode={mode}
      count={apps.length}
      coverage="each on its default branch"
      more="One project's page picks a branch and shows its coverage trend over recent commits."
      testId="tests-aggregate"
    >
      <PortfolioState portfolio={portfolio} subject="these projects' tests">
        <PortfolioContext.Provider value={view}>
          <ProjectBreakdown
            projects={apps}
            page={page}
            columns={columns}
            Cells={TestsCells}
            accessOf={accessOfRow(view.rows)}
            rowTestId={(project) => `tests-aggregate-row-${project.key}`}
            total={data && <TestsTotals totals={data.totals} />}
            totalSub={data && `${count(data.totals.projectsWithRuns)} of ${projectsWord(data.totals.projects)} with test runs`}
            foldLabel={foldLabelTests}
          />
        </PortfolioContext.Provider>
      </PortfolioState>
    </AggregatePage>
  );
}

/** A project's latest result: its newest report's counts, else its newest run's verdict. */
function latestResult(row: PortfolioProject): { words: string; tone: "success" | "danger" | "neutral" } | null {
  const totals = row.latest?.totals;
  if (totals && totals.failed > 0) return { words: `${totals.failed.toLocaleString("en-US")} failing`, tone: "danger" };
  if (totals && totals.passed > 0) return { words: "Passing", tone: "success" };
  return row.lastRun ? runVerdict(row.lastRun) : null;
}

/** A language as a coverage cell names it beside its figure: "Go", "TS". */
const LANG_SHORT: Record<string, string> = { go: "Go", ts: "TS", typescript: "TS", js: "JS", javascript: "JS", py: "Py", python: "Py", rb: "Ruby", rs: "Rust" };
const langShort = (lang: string) => LANG_SHORT[lang.toLowerCase()] ?? languageName(lang);

/** Coverage, one figure per language: "Go 71.2% · TS 64.0%" ("71.2%" with one language); the long names in its title. */
function coverageWords(coverage: readonly PortfolioCoverage[]): { words: string; title: string } | null {
  if (coverage.length === 0) return null;
  if (coverage.length === 1) return { words: formatPercent(coverage[0]!.combined.percent), title: coverageName(coverage[0]!) };
  return {
    words: coverage.map((c) => `${langShort(c.lang)} ${formatPercent(c.combined.percent)}`).join(" · "),
    title: coverage.map((c) => `${coverageName(c)} ${formatPercent(c.combined.percent)}`).join(", "),
  };
}

/** The pinned row: the server's totals across the projects, as they are. */
function TestsTotals({ totals }: { totals: PortfolioTotals }) {
  const failing = totals.latestTotals.failed;
  const coverage = coverageWords(totals.coverage);
  const flakyTitle = [`${count(totals.flaky)} flaky`, `${count(totals.suspected)} suspected`, `${count(totals.quarantined)} quarantined`].join(", ");
  return (
    <>
      <Cell value={dash} />
      <Cell
        align="end"
        className="font-semibold"
        value={totals.passRate === null ? dash : formatPassRate(totals.passRate)}
        sub={totals.passRate === null ? "no runs judged" : `${count(totals.passRateRuns)} ${totals.passRateRuns === 1 ? "run" : "runs"}`}
        title="Every project's passed runs over its judged runs, summed by the server"
        testId="tests-aggregate-total-pass-rate"
      />
      <Cell
        className="font-semibold"
        value={failing > 0 ? <Status tone="danger" label={`${count(failing)} failing`} size="sm" /> : totals.latestTotals.passed > 0 ? <Status tone="success" label="Passing" size="sm" /> : dash}
        sub={totals.latestTotals.passed > 0 ? `${count(totals.latestTotals.passed)} passed` : undefined}
        title={totals.latestTotals.passed > 0 ? "Passed and failing tests in each project's latest report, summed" : undefined}
      />
      <Cell align="end" className="font-semibold" value={count(totals.flaky)} sub={totals.suspected > 0 ? `+${count(totals.suspected)} suspected` : undefined} title={flakyTitle} />
      <Cell className="font-semibold" value={coverage ? coverage.words : <span className="font-normal text-ink-muted">No coverage</span>} title={coverage?.title} />
      <Cell align="end" value={dash} />
    </>
  );
}

function TestsCells({ project }: { project: SeveralApp }) {
  const { rows, now } = useContext(PortfolioContext);
  const row = rows.get(project.app);
  if (!row) return null;
  const result = latestResult(row);
  const coverage = coverageWords(row.coverage);
  const ran = ranAt(row);
  return (
    <>
      <Cell value={row.branch ? <code className="font-mono text-code">{row.branch}</code> : <span className="text-ink-muted">Every branch</span>} title={row.branch || undefined} />
      <Cell
        align="end"
        value={row.passRate === null ? dash : formatPassRate(row.passRate)}
        sub={row.passRate === null ? undefined : `${count(row.passRateRuns)} ${row.passRateRuns === 1 ? "run" : "runs"}`}
      />
      <Cell value={result ? <Status tone={result.tone} label={result.words} size="sm" /> : dash} />
      <Cell align="end" value={row.flaky === 0 ? <span className="text-ink-muted">0</span> : count(row.flaky)} />
      <Cell value={coverage ? coverage.words : <span className="text-ink-muted">No coverage</span>} title={coverage?.title} />
      <Cell align="end" value={ran === null ? dash : <span title={formatWhen(ran, now)}>{formatAgo(ran, now)}</span>} className="text-ink-muted" />
    </>
  );
}

// ── Tests › Coverage ────────────────────────────────────────────────────────

/** The aggregate Tests › Coverage: every project's newest report per language, lowest first. */
export function CoverageAggregatePage({ page, apps, mode }: AggregatePageProps) {
  const portfolio = useTestPortfolio(portfolioProjects(apps, mode));
  const data = portfolio.data;
  const columns = coverageColumns(data?.totals);
  const view = usePortfolioView(data, columns);
  const ranked = useMemo(() => rankByCoverage(apps, view.rows), [apps, view.rows]);
  const breakdown = useMemo((): readonly BreakdownColumn[] => {
    const languages =
      columns.length > 0
        ? columns.map(
            (c): BreakdownColumn => ({
              header: coverageName(c),
              align: "end",
              sortValue: (project) => view.rows.get(project.app)?.coverage.find((figure) => coverageKey(figure) === coverageKey(c))?.combined.percent ?? null,
            }),
          )
        : [{ header: "Coverage", align: "end" as const }];
    return [...languages, { header: "Report", align: "end" }];
  }, [columns, view.rows]);
  return (
    <AggregatePage
      title="Coverage"
      mode={mode}
      count={apps.length}
      coverage="the newest report on each project's default branch, generated code left out; lowest coverage first"
      more="One project's page browses its package and file tree."
      testId="tests-coverage-aggregate"
    >
      <PortfolioState portfolio={portfolio} subject="these projects' coverage">
        <PortfolioContext.Provider value={view}>
          <ProjectBreakdown
            projects={ranked}
            page={page}
            columns={breakdown}
            Cells={CoverageCells}
            accessOf={accessOfRow(view.rows)}
            rowTestId={(project) => `coverage-aggregate-row-${project.key}`}
            total={data && <CoverageTotals data={data} />}
            totalSub={data && `${count(data.totals.projectsWithReport)} of ${projectsWord(data.totals.projects)} with a report`}
            foldLabel={foldLabelTests}
          />
        </PortfolioContext.Provider>
      </PortfolioState>
    </AggregatePage>
  );
}

/** The pinned row: each (language, granularity) as the server summed it, covered over counted. */
function CoverageTotals({ data }: { data: TestPortfolio }) {
  const { totals } = data;
  return (
    <>
      {totals.coverage.length === 0 ? (
        <Cell align="end" value={<span className="text-ink-muted">No coverage</span>} />
      ) : (
        totals.coverage.map((c) => (
          <Cell key={coverageKey(c)} align="end" className="font-semibold" value={formatPercent(c.combined.percent)} sub={coverageCounts(c)} testId={`coverage-total-${c.lang}-${c.granularity}`} />
        ))
      )}
      <Cell align="end" value={dash} />
    </>
  );
}

function CoverageCells({ project }: { project: SeveralApp }) {
  const { rows, columns, now } = useContext(PortfolioContext);
  const row = rows.get(project.app);
  if (!row) return null;
  const byKey = new Map(row.coverage.map((c) => [coverageKey(c), c]));
  const updated = row.latest?.updatedMs ?? null;
  return (
    <>
      {columns.length === 0 ? (
        <Cell align="end" value={<span className="text-ink-muted">No coverage</span>} />
      ) : (
        columns.map((column) => {
          const figure = byKey.get(coverageKey(column));
          return (
            <Cell
              key={coverageKey(column)}
              align="end"
              value={figure ? formatPercent(figure.combined.percent) : dash}
              sub={figure ? coverageCounts(figure) : undefined}
              testId={`coverage-cell-${column.lang}-${column.granularity}`}
            />
          );
        })
      )}
      <Cell
        align="end"
        value={row.latest ? <code className="font-mono text-code">{shortSha(row.latest.gitCommit)}</code> : <span className="text-ink-muted">None yet</span>}
        sub={row.latest && updated !== null ? <span title={formatWhen(updated, now)}>{formatAgo(updated, now)}</span> : undefined}
      />
    </>
  );
}

// ── Shared ──────────────────────────────────────────────────────────────────

function usePortfolioView(data: TestPortfolio | undefined, columns: readonly PortfolioCoverage[]): PortfolioView {
  const rows = useMemo(() => rowsByProject(data), [data]);
  // The answer's moment: relative times are measured from when it arrived, so they do not move as rows re-render.
  return useMemo(() => ({ rows, columns, now: Date.now() }), [rows, columns]);
}

interface PortfolioRead {
  data?: TestPortfolio;
  error: unknown;
  isPending: boolean;
  isFetching: boolean;
  refetch: () => unknown;
  capped: boolean;
}

/**
 * The portfolio read's states around the breakdown: loading, the reader's
 * access, an older control plane, a failure, and notes on what the totals
 * leave out.
 */
function PortfolioState({ portfolio, subject, children }: { portfolio: PortfolioRead; subject: string; children: ReactNode }) {
  if (portfolio.error && !portfolio.data) {
    const kind = testsErrorKind(portfolio.error);
    if (kind === "denied") {
      return (
        <StateFrame testId="portfolio-denied" icon={<Lock className="h-4 w-4" />} title="Your access is limited to some environments">
          <p>
            Figures across projects merge test runs from every environment, so they need test access to the whole organization. Select one project to see the runs
            you can read there.
          </p>
        </StateFrame>
      );
    }
    if (kind === "not-configured") {
      return (
        <StateFrame testId="portfolio-unavailable" icon={<FlaskConical className="h-4 w-4" />} title="Test figures across projects aren't available here yet">
          <p>This control plane answers each project's tests on its own. Select one project to see its tests.</p>
        </StateFrame>
      );
    }
    return <TestsError error={portfolio.error} subject={subject} onRetry={() => void portfolio.refetch()} retrying={portfolio.isFetching} testId="portfolio-error" />;
  }
  if (!portfolio.data) {
    return (
      <div aria-busy="true" aria-label="Loading" data-testid="portfolio-loading">
        <SkeletonLoader variant="table-row" count={4} />
      </div>
    );
  }
  return (
    <>
      {portfolio.capped && <PortfolioNote testId="portfolio-capped">Only the first 50 of the chosen projects are counted: that is as many as one read covers.</PortfolioNote>}
      {portfolio.data.truncated && (
        <PortfolioNote testId="portfolio-truncated">Only the 50 projects with the most recent test runs are counted; other projects are not included in this read.</PortfolioNote>
      )}
      {children}
    </>
  );
}

function PortfolioNote({ children, testId }: { children: ReactNode; testId: string }) {
  return (
    <p className="flex items-center gap-2 text-meta text-ink-muted" data-testid={testId}>
      <Info className="size-3.5 shrink-0" aria-hidden="true" />
      {children}
    </p>
  );
}
