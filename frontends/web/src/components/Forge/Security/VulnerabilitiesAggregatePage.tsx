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
 * projects is two exposures. A project's own page lists the findings per
 * environment and opens each advisory, which a hint says.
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
import type { VulnPortfolio, VulnPortfolioProject } from "@/services/controlPlane/vulnerabilities/types";
import { cn } from "@/lib/utils";

import { AggregatePage, ProjectBreakdown, type BreakdownColumn, type ProjectAccess } from "../Console/aggregate/AggregatePage";
import { DrillDownHint } from "../Console/aggregate/DrillDownHint";
import type { AggregatePageProps } from "../Console/aggregate/registry";
import type { SeveralApp } from "../Console/severalProjects";
import { StateFrame } from "../Observability/ObsStates";
import { portfolioProjects } from "../Tests/portfolioModel";
import { VulnError } from "./VulnStates";
import { coverageWords, inProdTotal, portfolioRowsByProject, rankByExposure, vulnTotals } from "./vulnPortfolioModel";

const RowsContext = createContext<ReadonlyMap<string, VulnPortfolioProject>>(new Map());

const COLUMNS: readonly BreakdownColumn[] = [
  { header: "Critical", align: "end", track: "minmax(0,0.7fr)" },
  { header: "High", align: "end", track: "minmax(0,0.7fr)" },
  { header: "Medium", align: "end", track: "minmax(0,0.7fr)" },
  { header: "Low", align: "end", track: "minmax(0,0.7fr)" },
  { header: "In prod", align: "end", track: "minmax(0,0.7fr)" },
  { header: "Known exploited", align: "end", track: "minmax(0,0.9fr)" },
  { header: "Fixable", align: "end", track: "minmax(0,0.7fr)" },
  { header: "Coverage", track: "minmax(0,1.6fr)" },
];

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
  return (
    <AggregatePage
      title="Vulnerabilities"
      mode={mode}
      count={apps.length}
      coverage="each finding counted once per project across the environments you can read"
      totals={data ? vulnTotals(data.totals) : undefined}
      hint={<DrillDownHint purpose="see findings per environment and their advisories" projects={apps} page={page} />}
      testId="vulnerabilities-aggregate"
    >
      <PortfolioState portfolio={portfolio}>
        <RowsContext.Provider value={rows}>
          <ProjectBreakdown
            projects={ranked}
            page={page}
            columns={COLUMNS}
            Cells={VulnCells}
            accessOf={accessOfRow(rows)}
            rowTestId={(project) => `vulnerabilities-aggregate-row-${project.key}`}
          />
        </RowsContext.Provider>
      </PortfolioState>
    </AggregatePage>
  );
}

function Figure({ value, tone }: { value: number; tone?: "danger" | "warning" }) {
  return (
    <span className={cn("text-right tabular-nums", value === 0 ? "text-ink-muted" : tone === "danger" ? "font-medium text-danger-ink" : tone === "warning" ? "font-medium text-warning-ink" : undefined)}>
      {value.toLocaleString("en-US")}
    </span>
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
      <span className="min-w-0 truncate tabular-nums" title={detail ? `${coverage.words} · ${detail}` : coverage.words} data-testid={`vulnerabilities-coverage-${project.app}`}>
        {coverage.words}
        {detail && <span className="block truncate text-meta text-ink-muted">{detail}</span>}
      </span>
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
