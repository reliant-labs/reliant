// Copyright (c) 2026 Reliant Labs

/**
 * The Runs page's timeline card over forge's measured main gate: its
 * summary (span, lanes added up, the end of the critical path), a row per
 * run opening the run, lanes with no tests hatched and labelled, CPU as
 * cores or a dash, and the notes for a partial list and undated runs.
 */

import type { ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";

import { runOf } from "@/services/controlPlane/tests/wire";

import { FIXTURE_GATE_HOST, FIXTURE_GATE_NOW, fixtureGateRunsWire } from "../timelineFixtures";
import { CommitTimelineCard } from "../TestsTimeline";

vi.mock("@/components/forge-ui/link", () => ({
  default: ({ href, children, ...rest }: { href: string; children: ReactNode }) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
}));

const runs = () => fixtureGateRunsWire().map(runOf);
const runHref = (run: { runId: string }) => `/forge/p/forge/tests/runs/${run.runId}`;

describe("CommitTimelineCard", () => {
  it("sums up the gate: its span, its lanes added up, and the lane that finished last", () => {
    render(<CommitTimelineCard runs={runs()} runHref={runHref} now={FIXTURE_GATE_NOW} />);
    const gate = screen.getByTestId("tests-timeline-gate");
    expect(gate).toHaveAttribute("data-event", "main");
    expect(within(gate).getByText(/^Main gate of/)).toHaveTextContent(`Main gate of 00a26fe on ${FIXTURE_GATE_HOST}`);
    expect(screen.getByTestId("tests-timeline-span")).toHaveTextContent("1h 6m");
    expect(screen.getByTestId("tests-timeline-sum")).toHaveTextContent(/in parallel/);
    expect(screen.getByTestId("tests-timeline-critical")).toHaveTextContent("build");
  });

  it("draws one row per run, each opening its run", () => {
    const all = runs();
    render(<CommitTimelineCard runs={all} runHref={runHref} now={FIXTURE_GATE_NOW} />);
    const list = screen.getByRole("list", { name: /Lanes of the Main gate/ });
    const links = within(list).getAllByRole("link");
    expect(links).toHaveLength(all.length);
    // Numbered in start order (the list is newest first).
    const cliRace = all.filter((run) => run.lane === "cli-race").sort((a, b) => a.startedMs! - b.startedMs!);
    for (const [i, run] of cliRace.entries()) {
      const row = screen.getByTestId(`tests-timeline-row-${run.runId}`);
      expect(row).toHaveAttribute("href", runHref(run));
      expect(row).toHaveAccessibleName(new RegExp(`^cli-race #${i + 1}: passed`));
    }
  });

  it("labels a lane with no tests and hatches its bar; a run without CPU time shows a dash", () => {
    const all = runs();
    render(<CommitTimelineCard runs={all} runHref={runHref} now={FIXTURE_GATE_NOW} />);
    const golangci = screen.getByTestId(`tests-timeline-row-${all.find((run) => run.lane === "golangci")!.runId}`);
    expect(within(golangci).getByText("no tests")).toBeInTheDocument();
    expect(within(golangci).getByTestId("tests-timeline-bar").style.backgroundImage).toContain("repeating-linear-gradient");
    const guards = screen.getByTestId(`tests-timeline-row-${all.find((run) => run.lane === "guards")!.runId}`);
    expect(within(guards).queryByText("no tests")).toBeNull();
    expect(within(guards).getByTitle("No CPU time recorded for this run")).toHaveTextContent("—");
    const e2e = screen.getByTestId(`tests-timeline-row-${all.find((run) => run.lane === "e2e")!.runId}`);
    // 61 CPU minutes over 25 wall minutes.
    expect(within(e2e).getByTitle(/of CPU$/)).toHaveTextContent("2.44 cores");
  });

  it("draws a run still going up to now, and says so", () => {
    const all = runs().map((run) => (run.lane === "build" ? { ...run, finishedMs: null } : run));
    render(<CommitTimelineCard runs={all} runHref={runHref} now={FIXTURE_GATE_NOW} />);
    expect(screen.getByTestId("tests-timeline-span")).toHaveTextContent("so far");
    expect(screen.getByTestId(`tests-timeline-row-${all.find((run) => run.lane === "build")!.runId}`)).toHaveAttribute("data-state", "running");
  });

  it("says when the list is partial and when runs have no start time", () => {
    const all = runs();
    all[0] = { ...all[0]!, startedMs: null };
    render(<CommitTimelineCard runs={all} runHref={runHref} now={FIXTURE_GATE_NOW} partial />);
    expect(screen.getByTestId("tests-timeline-partial")).toBeInTheDocument();
    expect(screen.getByTestId("tests-timeline-undated")).toHaveTextContent("1 run has no start time");
    expect(screen.queryByTestId("tests-timeline-summary")).not.toBeInTheDocument();
  });

  it("draws two gates of one commit apart, and nothing without runs", () => {
    const first = runs();
    const rerun = first.map((run) => ({
      ...run,
      runId: `${run.runId}-re`,
      startedMs: run.startedMs! + 3 * 3_600_000,
      finishedMs: run.finishedMs! + 3 * 3_600_000,
    }));
    const { unmount } = render(<CommitTimelineCard runs={[...rerun, ...first]} runHref={runHref} now={FIXTURE_GATE_NOW + 4 * 3_600_000} />);
    expect(screen.getAllByTestId("tests-timeline-gate")).toHaveLength(2);
    unmount();
    const { container } = render(<CommitTimelineCard runs={[]} runHref={runHref} now={FIXTURE_GATE_NOW} />);
    expect(container).toBeEmptyDOMElement();
  });
});
