// Copyright (c) 2026 Reliant Labs

/**
 * Security › Vulnerabilities across several projects: the console's aggregate
 * page for `vulnerabilities` (Console/aggregate/registry.ts). It reads ONE
 * GetVulnerabilityPortfolio answer (control-plane#4024; hooks/vulnerability-
 * queries.ts useVulnerabilityPortfolio): a row per project and the server's
 * totals across them, shown as they are (vulnPortfolioModel.ts).
 *
 * The counting rule is the server's (owner-approved): within a project each
 * finding counts once, deduped across its environments by (advisory,
 * package); "in prod" is a finding present, not exempt, in an environment
 * named prod or production; totals sum the projects, so one advisory in two
 * projects is two exposures. The pinned "All projects" row is the server's
 * totals. A project's own page lists the findings per environment and opens
 * each advisory, which the subtitle says.
 *
 * The reader's access decides the page. A person or token bound to some
 * environments reads those only, and the rows (and a note) say so; one who
 * may read none of the selected projects is refused (PermissionDenied). A
 * control plane from before the portfolio answers Unimplemented: figures
 * across projects are not available there, which is a state, not an error.
 * Neither state, nor a project with nothing scanned, ever reads as clean.
 */

import { createContext, useContext, useMemo, type ReactNode } from "react";
import { Info, Lock, ShieldQuestion } from "lucide-react";

import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import { useVulnerabilityPortfolio, VULN_PORTFOLIO_MAX_PROJECTS } from "@/hooks/vulnerability-queries";
import { vulnErrorKind } from "@/services/controlPlane/vulnerabilities/errors";
import type { VulnPortfolio, VulnPortfolioProject, VulnPortfolioTotals } from "@/services/controlPlane/vulnerabilities/types";
import { cn } from "@/lib/utils";

import { AggregatePage, ProjectBreakdown, type BreakdownColumn, type ProjectAccess } from "../Console/aggregate/AggregatePage";
import { Cell, projectsWord } from "../Console/aggregate/AggregateTable";
import type { AggregatePageProps } from "../Console/aggregate/registry";
import type { SeveralApp } from "../Console/severalProjects";
import { StateFrame } from "../Observability/ObsStates";
import { portfolioProjects } from "../Tests/portfolioModel";
import { VulnError } from "./VulnStates";
import { coverageWords, inProdTotal, portfolioRowsByProject, rankByExposure } from "./vulnPortfolioModel";

const RowsContext = createContext<ReadonlyMap<string, VulnPortfolioProject>>(new Map());

/** A column's figure for a project with data; null without. */
function figureOf(rows: ReadonlyMap<string, VulnPortfolioProject>, pick: (row: VulnPortfolioProject) => number) {
  return (project: SeveralApp): number | null => {
    const row = rows.get(project.app);
    return row?.hasData ? pick(row) : null;
  };
}

function columnsOf(rows: ReadonlyMap<string, VulnPortfolioProject>): BreakdownColumn[] {
  const figure = (header: string, pick: (row: VulnPortfolioProject) => number, track = "minmax(0,0.7fr)"): BreakdownColumn => ({
    header,
    align: "end",
    track,
    sortValue: figureOf(rows, pick),
  });
  return [
    figure("Critical", (row) => row.counts.critical),
    figure("High", (row) => row.counts.high),
    figure("Medium", (row) => row.counts.medium),
    figure("Low", (row) => row.counts.low),
    figure("In prod", (row) => inProdTotal(row.inProdCounts)),
    figure("Known exploited", (row) => row.kev, "minmax(0,0.95fr)"),
    figure("Fixable", (row) => row.fixable),
    { header: "Coverage", track: "minmax(0,1.7fr)" },
  ];
}

/** A row with data is `ok`; a named project with nothing the reader may read is `no-data`; one the answer left out, `not-included`. */
function accessOfRow(rows: ReadonlyMap<string, VulnPortfolioProject>) {
  return (project: SeveralApp): ProjectAccess => {
    const row = rows.get(project.app);
    return row ? (row.hasData ? "ok" : "no-data") : "not-included";
  };
}

/** The aggregate Vulnerabilities page: every project's findings in one read, most critical first. */
export function VulnerabilitiesAggregatePage({ page, apps, mode }: AggregatePageProps) {
  const portfolio = useVulnerabilityPortfolio(portfolioProjects(apps, mode, VULN_PORTFOLIO_MAX_PROJECTS));
  const data = portfolio.data;
  const rows = useMemo(() => portfolioRowsByProject(data?.projects), [data]);
  const ranked = useMemo(() => rankByExposure(apps, rows), [apps, rows]);
  const columns = useMemo(() => columnsOf(rows), [rows]);
  return (
    <AggregatePage
      title="Vulnerabilities"
      mode={mode}
      count={apps.length}
      coverage="each finding counted once per project across the environments you can read"
      more="One project's page lists its findings per environment and opens each advisory."
      testId="vulnerabilities-aggregate"
    >
      <PortfolioState portfolio={portfolio}>
        <RowsContext.Provider value={rows}>
          <ProjectBreakdown
            projects={ranked}
            page={page}
            columns={columns}
            Cells={VulnCells}
            accessOf={accessOfRow(rows)}
            rowTestId={(project) => `vulnerabilities-aggregate-row-${project.key}`}
            total={data ? <VulnTotals totals={data.totals} /> : undefined}
            totalSub={data ? `${data.totals.projectsWithData} of ${projectsWord(data.totals.projects)} scanned` : undefined}
            foldLabel={(n) => `${projectsWord(n)} with nothing scanned`}
          />
        </RowsContext.Provider>
      </PortfolioState>
    </AggregatePage>
  );
}

function Figure({ value, tone, strong }: { value: number; tone?: "danger" | "warning"; strong?: boolean }) {
  return (
    <Cell
      align="end"
      className={cn(value === 0 ? "text-ink-muted" : tone === "danger" ? "font-medium text-danger-ink" : tone === "warning" ? "font-medium text-warning-ink" : undefined, strong && value !== 0 && "font-semibold")}
      value={value.toLocaleString("en-US")}
    />
  );
}

/** The pinned row: the server's totals, each finding counted once per project and summed across them. */
function VulnTotals({ totals }: { totals: VulnPortfolioTotals }) {
  const coverage = coverageWords(totals.coverage, totals.scanState);
  return (
    <>
      <Figure value={totals.counts.critical} tone="danger" strong />
      <Figure value={totals.counts.high} tone="warning" strong />
      <Figure value={totals.counts.medium} strong />
      <Figure value={totals.counts.low} strong />
      <Figure value={inProdTotal(totals.inProdCounts)} strong />
      <Figure value={totals.kev} tone="danger" strong />
      <Figure value={totals.fixable} strong />
      <Cell
        className="font-semibold"
        value={coverage.words}
        title={coverage.caveat ? `${coverage.words} · ${coverage.caveat}` : coverage.words}
        sub={[totals.blocking > 0 ? `${totals.blocking.toLocaleString("en-US")} blocking` : null, coverage.caveat].filter(Boolean).join(" · ") || undefined}
        testId="vulnerabilities-coverage-total"
      />
    </>
  );
}

function VulnCells({ project }: { project: SeveralApp }) {
  const rows = useContext(RowsContext);
  const row = rows.get(project.app);
  if (!row) return null;
  const coverage = coverageWords(row.coverage, row.scanState);
  const detail = [coverage.caveat, row.narrowed ? "your environments only" : null].filter(Boolean).join(" · ");
  return (
    <>
      <Figure value={row.counts.critical} tone="danger" />
      <Figure value={row.counts.high} tone="warning" />
      <Figure value={row.counts.medium} />
      <Figure value={row.counts.low} />
      <Figure value={inProdTotal(row.inProdCounts)} />
      <Figure value={row.kev} tone="danger" />
      <Figure value={row.fixable} />
      <Cell value={coverage.words} sub={detail || undefined} title={detail ? `${coverage.words} · ${detail}` : coverage.words} testId={`vulnerabilities-coverage-${project.app}`} />
    </>
  );
}

interface PortfolioRead {
  data: VulnPortfolio | undefined;
  error: unknown;
  isFetching: boolean;
  refetch: () => unknown;
  capped: boolean;
}

/** The portfolio read's states around the breakdown: loading, the reader's access, an older control plane, a failure, and what the totals leave out. */
function PortfolioState({ portfolio, children }: { portfolio: PortfolioRead; children: ReactNode }) {
  if (portfolio.error && !portfolio.data) {
    const kind = vulnErrorKind(portfolio.error);
    if (kind === "denied") {
      return (
        <StateFrame testId="vuln-portfolio-denied" icon={<Lock className="h-4 w-4" />} title="You can't read these projects' vulnerabilities">
          <p>
            Findings need the <code className="font-mono text-ink">vuln:read</code> grant in this organization, or for the environments, and none of the selected projects has an
            environment you may read. An organization admin can give it to you.
          </p>
        </StateFrame>
      );
    }
    if (kind === "not-configured") {
      return (
        <StateFrame testId="vuln-portfolio-unavailable" icon={<ShieldQuestion className="h-4 w-4" />} title="Vulnerability figures across projects aren't available here yet">
          <p>This control plane answers each project's findings on its own. Select one project to see its vulnerabilities. Nothing here means these projects are clean.</p>
        </StateFrame>
      );
    }
    return <VulnError error={portfolio.error} subject="these projects' vulnerabilities" onRetry={() => void portfolio.refetch()} retrying={portfolio.isFetching} testId="vuln-portfolio-error" />;
  }
  if (!portfolio.data) {
    return (
      <div aria-busy="true" aria-label="Loading" data-testid="vuln-portfolio-loading">
        <SkeletonLoader variant="table-row" count={4} />
      </div>
    );
  }
  const { totals, truncated } = portfolio.data;
  return (
    <>
      {portfolio.capped && (
        <PortfolioNote testId="vuln-portfolio-capped">Only the first {VULN_PORTFOLIO_MAX_PROJECTS} of the chosen projects are counted: that is as many as one read covers.</PortfolioNote>
      )}
      {truncated && (
        <PortfolioNote testId="vuln-portfolio-truncated">
          Only the {VULN_PORTFOLIO_MAX_PROJECTS} projects with the most recent SBOM are counted; other projects are not included in this read.
        </PortfolioNote>
      )}
      {totals.projectsNarrowed > 0 && (
        <PortfolioNote testId="vuln-portfolio-narrowed">
          Your access covers only some environments of {totals.projectsNarrowed === 1 ? "1 project" : `${totals.projectsNarrowed} projects`}: their figures count those environments.
        </PortfolioNote>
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
