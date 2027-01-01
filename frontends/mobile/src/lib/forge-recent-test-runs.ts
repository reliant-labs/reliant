// A scoped ListTestRuns response is evidence of recorded runs, not an inventory.
// Scope comes from the host's verified selection and exact request; rows do not
// carry an organization ID, and protobuf JSON can omit default-valued fields.
export type ForgeRecentTestRunsScope = {
  orgId: string;
  project: string;
  environmentId: string;
};

export type ForgeRecentTestRun = {
  id: string;
  lane: string;
  commit: string;
  createdAt: string;
  coveragePercent: number | null;
  outcome: "passed" | "failed" | "undetermined" | "unknown";
  ingest: "pending" | "ingested" | "failed" | "unknown";
};

function object(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function optionalString(value: unknown): string {
  if (value == null) return "";
  if (typeof value !== "string") throw new Error("Invalid test run response");
  return value;
}

function coveragePercent(value: unknown): number | null {
  if (value == null) return null;
  if (typeof value !== "number" || !Number.isFinite(value) || value < 0 || value > 100) {
    throw new Error("Invalid test run coverage");
  }
  return value;
}

function enumValue<T extends string>(value: unknown, names: Record<string, T>): T | "unknown" {
  if (value == null) return "unknown";
  if (typeof value !== "string" && typeof value !== "number") {
    throw new Error("Invalid test run response");
  }
  return names[String(value)] ?? "unknown";
}

const outcomes = {
  TEST_RUN_OUTCOME_PASSED: "passed",
  "1": "passed",
  TEST_RUN_OUTCOME_FAILED: "failed",
  "2": "failed",
  TEST_RUN_OUTCOME_UNDETERMINED: "undetermined",
  "3": "undetermined",
} as const;
const ingestStates = {
  TEST_RUN_INGEST_STATE_PENDING: "pending",
  "1": "pending",
  TEST_RUN_INGEST_STATE_INGESTED: "ingested",
  "2": "ingested",
  TEST_RUN_INGEST_STATE_FAILED: "failed",
  "3": "failed",
} as const;

export function decodeForgeRecentTestRuns(
  body: unknown,
  scope: ForgeRecentTestRunsScope,
): ForgeRecentTestRun[] {
  if (!scope.orgId || !scope.project || !scope.environmentId || !object(body)) {
    throw new Error("Invalid test run response or scope");
  }
  const rows = body.runs == null ? [] : body.runs;
  if (!Array.isArray(rows) || rows.length > 50) throw new Error("Invalid test run response");
  return rows.map((row: unknown) => {
    if (!object(row)) throw new Error("Invalid test run response");
    // Nonempty scoped requests must return both matching row scope fields.
    if (row.project !== scope.project || row.environmentId !== scope.environmentId) {
      throw new Error("Test run scope mismatch");
    }
    const id = optionalString(row.runId);
    if (!/^[1-9][0-9]*$/.test(id)) throw new Error("Invalid test run ID");
    return {
      id,
      lane: optionalString(row.lane),
      commit: optionalString(row.gitCommit),
      createdAt: optionalString(row.createdAt),
      coveragePercent: coveragePercent(row.coveragePercent),
      outcome: enumValue(row.outcome, outcomes),
      ingest: enumValue(row.ingestState, ingestStates),
    };
  });
}
