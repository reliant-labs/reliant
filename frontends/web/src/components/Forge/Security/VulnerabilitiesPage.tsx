// Copyright (c) 2025 Reliant Labs

/**
 * /forge/p/:project/security/vulnerabilities — Security › Vulnerabilities:
 * the known vulnerabilities in what the scope's environments run, from the
 * SBOMs of their releases (control-plane VulnerabilityService).
 *
 * The page answers, in order: can these findings be trusted (the summary's
 * scan state per environment, said in words when it is anything but
 * "scanned"), then what is affected (one row per advisory and package, most
 * severe first, as the server orders them). UNKNOWN IS NEVER CLEAN: before
 * any scan the page is "Not scanned yet", and "No known vulnerabilities" is
 * said only when everything in scope was scanned against a current database.
 *
 * The environment is the top bar's scope. The page's own filters are in the
 * URL (vulnModel.ts VulnSearch) and map one to one onto ListVulnerabilities'
 * optional fields. A row opens the advisory's own page.
 */

import { useCallback, useMemo, useState, type ReactNode } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import DataTable, { type DataTableColumn } from "@/components/forge-ui/data_table";
import { FilterBar, FilterChip, FilterMenu } from "@/components/forge-ui/filter_bar";
import Status from "@/components/forge-ui/status";
import Tag from "@/components/forge-ui/tag";
import { isMergedEnvId, mergedEnvName, useAppSet } from "@/hooks/appSet";
import { appOfFinding, appsOfFinding, useReleaseSboms, useVulnerabilities, useVulnerabilitySummary } from "@/hooks/vulnerability-queries";
import type { EnvVulnSummary, Finding, MinSeverity, SbomSource, SeverityCounts, VulnSummary } from "@/services/controlPlane/vulnerabilities/types";

import { MemberConsole } from "../Console/consoleAppSet";
import { useForgeConsole } from "../Console/consoleContext";
import type { SeveralApp } from "../Console/severalProjects";
import { formatAgo, formatWhen } from "../Observability/format";
import { ObsLoadingRows, StateFrame } from "../Observability/ObsStates";
import { PatchActions } from "./PatchActions";
import { SecurityFrame, useSecurityScope, type SecurityScope } from "./securityScope";
import { ScanStateNote, VulnError, VulnNoneKnown, VulnNotScannedYet } from "./VulnStates";
import {
  activeFilterCount,
  deployedEnvs,
  envVouchedClean,
  filtersOf,
  fixLabel,
  formatEpss,
  pickVulnSearch,
  releaseTrust,
  scopeTrust,
  sbomSourceLabel,
  SEVERITY_LABEL,
  SEVERITY_TONE,
  totalFindings,
  untrustedEnvs,
  type ReleaseTrust,
  type VulnSearch,
} from "./vulnModel";
import { patchPlan, type VulnPatchAccess } from "./vulnPatchModel";
import { useVulnPatchAccess } from "./vulnPatchRuntime";

const SUBTITLE = "Known vulnerabilities in what each environment runs, from the SBOMs of its releases.";

export function VulnerabilitiesPage() {
  const { href, forgeProject, projectId } = useForgeConsole();
  const resolved = useSecurityScope("vulnerability findings");
  const patchAccess = useVulnPatchAccess(forgeProject, projectId);
  const raw = useSearch({ strict: false }) as Record<string, unknown>;
  const search = useMemo(() => pickVulnSearch(raw), [raw]);
  const navigate = useNavigate();
  const onSearch = useCallback(
    (next: VulnSearch) =>
      void navigate({
        to: ".",
        // Only the scope survives from the old search: every filter is the new view's.
        search: (prev: Record<string, unknown>) => ({ env: prev.env as string | undefined, ...next }),
        replace: true,
      }),
    [navigate]
  );
  return (
    <SecurityFrame title="Vulnerabilities" subtitle={SUBTITLE} testId="console-vulnerabilities">
      {"blocked" in resolved ? (
        resolved.blocked
      ) : (
        <VulnerabilitiesView
          scope={resolved.scope}
          search={search}
          onSearch={onSearch}
          advisoryHref={(id, app) => href({ kind: "vulnerability", advisory: id }, undefined, app)}
          sbomsHref={(release) => href({ kind: "sboms" }, release ? { release } : {})}
          patch={{ access: patchAccess }}
        />
      )}
    </SecurityFrame>
  );
}

export interface VulnerabilitiesViewProps {
  scope: SecurityScope;
  search: VulnSearch;
  onSearch: (next: VulnSearch) => void;
  /** `app`: the app the finding is in, over a set of apps (hooks/appSet.tsx); undefined for the console's own. */
  advisoryHref: (advisoryId: string, app?: string) => string;
  sbomsHref: (release?: string) => string;
  /** Offer Patch and Patch with agent on a selection of findings; absent, the table is not selectable. */
  patch?: { access: VulnPatchAccess };
}

/** The page below its header, free of the console: what tests and the preview render. */
export function VulnerabilitiesView({ scope, search, onSearch, advisoryHref, sbomsHref, patch }: VulnerabilitiesViewProps) {
  const summary = useVulnerabilitySummary(scope.project, scope.environmentId);

  if (summary.isLoading) {
    return (
      <Card padding="none">
        <ObsLoadingRows testId="vuln-loading" />
      </Card>
    );
  }
  if (summary.error || !summary.data) {
    return <VulnError error={summary.error} subject="this project's vulnerabilities" onRetry={() => void summary.refetch()} retrying={summary.isFetching} />;
  }
  return <Findings scope={scope} summary={summary.data} search={search} onSearch={onSearch} advisoryHref={advisoryHref} sbomsHref={sbomsHref} patch={patch} />;
}

function Findings({ scope, summary, search, onSearch, advisoryHref, sbomsHref, patch }: VulnerabilitiesViewProps & { summary: VulnSummary }) {
  const envs = summary.environments;
  const deployed = deployedEnvs(envs);
  const trust = scopeTrust(envs, summary.database?.stale ?? false);
  const filtered = activeFilterCount(search) > 0;
  const envName = useMemo(() => new Map(envs.map((env) => [env.environmentId, env.environmentName])), [envs]);

  // The releases in scope: the scope's current ones, or the one the URL names. Their artifacts say where
  // each SBOM came from (a lockfile is labelled) and why a failing scan fails.
  const releases = useMemo(() => {
    if (search.release) return [{ version: search.release, environmentId: scope.environmentId }];
    const seen = new Map<string, { version: string; environmentId?: string }>();
    for (const env of deployed) if (!seen.has(env.releaseVersion)) seen.set(env.releaseVersion, { version: env.releaseVersion, environmentId: env.environmentId });
    return [...seen.values()];
  }, [deployed, search.release, scope.environmentId]);
  const releaseReads = useReleaseSboms(scope.project, releases);
  const sourceOf = useMemo(() => {
    const map = new Map<string, SbomSource>();
    for (const read of releaseReads) for (const artifact of read.data?.artifacts ?? []) if (artifact.source) map.set(artifact.artifactName, artifact.source);
    return map;
  }, [releaseReads]);
  const readOf = (version: string) => releaseReads[releases.findIndex((r) => r.version === version)];
  const artifactsOf = (version: string) => readOf(version)?.data?.artifacts;

  const nothingScanned = trust === "not-scanned-yet" && !filtered;
  const list = useVulnerabilities(scope.project, nothingScanned ? null : filtersOf(scope.environmentId, search));
  const rows = useMemo(() => list.data?.pages.flatMap((page) => page.findings) ?? [], [list.data]);
  const findingRows = useMemo(() => rows.map((finding) => ({ finding })), [rows]);

  const untrusted = untrustedEnvs(envs);
  const noteOf = (env: EnvVulnSummary) => (
    <ScanStateNote key={env.environmentId} env={env} database={summary.database} artifacts={artifactsOf(env.releaseVersion)} sbomsHref={sbomsHref(env.releaseVersion)} />
  );

  if (nothingScanned) {
    return (
      <div className="space-y-3">
        <VulnNotScannedYet envs={envs} />
        {untrusted.filter((env) => env.scanState === "failed").map(noteOf)}
      </div>
    );
  }

  // An empty answer is clean only when what it covers is vouched for: the scope's summary, or — for a
  // release named in the URL — a successful read of that release with every one of its artifacts
  // scanned against a current database. Anything else is loading, an error or unknown; never clean.
  const namedRelease = search.release ? readOf(search.release) : undefined;
  const emptyVerdict: ReleaseTrust = search.release ? releaseTrust(namedRelease) : trust === "trusted" ? "trusted" : "unknown";

  return (
    <div className="space-y-3">
      <ScopeCounts envs={deployed} databaseStale={summary.database?.stale ?? false} findings={!filtered && !list.hasNextPage && list.data ? rows : undefined} envName={envName} />
      {untrusted.map(noteOf)}
      <VulnFilters search={search} onSearch={onSearch} releases={[...new Set(deployed.map((env) => env.releaseVersion))]} />
      {/* No answer for this view yet, or only the previous view's (a placeholder): an empty one says nothing. */}
      {list.isPending || (list.isPlaceholderData && rows.length === 0) ? (
        <Card padding="none">
          <ObsLoadingRows testId="vuln-list-loading" />
        </Card>
      ) : list.error && !list.data ? (
        <VulnError error={list.error} subject={search.release ? `release ${search.release}` : "the findings"} onRetry={() => void list.refetch()} retrying={list.isFetching} />
      ) : rows.length === 0 ? (
        filtered && !(search.release && activeFilterCount(search) === 1) ? (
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
            <p>Other findings may exist in scope. Exempt findings are hidden unless you show them.</p>
          </StateFrame>
        ) : emptyVerdict === "trusted" ? (
          <VulnNoneKnown
            database={list.data?.pages[0]?.database ?? summary.database}
            envs={deployed}
            subject={search.release ? `release ${search.release}` : undefined}
          />
        ) : emptyVerdict === "loading" ? (
          <Card padding="none">
            <ObsLoadingRows testId="vuln-release-loading" />
          </Card>
        ) : emptyVerdict === "error" ? (
          <VulnError
            error={namedRelease?.error ?? null}
            subject={`release ${search.release}`}
            onRetry={() => void namedRelease?.refetch()}
            retrying={namedRelease?.isFetching}
            testId="vuln-release-error"
          />
        ) : (
          <StateFrame testId="vuln-none-in-scanned" icon={null} title="Nothing found in what was scanned">
            <p>
              {search.release ? `Not every artifact of release ${search.release} has an SBOM scanned against a current database` : "Some of what runs in scope is not fully scanned"}, so this
              is not a clean bill: its vulnerabilities are unknown.
            </p>
          </StateFrame>
        )
      ) : (
        <FindingsTable
          rows={findingRows}
          patch={patch ? { access: patch.access, env: scope.environmentId ? (envName.get(scope.environmentId) ?? (isMergedEnvId(scope.environmentId) ? mergedEnvName(scope.environmentId) : null)) : null } : undefined}
          envName={envName}
          sourceOf={sourceOf}
          advisoryHref={(row) => advisoryHref(row.finding.advisory.id, appOfFinding(row.finding))}
          hasMore={!!list.hasNextPage}
          loadingMore={list.isFetchingNextPage}
          onLoadMore={() => void list.fetchNextPage()}
        />
      )}
    </div>
  );
}

/**
 * Per environment in scope: its release and what its findings add up to. Zero
 * findings reads as "no known vulnerabilities" only for an environment whose
 * release is fully scanned against a current database.
 *
 * One row per environment name: over a set of apps (hooks/appSet.tsx) the
 * members' rows of one environment are its one row, running each member's
 * release (the first, and how many more, as the environment list says it),
 * its figures theirs together. Given every finding in scope (`findings`, the
 * merged list read to its end, unfiltered), the counts are those findings',
 * so a finding two members share counts once, as on the list.
 */
export function ScopeCounts({
  envs,
  databaseStale,
  findings,
  envName,
}: {
  envs: EnvVulnSummary[];
  databaseStale: boolean;
  findings?: readonly Finding[];
  envName?: ReadonlyMap<string, string>;
}) {
  const now = Date.now();
  const rows = useMemo(() => envRowsByName(envs, findings, envName), [envs, findings, envName]);
  if (rows.length === 0) return null;
  return (
    <Card padding="none" data-testid="vuln-scope-counts">
      <ul className="divide-y divide-border-subtle">
        {rows.map(({ env, releases }) => {
          const parts = (["critical", "high", "medium", "low"] as const).filter((sev) => env.counts[sev] > 0).map((sev) => `${env.counts[sev]} ${SEVERITY_LABEL[sev].toLowerCase()}`);
          const total = totalFindings(env.counts);
          return (
            <li key={env.environmentName} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-2 text-sm" data-testid={`vuln-env-${env.environmentName}`}>
              <span className="font-medium text-ink">{env.environmentName}</span>
              <span className="font-mono text-xs text-ink-muted" title={releases.length > 1 ? releases.join(" · ") : undefined}>
                {releases[0]}
                {releases.length > 1 && <span className="ml-1">+{releases.length - 1}</span>}
              </span>
              <span className="text-ink">
                {env.coverage.scanned === 0
                  ? "no findings yet"
                  : total > 0
                    ? parts.join(" · ") || `${total} findings`
                    : envVouchedClean(env, databaseStale)
                      ? "no known vulnerabilities"
                      : "nothing found in what was scanned"}
              </span>
              {env.kev > 0 && <Tag tone="danger">{env.kev} known exploited</Tag>}
              {env.fixable > 0 && <span className="text-xs text-ink-muted">{env.fixable} fixable</span>}
              {env.blocking > 0 && <span className="text-xs text-ink-muted">{env.blocking} blocking</span>}
              {env.exempt > 0 && <span className="text-xs text-ink-muted">{env.exempt} exempt</span>}
              <span className="ml-auto text-xs text-ink-muted" title={env.lastScannedMs ? formatWhen(env.lastScannedMs, now) : undefined}>
                {env.lastScannedMs ? `scanned ${formatAgo(env.lastScannedMs, now)}` : "never scanned"}
              </span>
            </li>
          );
        })}
      </ul>
    </Card>
  );
}

const NO_COUNTS: SeverityCounts = { critical: 0, high: 0, medium: 0, low: 0, negligible: 0, unknown: 0 };
const SCAN_TRUST: EnvVulnSummary["scanState"][] = ["none", "no-sbom", "failed", "pending", "stale", "scanned"];

/** `envs` one row per name (ScopeCounts), each with its releases; the identity for one app's, whose names are its own. */
export function envRowsByName(envs: readonly EnvVulnSummary[], findings?: readonly Finding[], envName?: ReadonlyMap<string, string>): { env: EnvVulnSummary; releases: string[] }[] {
  const byName = new Map<string, EnvVulnSummary[]>();
  for (const env of envs) byName.set(env.environmentName, [...(byName.get(env.environmentName) ?? []), env]);
  return [...byName.values()].map((group) => {
    const releases = group.map((env) => env.releaseVersion).filter(Boolean);
    if (group.length === 1) return { env: group[0]!, releases };
    const sum = (of: (env: EnvVulnSummary) => number) => group.reduce((n, env) => n + of(env), 0);
    const merged: EnvVulnSummary = {
      ...group[0]!,
      counts: Object.fromEntries(Object.keys(NO_COUNTS).map((sev) => [sev, sum((env) => env.counts[sev as keyof SeverityCounts])])) as unknown as SeverityCounts,
      kev: sum((env) => env.kev),
      fixable: sum((env) => env.fixable),
      blocking: sum((env) => env.blocking),
      exempt: sum((env) => env.exempt),
      coverage: { artifacts: sum((env) => env.coverage.artifacts), withSbom: sum((env) => env.coverage.withSbom), scanned: sum((env) => env.coverage.scanned) },
      lastScannedMs: group.some((env) => env.lastScannedMs === null) ? null : Math.min(...group.map((env) => env.lastScannedMs!)),
      scanState: group.map((env) => env.scanState).sort((a, b) => SCAN_TRUST.indexOf(a) - SCAN_TRUST.indexOf(b))[0]!,
      failingSinceMs: group.map((env) => env.failingSinceMs).filter((ms): ms is number => ms !== null).sort((a, b) => a - b)[0] ?? null,
    };
    if (findings && envName) {
      const here = findings.filter((finding) => !finding.exemption && finding.environmentIds.some((id) => envName.get(id) === merged.environmentName));
      const counts = { ...NO_COUNTS };
      for (const finding of here) counts[finding.advisory.severity] += 1;
      Object.assign(merged, {
        counts,
        kev: here.filter((finding) => finding.advisory.kev).length,
        fixable: here.filter((finding) => finding.fixState === "fixed").length,
        blocking: here.filter((finding) => finding.blocking).length,
      });
    }
    return { env: merged, releases };
  });
}

const SEVERITY_OPTIONS: { value: MinSeverity; label: string }[] = [
  { value: "critical", label: "Critical" },
  { value: "high", label: "High and above" },
  { value: "medium", label: "Medium and above" },
  { value: "low", label: "Low and above" },
];

/** The page's own filters (vulnModel.ts VulnSearch), one to one onto ListVulnerabilities' optional fields. */
export function VulnFilters({ search, onSearch, releases }: { search: VulnSearch; onSearch: (next: VulnSearch) => void; releases: string[] }) {
  const set = (patch: Partial<VulnSearch>) => onSearch({ ...search, ...patch });
  const releaseOptions = [...new Set([...releases, ...(search.release ? [search.release] : [])])].map((version) => ({ value: version, label: version }));
  return (
    <FilterBar label="Filter vulnerabilities" active={activeFilterCount(search)} onClear={() => onSearch({})} testId="vuln-filters">
      <FilterMenu label="Release" value={search.release} options={releaseOptions} onChange={(release) => set({ release })} testId="vuln-filter-release" />
      <FilterMenu
        label="Severity"
        value={search.severity}
        options={SEVERITY_OPTIONS}
        onChange={(severity) => set({ severity: severity as MinSeverity | undefined })}
        testId="vuln-filter-severity"
      />
      <FilterMenu
        label="Fix"
        value={search.fixable}
        options={[
          { value: "yes", label: "Has a fix" },
          { value: "no", label: "No fix" },
        ]}
        onChange={(fixable) => set({ fixable: fixable as VulnSearch["fixable"] })}
        testId="vuln-filter-fixable"
      />
      <FilterChip on={!!search.kev} onClick={() => set({ kev: search.kev ? undefined : "1" })} title="On CISA's Known Exploited Vulnerabilities list" testId="vuln-filter-kev">
        Known exploited
      </FilterChip>
      <FilterChip on={!!search.exempt} onClick={() => set({ exempt: search.exempt ? undefined : "1" })} title="Findings an environment's KCL exempts" testId="vuln-filter-exempt">
        Show exempt
      </FilterChip>
    </FilterBar>
  );
}

/**
 * Patch and Patch with agent for the selection, run in the app its findings
 * are in: over a set of apps (hooks/appSet.tsx) that is the owning member's
 * own access (its repository), and a selection across apps cannot be one patch.
 */
export function OwnPatchActions({ access, plan, owners, crossApp = CROSS_APP_PATCH }: { access: VulnPatchAccess; plan: ReturnType<typeof patchPlan>; owners: string[]; crossApp?: string }) {
  const set = useAppSet();
  if (!set) return <PatchActions access={access} plan={plan} />;
  // Nothing of an app chosen yet: what the selection still needs, never the URL's app's access.
  if (owners.length === 0) return <PatchActions access={{ state: "blocked", reason: plan.ok ? crossApp : plan.reason }} plan={plan} />;
  if (owners.length > 1) return <PatchActions access={{ state: "blocked", reason: crossApp }} plan={plan} />;
  return (
    <MemberConsole app={owners[0]!}>
      <MemberPatchActions plan={plan} />
    </MemberConsole>
  );
}

/** Why a patch of findings in several apps is refused: a patch is one run, opening one pull request in one repository. */
export const CROSS_APP_PATCH = "A patch runs in one app's repository: select findings of one app.";

function MemberPatchActions({ plan }: { plan: ReturnType<typeof patchPlan> }) {
  const { forgeProject, projectId } = useForgeConsole();
  return <PatchActions access={useVulnPatchAccess(forgeProject, projectId)} plan={plan} />;
}

/** A row of the findings table: a finding, and on a page across several apps the app it is in. */
export type FindingRow = { finding: Finding; app?: Pick<SeveralApp, "name" | "app"> };

function rowKey({ finding: f, app }: FindingRow): string {
  return `${app ? `${app.app}|` : ""}${f.advisory.id}|${f.package.purl || `${f.package.name}@${f.package.version}`}`;
}

/**
 * Bumped whenever the rows stop being the previous rows plus more (a refetch
 * that reordered or dropped one): DataTable's selection is by position, so a
 * selection must not outlive the rows it was made on. "Load more" only
 * appends, and keeps it.
 */
function useRowsGeneration(keys: readonly string[]): number {
  const [seen, setSeen] = useState({ keys, generation: 0 });
  const same = seen.keys.length === keys.length && seen.keys.every((key, i) => key === keys[i]);
  if (same) return seen.generation;
  const appended = keys.length > seen.keys.length && seen.keys.every((key, i) => key === keys[i]);
  const next = { keys, generation: appended ? seen.generation : seen.generation + 1 };
  setSeen(next);
  return next.generation;
}

export interface FindingsTableProps {
  rows: readonly FindingRow[];
  /** `env`: the scope's environment name, null for every environment. */
  patch?: { access: VulnPatchAccess; env: string | null };
  envName: ReadonlyMap<string, string>;
  sourceOf: ReadonlyMap<string, SbomSource>;
  /** Where a row opens: the advisory in its app. */
  advisoryHref: (row: FindingRow) => string;
  /** Rows carry their app: an App column leads (the blended page). */
  appTag?: (row: FindingRow) => ReactNode;
  hasMore: boolean;
  loadingMore: boolean;
  onLoadMore: () => void;
}

/** The findings, most severe first as given, each opening its advisory. */
export function FindingsTable({ rows, patch, envName, sourceOf, advisoryHref, appTag, hasMore, loadingMore, onLoadMore }: FindingsTableProps) {
  const now = Date.now();
  const generation = useRowsGeneration(useMemo(() => rows.map(rowKey), [rows]));
  const [selection, setSelection] = useState<{ generation: number; findings: Finding[] }>({ generation: 0, findings: [] });
  const selected = selection.generation === generation ? selection.findings : [];
  const plan = patchPlan(
    patch?.env ?? null,
    selected.map((finding) => ({ advisoryId: finding.advisory.id, fixState: finding.fixState }))
  );
  const columns: DataTableColumn<FindingRow>[] = [
    ...(appTag ? [{ key: "app", header: "App", render: (_: unknown, row: FindingRow) => appTag(row) } satisfies DataTableColumn<FindingRow>] : []),
    {
      key: "severity",
      header: "Severity",
      render: (_, { finding }) => (
        <span className="flex flex-col gap-0.5">
          <Status tone={SEVERITY_TONE[finding.advisory.severity]} label={SEVERITY_LABEL[finding.advisory.severity]} />
          {finding.advisory.cvss !== null && <span className="text-xs tabular-nums text-ink-muted">CVSS {finding.advisory.cvss.toFixed(1)}</span>}
        </span>
      ),
    },
    {
      key: "advisory",
      header: "Advisory",
      className: "w-full max-w-0",
      render: (_, { finding }) => (
        <>
          <span className="block truncate font-mono font-medium" data-testid={`vuln-open-${finding.advisory.id}`}>
            {finding.advisory.id}
          </span>
          {finding.advisory.aliases.length > 0 && <span className="block truncate font-mono text-xs text-ink-muted">{finding.advisory.aliases.join(", ")}</span>}
          {finding.advisory.summary && <span className="block truncate text-xs text-ink-muted">{finding.advisory.summary}</span>}
        </>
      ),
    },
    {
      key: "package",
      header: "Package",
      render: (_, { finding }) => (
        <span className="block min-w-[12rem]">
          <span className="block font-mono text-xs text-ink">
            {finding.package.name}@{finding.package.version}
          </span>
          <span className={finding.fixState === "fixed" ? "block text-xs text-ink" : "block text-xs text-ink-muted"}>→ {fixLabel(finding.fixState, finding.fixedVersions)}</span>
          {finding.artifactNames.length > 0 && (
            <span className="mt-0.5 flex flex-wrap items-center gap-1 text-xs text-ink-muted">
              {finding.artifactNames.map((name) => (
                <span key={name} className="inline-flex items-center gap-1">
                  {name}
                  {sourceOf.get(name) === "lockfile" && (
                    <Tag title="This artifact's SBOM was made from its lockfile, which can list more than the built bundle ships.">{sbomSourceLabel("lockfile")}</Tag>
                  )}
                </span>
              ))}
            </span>
          )}
        </span>
      ),
    },
    {
      key: "signals",
      header: "Exploit",
      render: (_, { finding }) => (
        <span className="flex flex-col items-start gap-1">
          {finding.advisory.kev && (
            <Tag tone="danger" title="On CISA's Known Exploited Vulnerabilities list">
              KEV
            </Tag>
          )}
          {finding.advisory.epss !== null && (
            <span className="text-xs tabular-nums text-ink-muted" title="EPSS: the probability of exploitation in the next 30 days">
              EPSS {formatEpss(finding.advisory.epss)}
            </span>
          )}
          {!finding.advisory.kev && finding.advisory.epss === null && <span className="text-xs text-ink-muted">—</span>}
        </span>
      ),
    },
    {
      key: "envs",
      header: "Environments",
      render: (_, { finding }) => (
        <span className="flex flex-wrap gap-1">
          {finding.environmentIds.length === 0 ? (
            <span className="text-xs text-ink-muted">none</span>
          ) : (
            // Over a set of apps each member's environment of one name is that environment: shown once.
            [...new Set(finding.environmentIds.map((id) => envName.get(id) ?? id))].map((name) => <Tag key={name}>{name}</Tag>)
          )}
        </span>
      ),
    },
    {
      key: "firstSeen",
      header: "First seen",
      render: (_, { finding }) => (
        <span className="whitespace-nowrap text-xs text-ink-muted" title={finding.firstSeenMs ? formatWhen(finding.firstSeenMs, now) : undefined}>
          {finding.firstSeenMs ? formatAgo(finding.firstSeenMs, now) : "—"}
        </span>
      ),
    },
    {
      key: "policy",
      header: "Policy",
      render: (_, { finding }) =>
        finding.exemption ? (
          <span className="flex flex-col items-start gap-0.5" data-testid={`vuln-exempt-${finding.advisory.id}`}>
            <Tag title={finding.exemption.reason}>exempt</Tag>
            {finding.exemption.expiresMs && <span className="whitespace-nowrap text-xs text-ink-muted">until {formatWhen(finding.exemption.expiresMs, now)}</span>}
          </span>
        ) : finding.blocking ? (
          <span title="The environment's vuln_gate policy blocks a promotion with this finding (when the gate enforces)">
            <Status tone="danger" label="Blocking" />
          </span>
        ) : (
          <span className="text-xs text-ink-muted">—</span>
        ),
    },
  ];
  return (
    <Card padding="none" className="overflow-hidden" data-testid="vuln-list">
      {patch && (
        <div className="border-b border-border/60 px-4 py-2.5">
          <OwnPatchActions access={patch.access} plan={plan} owners={[...new Set(selected.flatMap(appsOfFinding))]} />
        </div>
      )}
      <DataTable<FindingRow>
        key={generation}
        selectable={!!patch}
        onSelectionChange={(chosen) => setSelection({ generation, findings: chosen.map((row) => row.finding) })}
        flush
        stacked
        ariaLabel="Vulnerabilities in scope"
        columns={columns}
        data={rows as FindingRow[]}
        getRowKey={rowKey}
        getRowHref={advisoryHref}
        getRowLabel={({ finding, app }) => `${finding.advisory.id} in ${finding.package.name}${app ? ` (${app.name})` : ""}`}
        getRowProps={({ finding, app }) => ({
          className: "align-top",
          "data-testid": app ? `vuln-row-${app.app}-${finding.advisory.id}` : `vuln-row-${finding.advisory.id}`,
          "data-severity": finding.advisory.severity,
        })}
      />
      {hasMore && (
        <div className="border-t border-border/60 px-4 py-2">
          <Button variant="ghost" size="sm" onClick={onLoadMore} loading={loadingMore} data-testid="vuln-more">
            Load more findings
          </Button>
        </div>
      )}
    </Card>
  );
}
