// Copyright (c) 2026 Reliant Labs

/**
 * The aggregate Tests › Runs and Tests › Flaky tests (TestsListAggregatePages):
 * one merged list for the projects in scope, in the server's order, a
 * Project column, paging by the server's token, what one project's page adds, and the
 * states: a selection too large for one read, no access, an older server.
 */

import { cleanup, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { afterEach, describe, expect, it, vi } from "vitest";

const nav = vi.hoisted(() => ({ navigateWithShellScope: vi.fn(), setLastPick: vi.fn() }));

vi.mock("../../../Layout/shellScopeNav", () => ({ navigateWithShellScope: nav.navigateWithShellScope }));
vi.mock("../../../Layout/sidebar/shellProject", () => ({
  useShellLastPick: (select: (state: { set: (key: string) => void }) => unknown) => select({ set: nav.setLastPick }),
  useShellSeveral: () => ({ mode: null, rows: [] }),
  sectionsAppOf: () => null,
  deployedAppOf: () => null,
}));

import type { ListFlakyTestsRequest, ListTestRunsRequest } from "@/gen/controlplane/services/tests/v1/tests_pb";
import type { FlakyRequest, RunsRequest } from "@/services/controlPlane/tests/types";
import {
  flakyRequest,
  runsRequest,
  WireFlakeState,
  WireIngestState,
  WireRunOutcome,
  WireRunSource,
  type WireFlake,
  type WireListFlakyResponse,
  type WireListRunsResponse,
  type WireRunSummary,
} from "@/services/controlPlane/tests/wire";

import { flakyTestPath } from "../../Console/paths";
import { FlakyAggregatePage, RunsAggregatePage, runsTotals } from "../TestsListAggregatePages";
import { fixtureTests, type FixtureTests } from "../fixtures";
import { renderWithTests } from "./testsTestUtils";

const APPS = [
  { key: "p1", name: "Shop", app: "shop", deployed: true },
  { key: "p2", name: "Blog", app: "blog", deployed: true },
];

// A fixed moment: no assertion reads a relative time, and the rows are ordered by the server.
const NOW = Date.UTC(2026, 10, 18, 15, 30);

function run(id: string, project: string, outcome: number, hoursAgo: number): WireRunSummary {
  return {
    runId: id,
    project,
    gitCommit: `${id}c0ffee99`,
    treeHash: "t",
    dirty: false,
    branch: "main",
    baseSha: "",
    lane: "unit",
    source: WireRunSource.CI,
    environmentId: "",
    startedAt: timestampFromMs(NOW - hoursAgo * 3_600_000 - 60_000),
    finishedAt: timestampFromMs(NOW - hoursAgo * 3_600_000),
    exitCode: outcome === WireRunOutcome.FAILED ? 1 : 0,
    outcome,
    ingestState: WireIngestState.INGESTED,
    ingestError: "",
    totals: { passed: 10n, failed: outcome === WireRunOutcome.FAILED ? 2n : 0n, skipped: 0n, retryPassed: 0n },
    forgeVersion: "v1.12.0",
    uploadedBy: "ci",
  };
}

function flake(name: string, project: string, state: number, score: number): WireFlake {
  return {
    test: { id: `go:example.com/${project}/internal/x:${name}`, lang: "go", package: `example.com/${project}/internal/x`, name, file: "", line: 0 },
    state,
    score,
    scoreRuns: 120n,
    confirmedEvents30d: 2,
    signals: [],
    lastEventAt: timestampFromMs(NOW - 2 * 3_600_000),
    issueUrl: "",
    project,
  };
}

type RunsHandler = (req: ListTestRunsRequest) => WireListRunsResponse;
type FlakyHandler = (req: ListFlakyTestsRequest) => WireListFlakyResponse;

/** The fixture TestsService with its merged lists answered by `listTestRuns` / `listFlakyTests`. */
function fixture({ listTestRuns, listFlakyTests }: { listTestRuns?: RunsHandler; listFlakyTests?: FlakyHandler }): FixtureTests {
  const tests = fixtureTests();
  if (listTestRuns) tests.handlers.listTestRuns = listTestRuns;
  if (listFlakyTests) tests.handlers.listFlakyTests = listFlakyTests;
  return tests;
}

const refusing = (code: Code, message: string) => () => {
  throw new ConnectError(message, code);
};

afterEach(() => {
  cleanup();
  nav.navigateWithShellScope.mockClear();
  nav.setLastPick.mockClear();
});

describe("the request across projects", () => {
  it("sends the projects sorted, each once, with no single project", () => {
    const req: RunsRequest = { orgId: "org-1", project: "", projects: ["shop", "blog", "shop"], filters: {}, pageSize: 50 };
    expect(runsRequest(req)).toMatchObject({ project: "", projects: ["blog", "shop"], pageSize: 50 });
    const flaky: FlakyRequest = { orgId: null, project: "", projects: ["shop", "blog"], filters: {} };
    expect(flakyRequest(flaky)).toMatchObject({ project: "", projects: ["blog", "shop"] });
    // One project, as before: no `projects` on the wire.
    expect(runsRequest({ orgId: null, project: "shop", filters: {} })).not.toHaveProperty("projects");
  });
});

describe("the aggregate Tests › Runs", () => {
  const PAGE_1: WireListRunsResponse = { runs: [run("r3", "shop", WireRunOutcome.FAILED, 1), run("r2", "blog", WireRunOutcome.PASSED, 2)], nextPageToken: "tok-2", totalCount: 3n };
  const PAGE_2: WireListRunsResponse = { runs: [run("r1", "shop", WireRunOutcome.PASSED, 5)], nextPageToken: "" };

  it("reads one merged list for the projects' apps, in the server's order, each row naming its project", async () => {
    const list = vi.fn<RunsHandler>((req) => (req.pageToken ? PAGE_2 : PAGE_1));
    renderWithTests(fixture({ listTestRuns: list }), <RunsAggregatePage page={{ kind: "tests-runs" }} apps={APPS} mode="many" />);
    const rows = await screen.findAllByTestId(/^runs-aggregate-row-/);
    expect(list).toHaveBeenCalledTimes(1);
    expect(list.mock.calls[0]![0]).toMatchObject({ project: "", projects: ["blog", "shop"], pageToken: "" });
    expect(rows.map((row) => row.getAttribute("data-testid"))).toEqual(["runs-aggregate-row-r3", "runs-aggregate-row-r2"]);
    expect(within(rows[0]!).getByTestId("merged-row-project")).toHaveTextContent("Shop");
    expect(within(rows[0]!).getByText("2 failed")).toBeInTheDocument();
    expect(within(rows[1]!).getByTestId("merged-row-project")).toHaveTextContent("Blog");
    // A row opens its run in its project alone.
    expect(rows[0]).toHaveAttribute("href", "/forge/p/shop/tests/runs/r3");
    // The server's count, and the failures among the runs on screen, named as such: one slim line, no strip.
    expect(screen.queryByTestId("aggregate-totals")).toBeNull();
    expect(screen.getByTestId("runs-aggregate-totals")).toHaveTextContent("3 runs recorded · 1 failed, of the newest 2");
    expect(screen.queryByRole("note")).toBeNull();
    expect(screen.getByTestId("aggregate-more")).toHaveTextContent("One project's page filters its runs by branch, commit, release, environment, lane, source and status.");
  });

  it("loads the next page with the server's token, and stops when it gives none", async () => {
    const user = userEvent.setup();
    const list = vi.fn<RunsHandler>((req) => (req.pageToken ? PAGE_2 : PAGE_1));
    renderWithTests(fixture({ listTestRuns: list }), <RunsAggregatePage page={{ kind: "tests-runs" }} apps={APPS} mode="all" />);
    await user.click(await screen.findByTestId("runs-aggregate-more"));
    expect(await screen.findByTestId("runs-aggregate-row-r1")).toBeInTheDocument();
    expect(list.mock.calls[1]![0]).toMatchObject({ projects: ["blog", "shop"], pageToken: "tok-2" });
    expect(screen.queryByTestId("runs-aggregate-more")).toBeNull();
  });

  it("drills into the run's project alone", async () => {
    const user = userEvent.setup();
    renderWithTests(fixture({ listTestRuns: () => PAGE_1 }), <RunsAggregatePage page={{ kind: "tests-runs" }} apps={APPS} mode="many" />);
    await user.click(await screen.findByTestId("runs-aggregate-row-r2"));
    expect(nav.setLastPick).toHaveBeenCalledWith("p2");
    expect(nav.navigateWithShellScope).toHaveBeenCalledWith(undefined, { to: "/forge/p/blog/tests/runs/r2" });
  });

  it("shows no totals line without the server's count", () => {
    expect(runsTotals(null, [])).toBeUndefined();
  });

  it("reads an older control plane's refusal of the empty project as not available", async () => {
    renderWithTests(fixture({ listTestRuns: refusing(Code.InvalidArgument, "project: value is required") }), <RunsAggregatePage page={{ kind: "tests-runs" }} apps={APPS} mode="many" />);
    expect(await screen.findByTestId("aggregate-list-unavailable")).toHaveTextContent("Lists of runs across projects aren't available here yet");
    expect(screen.queryByTestId("runs-aggregate-totals")).toBeNull();
  });

  it("says when the reader may read no run of these projects", async () => {
    renderWithTests(fixture({ listTestRuns: refusing(Code.PermissionDenied, "denied") }), <RunsAggregatePage page={{ kind: "tests-runs" }} apps={APPS} mode="many" />);
    expect(await screen.findByTestId("aggregate-list-denied")).toHaveTextContent("You can't read test runs in these projects");
    expect(screen.getByTestId("aggregate-more")).toBeInTheDocument();
  });

  it("asks the reader to narrow a selection larger than one read, and reads nothing", () => {
    const list = vi.fn<RunsHandler>();
    const many = Array.from({ length: 51 }, (_, i) => ({ key: `k${i}`, name: `App ${i}`, app: `app-${i}` }));
    renderWithTests(fixture({ listTestRuns: list }), <RunsAggregatePage page={{ kind: "tests-runs" }} apps={many} mode="all" />);
    expect(screen.getByTestId("aggregate-too-many")).toHaveTextContent("One list covers at most 50 projects.");
    expect(list).not.toHaveBeenCalled();
  });
});

describe("the aggregate Tests › Flaky tests", () => {
  const PAGE_1: WireListFlakyResponse = { tests: [flake("TestCheckout", "shop", WireFlakeState.FLAKY, 0.12), flake("TestFeed", "blog", WireFlakeState.SUSPECTED, 0.04)], nextPageToken: "f-2" };
  const PAGE_2: WireListFlakyResponse = { tests: [flake("TestSlug", "blog", WireFlakeState.QUARANTINED, 0.01)], nextPageToken: "" };

  it("lists every project's flaky tests by flake rate, with project, state and rate, each opening its test", async () => {
    const user = userEvent.setup();
    const list = vi.fn<FlakyHandler>((req) => (req.pageToken ? PAGE_2 : PAGE_1));
    renderWithTests(fixture({ listFlakyTests: list }), <FlakyAggregatePage page={{ kind: "tests-flaky" }} apps={APPS} mode="many" />);
    const list1 = await screen.findByTestId("flaky-aggregate-list");
    const rows = within(list1).getAllByRole("listitem");
    expect(list.mock.calls[0]![0]).toMatchObject({ project: "", projects: ["blog", "shop"] });
    expect(within(rows[0]!).getByTestId("merged-row-project")).toHaveTextContent("Shop");
    expect(within(rows[0]!).getByText("TestCheckout")).toBeInTheDocument();
    expect(within(rows[0]!).getByText("Flaky")).toBeInTheDocument();
    expect(within(rows[0]!).getByText("12%")).toBeInTheDocument();
    expect(within(rows[1]!).getByText("Suspected")).toBeInTheDocument();
    expect(rows[0]).toHaveAttribute("href", flakyTestPath("shop", "go:example.com/shop/internal/x:TestCheckout"));
    expect(screen.getByTestId("aggregate-more")).toHaveTextContent("One project's page filters by state and shows each test's recent runs.");
    await user.click(screen.getByTestId("flaky-aggregate-more"));
    expect(await within(list1).findByText("TestSlug")).toBeInTheDocument();
    expect(list.mock.calls[1]![0]).toMatchObject({ pageToken: "f-2" });
  });

  it("says the reader's access is limited when the server refuses a caller bound to some environments", async () => {
    renderWithTests(fixture({ listFlakyTests: refusing(Code.PermissionDenied, "bound to an environment") }), <FlakyAggregatePage page={{ kind: "tests-flaky" }} apps={APPS} mode="many" />);
    expect(await screen.findByTestId("aggregate-list-denied")).toHaveTextContent("Your access is limited to some environments");
    expect(screen.queryByTestId("flaky-aggregate-list")).toBeNull();
  });

  it("reads Unimplemented as not available, never as no flaky tests", async () => {
    renderWithTests(fixture({ listFlakyTests: refusing(Code.Unimplemented, "unknown method") }), <FlakyAggregatePage page={{ kind: "tests-flaky" }} apps={APPS} mode="many" />);
    expect(await screen.findByTestId("aggregate-list-unavailable")).toBeInTheDocument();
    expect(screen.queryByTestId("flaky-aggregate-empty")).toBeNull();
  });
});
