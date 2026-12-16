// Copyright (c) 2026 Reliant Labs

/**
 * /forge/p/:project/tests/cost — Tests › Cost: where the project's CI time
 * goes (control-plane TestsService.GetTestCost, hand-wired until vendored:
 * services/controlPlane/tests/costService.ts).
 *
 * Top to bottom: the window (7, 30 or 90 days) and the gate (every gate, or
 * main, release or PR check), held in the URL (`?window=`, `?event=`); one
 * line saying what was counted; the costly rows that caught nothing, each
 * with what to do about it and the command that starts it; every lane under
 * every gate, ranked by its share of the window's cost; then the tests,
 * likewise, each opening its record (the flaky-test page).
 *
 * What the page will not do:
 *
 *   - add CPU time to wall time. A lane's share is in CPU when its runs
 *     all carried it (a forge that records it captured them), else in wall time,
 *     and the row says which. A test's cost is always wall time.
 *   - call a flake a catch. "Value" counts what failed outside a PR check and
 *     was not a flake or a host failure; PR-check failures are counted apart,
 *     because a PR that changed behaviour and updated the test looks the same
 *     as a catch until control-plane#5219.
 *   - call GetTestCost on a control plane that does not advertise "test-cost"
 *     (GetCapabilities.test_features): it says so, and how to review a local
 *     report meanwhile.
 *
 * Runs are judged across every environment, so neither the console's scope
 * nor a Tests environment narrows this page.
 */

import { useCallback, useMemo, type ReactNode } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { Timer } from "lucide-react";

import Card from "@/components/forge-ui/card";
import DataTable, { type DataTableColumn } from "@/components/forge-ui/data_table";
import { FilterBar, FilterMenu } from "@/components/forge-ui/filter_bar";
import Tabs from "@/components/forge-ui/tabs";
import Link from "@/components/forge-ui/link";
import Tag from "@/components/forge-ui/tag";
import { useTestCost, useTestFeatures } from "@/hooks/test-queries";
import { testsErrorKind } from "@/services/controlPlane/tests/errors";
import type { LaneCost, TestCost, TestCostReport } from "@/services/controlPlane/tests/types";

import { useForgeConsole } from "../Console/consoleContext";
import { CommandLine } from "../GettingStarted";
import { formatWhen } from "../Observability/format";
import { ObsLoadingRows, StateFrame } from "../Observability/ObsStates";
import {
  BASIS_MEANS,
  BASIS_WORD,
  COST_EVENT_LABEL,
  COST_EVENTS,
  COST_WINDOWS,
  costWindowDays,
  cpuCoverageWords,
  formatPerDay,
  formatShare,
  formatSpan,
  gateWords,
  laneAction,
  laneName,
  laneValue,
  pickCostSearch,
  testAction,
  testValue,
  windowParam,
  type CostSearch,
  type CostWindow,
  type ValueLine,
} from "./costModel";
import { FLAKE_STATE } from "./flakyModel";
import { Section, shortPackage } from "./TestsParts";
import { TestsFrame } from "./testsScope";
import { TestsError } from "./TestsStates";

const SUBTITLE = "Where CI time goes: each lane and test by its share of it, and what it caught.";

/** The control plane's feature that serves GetTestCost. */
const COST_FEATURE = "test-cost";

export function TestsCostPage() {
  const { forgeProject, href } = useForgeConsole();
  const raw = useSearch({ strict: false }) as Record<string, unknown>;
  const search = useMemo(() => pickCostSearch(raw), [raw]);
  const navigate = useNavigate();
  const onSearch = useCallback(
    (next: CostSearch) =>
      void navigate({
        to: ".",
        search: (prev: Record<string, unknown>) => ({ env: prev.env as string | undefined, ...next }),
        replace: true,
      }),
    [navigate]
  );
  return (
    <TestsFrame title="Cost" subtitle={SUBTITLE} testId="console-tests-cost">
      <TestsCostView
        project={forgeProject}
        search={search}
        onSearch={onSearch}
        testHref={(testId) => href({ kind: "tests-flaky-test", test: testId })}
        laneHref={(lane) => href({ kind: "tests-runs" }, { lane })}
      />
    </TestsFrame>
  );
}

export interface TestsCostViewProps {
  project: string;
  search: CostSearch;
  onSearch: (next: CostSearch) => void;
  /** A test's record (the flaky-test page, which holds any test's outcomes). */
  testHref: (testId: string) => string;
  /** A lane's runs (Tests › Runs, filtered to it). */
  laneHref?: (lane: string) => string;
  /** "Now", for relative times (tests pin it). */
  now?: number;
}

/** The page below its header, free of the console: what tests and the preview render. */
export function TestsCostView({ project, search, onSearch, testHref, laneHref, now }: TestsCostViewProps) {
  const windowDays = costWindowDays(search);
  const features = useTestFeatures();
  // Only an answer that names the features can say this one is absent: a failed read tries the call.
  const absent = !!features.data && !features.data.includes(COST_FEATURE);
  const cost = useTestCost(project, features.isLoading || absent ? null : { windowDays, event: search.event });
  const at = now ?? Date.now();

  const controls = <CostControls search={search} onSearch={onSearch} />;
  if (absent || (cost.error && testsErrorKind(cost.error) === "not-configured")) {
    return <CostNotRanked storesRuns={features.data?.includes("test-results")} />;
  }
  if (features.isLoading || cost.isLoading) {
    return (
      <div className="space-y-3">
        {controls}
        <Card padding="none">
          <ObsLoadingRows testId="tests-cost-loading" />
        </Card>
      </div>
    );
  }
  if (cost.error && !cost.data) {
    return <TestsError error={cost.error} subject="where this project's CI time goes" onRetry={() => void cost.refetch()} retrying={cost.isFetching} />;
  }
  const report = cost.data;
  if (!report) return null;

  const empty = report.lanes.length === 0 && report.tests.length === 0;
  return (
    <div className="space-y-5" data-testid="tests-cost" data-window={windowDays} data-event={search.event ?? ""}>
      <div className="space-y-2">
        {controls}
        <ScopeLine report={report} windowDays={windowDays} search={search} now={at} />
      </div>
      {empty ? (
        <StateFrame testId="tests-cost-empty" icon={null} title={`No runs were uploaded in the last ${windowDays} days${search.event ? ` from ${COST_EVENT_LABEL[search.event].toLowerCase()} gates` : ""}`}>
          <p>
            Upload a clean-tree commit&apos;s locally recorded runs from your checkout: <code className="font-mono text-ink">reliant forge test report --upload</code>.
            This uploads the latest recorded source&apos;s runs; it does not select a gate or time window.
          </p>
        </StateFrame>
      ) : (
        <>
          <Candidates report={report} windowDays={windowDays} testHref={testHref} />
          <LanesTable lanes={report.lanes} windowDays={windowDays} now={at} laneHref={laneHref} />
          <TestsTable tests={report.tests} windowDays={windowDays} now={at} testHref={testHref} minTestMs={report.minTestMs} />
        </>
      )}
      <CostNotes report={report} />
    </div>
  );
}

/** The window and the gate: the window always shows (30 days unset), the gate as a filter (every gate unset). */
function CostControls({ search, onSearch }: { search: CostSearch; onSearch: (next: CostSearch) => void }) {
  const windowDays = costWindowDays(search);
  return (
    <FilterBar
      label="Filter CI cost"
      active={search.event ? 1 : 0}
      onClear={() => onSearch({ window: search.window })}
      testId="tests-cost-filters"
      trailing={
        <div data-testid="tests-cost-window">
          <Tabs
            variant="pills"
            ariaLabel="Window"
            tabs={COST_WINDOWS.map((days) => ({ id: String(days), label: `${days} days` }))}
            activeTab={String(windowDays)}
            // 30 days is the default: it leaves the URL.
            onChange={(id) => onSearch({ ...search, window: Number(id) === 30 ? undefined : windowParam(Number(id) as CostWindow) })}
          />
        </div>
      }
    >
      <FilterMenu
        label="Gate"
        value={search.event}
        options={COST_EVENTS.map((event) => ({ value: event, label: COST_EVENT_LABEL[event] }))}
        onChange={(event) => onSearch({ ...search, event: event as CostSearch["event"] })}
        testId="tests-cost-filter-event"
      />
    </FilterBar>
  );
}

/** What was counted: the window, the gate, the runs and their time, wall and CPU apart. */
function ScopeLine({ report, windowDays, search, now }: { report: TestCostReport; windowDays: number; search: CostSearch; now: number }) {
  const { totals } = report;
  const parts: ReactNode[] = [
    <span key="window" data-testid="tests-cost-scope-window">
      {report.sinceMs !== null ? <span title={formatWhen(report.sinceMs, now)}>Last {windowDays} days</span> : `Last ${windowDays} days`}
    </span>,
    <span key="gate" data-testid="tests-cost-scope-gate">
      {search.event ? `${COST_EVENT_LABEL[search.event]} gates only` : "every gate"}
    </span>,
    <span key="runs">
      <span className="tabular-nums text-ink">{totals.runs.toLocaleString()}</span> {totals.runs === 1 ? "run" : "runs"}
    </span>,
    <span key="wall" data-testid="tests-cost-scope-wall">
      <span className="tabular-nums text-ink">{formatSpan(totals.wallMs)}</span> wall
    </span>,
    totals.cpuMs !== null ? (
      <span key="cpu" data-testid="tests-cost-scope-cpu">
        <span className="tabular-nums text-ink">{formatSpan(totals.cpuMs)}</span> cpu, in {totals.cpuRuns.toLocaleString()} of {totals.runs.toLocaleString()} runs
      </span>
    ) : (
      <span key="cpu" data-testid="tests-cost-scope-cpu">
        no cpu recorded
      </span>
    ),
  ];
  return (
    <p className="flex flex-wrap items-center gap-x-1.5 gap-y-1 text-meta text-ink-muted" data-testid="tests-cost-scope">
      {parts.flatMap((part, i) => (i === 0 ? [part] : [<span key={`dot-${i}`} aria-hidden="true">·</span>, part]))}
    </p>
  );
}

/** A share of the window's cost: a bar (relative to the costliest row), the percent, and what it is in. */
function ShareCell({ share, top, basis, testId }: { share: number; top: number; basis: LaneCost["costBasis"]; testId?: string }) {
  return (
    <span className="flex items-center justify-end gap-2 whitespace-nowrap" title={BASIS_MEANS[basis]} data-testid={testId} data-basis={basis}>
      <span className="block h-1 w-12 overflow-hidden rounded-full bg-ink-muted/15" aria-hidden="true">
        {/* Data colour: the page's one series hue (web-styling, "Chart series"). */}
        <span className="block h-full rounded-full" style={{ width: `${top > 0 ? Math.max(4, (share / top) * 100) : 0}%`, backgroundColor: "hsl(var(--chart-1))" }} />
      </span>
      <span className="w-11 text-right tabular-nums text-ink">{formatShare(share)}</span>
      <span className="w-7 text-meta text-ink-muted">{BASIS_WORD[basis]}</span>
    </span>
  );
}

/** What a row caught: each line a count and its words, the last real failure, or "never failed". */
function ValueCell({ lines, testId }: { lines: ValueLine[]; testId?: string }) {
  return (
    <span className="block space-y-0.5 text-meta text-ink-muted" data-testid={testId}>
      {lines.map((line) => (
        <span key={line.key} className="block" title={line.title} data-value={line.key}>
          {line.count !== undefined && <span className={line.key === "real" ? "font-medium tabular-nums text-ink" : "tabular-nums text-ink"}>{line.count.toLocaleString()} </span>}
          {line.words}
        </span>
      ))}
    </span>
  );
}

const CAUGHT_NOTHING = "Caught nothing";
const CAUGHT_NOTHING_MEANS = "Among the costliest rows that make 80% of the window's cost, with no real failure and no PR-check failure in it.";

function CandidateTag() {
  return (
    <Tag tone="warning" title={CAUGHT_NOTHING_MEANS}>
      {CAUGHT_NOTHING}
    </Tag>
  );
}

type LaneRow = { lane: LaneCost };

function LanesTable({ lanes, windowDays, now, laneHref }: { lanes: LaneCost[]; windowDays: number; now: number; laneHref?: (lane: string) => string }) {
  const top = Math.max(0, ...lanes.map((lane) => lane.costShare));
  const projects = new Set(lanes.map((lane) => lane.project));
  const columns: DataTableColumn<LaneRow>[] = [
    {
      key: "lane",
      header: "Lane",
      className: "min-w-[11rem]",
      render: (_, { lane }) => (
        <span className="block min-w-0">
          <span className="block truncate font-mono text-code text-ink">{lane.lane || "unnamed lane"}</span>
          <span className="flex flex-wrap items-center gap-1.5 text-meta text-ink-muted">
            <span title={lane.hosts.length ? `Ran on ${lane.hosts.join(", ")}` : undefined}>{lane.project || "—"}</span>
            {lane.noTests && <Tag title="Records no test results (a lint, build or generate step): judged by its exit code.">no tests</Tag>}
            {lane.candidate && <CandidateTag />}
          </span>
        </span>
      ),
    },
    { key: "gate", header: "Gate", render: (_, { lane }) => <span className="whitespace-nowrap text-ink" title={lane.event ? undefined : "Uploaded with no --event mark"}>{gateWords(lane.event)}</span> },
    {
      key: "perDay",
      header: "Runs/day",
      numeric: true,
      render: (_, { lane }) => (
        <span className="whitespace-nowrap text-ink" title={`${lane.runs.toLocaleString()} runs in ${windowDays} days`}>
          {formatPerDay(lane.runsPerDay)}
        </span>
      ),
    },
    {
      key: "wall",
      header: "Median wall",
      numeric: true,
      render: (_, { lane }) =>
        lane.wall ? (
          <span className="block whitespace-nowrap">
            <span className="block text-ink">{formatSpan(lane.wall.medianMs)}</span>
            <span className="block text-meta text-ink-muted">{formatSpan(lane.wall.totalMs)} total</span>
          </span>
        ) : (
          <span className="text-ink-muted">—</span>
        ),
    },
    {
      key: "cpu",
      header: "CPU",
      numeric: true,
      render: (_, { lane }) =>
        lane.cpu ? (
          <span className="block whitespace-nowrap" title={cpuCoverageWords(lane)} data-testid={`tests-cost-lane-cpu-${lane.lane}`}>
            <span className="block text-ink">{formatSpan(lane.cpu.medianMs)}</span>
            <span className="block text-meta text-ink-muted">{formatSpan(lane.cpu.totalMs)} total</span>
            {lane.cpuRuns < lane.runs && (
              <span className="block text-meta text-ink-muted">
                in {lane.cpuRuns.toLocaleString()} of {lane.runs.toLocaleString()} runs
              </span>
            )}
          </span>
        ) : (
          <span className="text-ink-muted" title="None of its runs carried CPU time: a forge that records it captures it" data-testid={`tests-cost-lane-cpu-${lane.lane}`}>
            —
          </span>
        ),
    },
    {
      key: "share",
      header: "Cost share",
      numeric: true,
      render: (_, { lane }) => <ShareCell share={lane.costShare} top={top} basis={lane.costBasis} testId={`tests-cost-lane-share-${rowId(lane)}`} />,
    },
    { key: "value", header: "Value", className: "min-w-[13rem]", render: (_, { lane }) => <ValueCell lines={laneValue(lane, windowDays, now)} testId={`tests-cost-lane-value-${rowId(lane)}`} /> },
  ];
  return (
    <Section
      title="Lanes"
      note={projects.size > 1 ? "Every project's lanes, by their share of the window's cost" : "By their share of the window's cost: in CPU time where every run carried it, else wall time"}
      testId="tests-cost-lanes"
      flush
    >
      <DataTable<LaneRow>
        flush
        stacked
        ariaLabel="Lanes by their share of CI cost"
        columns={columns}
        data={lanes.map((lane) => ({ lane }))}
        getRowKey={({ lane }) => rowId(lane)}
        getRowHref={laneHref ? ({ lane }) => laneHref(lane.lane) : undefined}
        getRowLabel={({ lane }) => `${laneName(lane, projects.size > 1)} under ${gateWords(lane.event)}: ${formatShare(lane.costShare)} of the cost in ${BASIS_WORD[lane.costBasis]} time`}
        getRowProps={({ lane }) => ({ className: "align-top", "data-testid": `tests-cost-lane-${rowId(lane)}`, "data-candidate": lane.candidate ? "true" : undefined })}
      />
    </Section>
  );
}

/** A lane row's id: a lane runs under several gates, each its own row. */
const rowId = (lane: Pick<LaneCost, "project" | "lane" | "event">) => `${lane.project}-${lane.lane}-${lane.event || "unmarked"}`;

type TestRow = { cost: TestCost };

function TestsTable({ tests, windowDays, now, testHref, minTestMs }: { tests: TestCost[]; windowDays: number; now: number; testHref: (testId: string) => string; minTestMs: number }) {
  const top = Math.max(0, ...tests.map((test) => test.costShare));
  const columns: DataTableColumn<TestRow>[] = [
    {
      key: "test",
      header: "Test",
      className: "min-w-[14rem] max-w-[22rem]",
      render: (_, { cost }) => (
        <span className="block min-w-0">
          <span className="block truncate font-mono text-code text-ink" title={cost.test.name}>
            {cost.test.name || cost.test.id}
          </span>
          <span className="flex flex-wrap items-center gap-1.5 text-meta text-ink-muted">
            <span className="truncate" title={cost.test.package}>
              {[cost.project, shortPackage(cost.test.package)].filter(Boolean).join(" · ")}
            </span>
            {cost.candidate && <CandidateTag />}
            {(cost.flakeState === "flaky" || cost.flakeState === "suspected" || cost.flakeState === "quarantined") && (
              <Tag tone={cost.flakeState === "quarantined" ? "neutral" : "warning"} title={FLAKE_STATE[cost.flakeState].means}>
                {FLAKE_STATE[cost.flakeState].label}
              </Tag>
            )}
          </span>
        </span>
      ),
    },
    { key: "lanes", header: "Lanes", render: (_, { cost }) => <span className="font-mono text-code text-ink">{cost.lanes.join(", ") || "—"}</span> },
    {
      key: "perDay",
      header: "Runs/day",
      numeric: true,
      render: (_, { cost }) => (
        <span className="whitespace-nowrap text-ink" title={`${cost.runs.toLocaleString()} runs in ${windowDays} days`}>
          {formatPerDay(cost.runsPerDay)}
        </span>
      ),
    },
    {
      key: "wall",
      header: "Median wall",
      numeric: true,
      render: (_, { cost }) =>
        cost.duration ? (
          <span className="block whitespace-nowrap">
            {/* The server estimates a test's median from half-octave buckets (within about 41%): "≈". */}
            <span className="block text-ink" title={`Estimated within about 41%; p90 ≈ ${formatSpan(cost.duration.p90Ms)}`} data-testid={`tests-cost-test-median-${cost.test.name}`}>
              ≈{formatSpan(cost.duration.medianMs)}
            </span>
            <span className="block text-meta text-ink-muted">{formatSpan(cost.duration.totalMs)} total</span>
          </span>
        ) : (
          <span className="text-ink-muted">—</span>
        ),
    },
    {
      key: "share",
      header: "Cost share",
      numeric: true,
      render: (_, { cost }) => <ShareCell share={cost.costShare} top={top} basis="wall" testId={`tests-cost-test-share-${cost.test.name}`} />,
    },
    { key: "value", header: "Value", className: "min-w-[13rem]", render: (_, { cost }) => <ValueCell lines={testValue(cost, windowDays, now)} testId={`tests-cost-test-value-${cost.test.name}`} /> },
  ];
  return (
    <Section title="Tests" note={`By their share of the time tests took, in wall time: go test reports no CPU per test. Tests under ${formatSpan(minTestMs)} are not counted.`} testId="tests-cost-tests" flush>
      {tests.length === 0 ? (
        <p className="px-4 pb-4 text-ui text-ink-muted" data-testid="tests-cost-tests-none">
          No test over {formatSpan(minTestMs)} ran in this window: the lanes above are all there is to rank.
        </p>
      ) : (
        <DataTable<TestRow>
          flush
          stacked
          ariaLabel="Tests by their share of CI cost"
          columns={columns}
          data={tests.map((cost) => ({ cost }))}
          getRowKey={({ cost }) => `${cost.project}/${cost.test.id}`}
          getRowHref={({ cost }) => testHref(cost.test.id)}
          getRowLabel={({ cost }) => `${cost.test.name}: ${formatShare(cost.costShare)} of test time`}
          getRowProps={({ cost }) => ({ className: "align-top", "data-testid": `tests-cost-test-${cost.test.name}`, "data-candidate": cost.candidate ? "true" : undefined })}
        />
      )}
    </Section>
  );
}

/** The costliest rows that caught nothing, each with what to do and the command that starts it. */
function Candidates({ report, windowDays, testHref }: { report: TestCostReport; windowDays: number; testHref: (testId: string) => string }) {
  const lanes = report.lanes.filter((lane) => lane.candidate);
  const tests = report.tests.filter((test) => test.candidate);
  const count = lanes.length + tests.length;
  return (
    <Section title="Expensive, never caught anything" note={CAUGHT_NOTHING_MEANS} testId="tests-cost-candidates">
      {count === 0 ? (
        <p className="text-ui text-ink-muted" data-testid="tests-cost-candidates-none">
          Every costly lane and test caught something in the last {windowDays} days.
        </p>
      ) : (
        <ul className="divide-y divide-border-subtle" aria-label="Costly lanes and tests that caught nothing">
          {lanes.map((lane) => (
            <CandidateItem
              key={rowId(lane)}
              kind="Lane"
              name={<span className="font-mono text-code text-ink">{lane.lane}</span>}
              detail={`${gateWords(lane.event)} · ${formatShare(lane.costShare)} of the cost in ${BASIS_WORD[lane.costBasis]} time · ${formatPerDay(lane.runsPerDay)} runs/day`}
              action={laneAction(lane)}
              testId={`tests-cost-candidate-lane-${rowId(lane)}`}
            />
          ))}
          {tests.map((test) => (
            <CandidateItem
              key={`${test.project}/${test.test.id}`}
              kind="Test"
              name={
                <Link href={testHref(test.test.id)} className="truncate font-mono text-code text-ink underline-offset-2 hover:underline">
                  {test.test.name || test.test.id}
                </Link>
              }
              detail={`${shortPackage(test.test.package)} · ${formatShare(test.costShare)} of test time · ${formatPerDay(test.runsPerDay)} runs/day${test.flakeState === "flaky" || test.flakeState === "suspected" ? ` · ${FLAKE_STATE[test.flakeState].label.toLowerCase()}` : ""}`}
              action={testAction(test, windowDays)}
              testId={`tests-cost-candidate-test-${test.test.name}`}
            />
          ))}
        </ul>
      )}
    </Section>
  );
}

function CandidateItem({ kind, name, detail, action, testId }: { kind: string; name: ReactNode; detail: string; action: ReturnType<typeof laneAction>; testId: string }) {
  return (
    <li className="space-y-1.5 py-3 first:pt-0 last:pb-0" data-testid={testId}>
      <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
        <span className="text-meta text-ink-muted">{kind}</span>
        {name}
        <CandidateTag />
      </div>
      <p className="text-meta text-ink-muted">{detail}</p>
      <p className="text-ui text-ink" data-testid={`${testId}-hint`}>
        {action.hint}
      </p>
      {action.command && <CommandLine command={action.command} />}
    </li>
  );
}

/** What the figures can and cannot say: the page's own caveats, then the server's, as it sent them. */
function CostNotes({ report }: { report: TestCostReport }) {
  return (
    <ul className="list-disc space-y-1 pl-4 text-meta text-ink-muted" aria-label="About these figures" data-testid="tests-cost-notes">
      <li>
        A PR-check failure is counted apart from a real failure: until control-plane#5219 a PR check records no branch or PR number, so a catch and a PR that changed
        behaviour and updated the test look the same.
      </li>
      <li>CPU appears only for runs captured by a forge that records it. A row without it is ranked by wall time, and says so.</li>
      <li>Tests under {formatSpan(report.minTestMs)} are not counted, and a test&apos;s median (≈) is an estimate.</li>
      <li>The window is whole UTC days, and counts start when this control plane began ranking cost: nothing before it is backfilled.</li>
      {report.notes.map((note) => (
        <li key={note} data-testid="tests-cost-server-note">
          {note}
        </li>
      ))}
    </ul>
  );
}

/** A control plane that does not advertise "test-cost": no ranking to show, and how to review a local report meanwhile. */
function CostNotRanked({ storesRuns }: { storesRuns?: boolean }) {
  return (
    <StateFrame testId="tests-cost-not-ranked" icon={<Timer className="h-4 w-4" />} title="This control plane does not rank CI cost yet">
      <p>
        {storesRuns ? "It stores test runs, but does not yet say where CI time goes." : "It does not yet say where CI time goes."} Meanwhile, review the latest
        locally recorded source&apos;s report from your checkout. This includes all its lanes, not a time-window cost ranking:
      </p>
      <div className="pt-1">
        <CommandLine command="reliant forge test report" />
      </div>
    </StateFrame>
  );
}
