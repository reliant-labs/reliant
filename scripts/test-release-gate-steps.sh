#!/usr/bin/env bash
# Hermetic test that scripts/release-gate.sh's steps run every independent
# check after a failure, so one release gate round names every cause:
#   - lint runs both forge lints when the first fails;
#   - npm installs every frontend when one fails, and a step that needs the
#     failed one's node_modules is UNJUDGED naming the install, not a FAIL;
#     the steps that do not need it still run and judge;
#   - test-go says no test ran when the pinned forge does not build;
#   - webbuild's task (Taskfile.yml build:web:verify, run by the real task
#     binary) builds after a failed lint, and skips verify-bundle, saying so,
#     after a failed build;
#   - test-mobile is installed and run by the part that has it, and its task
#     runs Jest after a failed type-check.
# git, jq, node and task are real; forge, pnpm, the gate's task, go and npm
# are stubs that log what they were asked to run.
set -uo pipefail
SRC="$(cd "$(dirname "$0")" && pwd)"
T="$(mktemp -d)"; trap 'rm -rf "$T"' EXIT
fails=0
check() { if [ "$2" = "$3" ]; then echo "ok: $1"; else echo "FAIL: $1 (got '$2', want '$3')"; fails=$((fails + 1)); fi; }
REAL_TASK="$(command -v task)" || { echo "FAIL: task is not installed"; exit 1; }

mkdir "$T/bin"
# The gate's tasks (generate:check, build:web:verify, test:web, test:electron,
# test:mobile):
# logged; a task named in RG_TEST_TASK_FAIL fails.
cat >"$T/bin/task" <<'EOF'
#!/usr/bin/env bash
echo "task $*" >>"$RG_TEST_LOG"
case " ${RG_TEST_TASK_FAIL:-} " in *" $1 "*) exit 1 ;; esac
EOF
# `pnpm install --dir <d> ...`: logged; a <d> named in RG_TEST_PNPM_FAIL fails.
cat >"$T/bin/pnpm" <<'EOF'
#!/usr/bin/env bash
d=""; while [ $# -gt 0 ]; do [ "$1" = --dir ] && { d="$2"; shift; }; shift; done
echo "pnpm $d" >>"$RG_TEST_LOG"
case " ${RG_TEST_PNPM_FAIL:-} " in *" $d "*) echo "ERR_PNPM_FETCH_404 in $d" >&2; exit 1 ;; esac
mkdir -p "$d/node_modules/electron"; touch "$d/node_modules/electron/path.txt"
EOF
# `go build -o <dir>/forge ...` (test-go's pinned forge) fails; anything else passes.
cat >"$T/bin/go" <<'EOF'
#!/usr/bin/env bash
echo "go $*" >>"$RG_TEST_LOG"
[ "$1" != build ] || { echo "go: github.com/reliant-labs/forge@v0.0.0: invalid version" >&2; exit 1; }
EOF
chmod +x "$T/bin/task" "$T/bin/pnpm" "$T/bin/go"
export GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@t GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@t
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 RELEASE_GATE_PUBLISH=0
# No heavy slot, no forge test record: only the steps' own commands run.
export RG_IN_SLOT=1 FORGE_TESTS=off RG_TEST_LOG="$T/steps.log"

R="$T/reliant"
git init -q -b main "$R"
mkdir -p "$R/scripts"
cp "$SRC/release-gate.sh" "$R/scripts/"
# The gate's forge resolver: no machine slots; `lint` logged, the Go lint
# (--skip-frontends) printing RG_TEST_GOLINT_OUT and exiting
# RG_TEST_GOLINT_RC, and the static-export one RG_TEST_WEBLINT_RC.
#
# Recorded (FORGE_TESTS unset): `test begin` makes a run, `test capture
# --help` offers --format none, and `test capture ... -- <cmd>` runs <cmd>
# in a new process, as forge does (record_step's _step re-entry), logging
# `capture <lane>`.
cat >"$R/scripts/forge.sh" <<'EOF'
#!/usr/bin/env bash
[ "$1" != --machine ] || exit 1
case "$1 ${2:-} ${3:-}" in
  "test begin "*) d="$PWD/.forge/tests/runs/R"; mkdir -p "$d"; echo "$d"; exit 0 ;;
  "test capture --help") echo "      --format string   none: a lane with no test results"; exit 0 ;;
  "test capture "*)
    shift 2; lane=""
    while [ "$1" != -- ]; do [ "$1" != --lane ] || { lane=$2; shift; }; shift; done; shift
    echo "capture $lane" >>"$RG_TEST_LOG"
    FORGE_TEST_LANE=$lane exec "$@" ;;
esac
echo "forge $*" >>"$RG_TEST_LOG"
case " $* " in
  *" --skip-frontends "*) echo "${RG_TEST_GOLINT_OUT:-}"; exit "${RG_TEST_GOLINT_RC:-0}" ;;
  *" --static-export "*) exit "${RG_TEST_WEBLINT_RC:-0}" ;;
esac
EOF
chmod +x "$R/scripts/forge.sh"
# none_run's lane claim.
cp "$SRC/test-capture.sh" "$R/scripts/"
echo "forge_version: v0.0.0-test" >"$R/forge.yaml"
for d in frontends/web frontends/mobile electron tools/protoc-gen-es; do
  mkdir -p "$R/$d"; echo '{"name": "x"}' >"$R/$d/package.json"; echo "lockfileVersion: '9.0'" >"$R/$d/pnpm-lock.yaml"
done
git -C "$R" add -A; git -C "$R" commit -q -m init
SHA="$(git -C "$R" rev-parse HEAD)"

# gate <case> <RG_ONLY> [VAR=value...]: one RG_ONLY run of SHA in a fresh
# private checkout; its exit code. Its output is in $T/<case>.out, what its
# steps ran in $T/<case>.log.
gate() {
  local c=$1 only=$2; shift 2
  : >"$RG_TEST_LOG"
  (cd "$R" && env -u FORGE_BIN PATH="$T/bin:$PATH" RELEASE_GATE_DIR="$T/rg-$c" RG_ONLY="$only" "$@" bash scripts/release-gate.sh run "$SHA") >"$T/$c.out" 2>&1
  local rc=$?
  cp "$RG_TEST_LOG" "$T/$c.log"
  echo "$rc"
}
# result <case> <step>: the step's result line, "<RESULT>[: <reason>]".
result() { sed -nE "s/^release-gate: $2 (PASS|FAIL|UNJUDGED)( \(rc [0-9]+; [^)]*\))?(: (.*))? in [0-9]+s$/\1\3/p" "$T/$1.out"; }
ran() { grep -cxF "$2" "$T/$1.log"; }

echo "-- lint: both forge lints run when the first fails"
check "a red Go lint fails the run" "$(gate golint lint RG_TEST_GOLINT_RC=1)" 1
check "lint is FAIL" "$(result golint lint)" FAIL
check "the Go lint ran" "$(ran golint 'forge lint --quiet --no-fix --skip-frontends')" 1
check "the static-export and SEO lint ran after it" "$(ran golint 'forge lint --quiet --no-fix --static-export --seo')" 1
check "a red static-export lint alone fails the run" "$(gate weblint lint RG_TEST_WEBLINT_RC=1)" 1
check "and fails lint" "$(result weblint lint)" FAIL
cut='   level=error msg="Timeout exceeded: try increasing it by passing --timeout option"'
check "a Go lint out of time fails the run" "$(gate cutlint lint RG_TEST_GOLINT_RC=1 RG_TEST_GOLINT_OUT="$cut")" 1
check "and says so" "$(result cutlint lint)" "FAIL: golangci-lint ran out of time (run.timeout in .golangci.yml): not every package was linted"
check "both green pass" "$(gate lintok lint)$(result lintok lint)" 0PASS

echo "-- npm: every frontend installs; the steps needing a failed one are UNJUDGED, the rest judge"
check "a failed install fails the run" "$(gate npm generate,webbuild,test-web,test-electron RG_TEST_PNPM_FAIL=frontends/web)" 1
check "npm is FAIL" "$(result npm npm)" FAIL
check "electron installed after frontends/web failed" "$(ran npm 'pnpm electron')" 1
check "tools/protoc-gen-es installed after it" "$(ran npm 'pnpm tools/protoc-gen-es')" 1
check "webbuild is UNJUDGED, naming the install" "$(result npm webbuild)" "UNJUDGED: npm install of frontends/web failed"
check "test-web is UNJUDGED, naming the install" "$(result npm test-web)" "UNJUDGED: npm install of frontends/web failed"
check "webbuild's task did not run" "$(ran npm 'task build:web:verify')" 0
check "test:web did not run" "$(ran npm 'task test:web')" 0
check "generate (tools/protoc-gen-es) ran and passed" "$(ran npm 'task generate:check')$(result npm generate)" 1PASS
check "test-electron ran and passed" "$(ran npm 'task test:electron')$(result npm test-electron)" 1PASS
check "a step's own red beside a failed install stays FAIL" "$(gate npm2 test-electron RG_TEST_PNPM_FAIL=frontends/web RG_TEST_TASK_FAIL=test:electron)$(result npm2 test-electron)" 1FAIL
check "after two failed installs, every frontend was tried" "$(gate npm3 generate,test-electron 'RG_TEST_PNPM_FAIL=frontends/web electron')$(grep -c '^pnpm ' "$T/npm3.log")" 13
check "and each step names the install it needs" "$(result npm3 generate)|$(result npm3 test-electron)" "PASS|UNJUDGED: npm install of electron failed"
check "the UNJUDGED step's line names its log, as control-plane's rc.sh reads it" \
  "$(grep -cE '^release-gate: webbuild UNJUDGED \(rc 3; /[^)]+/webbuild\.log\)' "$T/npm.out")" 1

echo "-- test-mobile: its part, and only a run with it, installs the native app"
check "a run without test-mobile does not install frontends/mobile" "$(ran npm 'pnpm frontends/mobile')$(ran npm3 'pnpm frontends/mobile')" 00
check "the web part lists it" "$(cd "$R" && bash scripts/release-gate.sh steps --part web | grep -cx test-mobile)" 1
check "a green test-mobile passes" "$(gate mobile test-mobile)$(result mobile test-mobile)" 0PASS
check "it installed the app and ran its task" "$(ran mobile 'pnpm frontends/mobile')$(ran mobile 'task test:mobile')" 11
check "a red test:mobile fails the run" "$(gate mobilered test-mobile RG_TEST_TASK_FAIL=test:mobile)$(result mobilered test-mobile)" 1FAIL
check "a failed install makes test-mobile UNJUDGED, and it does not run" \
  "$(gate mobilenpm test-mobile RG_TEST_PNPM_FAIL=frontends/mobile)|$(result mobilenpm test-mobile)|$(ran mobilenpm 'task test:mobile')" \
  "1|UNJUDGED: npm install of frontends/mobile failed|0"
check "recorded, the npm step's re-entry still sees the run's steps" \
  "$(gate mobilerec test-mobile FORGE_TESTS=)$(ran mobilerec 'pnpm frontends/mobile')$(ran mobilerec 'capture test-mobile')" 011

echo "-- recorded: each none lane re-enters the script (_step) and still sees the run's log directory"
# main red #2005: the re-entry had no \$L, so generate, webbuild and
# test-electron died "L: unbound variable" in 0s.
check "green, recorded: every step passes" "$(gate rec npm,generate,webbuild,test-electron FORGE_TESTS=)" 0
check "the steps ran as recorded lanes" "$(grep -c '^capture ' "$T/rec.log")" 4
check "generate, webbuild and test-electron ran their tasks" \
  "$(ran rec 'task generate:check')$(ran rec 'task build:web:verify')$(ran rec 'task test:electron')" 111
check "recorded, a failed install still makes webbuild UNJUDGED (the marker crosses the re-entry)" \
  "$(gate recnpm npm,webbuild,test-electron FORGE_TESTS= RG_TEST_PNPM_FAIL=frontends/web)|$(result recnpm webbuild)|$(result recnpm test-electron)" \
  "1|UNJUDGED: npm install of frontends/web failed|PASS"
check "_step without the log directory refuses, naming it" \
  "$(cd "$R" && env -u RG_STEP_LOGS bash scripts/release-gate.sh _step generate 2>&1 >/dev/null; echo "rc=$?")" \
  "release-gate: _step generate: RG_STEP_LOGS names no log directory (record_step passes the run's \$L)
rc=2"

echo "-- test-go: a pinned forge that does not build says no test ran"
check "test-go fails the run" "$(gate testgo test-go)" 1
check "test-go is FAIL" "$(result testgo test-go)" FAIL
tlog="$(sed -nE 's/^release-gate: test-go FAIL \(rc [0-9]+; ([^)]+)\).*/\1/p' "$T/testgo.out")"
check "its log says no test ran" "$(grep -c '^test-go: FAILED before any test ran: could not build the pinned forge' "${tlog:-/dev/null}")" 1
check "no Go test ran" "$(grep -c '^task test' "$T/testgo.log")" 0

echo "-- build:web:verify (the real task over Taskfile.yml): the build runs after a failed lint; verify-bundle only after a good build"
W="$T/web"
mkdir -p "$W/frontends/web" "$W/.github/scripts" "$W/wbin"
cp "$SRC/../Taskfile.yml" "$W/"
# Its global vars read go.mod.
printf 'module example.com/w\n\ngo 1.22\n' >"$W/go.mod"
# `npm run <script>`: logged; a script named in RG_TEST_NPM_FAIL fails.
cat >"$W/wbin/npm" <<'EOF'
#!/usr/bin/env bash
echo "npm $* NODE_ENV=${NODE_ENV:-}" >>"$RG_TEST_LOG"
case " ${RG_TEST_NPM_FAIL:-} " in *" $2 "*) exit 1 ;; esac
EOF
chmod +x "$W/wbin/npm"
echo 'import { appendFileSync } from "node:fs"; appendFileSync(process.env.RG_TEST_LOG, "verify " + process.argv.slice(2).join(" ") + "\n");' >"$W/.github/scripts/verify-bundle.mjs"
# webtask <case> [VAR=value...]: the task's exit code; what it ran in $T/<case>.log.
# Uncoloured: under FORCE_COLOR (the release gate's environment) task ends its
# command echo with a colour reset at the start of the command's first line.
webtask() {
  local c=$1; shift
  : >"$RG_TEST_LOG"
  (cd "$W" && env -u FORCE_COLOR -u CLICOLOR_FORCE NO_COLOR=1 PATH="$W/wbin:$PATH" "$@" "$REAL_TASK" build:web:verify) >"$T/$c.out" 2>&1
  local rc=$?
  cp "$RG_TEST_LOG" "$T/$c.log"
  echo "$rc"
}
want_all="$(printf '%s\n' 'npm run lint NODE_ENV=' 'npm run build NODE_ENV=production' 'verify --dist frontends/web/dist')"
check "green: lint, build, verify in order" "$(webtask wok)|$(cat "$T/wok.log")" "0|$want_all"
check "a failed lint still builds and verifies, and fails" "$([ "$(webtask wlint RG_TEST_NPM_FAIL=lint)" != 0 ] && echo red)|$(cat "$T/wlint.log")" "red|$want_all"
check "a failed build skips verify-bundle, and fails" "$([ "$(webtask wbuild 'RG_TEST_NPM_FAIL=lint build')" != 0 ] && echo red)|$(cat "$T/wbuild.log")" \
  "red|$(printf '%s\n' 'npm run lint NODE_ENV=' 'npm run build NODE_ENV=production')"
check "it says verify-bundle was skipped, and why" "$(grep -c '^build:web:verify: skipped: verify-bundle because the build failed$' "$T/wbuild.out")" 1

echo "-- test:mobile (the real task): Jest runs after a failed type-check"
mkdir -p "$W/frontends/mobile"
# `pnpm exec <tool> ...`: logged; a tool named in RG_TEST_EXEC_FAIL fails.
cat >"$W/wbin/pnpm" <<'EOF'
#!/usr/bin/env bash
echo "pnpm $*" >>"$RG_TEST_LOG"
case " ${RG_TEST_EXEC_FAIL:-} " in *" $2 "*) exit 1 ;; esac
EOF
chmod +x "$W/wbin/pnpm"
# mobiletask <case> [VAR=value...]: as webtask; SLOT= so it queues for nothing.
mobiletask() {
  local c=$1; shift
  : >"$RG_TEST_LOG"
  (cd "$W" && env PATH="$W/wbin:$PATH" "$@" "$REAL_TASK" test:mobile SLOT=) >"$T/$c.out" 2>&1
  local rc=$?
  cp "$RG_TEST_LOG" "$T/$c.log"
  echo "$rc"
}
want_mobile="$(printf '%s\n' 'pnpm exec tsc --noEmit' 'pnpm exec jest --ci --no-watchman --testTimeout=30000')"
check "green: the type-check, then every Jest file" "$(mobiletask mok)|$(cat "$T/mok.log")" "0|$want_mobile"
check "a failed type-check still runs Jest, and fails" "$([ "$(mobiletask mtsc RG_TEST_EXEC_FAIL=tsc)" != 0 ] && echo red)|$(cat "$T/mtsc.log")" "red|$want_mobile"
check "a failed Jest run fails" "$([ "$(mobiletask mjest RG_TEST_EXEC_FAIL=jest)" != 0 ] && echo red)" red

[ "$fails" = 0 ] && echo "PASS: release-gate steps run every check after a failure" || { echo "$fails check(s) failed"; exit 1; }
