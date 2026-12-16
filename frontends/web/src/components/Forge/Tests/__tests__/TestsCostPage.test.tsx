// Copyright (c) 2026 Reliant Labs

/**
 * Tests › Cost against the fixture TestsService (costFixtures.ts): lanes and
 * tests ranked by their share of the window's cost, CPU and wall never mixed,
 * what each caught (a flake is not a catch, a PR-check failure counted apart),
 * the costly rows that caught nothing with a command to act on them, the
 * window and gate held in the URL, and the honest states: CPU absent, no
 * candidates, an empty window, and a control plane that does not advertise
 * "test-cost".
 */

import type { ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";

import { forgeConsoleTestsCostSearchSchema } from "@/routeSchemas";

import { encodeTestIdSegment } from "../../Console/paths";
import type { CostScenario } from "../costFixtures";
import { FIXTURE_NOW, fixtureTests, type FixtureTests, type TestsScenario } from "../fixtures";
import { TestsCostPage, TestsCostView } from "../TestsCostPage";
import { renderRoutedPage, renderWithTests } from "./testsTestUtils";

vi.mock("@/components/forge-ui/link", () => ({
  default: ({ href, children, ...rest }: { href: string; children: ReactNode }) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
}));

vi.mock("../../Console/consoleContext", () => ({
  useForgeConsole: () => ({
    forgeProject: "shopfront",
    projectId: "proj-shopfront",
    env: "prod",
    href: (page: { kind: string; test?: string }, search?: Record<string, string>) =>
      page.kind === "tests-runs" ? `/forge/p/shopfront/tests/runs?lane=${search?.lane ?? ""}` : `/forge/p/shopfront/tests/flaky/${encodeTestIdSegment(page.test ?? "")}`,
  }),
}));

const MODULE = "github.com/acme/shopfront";

function renderCost({ scenario = "report", cost, query = "" }: { scenario?: TestsScenario; cost?: CostScenario; query?: string } = {}) {
  const api = fixtureTests(scenario, { cost });
  const utils = renderRoutedPage(api, {
    path: "/forge/p/$project/tests/cost",
    url: `/forge/p/shopfront/tests/cost${query}`,
    validateSearch: (search) => forgeConsoleTestsCostSearchSchema.parse(search),
    component: TestsCostPage,
  });
  return { ...utils, api };
}

/** A view with a pinned "now", for relative times. */
function renderView(api: FixtureTests) {
  return renderWithTests(api, <TestsCostView project="shopfront" search={{}} onSearch={() => {}} testHref={(id) => `/t/${id}`} now={FIXTURE_NOW} />);
}

const costRequests = (api: FixtureTests) => api.calls.filter((call) => call.method === "getTestCost").map((call) => call.req as Record<string, unknown>);
const laneRows = () => screen.getAllByTestId(/^tests-cost-lane-shopfront-/).map((row) => row.getAttribute("data-testid")!.replace("tests-cost-lane-shopfront-", ""));

describe("Tests › Cost: a full answer", () => {
  it("ranks lanes by their share, each under its gate, and labels each share cpu or wall", async () => {
    const { api } = renderCost();
    await screen.findByTestId("tests-cost-lanes");
    expect(laneRows()).toEqual([
      "e2e-main",
      "integration-pr",
      "integration-slow-release",
      "unit-pr",
      "lint-golangci-pr",
      "e2e-visual-main",
      "generate-pr",
      "unit-unmarked",
    ]);
    expect(screen.getByTestId("tests-cost-lane-share-shopfront-e2e-main")).toHaveAttribute("data-basis", "cpu");
    expect(screen.getByTestId("tests-cost-lane-share-shopfront-e2e-main")).toHaveTextContent("30%cpu");
    // e2e-visual's runs carried no CPU: its share is wall time and says so, and its CPU cell is a dash.
    expect(screen.getByTestId("tests-cost-lane-share-shopfront-e2e-visual-main")).toHaveAttribute("data-basis", "wall");
    expect(screen.getByTestId("tests-cost-lane-cpu-e2e-visual")).toHaveTextContent("—");
    // integration carried CPU on some runs only: the cell says how many, and its share is wall time (cp#5228).
    expect(screen.getByTestId("tests-cost-lane-cpu-integration")).toHaveTextContent("410 of 540 runs");
    expect(screen.getByTestId("tests-cost-lane-share-shopfront-integration-pr")).toHaveAttribute("data-basis", "wall");
    within(screen.getByTestId("tests-cost-lane-shopfront-unit-unmarked")).getByText("unmarked");
    expect(costRequests(api)).toEqual([expect.objectContaining({ project: "shopfront", windowDays: 30, top: 50 })]);
  });

  it("says what each lane caught: real failures in the owner's words, PR-check failures and flakes apart", async () => {
    renderCost();
    const e2e = await screen.findByTestId("tests-cost-lane-value-shopfront-e2e-main");
    expect(e2e).toHaveTextContent("2 failed outside a PR check, not as a flake");
    expect(e2e).toHaveTextContent("3 flaky runs");
    // The routed page reads the real clock: the time is relative to it.
    expect(e2e).toHaveTextContent(/last real failure \d+d ago/);
    expect(screen.getByTestId("tests-cost-lane-value-shopfront-integration-pr")).toHaveTextContent("7 PR-check failures");
    expect(screen.getByTestId("tests-cost-lane-value-shopfront-integration-slow-release")).toHaveTextContent("never failed in 30 days");
  });

  it("lists the costly rows that caught nothing, each with its hint and a command", async () => {
    renderCost();
    const section = await screen.findByTestId("tests-cost-candidates");
    const lane = within(section).getByTestId("tests-cost-candidate-lane-shopfront-integration-slow-release");
    expect(within(lane).getByTestId("getting-started-command")).toHaveTextContent(/^reliant forge test report$/);
    expect(within(lane).getByTestId("tests-cost-candidate-lane-shopfront-integration-slow-release-hint")).toHaveTextContent(/nightly lane/);
    // A lane with no tests: the review, and no test command to offer.
    const lint = within(section).getByTestId("tests-cost-candidate-lane-shopfront-lint-golangci-pr");
    expect(within(lint).queryByTestId("getting-started-command")).toBeNull();
    expect(lint).toHaveTextContent(/runs no tests/);
    const test = within(section).getByTestId("tests-cost-candidate-test-TestSearchIndexRebuild");
    expect(within(test).getByTestId("getting-started-command")).toHaveTextContent(
      `reliant forge test quarantine add go:${MODULE}/internal/search:TestSearchIndexRebuild --reason 'costly; caught nothing in 30d (Tests › Cost)'`
    );
    expect(within(test).getByRole("link", { name: "TestSearchIndexRebuild" })).toHaveAttribute("href", expect.stringContaining("/forge/p/shopfront/tests/flaky/"));
    // A flaky test that caught nothing is a candidate too: flakes are not catches.
    within(section).getByTestId("tests-cost-candidate-test-TestSyncJob");
    // Each candidate row is marked in its table.
    expect(screen.getByTestId("tests-cost-lane-shopfront-integration-slow-release")).toHaveAttribute("data-candidate", "true");
    expect(screen.getByTestId("tests-cost-test-TestSearchIndexRebuild")).toHaveAttribute("data-candidate", "true");
  });

  it("ranks tests by wall time, each opening its record", async () => {
    renderCost();
    const tests = await screen.findByTestId("tests-cost-tests");
    expect(tests).toHaveTextContent("go test reports no CPU per test");
    expect(screen.getByTestId("tests-cost-test-share-TestCheckoutFlow")).toHaveAttribute("data-basis", "wall");
    // A test's median is the server's bucket estimate: marked "≈".
    expect(screen.getByTestId("tests-cost-test-median-TestCheckoutFlow")).toHaveTextContent("≈2m 40s");
    expect(within(screen.getByTestId("tests-cost-test-TestRefund")).getByRole("link")).toHaveAttribute(
      "href",
      `/forge/p/shopfront/tests/flaky/${encodeTestIdSegment(`go:${MODULE}/internal/billing:TestRefund`)}`
    );
    expect(screen.getByTestId("tests-cost-test-value-TestRefund")).toHaveTextContent("3 PR-check failures");
    expect(screen.getByTestId("tests-cost-test-value-TestSyncJob")).toHaveTextContent("4 flaky failures");
  });

  it("states the window, the gate and the bounds, and the server's notes as sent", async () => {
    renderView(fixtureTests());
    const scope = await screen.findByTestId("tests-cost-scope");
    expect(scope).toHaveTextContent("Last 30 days");
    expect(scope).toHaveTextContent("every gate");
    expect(screen.getByTestId("tests-cost-scope-cpu")).toHaveTextContent(/cpu, in [\d,]+ of [\d,]+ runs/);
    const notes = screen.getByTestId("tests-cost-notes");
    expect(notes).toHaveTextContent("control-plane#5219");
    expect(notes).toHaveTextContent("CPU appears only for runs captured by a forge that records it");
    expect(notes).toHaveTextContent("Tests under 100ms are not counted");
    expect(notes).toHaveTextContent("whole UTC days");
    expect(screen.getAllByTestId("tests-cost-server-note")).toHaveLength(3);
  });
});

describe("Tests › Cost: the window and the gate", () => {
  it("reads both from the URL and asks for them", async () => {
    const { api } = renderCost({ query: "?window=7d&event=pr" });
    await screen.findByTestId("tests-cost-lanes");
    expect(costRequests(api).at(-1)).toMatchObject({ windowDays: 7, event: "pr" });
    expect(laneRows().every((row) => row.endsWith("-pr"))).toBe(true);
    expect(screen.getByTestId("tests-cost-scope-gate")).toHaveTextContent("PR check gates only");
  });

  it("writes a new window to the URL, and the default leaves it", async () => {
    const { search, api } = renderCost({ query: "?window=7d" });
    await screen.findByTestId("tests-cost-lanes");
    fireEvent.click(within(screen.getByTestId("tests-cost-window")).getByRole("tab", { name: "90 days" }));
    await waitFor(() => expect(search().window).toBe("90d"));
    await waitFor(() => expect(costRequests(api).at(-1)).toMatchObject({ windowDays: 90 }));
    fireEvent.click(within(screen.getByTestId("tests-cost-window")).getByRole("tab", { name: "30 days" }));
    await waitFor(() => expect(search().window).toBeUndefined());
  });
});

describe("Tests › Cost: honest states", () => {
  it("ranks every lane by wall time when no run carried CPU, and says so", async () => {
    renderCost({ cost: "no-cpu" });
    await screen.findByTestId("tests-cost-lanes");
    for (const share of screen.getAllByTestId(/^tests-cost-lane-share-/)) expect(share).toHaveAttribute("data-basis", "wall");
    expect(screen.getByTestId("tests-cost-scope-cpu")).toHaveTextContent("no cpu recorded");
    expect(screen.getAllByTestId("tests-cost-server-note")[0]).toHaveTextContent("ranked by wall time");
  });

  it("says when every costly row caught something", async () => {
    renderCost({ cost: "no-candidates" });
    expect(await screen.findByTestId("tests-cost-candidates-none")).toHaveTextContent("Every costly lane and test caught something in the last 30 days.");
    expect(screen.queryAllByTestId(/^tests-cost-candidate-(lane|test)-/)).toHaveLength(0);
  });

  it("says an empty window is empty, and how a gate fills it", async () => {
    renderCost({ cost: "empty" });
    const state = await screen.findByTestId("tests-cost-empty");
    expect(state).toHaveTextContent("No runs were uploaded in the last 30 days");
    expect(state.querySelector("code")).toHaveTextContent(/^reliant forge test report --upload$/);
    expect(state).toHaveTextContent("it does not select a gate or time window");
    expect(screen.queryByTestId("tests-cost-lanes")).toBeNull();
  });

  it("never calls GetTestCost on a control plane that does not advertise it", async () => {
    const { api } = renderCost({ cost: "absent" });
    const state = await screen.findByTestId("tests-cost-not-ranked");
    expect(state).toHaveTextContent("This control plane does not rank CI cost yet");
    expect(state).toHaveTextContent("It stores test runs");
    expect(within(state).getByTestId("getting-started-command")).toHaveTextContent(/^reliant forge test report$/);
    expect(state).toHaveTextContent("all its lanes, not a time-window cost ranking");
    expect(costRequests(api)).toEqual([]);
  });

  it("reads an Unimplemented GetTestCost as not ranked, whatever the features said", async () => {
    const api = fixtureTests("report", { cost: "absent" });
    api.testFeatures = ["test-results", "test-cost"];
    renderView(api);
    expect(await screen.findByTestId("tests-cost-not-ranked")).toBeInTheDocument();
    expect(costRequests(api)).toHaveLength(1);
  });

  it("says a control plane without TestsService does not rank cost", async () => {
    renderCost({ scenario: "not-configured" });
    const state = await screen.findByTestId("tests-cost-not-ranked");
    expect(state).not.toHaveTextContent("It stores test runs");
  });

  it("words a refusal as the other Tests pages do", async () => {
    renderCost({ scenario: "denied" });
    expect(await screen.findByTestId("tests-error")).toHaveAttribute("data-kind", "denied");
  });
});
