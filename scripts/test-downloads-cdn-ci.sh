#!/usr/bin/env bash
# Hermetic self-test of scripts/downloads-cdn-ci.sh, what the Downloads CDN
# config workflow runs: a plan never applies and fails on drift (3), a conflict
# (4) or an error; an apply writes only after a plan with changes pending, never
# after a failed plan, and fails unless a strict re-plan is in sync; a ref other
# than main runs nothing. A stub downloads-cdn.sh records each call; no network.
set -euo pipefail
src="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/downloads-cdn-ci.sh"
fx="$(mktemp -d)"
trap 'rm -rf "$fx"' EXIT
# The stub exits with the next code of $fx/codes (one per call, 0 when none
# is left) and records its arguments, one call per line.
cat > "$fx/cdn" << 'STUB'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$FX/calls"
code="$(head -n 1 "$FX/codes")"; sed -i.bak 1d "$FX/codes"
echo "stub plan output ($*)"
exit "${code:-0}"
STUB
chmod +x "$fx/cdn"
export FX="$fx" DOWNLOADS_CDN="$fx/cdn" GITHUB_ACTIONS=true GITHUB_REF=refs/heads/main GITHUB_STEP_SUMMARY="$fx/summary"
fail() { echo "FAIL: $*" >&2; exit 1; }

# case <mode> <want exit> <want calls, ; separated> <stub codes...>
case_() {
  local mode="$1" want="$2" calls="$3" rc=0
  shift 3
  : > "$fx/calls"; : > "$fx/summary"; printf '%s\n' "$@" > "$fx/codes"
  bash "$src" "$mode" > "$fx/out" 2>&1 || rc=$?
  [ "$rc" = "$want" ] || fail "$mode with codes $*: exit $rc, want $want: $(cat "$fx/out")"
  [ "$(paste -sd';' "$fx/calls")" = "$calls" ] || fail "$mode with codes $*: calls '$(paste -sd';' "$fx/calls")', want '$calls'"
}
P="--skip logpush"
S="--skip logpush --strict"
A="--skip logpush --apply"

case_ plan 0 "$S" 0
grep -q '^### Plan (exit 0)' "$fx/summary" && grep -q 'stub plan output' "$fx/summary" || fail "the plan is not in the job summary: $(cat "$fx/summary")"
case_ plan 1 "$S" 3
grep -q '::error::.*differs from scripts/downloads-cdn.sh' "$fx/out" || fail "drift is not an error: $(cat "$fx/out")"
case_ plan 1 "$S" 4
grep -q '::error::another Cloudflare cache rule overrides' "$fx/out" || fail "a conflict is not an error: $(cat "$fx/out")"
case_ plan 1 "$S" 1
case_ plan 1 "$S" 2
echo "ok: a plan never applies, and fails on drift, a conflict or an error"

case_ apply 0 "$P;$S" 0 0
grep -q 'in sync: nothing to apply' "$fx/out" || fail "an in-sync apply does not say so: $(cat "$fx/out")"
case_ apply 0 "$P;$A;$S" 3 0 0
grep -q '^### Apply (exit 0)' "$fx/summary" && grep -q '^### Plan after apply (exit 0)' "$fx/summary" || fail "the apply is not in the job summary: $(cat "$fx/summary")"
case_ apply 1 "$P" 1
grep -q 'nothing applied' "$fx/out" || fail "a failed plan does not say nothing was applied: $(cat "$fx/out")"
case_ apply 1 "$P" 4
case_ apply 1 "$P;$A" 3 1
case_ apply 1 "$P;$A;$S" 3 0 3
case_ apply 1 "$P;$A;$S" 3 0 4
case_ apply 1 "$P;$S" 0 4
echo "ok: an apply writes only after a plan with changes pending, and fails unless the strict re-plan is in sync"

GITHUB_REF=refs/heads/evil case_ apply 1 "" 3 0 0
grep -q '::error::downloads-cdn runs from main only, not refs/heads/evil' "$fx/out" || fail "a branch ref is not refused: $(cat "$fx/out")"
GITHUB_REF=refs/tags/v1.0.0 case_ plan 1 "" 0
case_ nope 2 "" 0
echo "ok: a ref other than main, and a bad mode, run nothing"
echo "PASS: downloads-cdn-ci.sh"
