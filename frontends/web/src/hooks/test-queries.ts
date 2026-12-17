// Copyright (c) 2026 Reliant Labs

/**
 * React Query hooks for the Tests pages: TestsService's reads, over the
 * generated query options (hooks/controlplane/tests-service-hooks_gen.ts).
 * The cache holds the messages; each read maps its answer into the console's
 * types in `select` (services/controlPlane/tests/wire.ts). Under a
 * TransportScope (the forge tour's sample app, a test's fixture) every read
 * goes to the scope's transport, by the QueryClient it runs on.
 *
 * Every request names the org and the forge project, so the generated key
 * does too: two orgs or two projects never share an answer. Runs arrive with
 * every CI lane and ingest fills their figures in within a minute, so the
 * summary and the runs list go stale after 30s; a commit's coverage never
 * changes once read, nothing polls.
 *
 * Without a control plane (config.js's CONTROL_PLANE_API_URL unset) there is
 * no service to ask, and a read on the app's transport fails Unimplemented,
 * the answer of a control plane without TestsService: the pages say "this
 * control plane doesn't store test runs yet", never "unavailable"
 * (onControlPlane).
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { useInfiniteQuery, useQueries, useQuery, type InfiniteData, type QueryClient } from "@tanstack/react-query";

import type { ListFlakyTestsResponse, ListTestRunsResponse } from "@/gen/controlplane/services/tests/v1/tests_pb";
import { deployServiceQueries } from "@/hooks/controlplane/deploy-service-hooks_gen";
import { testsServiceQueries } from "@/hooks/controlplane/tests-service-hooks_gen";
import { keepPreviousInOrg, orgQueryEnabled, useOrgScope, withOrgFailure, type OrgScope } from "@/lib/orgScope";
import { transportOf } from "@/lib/transportScope";
import { CONTROL_PLANE_API_URL } from "@/services/controlPlane/config";
import { testsRetry, testsRetryDelay } from "@/services/controlPlane/tests/errors";
import { getTestCost } from "@/services/controlPlane/tests/testApi";
import type { CostEvent, CoverageTarget, FlakyFilters, TestRunFilters } from "@/services/controlPlane/tests/types";
import {
  coverageRequest,
  coverageTreeOf,
  fileCoverageOf,
  fileCoverageRequest,
  flakePageOf,
  flakyRequest,
  portfolioOf,
  portfolioRequest,
  releaseTestsOf,
  releaseTestsRequest,
  runDetailOf,
  runPageOf,
  runRequest,
  runsRequest,
  summaryOf,
  summaryRequest,
  testDetailOf,
  testRequest,
} from "@/services/controlPlane/tests/wire";

/** GetTestPortfolio names at most this many projects. */
export const PORTFOLIO_MAX_PROJECTS = 50;

export const testKeys = {
  all: (orgId: string | null, project: string) => ["tests", orgId ?? "", project] as const,
  summary: (orgId: string | null, project: string, branch: string, environmentId: string) => [...testKeys.all(orgId, project), "summary", branch, environmentId] as const,
  runs: (orgId: string | null, project: string, filters: TestRunFilters) => [...testKeys.all(orgId, project), "runs", filters] as const,
  run: (orgId: string | null, project: string, runId: string) => [...testKeys.all(orgId, project), "run", runId] as const,
  coverage: (orgId: string | null, project: string, query: CoverageQuery) => [...testKeys.all(orgId, project), "coverage", query] as const,
  fileCoverage: (orgId: string | null, project: string, target: CoverageTarget, path: string, baseSha: string) =>
    [...testKeys.all(orgId, project), "file", target, path, baseSha] as const,
  release: (orgId: string | null, project: string, version: string) => [...testKeys.all(orgId, project), "release", version] as const,
  flaky: (orgId: string | null, project: string, filters: FlakyFilters) => [...testKeys.all(orgId, project), "flaky", filters] as const,
  test: (orgId: string | null, project: string, testId: string) => [...testKeys.all(orgId, project), "test", testId] as const,
  cost: (orgId: string | null, project: string, query: CostQuery) => [...testKeys.all(orgId, project), "cost", query.windowDays, query.event ?? ""] as const,
  /**
   * Several projects at once (GetTestPortfolio), sorted so a selection in any
   * order shares one answer. Its third segment is an object, never a project
   * name, so it cannot collide with one project's keys; Refresh of the org
   * (`["tests", orgId]`) covers it.
   */
  portfolio: (orgId: string | null, projects: readonly string[] | "all") =>
    ["tests", orgId ?? "", { portfolio: projects === "all" ? "all" : [...new Set(projects)].sort() }] as const,
};

/** Each project once, sorted: a key and a request in any order of selection are one, and a page token stays valid. */
function sortedProjects(projects: readonly string[]): string[] {
  return [...new Set(projects)].sort();
}

const READ = {
  retry: testsRetry,
  retryDelay: testsRetryDelay,
} as const;
const LIVE = { ...READ, staleTime: 30_000 } as const;
const SETTLED = { ...READ, staleTime: 5 * 60_000 } as const;

/** Rows per page of the runs and flaky tables. */
export const TESTS_PAGE_SIZE = 50;

/**
 * `options` (a generated read's, testsServiceQueries) with its fetch refused
 * as Unimplemented when it would reach the app's transport and this
 * deployment has no control plane: the same answer as a control plane
 * without TestsService. A scope's transport (a fixture pack's) needs no
 * control plane. For hooks and for `queryClient.fetchQuery` alike.
 */
export function onControlPlane<O extends { queryFn?: unknown }>(options: O): O {
  const queryFn = options.queryFn as ((context: { client: QueryClient }) => unknown) | undefined;
  if (typeof queryFn !== "function") return options;
  return {
    ...options,
    queryFn: (context: { client: QueryClient }) => {
      refuseWithoutControlPlane(context.client);
      return queryFn(context);
    },
  };
}

/**
 * onControlPlane's refusal, for an imperative caller to make before it reads
 * on `client` (`client.fetchQuery(testsServiceQueries.…)`): Unimplemented when
 * the read would reach the app's transport and this deployment has no control plane.
 */
export function refuseWithoutControlPlane(client: QueryClient): void {
  if (!CONTROL_PLANE_API_URL && transportOf(client) === undefined) throw new ConnectError("no control plane is configured", Code.Unimplemented);
}

/** A paged request as an infinite read takes it: the page token is the read's page param, never its key. */
const firstPage = <R extends { pageToken: string }>({ pageToken: _first, ...req }: R): Omit<R, "pageToken"> => req;

/** A read in `org`: refused without a control plane, and failing with the org's error while it failed to resolve. */
const inOrg = <O extends { queryFn?: unknown }>(options: O, org: OrgScope): O => withOrgFailure(onControlPlane(options), org);

const runPages = (data: InfiniteData<ListTestRunsResponse, string>) => ({ pages: data.pages.map(runPageOf), pageParams: data.pageParams });
const flakePages = (data: InfiniteData<ListFlakyTestsResponse, string>) => ({ pages: data.pages.map(flakePageOf), pageParams: data.pageParams });

/**
 * One branch's test health (the default branch when `branch` is empty), from
 * runs recorded against `environmentId` when one is named. What the Tests
 * Overview reads, and what decides its state. `project` empty: nothing is fetched.
 */
export function useTestSummary(project: string, { branch, environmentId }: { branch?: string; environmentId?: string } = {}) {
  const org = useOrgScope();
  return useQuery(
    inOrg(
      testsServiceQueries.getTestSummary(summaryRequest({ orgId: org.orgId, project, branch, environmentId }), {
        enabled: !!project && orgQueryEnabled(org),
        ...LIVE,
        select: summaryOf,
      }),
      org
    )
  );
}

/** Recorded runs matching `filters`, newest first, paged by the server's token. `null` filters: nothing is fetched. */
export function useTestRuns(project: string, filters: TestRunFilters | null) {
  const org = useOrgScope();
  return useInfiniteQuery(
    inOrg(
      testsServiceQueries.listTestRunsInfinite(firstPage(runsRequest({ orgId: org.orgId, project, filters: filters ?? {}, pageSize: TESTS_PAGE_SIZE })), {
        enabled: !!project && !!filters && orgQueryEnabled(org),
        // Only an answer read in this org: every request names it (generated key).
        placeholderData: keepPreviousInOrg(org.orgId),
        ...LIVE,
        select: runPages,
      }),
      org
    )
  );
}

/** One run: its failures with output, retry passes, slowest tests and zero-evidence packages. */
export function useTestRun(project: string, runId: string) {
  const org = useOrgScope();
  return useQuery(
    inOrg(
      testsServiceQueries.getTestRun(runRequest({ orgId: org.orgId, project, runId }), {
        enabled: !!project && !!runId && orgQueryEnabled(org),
        ...LIVE,
        select: runDetailOf,
      }),
      org
    )
  );
}

/** What GetCoverage is asked: whose report, which path, against which base, through which lens. */
export interface CoverageQuery {
  target: CoverageTarget;
  path: string;
  lane?: string;
  baseSha?: string;
  onlyE2e?: boolean;
  changedOnly?: boolean;
}

/** One path's coverage and its children. `null` query: nothing is fetched. */
export function useCoverage(project: string, query: CoverageQuery | null) {
  const org = useOrgScope();
  const options = testsServiceQueries.getCoverage(coverageRequest({ orgId: org.orgId, project, ...(query ?? { target: { gitCommit: "" }, path: "" }) }), {
    enabled: !!project && !!query && orgQueryEnabled(org),
    // Do not carry a previous selection through null: QueryObserver retains
    // its last successful query even after observing a disabled empty key.
    ...SETTLED,
    select: coverageTreeOf,
  });
  return useQuery(
    inOrg(
      {
        ...options,
        // A disabled selection is not a request, even one with default fields.
        queryKey: query ? options.queryKey : ["tests-coverage-disabled", org.orgId, project],
      },
      org
    )
  );
}

/** One file's coverage line by line, and its blob id. `path` empty: nothing is fetched. */
export function useFileCoverage(project: string, target: CoverageTarget | null, path: string, baseSha?: string) {
  const org = useOrgScope();
  return useQuery(
    inOrg(
      testsServiceQueries.getFileCoverage(fileCoverageRequest({ orgId: org.orgId, project, target: target ?? { gitCommit: "" }, path, baseSha }), {
        enabled: !!project && !!target && !!path && orgQueryEnabled(org),
        ...SETTLED,
        select: fileCoverageOf,
      }),
      org
    )
  );
}

/** A release's test evidence: its commit's report, and what changed since the previous release. */
export function useReleaseTests(project: string, version: string) {
  const org = useOrgScope();
  return useQuery(
    inOrg(
      testsServiceQueries.getReleaseTests(releaseTestsRequest({ orgId: org.orgId, project, version }), {
        enabled: !!project && !!version && orgQueryEnabled(org),
        ...LIVE,
        select: releaseTestsOf,
      }),
      org
    )
  );
}

/** Tests that are, or were, flaky, highest flake rate first. `null` filters: nothing is fetched. */
export function useFlakyTests(project: string, filters: FlakyFilters | null) {
  const org = useOrgScope();
  return useInfiniteQuery(
    inOrg(
      testsServiceQueries.listFlakyTestsInfinite(firstPage(flakyRequest({ orgId: org.orgId, project, filters: filters ?? {}, pageSize: TESTS_PAGE_SIZE })), {
        enabled: !!project && !!filters && orgQueryEnabled(org),
        // Only an answer read in this org: every request names it (generated key).
        placeholderData: keepPreviousInOrg(org.orgId),
        ...LIVE,
        select: flakePages,
      }),
      org
    )
  );
}

/** GetTest's options for one test, as useTest and useTests read it. */
const testRead = (org: OrgScope, project: string, testId: string) =>
  inOrg(
    testsServiceQueries.getTest(testRequest({ orgId: org.orgId, project, testId }), {
      enabled: !!project && !!testId && orgQueryEnabled(org),
      ...LIVE,
      select: testDetailOf,
    }),
    org
  );

/**
 * Several tests' records at once, by the same key as useTest: what the Flaky
 * tests list draws each row's recent runs from, so opening a test is
 * answered from the cache.
 */
export function useTests(project: string, testIds: readonly string[]) {
  const org = useOrgScope();
  return useQueries({ queries: testIds.map((testId) => testRead(org, project, testId)) });
}

/** One test: its outcomes over its last runs, flake record, events and failure signatures. */
export function useTest(project: string, testId: string) {
  const org = useOrgScope();
  return useQuery(testRead(org, project, testId));
}

/**
 * Several projects' test health on their default branches, and the server's
 * totals across them (GetTestPortfolio): what the aggregate Tests, Coverage
 * and Overview pages read. `projects` is the forge apps, as every other Tests
 * read names one; `"all"` asks for every project of the org with a recorded
 * run (the server lists and totals the 50 most recent, and says when it
 * truncated). A list longer than the server takes is cut to its first 50
 * (`capped`): totals are never stitched together from several answers in the
 * browser. `null`: nothing is fetched.
 */
export function useTestPortfolio(projects: readonly string[] | "all" | null) {
  const org = useOrgScope();
  const named = projects === null || projects === "all" ? [] : [...new Set(projects)].sort();
  const sent = named.slice(0, PORTFOLIO_MAX_PROJECTS);
  const capped = named.length > sent.length;
  const query = useQuery(
    inOrg(
      testsServiceQueries.getTestPortfolio(portfolioRequest({ orgId: org.orgId, projects: sent }), {
        enabled: (projects === "all" || sent.length > 0) && orgQueryEnabled(org),
        ...LIVE,
        select: portfolioOf,
      }),
      org
    )
  );
  return { ...query, capped };
}

/** ListTestRuns and ListFlakyTests name at most this many projects in one merged list. */
export const LIST_MAX_PROJECTS = 50;

/**
 * Several projects' list reads, as the aggregate Runs and Flaky pages make
 * them: the projects each once, sorted (a page token is valid only for the
 * same projects in the same order). More than one read takes is `tooMany`,
 * and nothing is fetched: a merged list is never stitched together from
 * several answers in the browser, so the page asks the reader to narrow.
 */
function acrossProjects(projects: readonly string[] | null): { sent: string[]; tooMany: boolean } {
  const named = projects === null ? [] : sortedProjects(projects);
  return named.length > LIST_MAX_PROJECTS ? { sent: [], tooMany: true } : { sent: named, tooMany: false };
}

/**
 * Several projects' runs merged into one list, newest first across them, paged
 * by the server's token (ListTestRuns.projects, control-plane#4013), narrowed
 * by `filters` (every ListTestRuns filter but the release, which needs one
 * project, and the environment, whose id is one project's). Its key is the
 * generated one, the request with the projects sorted. A server from before
 * it refuses the request (InvalidArgument on the empty project): the page
 * reads that as "not available here". `null`: nothing is fetched.
 */
export function useTestRunsAcross(projects: readonly string[] | null, filters: TestRunFilters = NO_FILTERS) {
  const org = useOrgScope();
  const { sent, tooMany } = acrossProjects(projects);
  const query = useInfiniteQuery(
    inOrg(
      testsServiceQueries.listTestRunsInfinite(firstPage(runsRequest({ orgId: org.orgId, project: "", projects: sent, filters, pageSize: TESTS_PAGE_SIZE })), {
        enabled: sent.length > 0 && orgQueryEnabled(org),
        // Only an answer read in this org: every request names it (generated key).
        placeholderData: keepPreviousInOrg(org.orgId),
        ...LIVE,
        select: runPages,
      }),
      org
    )
  );
  return { ...query, tooMany };
}

/**
 * Several projects' flaky tests merged into one list, by flake rate across
 * them (ListFlakyTests.projects), narrowed by `filters` (a state tab).
 * Authorized across the whole org: a caller bound to some environments is
 * refused (PermissionDenied). `null`: nothing is fetched.
 */
export function useFlakyTestsAcross(projects: readonly string[] | null, filters: FlakyFilters = NO_FILTERS) {
  const org = useOrgScope();
  const { sent, tooMany } = acrossProjects(projects);
  const query = useInfiniteQuery(
    inOrg(
      testsServiceQueries.listFlakyTestsInfinite(firstPage(flakyRequest({ orgId: org.orgId, project: "", projects: sent, filters, pageSize: TESTS_PAGE_SIZE })), {
        enabled: sent.length > 0 && orgQueryEnabled(org),
        placeholderData: keepPreviousInOrg(org.orgId),
        ...LIVE,
        select: flakePages,
      }),
      org
    )
  );
  return { ...query, tooMany };
}

const NO_FILTERS = {} as const;

/**
 * Tests of several projects at once, each by the same key as useTest: what a
 * flaky list across projects draws each row's recent runs from.
 */
export function useTestsAcross(tests: readonly { project: string; testId: string }[]) {
  const org = useOrgScope();
  return useQueries({ queries: tests.map(({ project, testId }) => testRead(org, project, testId)) });
}

/** What GetTestCost is asked: the window back from now, in days, and one gate kind (unset: every gate). */
export interface CostQuery {
  windowDays: number;
  event?: CostEvent;
}

/** Rows the Cost page asks for, of lanes and of tests: enough to rank a suite, under the server's 200. */
export const COST_TOP = 50;

/**
 * Where the project's CI time went over the window (GetTestCost, hand-wired
 * until vendored: services/controlPlane/tests/costService.ts), mapped by
 * wire.ts's costOf. Its key names the org and the project like every Tests
 * read; the answer moves only as runs are uploaded, so it is LIVE. `null`
 * query: nothing is fetched (the control plane does not advertise it).
 */
export function useTestCost(project: string, query: CostQuery | null) {
  const org = useOrgScope();
  const orgId = org.orgId;
  const { windowDays, event } = query ?? { windowDays: 0 };
  return useQuery(
    inOrg(
      {
        queryKey: testKeys.cost(orgId, project, { windowDays, event }),
        queryFn: ({ client, signal }: { client: QueryClient; signal: AbortSignal }) =>
          getTestCost({ orgId, project, windowDays, event, top: COST_TOP }, { signal }, transportOf(client)),
        enabled: !!project && !!query && orgQueryEnabled(org),
        ...LIVE,
      },
      org
    )
  );
}

/**
 * The TestsService behaviours this control plane says it implements
 * (GetCapabilities.test_features: "test-results", "test-cost", …). A page
 * asks before it calls a read a server may not have, and says so when the
 * feature is absent rather than calling it.
 */
export function useTestFeatures() {
  const org = useOrgScope();
  return useQuery(
    inOrg(
      deployServiceQueries.getCapabilities(
        { ...(org.orgId ? { orgId: org.orgId } : {}) },
        {
          enabled: orgQueryEnabled(org),
          ...SETTLED,
          select: (res) => res.testFeatures,
        }
      ),
      org
    )
  );
}
