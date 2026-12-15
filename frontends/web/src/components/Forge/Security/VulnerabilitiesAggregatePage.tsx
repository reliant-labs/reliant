// Copyright (c) 2026 Reliant Labs

/**
 * Security › Vulnerabilities across several projects: the console's aggregate
 * page for `vulnerabilities` (Console/aggregate/registry.ts), the org's
 * vulnerability portfolio. It reads ONE GetVulnerabilityPortfolio answer
 * (hooks/vulnerability-queries.ts useVulnerabilityPortfolio): a row per
 * project, its environments' current releases merged with each finding
 * counted once, and the server's totals, shown as they are
 * (portfolioModel.ts). A project whose repository's default branch is
 * scanned in CI (control-plane's RecordSourceSBOM) gets a source row under
 * its own, counted apart: a source tree is not what an environment runs.
 *
 * The reader's access decides the page. Every read needs vuln:read; a grant
 * bound to some environments reads those (a row says so), and one that
 * reads none of the projects' environments is refused (PermissionDenied).
 * A control plane without the portfolio read answers Unimplemented: figures
 * across projects are not available there, which is a state, not an error.
 * UNKNOWN IS NEVER CLEAN: a row whose releases were never scanned shows no
 * counts, never zeros.
 */

import { createContext, useContext, useMemo, type ReactNode } from "react";
import { AlertTriangle, ExternalLink, FileCode2, Info, Lock, ShieldQuestion } from "lucide-react";

import Link from "@/components/forge-ui/link";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Status from "@/components/forge-ui/status";
import { useVulnerabilityPortfolio } from "@/hooks/vulnerability-queries";
import { vulnErrorKind } from "@/services/controlPlane/vulnerabilities/errors";
import type { ScanState, SeverityCounts, VulnDatabase, VulnPortfolio, VulnPortfolioProject } from "@/services/controlPlane/vulnerabilities/types";

import { AggregatePage, BreakdownSubRow, ProjectBreakdown, type BreakdownColumn } from "../Console/aggregate/AggregatePage";
import { DrillDownHint } from "../Console/aggregate/DrillDownHint";
import type { AggregatePageProps } from "../Console/aggregate/registry";
import type { SeveralApp } from "../Console/severalProjects";
import { GettingStarted } from "../GettingStarted";
import { formatAgo, formatWhen } from "../Observability/format";
import { StateFrame } from "../Observability/ObsStates";
import {
  accessOf,
  environmentsWords,
  nothingScanned,
  PORTFOLIO_SEVERITIES,
  portfolioProjects,
  portfolioTotals,
  rowsByProject,
  safeRunUrl,
  scanWords,
  shortCommit,
  vouched,
} from "./portfolioModel";
import { SEVERITY_LABEL, VULN_DOCS_URL } from "./vulnModel";
import { VulnError } from "./VulnStates";

/** What a row's cells read: the portfolio's rows, and the moment the answer arrived. */
interface PortfolioView {
  rows: ReadonlyMap<string, VulnPortfolioProject>;
  now: number;
}

const PortfolioContext = createContext<PortfolioView>({ rows: new Map(), now: 0 });

const COUNT_TRACK = "minmax(0,0.55fr)";

const COLUMNS: readonly BreakdownColumn[] = [
  { header: "Scope", track: "minmax(0,1.5fr)" },
  ...PORTFOLIO_SEVERITIES.map((severity): BreakdownColumn => ({ header: SEVERITY_LABEL[severity], align: "end", track: COUNT_TRACK })),
  { header: "Fixable", align: "end", track: COUNT_TRACK },
  { header: "KEV", align: "end", track: COUNT_TRACK },
  { header: "Would block", align: "end", track: "minmax(0,0.7fr)" },
  { header: "Last scanned", align: "end", track: "minmax(0,1.1fr)" },
];

const dash = <span className="text-ink-muted">—</span>;

/** The aggregate Security › Vulnerabilities: every project in scope's known vulnerabilities, from one portfolio read. */
export function VulnerabilitiesAggregatePage({ page, apps, mode }: AggregatePageProps) {
  const portfolio = useVulnerabilityPortfolio(portfolioProjects(apps, mode));
  return <VulnerabilitiesPortfolio page={page} apps={apps} mode={mode} portfolio={portfolio} />;
}

/** The portfolio read as the page uses it: the hook's answer, or a test's. */
export interface PortfolioRead {
  data?: VulnPortfolio;
  error: unknown;
  isFetching: boolean;
  refetch: () => unknown;
  /** More projects were chosen than one read names: only the first 50 are counted. */
  capped: boolean;
}

/** The page over a portfolio read (VulnerabilitiesAggregatePage reads it). */
export function VulnerabilitiesPortfolio({ page, apps, mode, portfolio }: AggregatePageProps & { portfolio: PortfolioRead }) {
  const data = portfolio.data;
  const rows = useMemo(() => rowsByProject(data), [data]);
  // The answer's moment: relative times are measured from when it arrived, so they do not move as rows re-render.
  const view = useMemo(() => ({ rows, now: Date.now() }), [rows]);
  const empty = !!data && nothingScanned(data);
  return (
    <AggregatePage
      title="Vulnerabilities"
      mode={mode}
      count={apps.length}
      coverage="each finding counted once per project, across the environments you can read"
      totals={data && !empty ? portfolioTotals(data) : undefined}
      hint={<DrillDownHint purpose="filter its findings by environment, severity and fix, and open each advisory" projects={apps} page={page} />}
      testId="vuln-aggregate"
    >
      <PortfolioState portfolio={portfolio}>
        {data && empty ? (
          <PortfolioNotScanned />
        ) : (
          <>
            <DatabaseNote database={data?.database ?? null} now={view.now} />
            <PortfolioContext.Provider value={view}>
              <ProjectBreakdown
                projects={apps}
                page={page}
                columns={COLUMNS}
                Cells={ProjectCells}
                SubRows={SourceRow}
                accessOf={accessOf(view.rows)}
                rowTestId={(project) => `vuln-aggregate-row-${project.key}`}
              />
            </PortfolioContext.Provider>
          </>
        )}
      </PortfolioState>
    </AggregatePage>
  );
}

// ── Rows ────────────────────────────────────────────────────────────────────

/** A count, red when it is a critical or high finding: status colour is a count, never a fill. */
function Count({ value, alarming = false, testId }: { value: number; alarming?: boolean; testId?: string }) {
  return (
    <span className={alarming && value > 0 ? "text-right tabular-nums text-danger-ink" : "text-right tabular-nums"} data-testid={testId}>
      {value.toLocaleString("en-US")}
    </span>
  );
}

/** The four severity cells, then fixable and KEV; dashes when nothing behind them was scanned (unknown is not zero). */
function FindingCells({ counts, fixable, kev, known, testId }: { counts: SeverityCounts; fixable: number; kev: number; known: boolean; testId: string }) {
  if (!known) {
    return (
      <>
        {PORTFOLIO_SEVERITIES.map((severity) => (
          <span key={severity} className="text-right" data-testid={`${testId}-${severity}`}>
            {dash}
          </span>
        ))}
        <span className="text-right">{dash}</span>
        <span className="text-right">{dash}</span>
      </>
    );
  }
  return (
    <>
      {PORTFOLIO_SEVERITIES.map((severity) => (
        <Count key={severity} value={counts[severity]} alarming={severity === "critical" || severity === "high"} testId={`${testId}-${severity}`} />
      ))}
      <Count value={fixable} />
      <Count value={kev} alarming />
    </>
  );
}

/** When it was last scanned, and the state beside it when that state cannot vouch for the figures. */
function Freshness({ state, lastScannedMs, failingSinceMs, scanError, now }: { state: ScanState; lastScannedMs: number | null; failingSinceMs: number | null; scanError?: string; now: number }) {
  const caveat = vouched(state) ? null : scanWords(state);
  const failingTitle = state === "failed" && failingSinceMs !== null ? `Failing since ${formatWhen(failingSinceMs, now)}${scanError ? `: ${scanError}` : ""}` : scanError || undefined;
  return (
    <span className="min-w-0 text-right text-meta text-ink-muted">
      {lastScannedMs === null ? null : <span title={formatWhen(lastScannedMs, now)}>{formatAgo(lastScannedMs, now)}</span>}
      {caveat && (
        <span className="flex justify-end" title={failingTitle}>
          <Status tone={state === "failed" || state === "stale" ? "warning" : "neutral"} label={caveat} size="sm" />
        </span>
      )}
      {lastScannedMs === null && !caveat && "—"}
    </span>
  );
}

function ProjectCells({ project }: { project: SeveralApp }) {
  const { rows, now } = useContext(PortfolioContext);
  const row = rows.get(project.app);
  if (!row) return null;
  const testId = `vuln-aggregate-${project.key}`;
  if (!row.hasData) {
    // Listed for its source scan alone (the row under it): no environment it may read runs a release.
    return (
      <span className="min-w-0 truncate text-ink-muted" style={{ gridColumn: "2 / -2" }} data-testid={`${testId}-no-release`}>
        No deployed release{row.narrowed ? " you can read" : ""}
      </span>
    );
  }
  return (
    <>
      <span className="min-w-0 truncate" title={row.narrowed ? "Only the environments you can read are counted" : undefined}>
        {environmentsWords(row)}
        {row.narrowed && <span className="text-meta text-ink-muted"> · those you can read</span>}
      </span>
      <FindingCells counts={row.counts} fixable={row.fixable} kev={row.kev} known={row.coverage.scanned > 0} testId={testId} />
      {row.coverage.scanned > 0 ? <Count value={row.blocking} alarming /> : <span className="text-right">{dash}</span>}
      <Freshness state={row.scanState} lastScannedMs={row.lastScannedMs} failingSinceMs={row.failingSinceMs} now={now} />
    </>
  );
}

/** A project's current source scan, under its row: its default branch scanned in CI, counted on its own. */
function SourceRow({ project }: { project: SeveralApp }) {
  const { rows, now } = useContext(PortfolioContext);
  const source = rows.get(project.app)?.source;
  if (!source) return null;
  const testId = `vuln-aggregate-source-${project.key}`;
  const runUrl = safeRunUrl(source.runUrl);
  return (
    <BreakdownSubRow
      testId={testId}
      label={
        <>
          <FileCode2 className="size-3.5 shrink-0" aria-hidden="true" />
          <span className="min-w-0 truncate">Source scan</span>
        </>
      }
    >
      <span className="flex min-w-0 items-center gap-1.5 truncate">
        <code className="min-w-0 truncate font-mono text-code">{source.ref}</code>
        {source.commitSha && <span className="font-mono text-meta text-ink-muted">@ {shortCommit(source.commitSha)}</span>}
        {runUrl && (
          <Link href={runUrl} target="_blank" rel="noopener noreferrer" className="inline-flex shrink-0 items-center gap-0.5 text-meta" data-testid={`${testId}-run`}>
            CI run
            <ExternalLink className="size-3" aria-hidden="true" />
          </Link>
        )}
      </span>
      <FindingCells counts={source.counts} fixable={source.fixable} kev={source.kev} known={source.lastScannedMs !== null} testId={testId} />
      {/* No environment's vuln_gate applies to a source tree. */}
      <span className="text-right" title="No environment's policy applies to a source tree">
        {dash}
      </span>
      <Freshness state={source.scanState} lastScannedMs={source.lastScannedMs} failingSinceMs={source.failingSinceMs} scanError={source.scanError} now={now} />
    </BreakdownSubRow>
  );
}

// ── States ──────────────────────────────────────────────────────────────────

function PortfolioState({ portfolio, children }: { portfolio: PortfolioRead; children: ReactNode }) {
  if (portfolio.error) {
    const kind = vulnErrorKind(portfolio.error);
    if (kind === "denied") {
      return (
        <StateFrame testId="vuln-portfolio-denied" tone="error" icon={<Lock className="h-4 w-4" />} title="You can't read vulnerabilities across these projects">
          <p>
            Vulnerability findings need the <code className="font-mono text-ink">vuln:read</code> grant in this organization. No deploy grant implies it: a list
            of exploitable weaknesses is an attack map. A grant bound to some environments reads those, and yours reads none of these projects'. An organization
            admin can give it to you.
          </p>
        </StateFrame>
      );
    }
    if (kind === "not-configured") {
      return (
        <StateFrame testId="vuln-portfolio-unavailable" icon={<ShieldQuestion className="h-4 w-4" />} title="Vulnerabilities across projects aren't available here yet">
          <p>This control plane reports each project's vulnerabilities on its own. Select one project to see its findings.</p>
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
  return (
    <>
      {portfolio.capped && <PortfolioNote testId="vuln-portfolio-capped">Only the first 50 of the chosen projects are counted: that is as many as one read covers.</PortfolioNote>}
      {portfolio.data.truncated && (
        <PortfolioNote testId="vuln-portfolio-truncated">Only the 50 projects with the most recent SBOMs are counted; other projects are not included in this read.</PortfolioNote>
      )}
      {children}
    </>
  );
}

/** The scanner database the figures were computed with, and a warning when it is past its freshness bound. */
function DatabaseNote({ database, now }: { database: VulnDatabase | null; now: number }) {
  if (!database) return null;
  const scanner = [database.scanner, database.scannerVersion].filter(Boolean).join(" ");
  const built = database.builtAtMs !== null ? `a database built ${formatAgo(database.builtAtMs, now)}` : "a database of unknown age";
  if (database.stale) {
    return (
      <PortfolioNote testId="vuln-portfolio-database-stale" icon={<AlertTriangle className="size-3.5 shrink-0 text-warning-ink" aria-hidden="true" />}>
        Scanned {scanner ? `with ${scanner} ` : ""}against {built}, past its freshness bound: advisories published since are missing, so these figures are not a
        clean bill.
      </PortfolioNote>
    );
  }
  return (
    <PortfolioNote testId="vuln-portfolio-database">
      Scanned {scanner ? `with ${scanner} ` : ""}against {built}; deployed releases are rescanned daily.
    </PortfolioNote>
  );
}

/** Nothing in scope was ever scanned: what this page shows, and how a project gets onto it. Never "no vulnerabilities". */
function PortfolioNotScanned() {
  return (
    <GettingStarted
      testId="vuln-portfolio-not-scanned"
      icon={<FileCode2 className="h-4 w-4" />}
      title="No project here has been scanned yet"
      about="This page lists each project's known vulnerabilities across its environments, from the SBOM (software bill of materials) forge records for every artifact of a release, scanned by the control plane and rescanned daily."
      steps={[
        { text: "Deploy through Reliant: forge records the SBOMs when it cuts the release, and the scan follows within minutes.", command: "reliant forge env deploy <env>" },
        {
          text: "Deploying from your own CI: record the release, with the source tree's lockfiles as its SBOM.",
          command: "reliant forge release record --env <env> --version <version> --sbom-source .",
        },
      ]}
      docs={{ href: VULN_DOCS_URL, label: "How SBOMs and vulnerability scans work" }}
      projectCta={false}
    >
      <p>None of these projects runs a release with an SBOM yet, so their vulnerabilities are unknown, not absent.</p>
    </GettingStarted>
  );
}

function PortfolioNote({ children, testId, icon }: { children: ReactNode; testId: string; icon?: ReactNode }) {
  return (
    <p className="flex items-center gap-2 text-meta text-ink-muted" data-testid={testId}>
      {icon ?? <Info className="size-3.5 shrink-0" aria-hidden="true" />}
      <span className="min-w-0">{children}</span>
    </p>
  );
}
