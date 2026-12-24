// node --test .github/scripts/*.test.mjs
//
// check-main-health.mjs against a fake `gh` that answers `run list` and `run
// view` from fixtures. Nothing here talks to GitHub.
import { test } from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const SCRIPT = join(dirname(fileURLToPath(import.meta.url)), "check-main-health.mjs");
const FAKE_GH = `#!/usr/bin/env bash
case "$1 $2" in
  "run list") cat "$FIX/runs.json" ;;
  "run view") cat "$FIX/jobs.json" ;;
  *) echo "unexpected: gh $*" >&2; exit 1 ;;
esac
`;

const run = (databaseId, event, conclusion) => ({
  databaseId, event, conclusion, status: "completed", headSha: "0123456789abcdef",
  createdAt: `2026-12-${databaseId}T06:00:00Z`, url: `https://x/runs/${databaseId}`, displayTitle: "CI",
});

// audit(runs) -> { status, judged }: the exit code and the run it judged.
function audit(runs) {
  const dir = mkdtempSync(join(tmpdir(), "main-health-"));
  writeFileSync(join(dir, "gh"), FAKE_GH, { mode: 0o755 });
  writeFileSync(join(dir, "runs.json"), JSON.stringify(runs));
  writeFileSync(join(dir, "jobs.json"), JSON.stringify({ jobs: [{ name: "Release gate", conclusion: "success", url: "u" }] }));
  const r = spawnSync(process.execPath, [SCRIPT, "--json"], {
    encoding: "utf8",
    env: { ...process.env, PATH: `${dir}:${process.env.PATH}`, FIX: dir, GITHUB_OUTPUT: "" },
  });
  return { status: r.status, judged: r.status === 2 ? null : JSON.parse(r.stdout).run.databaseId };
}

test("main is judged by its newest push or dispatch run, never the nightly", () => {
  assert.deepEqual(audit([run(23, "schedule", "failure"), run(22, "push", "success")]), { status: 0, judged: 22 });
  assert.deepEqual(audit([run(23, "schedule", "success"), run(22, "push", "failure")]), { status: 1, judged: 22 });
  assert.deepEqual(audit([run(23, "workflow_dispatch", "failure"), run(22, "push", "success")]), { status: 1, judged: 23 });
});

test("only nightly runs is no verdict, not a green main", () => {
  assert.deepEqual(audit([run(23, "schedule", "success")]), { status: 2, judged: null });
});
