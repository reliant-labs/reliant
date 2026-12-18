// Copyright (c) 2026 Reliant Labs

/**
 * /forge/p/:project/tests/runs — Tests › Runs: every recorded run of the
 * project's test lanes, newest first (control-plane
 * TestsService.ListTestRuns; forge docs/proposals/tests-coverage-flakes.md
 * §3.2).
 *
 * One single-line row per run (one lane on one tree): its verdict, lane,
 * where it ran (CI, a local checkout, against an environment, or a flake
 * confirm), the commit (and its branch, when not the default one), its
 * counts, the tests that passed only on a retry, how long it took, when, and
 * the CI run behind it. A row opens the run.
 *
 * The filters are the URL's (runsModel.ts RunsSearch: environment, branch,
 * commit, release, lane, source, status), each one ListTestRuns' optional
 * field. The Environment filter defaults to All and is this page's own key
 * (`?environment=`): the console's `?env=` scope never narrows it, because CI
 * and local runs carry no environment (testsScope.tsx). An environment the
 * reader picks that has no runs says so and offers every environment.
 *
 * Honest about its data: a run still being ingested is "Processing", never
 * passed; a count it did not record is a dash.
 *
 * Filtered to one commit (`?commit=`, or `?release=`: the commit it was cut
 * from), the list is a gate's lanes, so a timeline of them sits above it
 * (TestsTimeline.tsx): when each ran, side by side or one after another.
 */

import { useCallback, useMemo, type ReactNode } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import DataTable, { type DataTableColumn } from "@/components/forge-ui/data_table";
import { FilterBar, FilterMenu } from "@/components/forge-ui/filter_bar";
import Status from "@/components/forge-ui/status";
import Tag from "@/components/forge-ui/tag";
import { useTestRuns, useTestSummary } from "@/hooks/test-queries";
import type { TestRun } from "@/services/controlPlane/tests/types";

import { useForgeConsole } from "../Console/consoleContext";
import { formatAgo, formatDuration, formatWhen } from "../Observability/format";
import { ObsLoadingRows, StateFrame } from "../Observability/ObsStates";
import {
  activeRunsFilterCount,
  pickRunsSearch,
  RUN_SOURCE_LABEL,
  RUN_SOURCES,
  RUN_STATUS_LABEL,
  RUN_STATUSES,
  runAtMs,
  runDurationMs,
  runsFiltersOf,
  runSourceLabel,
  totalsWords,
  type RunsSearch,
} from "./runsModel";
import { orderLanes, runVerdict, shortSha } from "./testsModel";
import { OutLink, TextFilter } from "./TestsParts";
import { TestsFrame, useTestsScope, type TestsScope } from "./testsScope";
import { TestsError, TestsNoRunsYet } from "./TestsStates";
import { CommitTimelineCard } from "./TestsTimeline";

const SUBTITLE = "Every recorded run of the project's test lanes, newest first.";

export function TestsRunsPage() {
  const { href, projectId, roster } = useForgeConsole();
  const resolved = useTestsScope("test runs");
  const raw = useSearch({ strict: false }) as Record<string, unknown>;
  const search = useMemo(() => pickRunsSearch(raw), [raw]);
  const navigate = useNavigate();
  const onSearch = useCallback(
    (next: RunsSearch) =>
      void navigate({
        to: ".",
        // Only the console's scope survives from the old search: every filter (the environment too) is the new view's.
        search: (prev: Record<string, unknown>) => ({ env: prev.env as string | undefined, ...next }),
        replace: true,
      }),
    [navigate]
  );
  const environments = roster.envs.map((candidate) => ({ name: candidate.name, id: candidate.live?.id }));
  return (
    <TestsFrame title="Runs" subtitle={SUBTITLE} testId="console-tests-runs">
      {"blocked" in resolved ? (
        resolved.blocked
      ) : (
        <TestsRunsView
          scope={resolved.scope}
          search={search}
          onSearch={onSearch}
          environments={environments}
          projectId={projectId}
          runHref={(runId) => href({ kind: "tests-run", run: runId })}
        />
      )}
    </TestsFrame>
  );
}

/** One of the project's environments: its name (what the Environment filter offers) and its control-plane id once Reliant has a record of it. */
export interface TestsEnvironment {
  name: string;
  id?: string;
}

export interface TestsRunsViewProps {
  scope: TestsScope;
  search: RunsSearch;
  onSearch: (next: RunsSearch) => void;
  /** The project's environments: the Environment filter's options, and the names of the runs recorded against one. */
  environments?: TestsEnvironment[];
  projectId?: string | null;
  runHref: (runId: string) => string;
  /** "Now", for relative times (tests pin it). */
  now?: number;
}

/** The page below its header, free of the console: what tests and the preview render. */
export function TestsRunsView({ scope, search, onSearch, environments = [], projectId, runHref, now }: TestsRunsViewProps) {
  const list = useTestRuns(scope.project, runsFiltersOf(scope.environmentId, search));
  const rows = useMemo(() => list.data?.pages.flatMap((page) => page.runs) ?? [], [list.data]);
  // The default branch (the summary's answer when none is named, the Overview's own read): its runs show the sha alone.
  const defaultBranch = useTestSummary(scope.project).data?.branch || undefined;
  const filterCount = activeRunsFilterCount(search);
  // The chosen environment is the only filter: an empty list is about that environment, not about the filters.
  const onlyEnvironment = !!search.environment && filterCount === 1;

  if (list.isLoading) {
    return (
      <Card padding="none">
        <ObsLoadingRows testId="tests-runs-loading" />
      </Card>
    );
  }
  if (list.error && !list.data) {
    return <TestsError error={list.error} subject="this project's test runs" onRetry={() => void list.refetch()} retrying={list.isFetching} />;
  }
  if (rows.length === 0 && filterCount === 0) return <TestsNoRunsYet projectId={projectId} />;

  const envName = new Map(environments.filter((choice) => choice.id).map((choice) => [choice.id!, choice.name]));
  return (
    <div className="space-y-3" data-testid="tests-runs">
      <RunsFilters search={search} onSearch={onSearch} environments={environments} lanes={rows.map((r) => r.lane)} />
      {rows.length === 0 ? (
        !onlyEnvironment ? (
          <StateFrame
            testId="tests-runs-no-match"
            icon={null}
            title="No runs match these filters"
            actions={
              <Button variant="outline" size="sm" onClick={() => onSearch({})} data-testid="tests-runs-no-match-clear">
                Clear filters
              </Button>
            }
          >
            <p>{search.environment ? `Only runs recorded against ${search.environment} are searched.` : "Other runs exist in this project."}</p>
          </StateFrame>
        ) : (
          <StateFrame
            testId="tests-runs-none-in-env"
            icon={null}
            title={`No runs recorded against ${search.environment}`}
            actions={
              <Button variant="outline" size="sm" onClick={() => onSearch({ ...search, environment: undefined })} data-testid="tests-runs-all-envs">
                Show every environment
              </Button>
            }
          >
            <p>
              CI and local runs carry no environment, so they are listed under every environment, not here. Only a lane run against a deployed environment (a
              preview&apos;s e2e, say) is recorded against one.
            </p>
          </StateFrame>
        )
      ) : (
        <>
          {/* One commit's runs (a commit, or the commit a release was cut from): its gates lane by lane on a time axis. */}
          {(search.commit || search.release) && (
            <CommitTimelineCard
              runs={rows}
              runHref={(run) => runHref(run.runId)}
              now={now ?? Date.now()}
              partial={!!list.hasNextPage}
              filtered={!!(search.lane || search.status || search.source || search.branch || search.environment)}
            />
          )}
          <RunsTable
            rows={rows}
            envName={envName}
            runHref={(run) => runHref(run.runId)}
            defaultBranch={() => defaultBranch}
            now={now ?? Date.now()}
            hasMore={!!list.hasNextPage}
            loadingMore={list.isFetchingNextPage}
            onLoadMore={() => void list.fetchNextPage()}
            moreError={list.isFetchNextPageError ? list.error : null}
          />
        </>
      )}
    </div>
  );
}

const SOURCE_OPTIONS = RUN_SOURCES.map((value) => ({ value, label: RUN_SOURCE_LABEL[value] }));
const STATUS_OPTIONS = RUN_STATUSES.map((value) => ({ value, label: RUN_STATUS_LABEL[value] }));

/**
 * The Runs filters. `across`: a list across several apps (ListTestRuns.projects),
 * which takes neither a release (one project's) nor an environment (one
 * project's id), so it offers neither.
 */
export function RunsFilters({
  search,
  onSearch,
  environments,
  lanes,
  across,
}: {
  search: RunsSearch;
  onSearch: (next: RunsSearch) => void;
  environments: TestsEnvironment[];
  lanes: string[];
  across?: boolean;
}) {
  const set = (patch: Partial<RunsSearch>) => onSearch({ ...search, ...patch });
  // The project's environments, and the one the URL names.
  const envOptions = [...new Set([...environments.map((choice) => choice.name), ...(search.environment ? [search.environment] : [])])].map((name) => ({ value: name, label: name }));
  // The scaffolded lanes, any other lane a run on screen has, and the one the URL names.
  const laneOptions = orderLanes(["unit", "integration", "e2e", ...lanes, ...(search.lane ? [search.lane] : [])]).map((lane) => ({ value: lane, label: lane }));
  return (
    <FilterBar label="Filter runs" active={activeRunsFilterCount(search)} onClear={() => onSearch({})} testId="tests-runs-filters">
      <TextFilter label="Branch" value={search.branch} placeholder="main" onChange={(branch) => set({ branch })} testId="tests-runs-filter-branch" mono />
      <TextFilter label="Commit" value={search.commit} placeholder="sha or prefix" onChange={(commit) => set({ commit })} testId="tests-runs-filter-commit" mono />
      {!across && <TextFilter label="Release" value={search.release} placeholder="version" onChange={(release) => set({ release })} testId="tests-runs-filter-release" mono />}
      {/* Unset (the default) is every environment: the console's scope does not narrow this list. */}
      {!across && <FilterMenu label="Environment" value={search.environment} options={envOptions} onChange={(environment) => set({ environment })} testId="tests-runs-filter-env" />}
      <FilterMenu label="Lane" value={search.lane} options={laneOptions} onChange={(lane) => set({ lane })} testId="tests-runs-filter-lane" />
      <FilterMenu label="Source" value={search.source} options={SOURCE_OPTIONS} onChange={(source) => set({ source: source as RunsSearch["source"] })} testId="tests-runs-filter-source" />
      <FilterMenu label="Status" value={search.status} options={STATUS_OPTIONS} onChange={(status) => set({ status: status as RunsSearch["status"] })} testId="tests-runs-filter-status" />
    </FilterBar>
  );
}

type Row = { run: TestRun };

/**
 * The runs, one row each, opening the run. `tag`: a list across several
 * apps, its first column naming each run's app (Console/blend AppTag).
 */
export function RunsTable({
  rows,
  envName,
  runHref,
  now,
  hasMore,
  loadingMore,
  onLoadMore,
  moreError,
  tag,
  defaultBranch,
  ariaLabel = "Recorded test runs",
}: {
  rows: readonly TestRun[];
  envName: Map<string, string>;
  runHref: (run: TestRun) => string;
  now: number;
  hasMore: boolean;
  loadingMore: boolean;
  onLoadMore: () => void;
  moreError: unknown;
  tag?: (run: TestRun) => ReactNode;
  /** The default branch of the run's app, when known: a run on it shows its sha alone. */
  defaultBranch?: (run: TestRun) => string | undefined;
  ariaLabel?: string;
}) {
  const columns: DataTableColumn<Row>[] = [
    ...(tag ? [{ key: "app", header: "App", render: (_: unknown, { run }: Row) => tag(run) } satisfies DataTableColumn<Row>] : []),
    {
      key: "status",
      header: "Status",
      render: (_, { run }) => {
        const verdict = runVerdict(run);
        return (
          <span title={run.ingestState === "failed" ? run.ingestError || undefined : undefined}>
            <Status tone={verdict.tone} label={verdict.words} />
          </span>
        );
      },
    },
    { key: "lane", header: "Lane", render: (_, { run }) => <span className="whitespace-nowrap font-mono text-code text-ink">{run.lane || "—"}</span> },
    {
      key: "source",
      header: "Source",
      render: (_, { run }) => {
        // A run against an environment names the environment; the uploader of a local run is a hover.
        if (run.source === "env" && run.environmentId) {
          const name = envName.get(run.environmentId) ?? run.environmentId;
          return (
            <span className="block max-w-[6rem] truncate whitespace-nowrap text-ink" title={`Run against the ${name} environment`} data-testid={`tests-run-env-${run.runId}`}>
              <span className="sr-only">Environment </span>
              {name}
            </span>
          );
        }
        return (
          <span className="whitespace-nowrap text-ink" title={run.source === "local" && run.uploadedBy ? `Uploaded by ${run.uploadedBy}` : undefined}>
            {runSourceLabel(run)}
          </span>
        );
      },
    },
    {
      key: "commit",
      header: "Commit",
      className: "w-full max-w-0",
      render: (_, { run }) => {
        // The default branch goes without saying: only another branch (or none) is named, beside the sha.
        const branch = defaultBranch && run.branch === defaultBranch(run) ? null : run.branch || "no branch";
        return (
          <span className="flex min-w-0 items-center gap-1.5">
            <code className="shrink-0 font-mono text-code text-ink" title={run.gitCommit}>
              {shortSha(run.gitCommit) || "—"}
            </code>
            {run.dirty && (
              <span className="shrink-0">
                <Tag title="Recorded from a checkout with uncommitted changes: it never counts toward its commit">uncommitted</Tag>
              </span>
            )}
            {branch && (
              <span className="min-w-0 truncate text-meta text-ink-muted" title={run.branch || undefined} data-testid={`tests-run-branch-${run.runId}`}>
                {branch}
              </span>
            )}
          </span>
        );
      },
    },
    {
      key: "tests",
      header: "Tests",
      render: (_, { run }) =>
        run.ingestState === "ingested" ? <span className="whitespace-nowrap text-ink">{totalsWords(run.totals)}</span> : <span className="text-ink-muted">—</span>,
    },
    {
      key: "retry",
      header: "Retries",
      numeric: true,
      render: (_, { run }) =>
        run.ingestState !== "ingested" ? (
          <span className="text-ink-muted">—</span>
        ) : (
          <span className={run.totals.retryPassed > 0 ? "font-medium text-warning-ink" : "text-ink-muted"} title="Tests that failed, then passed on a retry within the run: a flake signal">
            {run.totals.retryPassed}
          </span>
        ),
    },
    {
      key: "duration",
      header: "Duration",
      numeric: true,
      // One line: how long it took, then when (a column of its own would push the CI link off a group's table).
      render: (_, { run }) => {
        const took = runDurationMs(run);
        const at = runAtMs(run);
        return (
          <span className="whitespace-nowrap">
            <span className="text-ink">{took === null ? "—" : formatDuration(took)}</span>
            {at !== null && (
              <span className="text-meta text-ink-muted" title={formatWhen(at, now)}>
                {" · "}
                {formatAgo(at, now)}
              </span>
            )}
          </span>
        );
      },
    },
    {
      key: "ci",
      header: "CI run",
      interactive: true,
      render: (_, { run }) =>
        run.ci?.runUrl ? (
          <OutLink href={run.ci.runUrl} testId={`tests-run-ci-${run.runId}`}>
            {run.ci.runId ? `#${run.ci.runId}` : "CI run"}
          </OutLink>
        ) : (
          <span className="text-ink-muted">—</span>
        ),
    },
  ];
  return (
    <Card padding="none" className="overflow-hidden" data-testid="tests-runs-list">
      <DataTable<Row>
        flush
        stacked
        ariaLabel={ariaLabel}
        columns={columns}
        data={rows.map((run) => ({ run }))}
        getRowKey={({ run }) => `${run.project}/${run.runId}`}
        getRowHref={({ run }) => runHref(run)}
        getRowLabel={({ run }) => `${tag ? `${run.project}: ` : ""}${run.lane} run of ${run.branch || "no branch"} ${shortSha(run.gitCommit)}: ${runVerdict(run).words}`}
        getRowProps={({ run }) => ({ "data-testid": `tests-run-row-${run.runId}`, "data-outcome": run.outcome, "data-project": run.project })}
      />
      {(hasMore || !!moreError) && (
        <div className="flex flex-wrap items-center gap-3 border-t border-border-subtle px-4 py-2">
          <Button variant="ghost" size="sm" onClick={onLoadMore} loading={loadingMore} data-testid="tests-runs-more">
            {moreError ? "Retry loading more runs" : "Load more runs"}
          </Button>
          {!!moreError && <span className="text-meta text-danger-ink">The next page didn&apos;t load.</span>}
        </div>
      )}
    </Card>
  );
}
