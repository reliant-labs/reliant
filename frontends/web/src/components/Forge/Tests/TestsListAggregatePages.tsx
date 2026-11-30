// Copyright (c) 2026 Reliant Labs

/**
 * Tests › Runs and Tests › Flaky tests across several projects: the
 * console's aggregate pages for `tests-runs` and `tests-flaky`
 * (Console/aggregate/registry.ts). Each is ONE merged list the server pages
 * (hooks/test-queries.ts useTestRunsAcross, useFlakyTestsAcross;
 * control-plane#4013): runs newest first, flaky tests by flake rate, across
 * every project in scope, each row naming its project and opening its run or
 * test in that project alone (MergedList).
 *
 * Neither page offers the one-project page's filters (branch, commit,
 * release, environment, lane, source and status for runs; the state tabs and
 * each test's recent runs for flaky tests): the subtitle says that one
 * project's page does.
 *
 * The states:
 *   - more projects than one read names (50): nothing is read, and the page
 *     asks the reader to narrow the selection. A merged list is never
 *     stitched together from several answers.
 *   - PermissionDenied: runs narrow a caller bound to some environments to
 *     the environments they may read, and refuse only one who may read none;
 *     flaky tests are judged across every environment, so such a caller is
 *     refused outright, as on the aggregate Tests page.
 *   - a control plane from before #4013 refuses the request (the empty
 *     project it requires: InvalidArgument), or has no TestsService at all
 *     (Unimplemented): lists across projects are not available there, which
 *     is a state, not an error.
 */

import { useMemo, type ReactNode } from "react";
import { FlaskConical, Lock } from "lucide-react";

import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Status from "@/components/forge-ui/status";
import { LIST_MAX_PROJECTS, useFlakyTestsAcross, useTestRunsAcross } from "@/hooks/test-queries";
import { testsErrorKind } from "@/services/controlPlane/tests/errors";
import type { TestFlake, TestRun } from "@/services/controlPlane/tests/types";

import { AggregatePage, type AggregateTotal } from "../Console/aggregate/AggregatePage";
import { InlineTotals } from "../Console/aggregate/AggregateTable";
import { ListNote, LoadMore, MergedList, type MergedColumn } from "../Console/aggregate/MergedList";
import type { AggregatePageProps } from "../Console/aggregate/registry";
import type { SeveralApp } from "../Console/severalProjects";
import { formatAgo, formatDuration, formatWhen } from "../Observability/format";
import { StateFrame } from "../Observability/ObsStates";
import { agoWords, FLAKE_RATE_MEANS, FLAKE_STATE, flakeRateWords, formatFlakeRate } from "./flakyModel";
import { runAtMs, runDurationMs, totalsWords } from "./runsModel";
import { runVerdict, shortSha } from "./testsModel";
import { TestName } from "./TestsParts";
import { TestsError } from "./TestsStates";

/** The forge apps a merged tests list names: every app in scope, each once. A list names them even for "every project". */
export function listProjects(apps: readonly SeveralApp[]): string[] {
  return [...new Set(apps.map((app) => app.app))];
}

const count = (value: number) => value.toLocaleString("en-US");

// ── Tests › Runs ────────────────────────────────────────────────────────────

/**
 * The totals line: the server's count of every run in scope (total_count),
 * and how many of the runs on screen failed, named as such. Without the
 * server's count there is no line: the rows on screen are not the total.
 */
export function runsTotals(totalCount: number | null, rows: readonly TestRun[]): AggregateTotal[] | undefined {
  if (totalCount === null) return undefined;
  const failed = rows.filter((run) => run.outcome === "failed").length;
  return [
    { label: totalCount === 1 ? "run recorded" : "runs recorded", value: count(totalCount) },
    { label: rows.length === 1 ? "failed, of the newest run" : `failed, of the newest ${count(rows.length)}`, value: count(failed) },
  ];
}

const RUN_COLUMNS = (now: number): MergedColumn<TestRun>[] => [
  {
    header: "Status",
    track: "minmax(0,1fr)",
    cell: (run) => <Status tone={runVerdict(run).tone} label={runVerdict(run).words} size="sm" />,
  },
  { header: "Lane", track: "minmax(0,0.8fr)", cell: (run) => <span className="truncate font-mono text-code">{run.lane || "—"}</span> },
  {
    header: "Commit",
    track: "minmax(0,1.4fr)",
    cell: (run) => (
      <span className="block min-w-0">
        <code className="block font-mono text-code" title={run.gitCommit}>
          {shortSha(run.gitCommit) || "—"}
        </code>
        <span className="block truncate text-meta text-ink-muted" title={run.branch}>
          {run.branch || "no branch"}
        </span>
      </span>
    ),
  },
  {
    header: "Tests",
    track: "minmax(0,1.4fr)",
    cell: (run) => (run.ingestState === "ingested" ? <span className="truncate">{totalsWords(run.totals)}</span> : <span className="text-ink-muted">—</span>),
  },
  {
    header: "Duration",
    align: "end",
    cell: (run) => {
      const took = runDurationMs(run);
      const at = runAtMs(run);
      return (
        <span className="block whitespace-nowrap">
          <span className="block">{took === null ? "—" : formatDuration(took)}</span>
          {at !== null && (
            <span className="block text-meta text-ink-muted" title={formatWhen(at, now)}>
              {formatAgo(at, now)}
            </span>
          )}
        </span>
      );
    },
  },
];

/** The aggregate Tests › Runs: every project's recorded runs in one list, newest first, paged by the server. */
export function RunsAggregatePage({ apps, mode }: AggregatePageProps) {
  const list = useTestRunsAcross(listProjects(apps));
  const rows = useMemo(() => list.data?.pages.flatMap((p) => p.runs) ?? [], [list.data]);
  const totalCount = list.data?.pages[0]?.totalCount ?? null;
  // The answer's moment: relative times are measured from when it arrived, so they do not move as rows re-render.
  const now = list.dataUpdatedAt;
  const columns = useMemo(() => RUN_COLUMNS(now), [now]);
  return (
    <AggregatePage
      title="Runs"
      mode={mode}
      count={apps.length}
      coverage="newest first across them"
      more="One project's page filters its runs by branch, commit, release, environment, lane, source and status."
      summary={list.data ? <InlineTotals items={runsTotals(totalCount, rows) ?? []} testId="runs-aggregate-totals" /> : undefined}
      testId="runs-aggregate"
    >
      <ListState list={list} subject="these projects' test runs" noun="runs" deniedWords={RUNS_DENIED}>
        {rows.length === 0 ? (
          <StateFrame testId="runs-aggregate-empty" icon={<FlaskConical className="h-4 w-4" />} title="No test runs recorded yet">
            <p>None of these projects has recorded a test run. Select one project to see how to record its first.</p>
          </StateFrame>
        ) : (
          <MergedList
            rows={rows}
            rowKey={(run) => `${run.project}/${run.runId}`}
            projectOf={(run) => run.project}
            pageOf={(run) => ({ kind: "tests-run", run: run.runId })}
            apps={apps}
            columns={columns}
            label="Recorded test runs across projects"
            rowLabel={(run) => `${run.project}: ${run.lane} run of ${run.branch || "no branch"} ${shortSha(run.gitCommit)}: ${runVerdict(run).words}`}
            rowTestId={(run) => `runs-aggregate-row-${run.runId}`}
            testId="runs-aggregate-list"
            footer={
              <LoadMore
                hasMore={!!list.hasNextPage}
                loading={list.isFetchingNextPage}
                failed={list.isFetchNextPageError}
                onLoad={() => void list.fetchNextPage()}
                noun="runs"
                testId="runs-aggregate-more"
              />
            }
          />
        )}
      </ListState>
    </AggregatePage>
  );
}

const RUNS_DENIED = {
  title: "You can't read test runs in these projects",
  body: "Your access is limited to environments none of these projects' runs were recorded against. Select one project to see the runs you can read there.",
};

// ── Tests › Flaky tests ─────────────────────────────────────────────────────

const FLAKY_COLUMNS = (now: number): MergedColumn<TestFlake>[] => [
  { header: "Test", track: "minmax(0,2.4fr)", cell: (flake) => <TestName test={flake.test} /> },
  {
    header: "State",
    cell: (flake) => (
      <span title={FLAKE_STATE[flake.state].means}>
        <Status tone={FLAKE_STATE[flake.state].tone} label={FLAKE_STATE[flake.state].label} size="sm" />
      </span>
    ),
  },
  {
    header: <span title={FLAKE_RATE_MEANS}>Flake rate</span>,
    align: "end",
    cell: (flake) => <span title={flakeRateWords(flake)}>{flake.scoreRuns > 0 ? formatFlakeRate(flake.score) : "—"}</span>,
  },
  {
    header: "Last flaked",
    align: "end",
    cell: (flake) =>
      flake.lastEventMs === null ? (
        <span className="text-ink-muted">—</span>
      ) : (
        <span className="text-meta text-ink-muted" title={formatWhen(flake.lastEventMs, now)}>
          {agoWords(flake.lastEventMs, now)}
        </span>
      ),
  },
];

/** The aggregate Tests › Flaky tests: every project's flaky tests in one list, by flake rate, paged by the server. */
export function FlakyAggregatePage({ apps, mode }: AggregatePageProps) {
  const list = useFlakyTestsAcross(listProjects(apps));
  const rows = useMemo(() => list.data?.pages.flatMap((p) => p.tests) ?? [], [list.data]);
  const now = list.dataUpdatedAt;
  const columns = useMemo(() => FLAKY_COLUMNS(now), [now]);
  return (
    <AggregatePage
      title="Flaky tests"
      mode={mode}
      count={apps.length}
      coverage="by flake rate across them"
      more="One project's page filters by state and shows each test's recent runs."
      testId="flaky-aggregate"
    >
      <ListState list={list} subject="these projects' flaky tests" noun="flaky tests" deniedWords={FLAKY_DENIED}>
        {rows.length === 0 ? (
          <StateFrame testId="flaky-aggregate-empty" icon={<FlaskConical className="h-4 w-4" />} title="No flaky tests">
            <p>No test in these projects is, or was, flaky on its default branch.</p>
          </StateFrame>
        ) : (
          <MergedList
            rows={rows}
            rowKey={(flake) => `${flake.project}/${flake.test.id}`}
            projectOf={(flake) => flake.project}
            pageOf={(flake) => ({ kind: "tests-flaky-test", test: flake.test.id })}
            apps={apps}
            columns={columns}
            label="Flaky tests across projects"
            rowLabel={(flake) => `${flake.project}: ${flake.test.name || flake.test.id}, ${FLAKE_STATE[flake.state].label}`}
            rowTestId={(flake) => `flaky-aggregate-row-${flake.project}-${flake.test.id}`}
            testId="flaky-aggregate-list"
            footer={
              <LoadMore
                hasMore={!!list.hasNextPage}
                loading={list.isFetchingNextPage}
                failed={list.isFetchNextPageError}
                onLoad={() => void list.fetchNextPage()}
                noun="flaky tests"
                testId="flaky-aggregate-more"
              />
            }
          />
        )}
      </ListState>
    </AggregatePage>
  );
}

const FLAKY_DENIED = {
  title: "Your access is limited to some environments",
  body: "Flakes are judged on runs from every environment, so a list across projects needs test access to the whole organization. Select one project to see the tests you can read there.",
};

// ── States ──────────────────────────────────────────────────────────────────

interface ListRead {
  data?: unknown;
  error: unknown;
  isFetching: boolean;
  refetch: () => unknown;
  tooMany: boolean;
}

/**
 * A merged list's read, around the list: a selection too large for one read,
 * the reader's access, a control plane without lists across projects, a
 * failure, and loading.
 */
function ListState({ list, subject, noun, deniedWords, children }: { list: ListRead; subject: string; noun: string; deniedWords: { title: string; body: string }; children: ReactNode }) {
  if (list.tooMany) {
    return (
      <ListNote testId="aggregate-too-many">
        {`One list covers at most ${LIST_MAX_PROJECTS} projects. Choose ${LIST_MAX_PROJECTS} or fewer to see their ${noun} together.`}
      </ListNote>
    );
  }
  if (list.error && !list.data) {
    const kind = testsErrorKind(list.error);
    if (kind === "denied") {
      return (
        <StateFrame testId="aggregate-list-denied" icon={<Lock className="h-4 w-4" />} title={deniedWords.title}>
          <p>{deniedWords.body}</p>
        </StateFrame>
      );
    }
    // The first page carries no token, so an InvalidArgument here is a server refusing the empty project of a list across projects.
    if (kind === "not-configured" || kind === "bad-token") {
      return (
        <StateFrame testId="aggregate-list-unavailable" icon={<FlaskConical className="h-4 w-4" />} title={`Lists of ${noun} across projects aren't available here yet`}>
          <p>{`This control plane lists each project's ${noun} on its own. Select one project to see its ${noun}.`}</p>
        </StateFrame>
      );
    }
    return <TestsError error={list.error} subject={subject} onRetry={() => void list.refetch()} retrying={list.isFetching} testId="aggregate-list-error" />;
  }
  if (!list.data) {
    return (
      <div aria-busy="true" aria-label="Loading" data-testid="aggregate-list-loading">
        <SkeletonLoader variant="table-row" count={4} />
      </div>
    );
  }
  return <>{children}</>;
}
