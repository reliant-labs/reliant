import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { ForgeRecentTestRunsPanel } from "../src/components/forge-recent-test-runs";
import { decodeForgeRecentTestRuns } from "../src/lib/forge-recent-test-runs";

jest.mock("../src/lib/theme", () => ({
  usePalette: () => ({ ink: "black", quiet: "gray", border: "gray" }),
}));
const scope = { orgId: "org", project: "app", environmentId: "env" };
const row = {
  runId: "9007199254740993123",
  project: "app",
  environmentId: "env",
  lane: "unit",
  gitCommit: "abc",
  createdAt: "2026-01-01T00:00:00Z",
};

it("decodes protobuf JSON including omitted defaults and preserves decimal IDs", () => {
  expect(decodeForgeRecentTestRuns({}, scope)).toEqual([]);
  expect(
    decodeForgeRecentTestRuns(
      { runs: [{ runId: row.runId, project: "app", environmentId: "env" }] },
      scope,
    ),
  ).toEqual([
    { id: row.runId, lane: "", commit: "", createdAt: "", coveragePercent: null, outcome: "unknown", ingest: "unknown" },
  ]);
  expect(
    decodeForgeRecentTestRuns(
      { runs: [{ ...row, outcome: "TEST_RUN_OUTCOME_PASSED", ingestState: 2 }] },
      scope,
    )[0],
  ).toMatchObject({ id: row.runId, outcome: "passed", ingest: "ingested" });
});

it("rejects mismatched explicit row scope and malformed pages", () => {
  for (const bad of [
    { ...row, project: undefined },
    { ...row, environmentId: undefined },
    { ...row, project: null },
    { ...row, environmentId: null },
    { ...row, project: "other" },
    { ...row, environmentId: "other" },
    { ...row, environmentId: "" },
    { ...row, runId: 123 },
    { ...row, runId: "0" },
  ]) {
    expect(() => decodeForgeRecentTestRuns({ runs: [bad] }, scope)).toThrow();
  }
  expect(() => decodeForgeRecentTestRuns({ runs: Array(51).fill(row) }, scope)).toThrow();
  expect(() => decodeForgeRecentTestRuns({ runs: "bad" }, scope)).toThrow();
  expect(() => decodeForgeRecentTestRuns({}, { ...scope, orgId: "" })).toThrow();
});

it("validates optional per-run coverage without confusing zero and absent", () => {
  for (const value of [0, 42.75, 100]) {
    expect(decodeForgeRecentTestRuns({ runs: [{ ...row, coveragePercent: value }] }, scope)[0].coveragePercent).toBe(value);
  }
  expect(decodeForgeRecentTestRuns({ runs: [{ ...row, coveragePercent: null }] }, scope)[0].coveragePercent).toBeNull();
  for (const value of [-1, 100.01, NaN, Infinity, "0", {}, false]) {
    expect(decodeForgeRecentTestRuns({ runs: [{ ...row, coveragePercent: value }] }, scope)[0].coveragePercent).toBeNull();
  }
});

it("keeps all runs and outcomes visible on a mixed valid/invalid coverage page", async () => {
  const runs = decodeForgeRecentTestRuns(
    {
      runs: [
        { ...row, runId: "1", lane: "valid-before", coveragePercent: 42.75, ingestState: 2, outcome: 1 },
        { ...row, runId: "2", lane: "invalid-coverage", coveragePercent: "bad", ingestState: 2, outcome: 2 },
        { ...row, runId: "3", lane: "valid-after", coveragePercent: 0, ingestState: 2, outcome: 1 },
      ],
    },
    scope,
  );
  expect(runs.map((run) => run.id)).toEqual(["1", "2", "3"]);
  expect(runs.map((run) => run.coveragePercent)).toEqual([42.75, null, 0]);
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<ForgeRecentTestRunsPanel runs={runs} />);
  });
  const text = JSON.stringify(tree.toJSON());
  for (const run of runs) expect(text).toContain(run.lane);
  expect(text.match(/Outcome: passed/g)).toHaveLength(2);
  expect(text.match(/Outcome: failed/g)).toHaveLength(1);
  expect(text).toContain("Run coverage: 42.75%");
  expect(text).toContain("Run coverage: not recorded");
  expect(text).toContain("Run coverage: 0%");
  await act(async () => {
    tree.unmount();
  });
});

it("distinguishes ingest from outcome, unknown and empty", async () => {
  const runs = decodeForgeRecentTestRuns(
    {
      runs: [
        {
          ...row,
          ingestState: "TEST_RUN_INGEST_STATE_PENDING",
          outcome: "TEST_RUN_OUTCOME_PASSED",
        },
        { ...row, runId: "2", ingestState: "TEST_RUN_INGEST_STATE_FAILED" },
        {
          ...row,
          runId: "3",
          coveragePercent: 0,
          ingestState: "TEST_RUN_INGEST_STATE_INGESTED",
          outcome: "TEST_RUN_OUTCOME_UNDETERMINED",
        },
        {
          ...row,
          runId: "4",
          coveragePercent: 78.25,
          ingestState: "TEST_RUN_INGEST_STATE_INGESTED",
          outcome: "TEST_RUN_OUTCOME_PASSED",
        },
      ],
    },
    scope,
  );
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<ForgeRecentTestRunsPanel runs={runs} />);
  });
  let text = JSON.stringify(tree.toJSON());
  expect(text).toContain("Run coverage: not recorded");
  expect(text).toContain("Run coverage: 0%");
  expect(text).toContain("Run coverage: 78.25%");
  expect(text).toContain("Ingest: pending");
  expect(text).toContain("Ingest: failed");
  expect(text).toContain("Outcome: not yet available");
  expect(text).toContain("Outcome: undetermined");
  expect(text.match(/Outcome: passed/g)).toHaveLength(1);
  await act(async () => {
    tree.update(<ForgeRecentTestRunsPanel runs={[]} />);
  });
  text = JSON.stringify(tree.toJSON());
  expect(text).toContain("No recorded runs");
  expect(text).not.toContain("passed");
  await act(async () => {
    tree.unmount();
  });
});
