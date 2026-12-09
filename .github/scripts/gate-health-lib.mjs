// The decision logic of check-gate-health.mjs, kept free of `gh` calls so
// gate-health-lib.test.mjs can pin it.

/** A job outcome that means "this gate produced no pass signal". */
export const BAD_CONCLUSIONS = new Set(["failure", "cancelled", "timed_out", "skipped"]);

/**
 * The consecutive bad streak of one job, counted from its newest result.
 *
 * results: [{ conclusion, event }], newest first. `event` is the run's
 * triggering event (`pull_request`, `workflow_dispatch`, ...).
 *
 * A single success anywhere clears the streak: one green run proves the gate
 * can still pass, which is the property being monitored.
 *
 * A SKIP IS NO EVIDENCE EITHER WAY. ci.yml selects its jobs by event and by
 * path: the merge gate runs only on pull requests, the release gate only off
 * them, and a web-only PR skips the electron lane. So a run of skips is the
 * selection working as designed, not a gate going dark, and skips neither
 * extend nor clear the streak. A job that should have run and did not is
 * caught elsewhere: ci.yml's `CI result` fails a run whose tier gate did not
 * run, or (off a pull request) any lane that was skipped. Whether main is
 * green is not this repository's question: control-plane's main gate judges
 * it (refs/notes/ci-full).
 */
export function badStreak(results) {
  let streak = 0;
  for (const r of results) {
    if (r.conclusion === "skipped") continue;
    if (!BAD_CONCLUSIONS.has(r.conclusion)) break;
    streak++;
  }
  return streak;
}
