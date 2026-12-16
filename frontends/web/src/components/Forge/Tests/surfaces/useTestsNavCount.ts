// Copyright (c) 2026 Reliant Labs

import { useMemo } from "react";

import { isSetFocus, useAppSet } from "@/hooks/appSet";
import { useAppTestSummary, useTestPortfolio, useTestSummary } from "@/hooks/test-queries";
import type { PortfolioProject, TestsFlakePolicy } from "@/services/controlPlane/tests/types";

import { testsAttentionCount } from "./surfacesModel";

/**
 * The Tests nav group's badge count for `project`: the console nav model's
 * `navCounts.tests` (useConsoleNavCounts), drawn by navConfig/tests.tsx.
 * The default branch's flaky tests, plus its suspected ones when the
 * project acts at `suspected` (surfacesModel.ts testsAttentionCount; the
 * policy is the summary's, flaky-only while the server does not say).
 *
 * The default branch's summary is the Tests Overview's own read, so it costs
 * no request of its own. 0 while it loads, and on any failure: a control
 * plane without TestsService answers Unimplemented, which is never retried.
 *
 * Over a set of apps (hooks/appSet.tsx) the badge is the set's merged
 * summary's (test-queries.ts mergeSummaries), read on every page without a
 * summary per member: the members' flaky and suspected counts from ONE
 * GetTestPortfolio (its rows are GetTestSummary's default-branch counts), and
 * the policy of the member mergeSummaries leads with (setTestsLead), whose
 * own summary is the one other read.
 */
export function useTestsNavCount(project: string): number {
  const set = useAppSet();
  const inSet = isSetFocus(set, project);
  const apps = useMemo(() => (inSet ? set.members.map((member) => member.app) : null), [inSet, set]);
  const summary = useTestSummary(inSet ? "" : project);
  const portfolio = useTestPortfolio(apps);
  const lead = apps && portfolio.data ? setTestsLead(apps, portfolio.data.projects, set?.focus ?? project) : "";
  const leadSummary = useAppTestSummary(lead);
  if (!apps) return testsAttentionCount(summary.data, summary.data?.flakePolicy ?? "flaky");
  if (!portfolio.data || !leadSummary.data) return 0;
  return setTestsAttentionCount(apps, portfolio.data.projects, leadSummary.data.flakePolicy);
}

/** The set's badge: the members' flaky tests, and their suspected ones when the lead member acts at `suspected` (mergeSummaries' figures). */
export function setTestsAttentionCount(apps: readonly string[], rows: readonly PortfolioProject[], leadPolicy: TestsFlakePolicy): number {
  const members = rows.filter((row) => apps.includes(row.project));
  const sum = (pick: (row: PortfolioProject) => number) => members.reduce((n, row) => n + pick(row), 0);
  return testsAttentionCount({ flaky: sum((row) => row.flaky), suspected: sum((row) => row.suspected) }, leadPolicy);
}

/**
 * The member whose summary a set's merged summary leads with
 * (test-queries.ts mergeSummaries), from the portfolio's rows: `focus` when
 * it has a commit report, else the member reported (or run) last, the
 * earlier member on a tie.
 */
export function setTestsLead(apps: readonly string[], rows: readonly PortfolioProject[], focus: string): string {
  const byApp = new Map(rows.map((row) => [row.project, row]));
  if (byApp.get(focus)?.latest) return focus;
  const at = (app: string) => {
    const row = byApp.get(app);
    return row?.latest?.updatedMs ?? row?.lastRun?.startedMs ?? 0;
  };
  return apps.reduce((best, app) => (at(app) > at(best) ? app : best), apps[0] ?? focus);
}
