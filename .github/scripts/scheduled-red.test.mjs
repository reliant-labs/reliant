// node --test .github/scripts/*.test.mjs
//
// scheduled-red.sh (and rolling-issue.sh under it) against a fake `gh` that
// answers its reads from fixture files and logs every write. A read with no
// fixture fails, as a 404 does. Nothing here talks to GitHub.
import { test } from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const HERE = dirname(fileURLToPath(import.meta.url));
const hasJq = spawnSync("jq", ["--version"]).status === 0;
const opts = { skip: !hasJq && "jq not on PATH" };

const FAKE_GH = `#!/usr/bin/env bash
case "$1 $2" in
  "api "*/workflows/*) f="\${2#*/workflows/}"; ev=""
    case "$2" in *event=*) ev="\${2#*event=}"; ev="\${ev%%&*}" ;; esac
    jq --arg ev "$ev" '.workflow_runs |= map(select($ev == "" or .event == $ev))' "$FIX/runs-\${f%%/*}.json" ;;
  "api "*/jobs*) f="\${2#*/actions/runs/}"; cat "$FIX/jobs-\${f%%/*}.json" ;;
  "issue list") l=""; p=""; for a in "$@"; do [ "$p" = --label ] && l="$a"; p="$a"; done
    if [ -f "$FIX/issues-$l.json" ]; then cat "$FIX/issues-$l.json"; else echo "[]"; fi ;;
  "issue view") cat "$FIX/view.json" ;;
  "label create") ;;
  *) echo "$1 $2 $3" >>"$FIX/log" ;;
esac
`;

const run = (id, conclusion, event = "schedule") => ({
  id, name: "CI", event, conclusion, html_url: `https://x/runs/${id}`,
  created_at: `2026-12-${id}T06:17:00Z`, head_sha: "0123456789abcdef",
});
const failed = { jobs: [{ name: "Release gate (go 4/4)", conclusion: "failure", html_url: "https://x/job/1", steps: [{}] }] };
const issue = (state) => [{ number: 7, state, title: "Scheduled run is red: CI" }];
const reported = (hoursAgo) => ({
  body: "x\n<!-- rolling-issue: Release gate (go 4/4)=failure -->",
  createdAt: new Date(Date.now() - hoursAgo * 3600e3).toISOString().replace(/\.\d+Z$/, "Z"),
  comments: [],
});

// report(runs, {issues, view, own, extra}) -> the gh writes, one per entry.
function report(runs, { issues = [], view, own = "", extra = {}, args = ["ci.yml"], env = {}, status = 0 } = {}) {
  const dir = mkdtempSync(join(tmpdir(), "scheduled-red-"));
  const put = (name, value) => writeFileSync(join(dir, name), JSON.stringify(value));
  writeFileSync(join(dir, "gh"), FAKE_GH, { mode: 0o755 });
  put("runs-ci.yml.json", { workflow_runs: runs });
  put("jobs-22.json", failed);
  put("issues-ci:scheduled-red.json", issues);
  if (view) put("view.json", view);
  for (const [name, value] of Object.entries(extra)) put(name, value);
  const r = spawnSync("bash", [join(HERE, "scheduled-red.sh"), ...args], {
    encoding: "utf8",
    env: { ...process.env, PATH: `${dir}:${process.env.PATH}`, FIX: dir, GH_REPO: "o/r", DRY_RUN: "", OWN_ISSUE: own, ...env },
  });
  assert.equal(r.status, status, r.stdout + r.stderr);
  const log = join(dir, "log");
  return existsSync(log) ? readFileSync(log, "utf8").trim().split("\n") : [];
}

test("a red schedule opens one issue, reopens it, and repeats itself once a day", opts, () => {
  const red = [run(22, "failure"), run(21, "success")];
  assert.deepEqual(report(red), ["issue create --title"]);
  assert.deepEqual(report(red, { issues: issue("CLOSED") }), ["issue reopen 7", "issue comment 7"]);
  assert.deepEqual(report(red, { issues: issue("OPEN"), view: reported(1) }), []);
  assert.deepEqual(report(red, { issues: issue("OPEN"), view: reported(24) }), ["issue comment 7"]);
});

test("the schedule's next green closes it", opts, () => {
  assert.deepEqual(report([run(23, "success"), run(22, "failure")], { issues: issue("OPEN") }), ["issue close 7"]);
});

test("a green push or dispatch run neither hides a red schedule nor closes its issue", opts, () => {
  const runs = [run(24, "success", "push"), run(23, "success", "workflow_dispatch"), run(22, "failure")];
  assert.deepEqual(report(runs), ["issue create --title"]);
  assert.deepEqual(report(runs, { issues: issue("OPEN"), view: reported(1) }), []);
  // Nor does a red push open one for a schedule that is green.
  assert.deepEqual(report([run(24, "failure", "push"), run(22, "success")]), []);
});

test("a run cancelled while it ran is red; one cancelled in the queue is passed over", opts, () => {
  const runs = [run(23, "cancelled"), run(21, "success")];
  const job = (steps) => ({ "jobs-23.json": { jobs: [{ name: "go", conclusion: "cancelled", html_url: "u", steps }] } });
  assert.deepEqual(report(runs, { extra: job([{}]) }), ["issue create --title"]);
  assert.deepEqual(report(runs, { extra: job([]), issues: issue("OPEN") }), ["issue close 7"]);
});

test("a workflow whose own issue is open gets no second one", opts, () => {
  const red = [run(22, "failure")];
  assert.deepEqual(report(red, { own: "ci.yml=own", extra: { "issues-own.json": [{ number: 3 }] } }), []);
  assert.deepEqual(report(red, { own: "ci.yml=own" }), ["issue create --title"]);
});

test("every workflow with a schedule is judged, and an unreadable one fails the run", opts, () => {
  const dir = join(mkdtempSync(join(tmpdir(), "workflows-")), "workflows");
  mkdirSync(dir);
  for (const name of ["a-unreadable.yml", "ci.yml"]) writeFileSync(join(dir, name), 'on:\n  schedule:\n    - cron: "1 1 * * *"\n');
  writeFileSync(join(dir, "push-only.yml"), "on:\n  push:\n");
  assert.deepEqual(report([run(22, "failure")], { args: [], env: { WORKFLOWS_DIR: dir }, status: 1 }), ["issue create --title"]);
});
