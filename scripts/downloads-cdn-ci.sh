#!/usr/bin/env bash
# downloads-cdn-ci.sh — what .github/workflows/downloads-cdn.yml runs: the
# plan/apply of downloads.reliantlabs.io's Cloudflare edge config
# (scripts/downloads-cdn.sh), with the verdicts a workflow needs. Logpush is
# always skipped (its ownership challenge needs gcloud on the bucket).
#
#   downloads-cdn-ci.sh plan    plan --strict; fail on ANY difference: a pending
#                               change (drift) or another rule overriding these
#   downloads-cdn-ci.sh apply   plan; apply only when changes are pending; then
#                               plan --strict again and fail unless in sync
#
# Under GitHub Actions it refuses any ref but main before running anything, so
# a dispatch from a branch can never run that branch's script with the token.
# Each plan and apply is also appended to $GITHUB_STEP_SUMMARY when set.
# DOWNLOADS_CDN names the script (scripts/test-downloads-cdn-ci.sh stubs it).
#
# Exit: 0 in sync (or applied, and then in sync) · 1 drift, conflict or error · 2 usage
set -uo pipefail

CDN="${DOWNLOADS_CDN:-$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/downloads-cdn.sh}"
mode="${1:-}"
case "$mode" in plan|apply) ;; *) echo "usage: downloads-cdn-ci.sh plan|apply" >&2; exit 2 ;; esac
if [ "${GITHUB_ACTIONS:-}" = true ] && [ "${GITHUB_REF:-}" != refs/heads/main ]; then
  echo "::error::downloads-cdn runs from main only, not ${GITHUB_REF:-an unknown ref}: dispatch it on main"
  exit 1
fi

# step <title> <args...>: run the script, tee its output to the log and the job
# summary; RC is its exit code.
step() {
  local title="$1" out
  shift
  out="$(mktemp)"
  "$CDN" --skip logpush "$@" 2>&1 | tee "$out"
  RC=${PIPESTATUS[0]}
  if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
    { echo "### $title (exit $RC)"; echo '```'; cat "$out"; echo '```'; } >> "$GITHUB_STEP_SUMMARY"
  fi
  rm -f "$out"
}
# verdict: the error for a strict plan's exit code, and that code's exit.
verdict() {
  case "$RC" in
    0) return 0 ;;
    3) echo "::error::downloads.reliantlabs.io's edge config differs from scripts/downloads-cdn.sh (CHANGE lines above). Apply: gh workflow run downloads-cdn.yml -f apply=true" ;;
    4) echo "::error::another Cloudflare cache rule overrides the downloads rules (CONFLICT above): delete or move it in the dashboard; --apply never edits another rule" ;;
    *) echo "::error::scripts/downloads-cdn.sh failed (exit $RC)" ;;
  esac
  exit 1
}

if [ "$mode" = plan ]; then
  step Plan --strict
  verdict
  exit 0
fi

step Plan
case "$RC" in
  0) echo "in sync: nothing to apply" ;;
  3) step Apply --apply
     [ "$RC" = 0 ] || { echo "::error::scripts/downloads-cdn.sh --apply failed (exit $RC)"; exit 1; } ;;
  *) echo "::error::scripts/downloads-cdn.sh plan failed (exit $RC): nothing applied"; exit 1 ;;
esac
step "Plan after apply" --strict
verdict
