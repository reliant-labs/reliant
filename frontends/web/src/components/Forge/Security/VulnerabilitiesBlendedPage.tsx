// Copyright (c) 2026 Reliant Labs

/**
 * Security › Vulnerabilities across several apps, BLENDED
 * (dev-docs/design/group-console.md): the one-app page's layout with every
 * app in scope in it at once.
 *
 *   group summary  ONE GetVulnerabilityPortfolio read over the shown apps
 *                  (useVulnerabilityPortfolio): the server's totals, then a line
 *                  per app with its scan state in words, and per environment
 *                  in scope its release and what its findings add up to.
 *   scan notes     every environment whose findings fall short of a current,
 *                  complete scan, tagged with its app (ScanStateNote).
 *   filters        the one-app page's (VulnFilters), applied to every app.
 *   findings       ONE list across apps, most severe first (the server's
 *                  order, byServerOrder), each row tagged with its app and
 *                  opening the advisory in that app.
 *
 * The findings have no multi-app read: each app's summary and list are read
 * by its own probe (useFanOut), only for the shown apps. UNKNOWN IS NEVER
 * CLEAN, as on the one-app page: "No known vulnerabilities" is said only when
 * every shown app's environments are fully scanned against a current
 * database and nothing was found, with what a published site's SBOM leaves
 * out beside it (useSiteScripts).
 */

import { createContext, useCallback, useContext, useMemo } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import Tag from "@/components/forge-ui/tag";
import { useVulnerabilities, useVulnerabilityPortfolio, useVulnerabilitySummary } from "@/hooks/vulnerability-queries";
import { vulnErrorKind } from "@/services/controlPlane/vulnerabilities/errors";
import type { EnvVulnSummary, Finding, VulnPortfolio, VulnSummary } from "@/services/controlPlane/vulnerabilities/types";

import { AppTag, BlendHeader, blendTagged, mergeTagged, useBlendScope, useFanOut, type BlendedPageProps, type BlendScope } from "../Console/blend";
import { ENV_ALL } from "../Console/envScope";
import { consolePath } from "../Console/paths";
import type { SeveralApp } from "../Console/severalProjects";
import { formatAgo, formatWhen } from "../Observability/format";
import { ObsLoadingRows, StateFrame } from "../Observability/ObsStates";
import { FindingsTable, VulnFilters, type FindingRow } from "./VulnerabilitiesPage";
import { environmentIdOf } from "./securityBlend";
import { byServerOrder } from "./vulnDataset";
import { useSiteScripts } from "./useSiteScripts";
import { ScanStateNote, VulnError, VulnNoneKnown, VulnNotScannedYet } from "./VulnStates";
import {
  activeFilterCount,
  allSiteScripts,
  deployedEnvs,
  filtersOf,
  noFindingsWords,
  pickVulnSearch,
  scopeTrust,
  SEVERITY_LABEL,
  totalFindings,
  untrustedEnvs,
  VULN_SEARCH_KEYS,
  type ScopeTrust,
  type SiteScripts,
  type VulnSearch,
} from "./vulnModel";
import { countsTotal, scanWords } from "./vulnPortfolioModel";

/** What every app's probe reads by: the page's filters and environment. */
const FindingsScope = createContext<{ search: VulnSearch; env: string }>({ search: {}, env: ENV_ALL });

/** One app's findings, as its own page reads them: the summary first, then the list unless nothing is scanned. */
export interface AppFindings {
  summary: VulnSummary | undefined;
  summaryError: unknown;
  trust: ScopeTrust | null;
  /** By release: what the SBOMs of one without findings leave out. */
  scripts: ReadonlyMap<string, SiteScripts>;
  rows: readonly Finding[];
  /** The list has not answered for this view yet. */
  listPending: boolean;
  listError: unknown;
  hasMore: boolean;
  fetchingMore: boolean;
  fetchMore: () => unknown;
  retry: () => unknown;
}

const NO_FINDINGS: readonly Finding[] = [];

/** A probe's read: memoised field by field (useFanOut). */
function useAppFindings(app: SeveralApp): AppFindings {
  const { search, env } = useContext(FindingsScope);
  const environmentId = environmentIdOf(app, env);
  const summary = useVulnerabilitySummary(app.app, environmentId);
  const trust = summary.data ? scopeTrust(summary.data.environments, summary.data.database?.stale ?? false) : null;
  const scripts = useSiteScripts(app.app, summary.data?.environments, summary.data?.database?.stale ?? false);
  const nothingScanned = trust === "not-scanned-yet" && activeFilterCount(search) === 0;
  const list = useVulnerabilities(app.app, summary.data && !nothingScanned ? filtersOf(environmentId, search) : null);
  const rows = useMemo(() => list.data?.pages.flatMap((page) => page.findings) ?? NO_FINDINGS, [list.data]);
  const listPending = !!summary.data && !nothingScanned && (list.isPending || (list.isPlaceholderData && rows.length === 0));
  const listError = list.error && !list.data ? list.error : null;
  const { refetch: refetchSummary } = summary;
  const { refetch: refetchList, fetchNextPage } = list;
  const retry = useCallback(() => (summary.error ? refetchSummary() : refetchList()), [summary.error, refetchSummary, refetchList]);
  return useMemo(
    () => ({
      summary: summary.data,
      summaryError: summary.error && !summary.data ? summary.error : null,
      trust,
      scripts,
      rows,
      listPending,
      listError,
      hasMore: !!list.hasNextPage,
      fetchingMore: list.isFetchingNextPage,
      fetchMore: fetchNextPage,
      retry,
    }),
    [summary.data, summary.error, trust, scripts, rows, listPending, listError, list.hasNextPage, list.isFetchingNextPage, fetchNextPage, retry]
  );
}

/** The search with the page's own filters dropped: the shell's (projects, group, only, env, range) stay. */
function withoutFilters(prev: Record<string, unknown>): Record<string, unknown> {
  const next = { ...prev };
  for (const key of VULN_SEARCH_KEYS) delete next[key];
  return next;
}

export function VulnerabilitiesBlendedPage(props: BlendedPageProps) {
  const scope = useBlendScope(props);
  const raw = useSearch({ strict: false }) as Record<string, unknown>;
  const search = useMemo(() => pickVulnSearch(raw), [raw]);
  const navigate = useNavigate();
  const onSearch = useCallback(
    (next: VulnSearch) => void navigate({ to: ".", search: (prev: Record<string, unknown>) => ({ ...withoutFilters(prev), ...next }), replace: true } as never),
    [navigate]
  );
  const probeScope = useMemo(() => ({ search, env: scope.env }), [search, scope.env]);
  const fan = useFanOut(scope.shown, useAppFindings, { page: props.page });
  const names = useMemo(() => scope.shown.map((app) => app.app), [scope.shown]);
  const portfolio = useVulnerabilityPortfolio(names);

  return (
    <div className="min-w-0 space-y-4" data-testid="vulnerabilities-blended">
      <BlendHeader title="Vulnerabilities" scope={scope} />
      <FindingsScope.Provider value={probeScope}>{fan.probes}</FindingsScope.Provider>
      {scope.loading && scope.shown.length === 0 ? (
        <Card padding="none">
          <ObsLoadingRows testId="vuln-blended-loading" />
        </Card>
      ) : scope.shown.length === 0 ? null : (
        <>
          <GroupSummary scope={scope} portfolio={portfolio} results={fan.results} page={props.page} />
          <Body scope={scope} results={fan.results} pending={fan.pending} search={search} onSearch={onSearch} />
        </>
      )}
    </div>
  );
}

const SEVERITIES = ["critical", "high", "medium", "low"] as const;

/** "2 critical · 1 high", from counts. */
function countsWords(counts: EnvVulnSummary["counts"]): string {
  return SEVERITIES.filter((sev) => counts[sev] > 0)
    .map((sev) => `${counts[sev]} ${SEVERITY_LABEL[sev].toLowerCase()}`)
    .join(" · ");
}

/** One environment of one app in words, as the one-app page's ScopeCounts says it. */
function envWords(env: EnvVulnSummary, databaseStale: boolean, scripts: SiteScripts | undefined): string {
  const total = totalFindings(env.counts);
  if (env.coverage.scanned === 0) return "no findings yet";
  if (total > 0) return countsWords(env.counts) || `${total} findings`;
  return noFindingsWords(env, databaseStale, scripts);
}

interface PortfolioRead {
  data: VulnPortfolio | undefined;
  error: unknown;
  isLoading: boolean;
}

/**
 * The group summary: the portfolio's totals, then a line per app (its scan
 * state in words) with each of its environments in scope.
 */
function GroupSummary({ scope, portfolio, results, page }: { scope: BlendScope; portfolio: PortfolioRead; results: ReadonlyMap<string, AppFindings>; page: BlendedPageProps["page"] }) {
  const now = Date.now();
  const tagged = blendTagged(scope);
  const data = portfolio.data;
  const rows = useMemo(() => new Map((data?.projects ?? []).map((row) => [row.project, row])), [data]);
  const kind = portfolio.error && !data ? vulnErrorKind(portfolio.error) : null;
  const totals = data?.totals;
  const figures = totals
    ? [
        ...SEVERITIES.map((sev) => ({ label: SEVERITY_LABEL[sev], value: totals.counts[sev] })),
        { label: "In prod", value: countsTotal(totals.inProdCounts) },
        { label: "Known exploited", value: totals.kev },
        { label: "Fixable", value: totals.fixable },
        { label: "Blocking", value: totals.blocking },
      ]
    : [];
  return (
    <Card padding="none" data-testid="vuln-group-summary">
      <div className="border-b border-border-subtle px-4 py-3">
        {totals ? (
          <dl className="flex flex-wrap gap-x-6 gap-y-2" data-testid="vuln-group-totals">
            {figures.map((figure) => (
              <div key={figure.label} className="min-w-16">
                <dt className="text-meta text-ink-muted">{figure.label}</dt>
                <dd className="text-section tabular-nums text-ink">{figure.value.toLocaleString("en-US")}</dd>
              </div>
            ))}
          </dl>
        ) : portfolio.isLoading ? (
          <p className="text-meta text-ink-muted">Reading the totals…</p>
        ) : kind === "not-configured" ? (
          <p className="text-meta text-ink-muted" data-testid="vuln-group-totals-unavailable">
            Totals across apps aren&apos;t available from this control plane yet. Each app&apos;s findings are below.
          </p>
        ) : portfolio.error ? (
          <VulnError error={portfolio.error} subject="these apps' totals" testId="vuln-group-totals-error" />
        ) : null}
        {totals && (
          <p className="mt-2 text-meta text-ink-muted">Each finding counted once per app, across the environments you can read; the list below is {scope.env === ENV_ALL ? "every environment" : scope.env}.</p>
        )}
      </div>
      <ul className="divide-y divide-border-subtle">
        {scope.shown.map((app) => {
          const row = rows.get(app.app);
          const result = results.get(app.app);
          const stale = result?.summary?.database?.stale ?? data?.database?.stale ?? false;
          const envs = deployedEnvs(result?.summary?.environments ?? []);
          return (
            <li key={app.key} className="space-y-1 px-4 py-2.5" data-testid={`vuln-group-app-${app.app}`}>
              <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-ui">
                {tagged && <AppTag app={app} href={consolePath(app.app, page)} />}
                {row && row.hasData && <span className="text-ink">{countsWords(row.counts) || (countsTotal(row.counts) > 0 ? `${countsTotal(row.counts)} findings` : "no findings")}</span>}
                {row && row.kev > 0 && <Tag tone="danger">{row.kev} known exploited</Tag>}
                <span className="text-meta text-ink-muted" data-testid={`vuln-group-scan-${app.app}`}>
                  {row ? scanWords(row, data?.database?.stale) : portfolio.isLoading ? "…" : "not in the totals"}
                </span>
                {row?.lastScannedMs && (
                  <span className="ml-auto text-meta text-ink-muted" title={formatWhen(row.lastScannedMs, now)}>
                    scanned {formatAgo(row.lastScannedMs, now)}
                  </span>
                )}
              </div>
              {envs.length > 0 && (
                <ul className="flex flex-wrap gap-x-4 gap-y-0.5 pl-1 text-meta text-ink-muted">
                  {envs.map((env) => (
                    <li key={env.environmentId} data-testid={`vuln-group-env-${app.app}-${env.environmentName}`}>
                      <span className="text-ink">{env.environmentName}</span> <span className="font-mono">{env.releaseVersion}</span> · {envWords(env, stale, result?.scripts.get(env.releaseVersion))}
                    </li>
                  ))}
                </ul>
              )}
            </li>
          );
        })}
      </ul>
    </Card>
  );
}

function Body({
  scope,
  results,
  pending,
  search,
  onSearch,
}: {
  scope: BlendScope;
  results: ReadonlyMap<string, AppFindings>;
  pending: number;
  search: VulnSearch;
  onSearch: (next: VulnSearch) => void;
}) {
  const filtered = activeFilterCount(search) > 0;
  const tagged = blendTagged(scope);
  const merged = useMemo(() => mergeTagged(scope.shown, results, (result) => result.rows, byServerOrder), [scope.shown, results]);
  const rows = useMemo<FindingRow[]>(() => merged.map(({ app, item }) => ({ finding: item, app })), [merged]);
  const envName = useMemo(() => {
    const names = new Map<string, string>();
    for (const result of results.values()) for (const env of result.summary?.environments ?? []) names.set(env.environmentId, env.environmentName);
    return names;
  }, [results]);
  const entries = scope.shown.flatMap((app) => {
    const result = results.get(app.app);
    return result ? [{ app, result }] : [];
  });
  const failed = entries.filter(({ result }) => result.summaryError || result.listError);
  const notScanned = entries.filter(({ result }) => result.trust === "not-scanned-yet" && !filtered);
  const releases = [...new Set(entries.flatMap(({ result }) => deployedEnvs(result.summary?.environments ?? []).map((env) => env.releaseVersion)))];
  const loading = pending > 0 || entries.some(({ result }) => !result.summary && !result.summaryError) || entries.some(({ result }) => result.listPending);
  const sbomsHref = (app: SeveralApp, release: string) => `${consolePath(app.app, { kind: "sboms" })}?release=${encodeURIComponent(release)}`;

  if (!loading && entries.length > 0 && notScanned.length === entries.length) {
    return <VulnNotScannedYet envs={entries.flatMap(({ result }) => result.summary?.environments ?? [])} />;
  }

  const notes = entries.flatMap(({ app, result }) =>
    untrustedEnvs(result.summary?.environments ?? []).map((env) => (
      <div key={`${app.app}|${env.environmentId}`} className="space-y-1.5" data-testid={`vuln-note-${app.app}`}>
        {tagged && <AppTag app={app} />}
        <ScanStateNote env={env} database={result.summary?.database ?? null} sbomsHref={sbomsHref(app, env.releaseVersion)} />
      </div>
    ))
  );
  // Clean only when every app answered, each fully scanned against a current database.
  const allTrusted = entries.length === scope.shown.length && entries.every(({ result }) => result.trust === "trusted" && !result.listError);
  const scripts = allSiteScripts(entries.flatMap(({ result }) => [...result.scripts.values()]));
  const hasMore = entries.some(({ result }) => result.hasMore);

  return (
    <div className="space-y-3">
      {failed.map(({ app, result }) => (
        <div key={app.app} className="space-y-1.5">
          {tagged && <AppTag app={app} />}
          <VulnError error={result.summaryError ?? result.listError} subject={`${app.name}'s vulnerabilities`} onRetry={() => void result.retry()} testId={`vuln-error-${app.app}`} />
        </div>
      ))}
      {notScanned.length > 0 && (
        <p className="text-meta text-ink-muted" data-testid="vuln-not-scanned-apps">
          Not scanned yet, so their vulnerabilities are unknown, not absent: {notScanned.map(({ app }) => app.name).join(", ")}.
        </p>
      )}
      {notes}
      <VulnFilters search={search} onSearch={onSearch} releases={releases} />
      {rows.length === 0 ? (
        loading || (!filtered && allTrusted && scripts === "reading") ? (
          <Card padding="none">
            <ObsLoadingRows testId="vuln-list-loading" />
          </Card>
        ) : filtered ? (
          <StateFrame
            testId="vuln-no-match"
            icon={null}
            title="No findings match these filters"
            actions={
              <Button variant="outline" size="sm" onClick={() => onSearch({})} data-testid="vuln-no-match-clear">
                Clear filters
              </Button>
            }
          >
            <p>Other findings may exist in these apps. Exempt findings are hidden unless you show them.</p>
          </StateFrame>
        ) : allTrusted ? (
          <VulnNoneKnown database={entries[0]?.result.summary?.database ?? null} envs={[]} subject={`the releases ${scope.shown.map((app) => app.name).join(", ")} run`} scripts={scripts} />
        ) : (
          <StateFrame testId="vuln-none-in-scanned" icon={null} title="Nothing found in what was scanned">
            <p>Some of what these apps run is not fully scanned, so this is not a clean bill: their vulnerabilities are unknown.</p>
          </StateFrame>
        )
      ) : (
        <FindingsTable
          rows={rows}
          envName={envName}
          sourceOf={NO_SOURCES}
          appTag={tagged ? ({ app }) => (app ? <AppTag app={app} /> : null) : undefined}
          advisoryHref={({ finding, app }) => consolePath(app?.app ?? "", { kind: "vulnerability", advisory: finding.advisory.id })}
          hasMore={hasMore}
          loadingMore={entries.some(({ result }) => result.fetchingMore)}
          onLoadMore={() => {
            for (const { result } of entries) if (result.hasMore) void result.fetchMore();
          }}
        />
      )}
    </div>
  );
}

const NO_SOURCES: ReadonlyMap<string, never> = new Map<string, never>();
