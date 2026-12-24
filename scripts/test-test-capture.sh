#!/usr/bin/env bash
# Self-test of scripts/test-capture.sh. Its Vitest lane: a record captured in
# one checkout reads correctly in ANOTHER checkout of the same commit. That
# handoff is ci.yml's: the release gate records `task test:web` in its private
# snapshot, and the test-upload job reports the snapshot's runs from the
# runner's own checkout.
#
# A fixture project (a git repo with a forge.yaml at reliant's pin and one
# TypeScript file) is checkout A. A fake `vitest` writes what Vitest writes
# into $FORGE_TEST_LANE_DIR: Istanbul coverage-final.json and vitest.json,
# both naming files by ABSOLUTE path under A. Checkout B is a clone of A in
# another directory; it gets A's runs and reports them. The test asserts:
#   - the lane's files name sources repo-relative (web/src/a.ts), not A's path;
#   - `forge test coverage` in B places the file at web/src/a.ts with the git
#     blob id of that file at the commit;
#   - the lane's exit status is the command's.
# Its Playwright lane records the JUnit report the runner writes, the halves
# of a suite (`task test:web:e2e:desktop` and `:responsive`) under ONE lane
# name, playwright, the second in the run beside the first (--sibling: lanes
# are stable), and its none lane (a build, a lint) passes the output through untouched with the
# command's status: recorded as a lane with no test results by a forge that
# has `forge test capture --format none`, unrecorded by one that has not.
#
# Needs the pinned forge (scripts/forge.sh resolves it: FORGE_BIN, a forge on
# PATH at the pin, reliant, go run), git and jq.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo="$(cd "$here/.." && pwd)"
fx="$(mktemp -d)"
trap 'rm -rf "$fx"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }
g() { git -c user.name=fx -c user.email=fx@example.com -c init.defaultBranch=main "$@"; }

a="$fx/a"
mkdir -p "$a/web/src" "$a/scripts"
pin=$(sed -n 's/^forge_version:[[:space:]]*//p' "$repo/forge.yaml" | head -1)
printf 'name: fx\nforge_version: %s\n' "$pin" >"$a/forge.yaml"
printf 'export const answer = 42;\n' >"$a/web/src/a.ts"
printf '.forge/\n' >"$a/.gitignore"
cp "$repo/scripts/test-capture.sh" "$repo/scripts/forge.sh" "$repo/scripts/go-test.sh" "$a/scripts/"
g -C "$a" init -q && g -C "$a" add -A && g -C "$a" commit -qm fixture
a=$(cd "$a" && pwd -P)

# The fake vitest: coverage and results by absolute path, as Vitest writes
# them, and exit 3 so the lane's status is checked too.
cat >"$fx/vitest" <<'SH'
#!/usr/bin/env bash
src="$PWD/src/a.ts"
cat >"$FORGE_TEST_LANE_DIR/coverage-final.json" <<JSON
{"$src":{"path":"$src","statementMap":{"0":{"start":{"line":1,"column":0},"end":{"line":1,"column":26}}},"fnMap":{},"branchMap":{},"s":{"0":1},"f":{},"b":{}}}
JSON
cat >"$FORGE_TEST_LANE_DIR/vitest.json" <<JSON
{"numTotalTests":1,"testResults":[{"name":"$PWD/src/a.test.ts","status":"passed","assertionResults":[{"ancestorTitles":["a"],"title":"answers","status":"passed","duration":1}]}]}
JSON
exit 3
SH
chmod +x "$fx/vitest"

rc=0
(cd "$a/web" && "$a/scripts/test-capture.sh" vitest frontend "$fx/vitest") >"$fx/capture.log" 2>&1 || rc=$?
[[ "$rc" -eq 3 ]] || fail "the lane exits with the command's status (3), got $rc: $(cat "$fx/capture.log")"
lane=$(ls -d "$a"/.forge/tests/runs/*/frontend 2>/dev/null | head -1)
[[ -n "$lane" ]] || fail "no frontend lane was recorded: $(cat "$fx/capture.log")"
keys=$(jq -r 'keys[]' "$lane/coverage-final.json")
paths=$(jq -r '.[].path' "$lane/coverage-final.json")
names=$(jq -r '.testResults[].name' "$lane/vitest.json")
[[ "$keys $paths $names" == "web/src/a.ts web/src/a.ts web/src/a.test.ts" ]] ||
  fail "the record names files by absolute path (keys: $keys; paths: $paths; tests: $names)"

b="$fx/b"
g clone -q "$a" "$b"
mkdir -p "$b/.forge/tests"
cp -r "$a/.forge/tests/runs" "$b/.forge/tests/"
(cd "$b" && "$b/scripts/forge.sh" test coverage --json --by file) >"$fx/cov.json" 2>"$fx/cov.err" ||
  fail "forge test coverage in the second checkout: $(cat "$fx/cov.err")"
want_blob=$(git -C "$b" rev-parse HEAD:web/src/a.ts)
got=$(jq -r '.coverage.files[] | select(.lang == "ts") | "\(.path) \(.blob_id // "none")"' "$fx/cov.json")
[[ "$got" == "web/src/a.ts $want_blob" ]] ||
  fail "in another checkout the TypeScript file is \"$got\", want \"web/src/a.ts $want_blob\""

# The Playwright lane: results from the JUnit report the runner writes into
# $FORGE_TEST_LANE_DIR (playwright.config.ts), the lane's status the command's.
cat >"$fx/playwright" <<'SH'
#!/usr/bin/env bash
cat >"$FORGE_TEST_LANE_DIR/junit.xml" <<XML
<testsuites tests="2" failures="1"><testsuite name="a.spec.ts" tests="2" failures="1"><testcase name="loads" classname="a.spec.ts" time="0.1"/><testcase name="clicks" classname="a.spec.ts" time="0.2"><failure message="no"/></testcase></testsuite></testsuites>
XML
exit 1
SH
chmod +x "$fx/playwright"
rc=0
(cd "$a/web" && "$a/scripts/test-capture.sh" playwright playwright "$fx/playwright") >"$fx/pw.log" 2>&1 || rc=$?
[[ "$rc" -eq 1 ]] || fail "the Playwright lane exits with the command's status (1), got $rc: $(cat "$fx/pw.log")"
pw=$(ls -d "$a"/.forge/tests/runs/*/playwright 2>/dev/null | head -1)
[[ -n "$pw" ]] || fail "no playwright lane was recorded: $(cat "$fx/pw.log")"
got=$(jq -r '"\(.format) \(.results)"' "$pw/capture.json")
[[ "$got" == "junit parsed" ]] || fail "the playwright lane's record is \"$got\", want \"junit parsed\": $(cat "$pw/capture.json")"

# Both halves of the suite into one gate's run, as the Taskfile's
# test:web:e2e:desktop and :responsive record them: lane playwright each, the
# first in the run, the second in the run beside it, <run>-responsive.
shared="$a/.forge/tests/runs/gate"
for half in desktop responsive; do
  (cd "$a/web" && FORGE_TEST_RUN="$shared" "$a/scripts/test-capture.sh" --sibling "$half" playwright playwright "$fx/playwright") >"$fx/pw-$half.log" 2>&1 || true
done
got=$(cd "$a/.forge/tests/runs" && find gate* -mindepth 2 -maxdepth 2 -name capture.json | sed 's|/capture.json||' | LC_ALL=C sort | paste -sd, -)
[[ "$got" == "gate-responsive/playwright,gate/playwright" ]] ||
  fail "the two halves recorded lanes \"$got\", want \"gate-responsive/playwright,gate/playwright\": $(cat "$fx/pw-responsive.log")"
# claim: of concurrent claimants of one lane in one run, exactly one gets
# the run; every other gets the run beside it named for its tag.
mkdir -p "$fx/claims"
for i in 1 2 3 4 5 6; do "$a/scripts/test-capture.sh" claim "$fx/claims/run" pnpm "d$i" >"$fx/claims/$i" & done
wait
got=$(cat "$fx/claims"/[0-9] | grep -cx "$fx/claims/run" || true)
[[ "$got" == 1 ]] || fail "$got of 6 concurrent claims of lane pnpm got the run, want exactly 1: $(cat "$fx/claims"/[0-9])"

# A lane with no test results (a build, a lint): its output passes through
# byte for byte and its status is the command's. A forge whose capture has
# --format none records it as such; an older one runs it unrecorded.
cat >"$fx/build" <<'SH'
#!/usr/bin/env bash
printf 'compiling\n  two spaces kept\n'; echo 'to stderr' >&2
[ -z "${FORGE_TEST_LANE_DIR:-}" ] || echo "lane dir: $FORGE_TEST_LANE_DIR" >&2
exit 5
SH
chmod +x "$fx/build"
rc=0
(cd "$a" && "$a/scripts/test-capture.sh" none build "$fx/build") >"$fx/none.out" 2>"$fx/none.err" || rc=$?
[[ "$rc" -eq 5 ]] || fail "the none lane exits with the command's status (5), got $rc: $(cat "$fx/none.err")"
[[ "$(cat "$fx/none.out")" == "$(printf 'compiling\n  two spaces kept')" ]] || fail "the none lane changed the command's stdout: $(cat "$fx/none.out")"
grep -qx 'to stderr' "$fx/none.err" || fail "the none lane lost the command's stderr: $(cat "$fx/none.err")"
none=$(ls -d "$a"/.forge/tests/runs/*/build 2>/dev/null | head -1 || true)
if (cd "$a" && "$a/scripts/forge.sh" test capture --help 2>&1) | grep -c -- '--format.*none' >/dev/null; then
  [[ -n "$none" ]] || fail "this forge records a none lane, but none was recorded: $(cat "$fx/none.err")"
  got=$(jq -r '"\(.format) \(.results) \(.exit_code // .exit // "?")"' "$none/capture.json")
  [[ "$got" == "none none 5" ]] || fail "the none lane's record is \"$got\", want \"none none 5\": $(cat "$none/capture.json")"
  echo "test-capture self-test: none lane recorded (format none)"
else
  [[ -z "$none" ]] || fail "this forge has no --format none, but a lane was recorded at $none"
  ! grep -q 'lane dir:' "$fx/none.err" || fail "without --format none the command must run exactly as unrecorded (it saw FORGE_TEST_LANE_DIR)"
  echo "test-capture self-test: this forge has no --format none; the none lane ran unrecorded"
fi

echo "test-capture self-test: ok"
