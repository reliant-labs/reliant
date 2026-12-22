// @vitest-environment node
import { test } from "vitest";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, writeFileSync, chmodSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { spawnSync } from "node:child_process";
import { reconcile } from "./voice-reconcile.mjs";

const funded = { id: "funded", ended_at: "2026-12-21", end_reason: "hangup", waived: false, expected: "12345678901234567", billed: "12345678901234567", charged: "12345678901234567", ledger: "12345678901234567", charges: 1 };
const partial = { ...funded, id: "budget", end_reason: "credit_exhausted", charged: "100000", ledger: "100000" };

test("exact funded and partially funded reconciliation", () => {
  reconcile([funded]);
  reconcile([funded, partial], true);
  reconcile([funded, { ...funded, waived: true, charged: "0", ledger: null }]);
});

for (const [name, rows, limits] of [
  ["empty", [], false],
  ["zero usage", [{ ...funded, expected: "0", billed: "0", charged: "0", ledger: null, charges: 0 }], false],
  ["missing amount", [{ ...funded, expected: null }], false],
  ["unfinalized", [{ ...funded, ended_at: null }], false],
  ["incorrect bill", [{ ...funded, billed: "12345678901234568" }], false],
  ["incorrect collection", [{ ...funded, charged: "1", ledger: "1" }], false],
  ["missing ledger", [{ ...funded, ledger: null }], false],
  ["incorrect ledger", [{ ...funded, ledger: "1" }], false],
  ["missing charges", [{ ...funded, charges: 0 }], false],
  ["no paid samples", [{ ...funded, waived: true, charged: "0", ledger: null }], false],
  ["partial without limits", [partial], false],
  ["limits without cutoff", [funded], true],
  ["limits overcharge", [{ ...partial, charged: "99999999999999999" }], true],
  ["limits missing ledger", [{ ...partial, ledger: null }], true],
  ["limits wrong ledger", [{ ...partial, ledger: "999" }], true],
  ["limits undercollection on ordinary call", [{ ...partial, end_reason: "hangup" }], true],
]) test(`rejects ${name}`, () => assert.throws(() => reconcile(rows, limits)));

// Exercise the real shell runner, including its EXIT trap, with an isolated
// dev-stack fixture. No network, database or wallet is accessed.
function run(args, rows, options = {}) {
  const dir = mkdtempSync(join(tmpdir(), "voice-e2e-"));
  try {
    const bin = join(dir, "bin");
    mkdirSync(bin);
    writeFileSync(join(dir, "rows"), JSON.stringify(rows));
    writeFileSync(join(dir, "count"), "0");
    const stub = `#!/usr/bin/env bash
set -eu
case "$(basename "$0")" in
reliant) printf 'GRPC_PORT 1\nPORT 2\nLITELLM_URL http://fixture\nDATABASE_URL postgres://fixture/db?sslmode=disable\nVOICE_MAX_CONCURRENT_SESSIONS 2\n' ;;
go) echo fixture-token ;;
curl) : ;;
npx)
  echo occupied > "$FIXTURE/occupied"
  # Exactly the command the live test uses after requesting socket closure.
  bash -c "$VOICE_E2E_WAIT_RELEASE"
  [ ! -f "$FIXTURE/occupied" ]
  bash -c "$VOICE_E2E_DRAIN"
  exit "\${TEST_RC:-0}" ;;
docker)
  echo "$*" >> "$FIXTURE/queries"
  case "$*" in
    *"SELECT m.org_id"*) echo fixture-org ;;
    *"SELECT now()"*) echo 2026-12-21 ;;
    *"SELECT balance_cents"*) echo '20 200000 200000000' ;;
    *"SELECT count(*)"*)
      n=$(cat "$FIXTURE/count"); n=$((n+1)); echo "$n" > "$FIXTURE/count"
      if [ "$n" -lt 4 ]; then echo 2; else rm -f "$FIXTURE/occupied"; echo 0; fi ;;
    *"SELECT coalesce(json_agg"*) cat "$FIXTURE/rows" ;;
  esac ;;
esac
`;
    for (const cmd of ["reliant", "go", "curl", "npx", "docker"]) {
      writeFileSync(join(bin, cmd), stub);
      chmodSync(join(bin, cmd), 0o755);
    }
    // Omitted directory uses the documented sibling default. Redirect just
    // that default in a fixture copy; every executable statement is unchanged.
    const source = readFileSync(new URL("./voice-e2e.sh", import.meta.url), "utf8")
      .replace('cp_dir="$here/../../../control-plane"', 'cp_dir="$FIXTURE"');
    const script = join(dir, "runner.sh");
    writeFileSync(script, source.replace('here="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"', `here='${fileURLToPath(new URL("../", import.meta.url))}'`));
    const result = spawnSync("bash", [script, ...args.map(a => a === "DIR" ? dir : a)], {
      encoding: "utf8", env: { ...process.env, PATH: `${bin}:${process.env.PATH}`, FIXTURE: dir, VOICE_E2E_REPORT: join(dir, "report.json"), ...options }, timeout: 10000,
    });
    return { ...result, queries: readFileSync(join(dir, "queries"), "utf8"), polls: Number(readFileSync(join(dir, "count"), "utf8")) };
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

for (const args of [["--limits"], ["DIR", "--limits"], ["--limits", "DIR"]]) {
  test(`runner accepts ${args.join(" ")} and waits for delayed release`, () => {
    const r = run(args, [funded, partial]);
    assert.equal(r.status, 0, r.stderr);
    assert.ok(r.polls >= 4);
    assert.match(r.queries, /balance_usd_micros = 100, balance_usd_nanos = 100000/);
    assert.match(r.queries, /balance_cents = 20, balance_usd_micros = 200000, balance_usd_nanos = 200000000/);
    assert.match(r.stdout, /wallet restored/);
    // Speech is pass-through: the expected bill is cost, never cost plus a markup.
    assert.doesNotMatch(r.queries, /markup_basis_points/);
  });
}

for (const rows of [[], [{ ...partial, ledger: null }], [{ ...partial, billed: "1" }]]) {
  test("runner fails bad billing and still restores wallet", () => {
    const r = run(["--limits"], rows);
    assert.notEqual(r.status, 0);
    assert.match(r.stderr, /voice-e2e:/);
    assert.match(r.stdout, /wallet restored/);
  });
}

test("runner preserves live-test failure and restores wallet", () => {
  const r = run(["--limits"], [partial], { TEST_RC: "7" });
  assert.equal(r.status, 7);
  assert.match(r.stdout, /wallet restored/);
});

for (const rc of [0, 7]) {
  test(`voice-chat-only mode needs no speech sessions and preserves exit status ${rc}`, () => {
    // Chat-only never drains the wallet or opens a speech session.
    const r = run(["--voice-chat-only"], [], { VOICE_E2E_DRAIN: ":", TEST_RC: String(rc) });
    assert.equal(r.status, rc, r.stderr);
    assert.doesNotMatch(r.queries, /SELECT coalesce\(json_agg/);
  });
}
