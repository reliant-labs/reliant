// Copyright (c) 2025 Reliant Labs
package main

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// fakeTask is `task test TEST_LANE=<lane> -- [-timeout <d>] <pkg>...` for
// release-gate.sh's test_go: it logs each invocation and, per package, takes
// the next outcome (pass, timeout, kill, pglost, budget, fail, or a host
// signature beside other failures: mixed, passing-signature, subtest, …, which
// a budget- prefix makes the scenario budget marker in place of SQLSTATE) from
// $STATE/<n> (packages numbered in $STATE/names), writing the `go test -json` events forge test capture
// would store in $FORGE_TEST_RUN/<lane>/results.json. Each invocation is
// logged with the base name of its run directory.
const fakeTask = `#!/usr/bin/env bash
set -u
lane=; to=300s
for a in "$@"; do case "$a" in TEST_LANE=*) lane=${a#TEST_LANE=} ;; test:integration) lane=integration ;; test:e2e) lane=e2e ;; --) break ;; esac; done
while [ $# -gt 0 ] && [ "$1" != -- ]; do shift; done; [ $# -eq 0 ] || shift
[ "${1:-}" = -timeout ] && { to=$2; shift 2; }
# test:integration with no packages runs every one there is.
[ $# -gt 0 ] || set -- $(cat "$STATE/names")
echo "run=$(basename "$FORGE_TEST_RUN") lane=$lane timeout=$to pkgs=$*" >>"$STATE/log"
mkdir -p "$FORGE_TEST_RUN/$lane"; out="$FORGE_TEST_RUN/$lane/results.json"; : >"$out"
rc=0
for p in "$@"; do
  n=$(grep -nxF "$p" "$STATE/names" | cut -d: -f1)
  o=$(head -1 "$STATE/$n"); sed -i 1d "$STATE/$n"
  case "$o" in
    pass) echo "{\"Action\":\"pass\",\"Package\":\"$p\",\"Elapsed\":1}" >>"$out" ;;
    timeout) echo "{\"Action\":\"output\",\"Package\":\"$p\",\"Test\":\"TestSlow\",\"Output\":\"panic: test timed out after $to\\n\"}" >>"$out"
             echo "{\"Action\":\"fail\",\"Package\":\"$p\",\"Elapsed\":300}" >>"$out"; rc=1 ;;
    kill) echo "{\"Action\":\"output\",\"Package\":\"$p\",\"Output\":\"*** Test killed with quit: ran too long (6m0s).\\n\"}" >>"$out"
          echo "{\"Action\":\"fail\",\"Package\":\"$p\",\"Elapsed\":360}" >>"$out"; rc=1 ;;
    pglost) echo "{\"Action\":\"output\",\"Package\":\"$p\",\"Test\":\"TestDB\",\"Output\":\"    db_test.go:9: pgtest: ping forge_test_1: server error: FATAL: the database system is shutting down (SQLSTATE 57P03)\\n\"}" >>"$out"
            echo "{\"Action\":\"fail\",\"Package\":\"$p\",\"Test\":\"TestDB\"}" >>"$out"
            echo "{\"Action\":\"fail\",\"Package\":\"$p\"}" >>"$out"; rc=1 ;;
    pgrefused|pgreset|pgclosed)
            case "$o" in
              pgrefused) msg='pgtest: clone template t into d: failed to connect to user=forge database=postgres: 127.0.0.1:1 (localhost): dial error: dial tcp 127.0.0.1:1: connect: connection refused' ;;
              pgreset) msg='pgtest: clone template t into d: failed to connect to user=forge database=postgres: 127.0.0.1:1 (localhost): failed to receive message: read tcp 127.0.0.1:2->127.0.0.1:1: read: connection reset by peer' ;;
              pgclosed) msg='test database (template reliant_1): sql: database is closed' ;;
            esac
            echo "{\"Action\":\"output\",\"Package\":\"$p\",\"Test\":\"TestDB\",\"Output\":\"    db_test.go:9: $msg\\n\"}" >>"$out"
            echo "{\"Action\":\"fail\",\"Package\":\"$p\",\"Test\":\"TestDB\"}" >>"$out"
            echo "{\"Action\":\"fail\",\"Package\":\"$p\"}" >>"$out"; rc=1 ;;
    pgpanic|nilpanic|pgpanic-mixed|pgpanic-attributed|pgpanic-subtest|pgpanic-nested|pgpanic-nested-sibling)
            # A completed failure is not explained by a later panic. A DB
            # failure can carry its own evidence, including from a subtest.
            case "$o" in
              pgpanic-mixed|pgpanic-attributed|pgpanic-subtest)
                test=TestBroken
                [ "$o" != pgpanic-subtest ] || test=TestBroken/assertion
                echo "{\"Action\":\"run\",\"Package\":\"$p\",\"Test\":\"$test\"}" >>"$out"
                msg='assertion failed'
                [ "$o" != pgpanic-attributed ] || msg='SQLSTATE 57P03'
                echo "{\"Action\":\"output\",\"Package\":\"$p\",\"Test\":\"$test\",\"Output\":\"$msg\\n\"}" >>"$out"
                echo "{\"Action\":\"output\",\"Package\":\"$p\",\"Test\":\"$test\",\"Output\":\"    --- FAIL: $test (0.00s)\\n\"}" >>"$out"
                echo "{\"Action\":\"fail\",\"Package\":\"$p\",\"Test\":\"$test\"}" >>"$out" ;;
            esac
            # tRunner flushes the panic victim's FAIL output before printing
            # the stack. test2json emits its fail event only after the stack.
            # A parent may still be running after a subtest already failed.
            [ "$o" != pgpanic-subtest ] || echo "{\"Action\":\"run\",\"Package\":\"$p\",\"Test\":\"TestBroken\"}" >>"$out"
            echo "{\"Action\":\"run\",\"Package\":\"$p\",\"Test\":\"TestRunning\"}" >>"$out"
            echo "{\"Action\":\"output\",\"Package\":\"$p\",\"Test\":\"TestRunning\",\"Output\":\"    2026/12/20 DEBUG an unrelated log line\\n\"}" >>"$out"
            case "$o" in pgpanic-nested*)
              echo "{\"Action\":\"run\",\"Package\":\"$p\",\"Test\":\"TestRunning/child\"}" >>"$out" ;;
            esac
            echo "{\"Action\":\"output\",\"Package\":\"$p\",\"Test\":\"TestRunning\",\"Output\":\"--- FAIL: TestRunning (0.00s)\\n\"}" >>"$out"
            if [ "$o" = pgpanic-nested-sibling ]; then
              echo "{\"Action\":\"output\",\"Package\":\"$p\",\"Test\":\"TestRunning/sibling\",\"Output\":\"    --- FAIL: TestRunning/sibling (0.00s)\\n\"}" >>"$out"
              echo "{\"Action\":\"fail\",\"Package\":\"$p\",\"Test\":\"TestRunning/sibling\"}" >>"$out"
            fi
            # Go flushes the enclosing parent before the buffered child report.
            case "$o" in pgpanic-nested*)
              echo "{\"Action\":\"output\",\"Package\":\"$p\",\"Test\":\"TestRunning/child\",\"Output\":\"    --- FAIL: TestRunning/child (0.00s)\\n\"}" >>"$out"
              echo "{\"Action\":\"fail\",\"Package\":\"$p\",\"Test\":\"TestRunning/child\"}" >>"$out" ;;
            esac
            echo "{\"Action\":\"output\",\"Package\":\"$p\",\"Test\":\"TestRunning\",\"Output\":\"panic: runtime error: invalid memory address or nil pointer dereference [recovered, repanicked]\\n\"}" >>"$out"
            echo "{\"Action\":\"output\",\"Package\":\"$p\",\"Test\":\"TestRunning\",\"Output\":\"database/sql.(*DB).conn(0x0, {0x3f8cc30, 0x265f0a636d20}, 0x1)\\n\"}" >>"$out"
            [ "$o" = nilpanic ] || echo "{\"Action\":\"output\",\"Package\":\"$p\",\"Test\":\"TestRunning\",\"Output\":\"github.com/reliant-labs/forge/pkg/pgtest.cloneTemplate(0x265f0a87de40, {0x265f09f16528, 0x14})\\n\"}" >>"$out"
            echo "{\"Action\":\"fail\",\"Package\":\"$p\",\"Test\":\"TestRunning\"}" >>"$out"
            [ "$o" != pgpanic-subtest ] || echo "{\"Action\":\"fail\",\"Package\":\"$p\",\"Test\":\"TestBroken\"}" >>"$out"
            echo "{\"Action\":\"fail\",\"Package\":\"$p\"}" >>"$out"; rc=1 ;;
    budget) echo "{\"Action\":\"output\",\"Package\":\"$p\",\"Test\":\"TestLoop\",\"Output\":\"    loop_test.go:9: scenario did not terminate within the run budget (cut off after 20s) — no loop was iterating [host-time-budget]\\n\"}" >>"$out"
            echo "{\"Action\":\"fail\",\"Package\":\"$p\",\"Test\":\"TestLoop\"}" >>"$out"
            echo "{\"Action\":\"fail\",\"Package\":\"$p\"}" >>"$out"; rc=1 ;;
    mixed|passing-signature|package-signature|subtest|passing-sibling|budget-mixed|budget-passing-signature|budget-subtest)
          sig='SQLSTATE 57P03'
          case "$o" in budget-*) o=${o#budget-}; sig='scenario cut off after 20s [host-time-budget]' ;; esac
          test=TestDB; action=fail
          [ "$o" != passing-signature ] || action=pass
          [ "$o" != package-signature ] || test=
          case "$o" in subtest|passing-sibling) test=TestDB/connection ;; esac
          [ "$o" != passing-sibling ] || action=pass
          echo "{\"Action\":\"output\",\"Package\":\"$p\",\"Test\":\"$test\",\"Output\":\"$sig\"}" >>"$out"
          [ -z "$test" ] || echo "{\"Action\":\"$action\",\"Package\":\"$p\",\"Test\":\"$test\"}" >>"$out"
          case "$o" in
            subtest) echo "{\"Action\":\"fail\",\"Package\":\"$p\",\"Test\":\"TestDB\"}" >>"$out" ;;
            passing-sibling) echo "{\"Action\":\"fail\",\"Package\":\"$p\",\"Test\":\"TestDB/assertion\"}" >>"$out"
                             echo "{\"Action\":\"fail\",\"Package\":\"$p\",\"Test\":\"TestDB\"}" >>"$out" ;;
            *) echo "{\"Action\":\"fail\",\"Package\":\"$p\",\"Test\":\"TestBroken\"}" >>"$out" ;;
          esac
          echo "{\"Action\":\"fail\",\"Package\":\"$p\"}" >>"$out"; rc=1 ;;
    fail) echo "{\"Action\":\"fail\",\"Package\":\"$p\",\"Test\":\"TestBroken\"}" >>"$out"
          echo "{\"Action\":\"fail\",\"Package\":\"$p\"}" >>"$out"; rc=1 ;;
  esac
done
exit $rc
`

// test_go (scripts/release-gate.sh's test-go step) runs the packages with a
// declared budget together after the others, names a timeout as one and reruns
// it once, alone,
// and never reruns a real failure. A step whose only failures were timeouts
// that passed their rerun passes; the coverage step reads go-timeouts to stay
// unjudged. A failure that is not a timeout is named with its failed tests in
// go-failures, the record's go_failures, so a red record says what failed.
func TestReleaseGateTestGoBudgetsAndTimeouts(t *testing.T) {
	testkit.Slow(t, "runs release-gate.sh's test_go in bash against a fake task",
		testkit.Inputs("scripts/release-gate.sh"))
	const slow, a, c = "example.com/slow", "example.com/a", "example.com/c"
	for _, tc := range []struct {
		name     string
		outcomes map[string]string // package -> its outcomes, in order
		wantOK   bool
		wantLog  []string // invocations, in order
		timeouts string   // go-timeouts
		reruns   string   // go-reruns
		failures string   // go-failures
	}{
		{"green: the budgeted package runs after the others, under its budget",
			map[string]string{slow: "pass", a: "pass", c: "pass"}, true,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow}, "", "", ""},
		{"a timeout whose one rerun passes is green",
			map[string]string{slow: "pass", a: "timeout pass", c: "pass"}, true,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=300s pkgs=" + a}, "", `{"` + a + `":"PASS"}`, ""},
		{"a budgeted package's rerun keeps its budget; timing out twice is red, named as a timeout",
			map[string]string{slow: "timeout timeout", a: "pass", c: "pass"}, false,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=600s pkgs=" + slow}, slow, `{"` + slow + `":"TIMEOUT"}`, ""},
		{"a real failure is never rerun, and a passing rerun does not hide it",
			map[string]string{slow: "pass", a: "timeout pass", c: "fail"}, false,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=300s pkgs=" + a}, "", `{"` + a + `":"PASS"}`, `{"` + c + `":["TestBroken"]}`},
		{"a failure with no timeout is not rerun, and is named with its failed test",
			map[string]string{slow: "pass", a: "fail", c: "pass"}, false,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow}, "", "", `{"` + a + `":["TestBroken"]}`},
		{"a timeout whose rerun fails is named with the rerun's failed test",
			map[string]string{slow: "pass", a: "timeout fail", c: "pass"}, false,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=300s pkgs=" + a}, "", `{"` + a + `":"FAIL"}`, `{"` + a + `":["TestBroken"]}`},
		{"a killed test binary whose one rerun passes is green",
			map[string]string{slow: "pass", a: "kill pass", c: "pass"}, true,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=300s pkgs=" + a}, "", `{"` + a + `":"PASS"}`, ""},
		{"a second kill stays red and is named as a timeout",
			map[string]string{slow: "pass", a: "kill kill", c: "pass"}, false,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=300s pkgs=" + a}, a, `{"` + a + `":"TIMEOUT"}`, ""},
		{"a passing rerun of a killed test binary does not hide an unrelated failure",
			map[string]string{slow: "pass", a: "kill pass", c: "fail"}, false,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=300s pkgs=" + a}, "", `{"` + a + `":"PASS"}`, `{"` + c + `":["TestBroken"]}`},
		{"a package that lost the shared test Postgres is rerun once, and its passing rerun is green",
			map[string]string{slow: "pass", a: "pglost pass", c: "pass"}, true,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=300s pkgs=" + a}, "", `{"` + a + `":"PASS"}`, ""},
		{"mixed failures in one package are never rerun, even if a rerun would pass",
			map[string]string{slow: "pass", a: "mixed pass", c: "pass"}, false,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow}, "", "", `{"` + a + `":["TestBroken","TestDB"]}`},
		{"a passing test's shutdown output cannot explain another test's failure",
			map[string]string{slow: "pass", a: "passing-signature pass", c: "pass"}, false,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow}, "", "", `{"` + a + `":["TestBroken"]}`},
		{"package output cannot explain a failed test",
			map[string]string{slow: "pass", a: "package-signature pass", c: "pass"}, false,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow}, "", "", `{"` + a + `":["TestBroken"]}`},
		{"a failed subtest's shutdown output explains its parent failure",
			map[string]string{slow: "pass", a: "subtest pass", c: "pass"}, true,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=300s pkgs=" + a}, "", `{"` + a + `":"PASS"}`, ""},
		{"a passing subtest's shutdown output cannot explain a failed sibling",
			map[string]string{slow: "pass", a: "passing-sibling pass", c: "pass"}, false,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow}, "", "", `{"` + a + `":["TestDB"]}`},
		{"a package that lost the shared test Postgres and fails its rerun stays red",
			map[string]string{slow: "pass", a: "pglost fail", c: "pass"}, false,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=300s pkgs=" + a}, "", `{"` + a + `":"FAIL"}`, `{"` + a + `":["TestBroken","TestDB"]}`},
		{"a lost shared test Postgres does not hide an unrelated failure",
			map[string]string{slow: "pglost pass", a: "pass", c: "fail"}, false,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=600s pkgs=" + slow}, "", `{"` + slow + `":"PASS"}`, `{"` + c + `":["TestBroken"]}`},
		{"a refused connect to the gone server is a lost Postgres: rerun once, and its passing rerun is green",
			map[string]string{slow: "pass", a: "pgrefused pass", c: "pass"}, true,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=300s pkgs=" + a}, "", `{"` + a + `":"PASS"}`, ""},
		{"a connect reset by the gone server is a lost Postgres",
			map[string]string{slow: "pass", a: "pgreset pass", c: "pass"}, true,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=300s pkgs=" + a}, "", `{"` + a + `":"PASS"}`, ""},
		{"a test database closed under its test is a lost Postgres",
			map[string]string{slow: "pass", a: "pgclosed pass", c: "pass"}, true,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=300s pkgs=" + a}, "", `{"` + a + `":"PASS"}`, ""},
		{"a binary that panicked in pgtest on the lost server's nil DB is rerun once, and its passing rerun is green",
			map[string]string{slow: "pass", a: "pgpanic pass", c: "pass"}, true,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=300s pkgs=" + a}, "", `{"` + a + `":"PASS"}`, ""},
		{"a panicking subtest and its parent's FAIL output are both explained by the pgtest panic",
			map[string]string{slow: "pass", a: "pgpanic-nested pass", c: "pass"}, true,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=300s pkgs=" + a}, "", `{"` + a + `":"PASS"}`, ""},
		{"a nested panic does not explain an independent sibling's buffered FAIL output",
			map[string]string{slow: "pass", a: "pgpanic-nested-sibling pass", c: "pass"}, false,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow}, "", "", `{"` + a + `":["TestRunning"]}`},
		{"a completed unrelated failure before a pgtest panic is never rerun, even if a rerun would pass",
			map[string]string{slow: "pass", a: "pgpanic-mixed pass", c: "pass"}, false,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow}, "", "", `{"` + a + `":["TestBroken","TestRunning"]}`},
		{"a completed subtest failure before a pgtest panic is never rerun",
			map[string]string{slow: "pass", a: "pgpanic-subtest pass", c: "pass"}, false,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow}, "", "", `{"` + a + `":["TestBroken","TestRunning"]}`},
		{"a completed DB failure and interrupted tests are both attributed to the outage",
			map[string]string{slow: "pass", a: "pgpanic-attributed pass", c: "pass"}, true,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=300s pkgs=" + a}, "", `{"` + a + `":"PASS"}`, ""},
		{"a pgtest panic whose rerun fails stays red",
			map[string]string{slow: "pass", a: "pgpanic fail", c: "pass"}, false,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=300s pkgs=" + a}, "", `{"` + a + `":"FAIL"}`, `{"` + a + `":["TestBroken","TestRunning"]}`},
		{"a nil DB panic outside pgtest is a test failure, never rerun",
			map[string]string{slow: "pass", a: "nilpanic pass", c: "pass"}, false,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow}, "", "", `{"` + a + `":["TestRunning"]}`},
		{"a scenario that ran out of its wall-clock budget on host load is rerun once, and its passing rerun is green",
			map[string]string{slow: "pass", a: "budget pass", c: "pass"}, true,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=300s pkgs=" + a}, "", `{"` + a + `":"PASS"}`, ""},
		{"a scenario budget hit whose rerun fails stays red",
			map[string]string{slow: "pass", a: "budget budget", c: "pass"}, false,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=300s pkgs=" + a}, "", `{"` + a + `":"FAIL"}`, `{"` + a + `":["TestLoop"]}`},
		{"a scenario budget hit does not hide an unrelated failure",
			map[string]string{slow: "pass", a: "budget pass", c: "fail"}, false,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=300s pkgs=" + a}, "", `{"` + a + `":"PASS"}`, `{"` + c + `":["TestBroken"]}`},
		{"a scenario budget hit beside an unrelated failure in the same package is never rerun",
			map[string]string{slow: "pass", a: "budget-mixed pass", c: "pass"}, false,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow}, "", "", `{"` + a + `":["TestBroken","TestDB"]}`},
		{"a passing test's budget marker cannot explain another test's failure",
			map[string]string{slow: "pass", a: "budget-passing-signature pass", c: "pass"}, false,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow}, "", "", `{"` + a + `":["TestBroken"]}`},
		{"a failed subtest's budget marker explains its parent failure",
			map[string]string{slow: "pass", a: "budget-subtest pass", c: "pass"}, true,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=300s pkgs=" + a}, "", `{"` + a + `":"PASS"}`, ""},
		{"a killed test binary whose rerun fails stays red with its failed test",
			map[string]string{slow: "pass", a: "kill fail", c: "pass"}, false,
			[]string{"run=run lane=unit timeout=300s pkgs=" + a + " " + c, "run=run-budget-1 lane=unit timeout=600s pkgs=" + slow, "run=run-rerun-1 lane=unit timeout=300s pkgs=" + a}, "", `{"` + a + `":"FAIL"}`, `{"` + a + `":["TestBroken"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, out, err := runTestGo(t, slow+" 600 a reason, with words\n", tc.outcomes, a, slow, c)
			state, l := filepath.Join(dir, "state"), filepath.Join(dir, "L")
			if (err == nil) != tc.wantOK {
				t.Fatalf("test_go: err=%v, want ok=%v:\n%s", err, tc.wantOK, out)
			}
			log, _ := os.ReadFile(filepath.Join(state, "log"))
			if got := strings.Split(strings.TrimSpace(string(log)), "\n"); strings.Join(got, "\n") != strings.Join(tc.wantLog, "\n") {
				t.Fatalf("invocations:\n%s\nwant:\n%s\noutput:\n%s", strings.Join(got, "\n"), strings.Join(tc.wantLog, "\n"), out)
			}
			read := func(name string) string {
				b, _ := os.ReadFile(filepath.Join(l, name))
				return strings.TrimSpace(string(b))
			}
			if got := read("go-timeouts"); got != tc.timeouts {
				t.Errorf("go-timeouts = %q, want %q", got, tc.timeouts)
			}
			if got := read("go-reruns"); got != tc.reruns {
				t.Errorf("go-reruns = %q, want %q", got, tc.reruns)
			}
			if got := read("go-failures"); got != tc.failures {
				t.Errorf("go-failures = %q, want %q", got, tc.failures)
			}
			if tc.failures != "" && !strings.Contains(string(out), "test-go: FAILED (not a timeout): ") {
				t.Errorf("a failure is named as one:\n%s", out)
			}
			if tc.timeouts != "" && !strings.Contains(string(out), "TIMED OUT (host/budget, not a test failure): "+tc.timeouts) {
				t.Errorf("a timeout is named as one:\n%s", out)
			}
		})
	}
}

// runTestGo runs release-gate.sh's test_go over pkgs in a new directory,
// against fakeTask (each package's outcomes, in order), with budgets as
// scripts/go-test-budgets.txt and $FORGE_TEST_RUN <dir>/run. It returns the
// directory: state/log holds the invocations, L the step's files.
func runTestGo(t *testing.T, budgets string, outcomes map[string]string, pkgs ...string) (string, []byte, error) {
	t.Helper()
	return runGateStep(t, "test_go", budgets, outcomes, pkgs...)
}

// runGateStep is runTestGo for any of release-gate.sh's Go test steps
// (test_go, test_integration, test_e2e), called with pkgs as its arguments.
func runGateStep(t *testing.T, step, budgets string, outcomes map[string]string, pkgs ...string) (string, []byte, error) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot, "scripts", "release-gate.sh"))
	if err != nil {
		t.Fatal(err)
	}
	var fns []string
	for _, name := range []string{"go_budgets", "lane_packages", "timed_out_packages", "pg_lost_packages", "pg_panicked_packages", "host_budget_packages", "attributed_failure_packages", "failed_packages", "go_failures", "go_failures_text", "go_test_run", "go_test_lane", "test_go_failed", "test_go", "test_rerun_pg_lost", "test_integration", "test_e2e"} {
		fn := regexp.MustCompile(`(?s)\n` + name + `\(\) \{[^\n]*\}\n|\n` + name + `\(\) \{\n.*?\n\}\n`).FindString(string(b))
		if fn == "" {
			t.Fatalf("release-gate.sh has no %s function", name)
		}
		fns = append(fns, fn)
	}
	dir := t.TempDir()
	state, bin, run, l := filepath.Join(dir, "state"), filepath.Join(dir, "bin"), filepath.Join(dir, "run"), filepath.Join(dir, "L")
	for _, d := range []string{state, bin, run, l, filepath.Join(dir, "scripts")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, body string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(bin, "task"), fakeTask, 0o755)
	// `go list <import paths>` prints them back.
	write(filepath.Join(bin, "go"), "#!/usr/bin/env bash\n[ \"$1\" = list ] && shift && printf '%s\\n' \"$@\"\n", 0o755)
	write(filepath.Join(dir, "scripts", "go-test-budgets.txt"), "# budgets\n"+budgets, 0o644)
	write(filepath.Join(state, "names"), strings.Join(pkgs, "\n")+"\n", 0o644)
	for i, p := range pkgs {
		write(filepath.Join(state, strconv.Itoa(i+1)), strings.ReplaceAll(outcomes[p], " ", "\n")+"\n", 0o644)
	}
	cmd := exec.Command("bash", append([]string{"-c", strings.Join(fns, "") + "\n" + step + " \"$@\"", "bash"}, pkgs...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "STATE="+state, "FORGE_TEST_RUN="+run, "L="+l)
	out, err := cmd.CombinedOutput()
	return dir, out, err
}

// Lanes are stable: test_go records its budgeted packages (shards of lane
// unit) and its reruns (attempts of it) as lane unit, each in a run of its
// own beside the step's ($FORGE_TEST_RUN-budget-1, -rerun-<n>), never as a
// lane of their own. A commit's merged coverage grows with its lanes
// (control-plane#5335), and the control plane reads a rerun that passes
// as a flake signal on lane unit only when it is recorded as unit.
func TestReleaseGateTestGoRecordsOneLane(t *testing.T) {
	testkit.Slow(t, "runs release-gate.sh's test_go in bash against a fake task",
		testkit.Inputs("scripts/release-gate.sh"))
	const s1, s2, a, c = "example.com/s1", "example.com/s2", "example.com/a", "example.com/c"
	dir, out, err := runTestGo(t, s1+" 600 why\n"+s2+" 900 why\n",
		map[string]string{s1: "timeout pass", s2: "pass", a: "timeout pass", c: "pass"}, a, s1, c, s2)
	if err != nil {
		t.Fatalf("test_go: %v (two timeouts whose reruns pass are green):\n%s", err, out)
	}
	// The budgeted packages share one go test, under the largest budget; a
	// rerun is alone, under the package's own.
	want := strings.Join([]string{
		"run=run lane=unit timeout=300s pkgs=" + a + " " + c,
		"run=run-budget-1 lane=unit timeout=900s pkgs=" + s1 + " " + s2,
		"run=run-rerun-1 lane=unit timeout=300s pkgs=" + a,
		"run=run-rerun-2 lane=unit timeout=600s pkgs=" + s1,
	}, "\n")
	if log, _ := os.ReadFile(filepath.Join(dir, "state", "log")); strings.TrimSpace(string(log)) != want {
		t.Errorf("invocations:\n%s\nwant:\n%s", log, want)
	}
	lanes, runs := map[string]bool{}, map[string]bool{}
	recorded, _ := filepath.Glob(filepath.Join(dir, "run*", "*"))
	for _, d := range recorded {
		runs[filepath.Base(filepath.Dir(d))] = true
		lanes[filepath.Base(d)] = true
	}
	if want := map[string]bool{"unit": true}; !maps.Equal(lanes, want) {
		t.Errorf("lanes across the step's runs = %v, want exactly unit:\n%s", lanes, out)
	}
	if want := map[string]bool{"run": true, "run-budget-1": true, "run-rerun-1": true, "run-rerun-2": true}; !maps.Equal(runs, want) {
		t.Errorf("runs = %v, want %v:\n%s", runs, want, out)
	}
}

// test_integration (the integration step) reruns, once and alone, a package
// whose failed tests all lost the shared test Postgres, as test_go does, into
// a run of its own beside the step's; any other failure fails the step unrerun.
func TestReleaseGateIntegrationRerunsALostPostgres(t *testing.T) {
	testkit.Slow(t, "runs release-gate.sh's test_integration in bash against a fake task",
		testkit.Inputs("scripts/release-gate.sh"))
	const a, c = "example.com/a", "example.com/c"
	for _, tc := range []struct {
		name     string
		outcomes map[string]string
		wantOK   bool
		wantLog  []string
		reruns   string
	}{
		{"green: nothing is rerun",
			map[string]string{a: "pass", c: "pass"}, true,
			[]string{"run=run lane=integration timeout=300s pkgs=" + a + " " + c}, ""},
		{"a package that lost the shared test Postgres is rerun once, and its passing rerun is green",
			map[string]string{a: "pglost pass", c: "pass"}, true,
			[]string{"run=run lane=integration timeout=300s pkgs=" + a + " " + c, "run=run-rerun-integration-1 lane=integration timeout=300s pkgs=" + a}, `{"` + a + `":"PASS"}`},
		{"a lost Postgres whose rerun fails stays red",
			map[string]string{a: "pglost fail", c: "pass"}, false,
			[]string{"run=run lane=integration timeout=300s pkgs=" + a + " " + c, "run=run-rerun-integration-1 lane=integration timeout=300s pkgs=" + a}, `{"` + a + `":"FAIL"}`},
		{"a lost Postgres beside an unrelated failure is never rerun",
			map[string]string{a: "pglost pass", c: "fail"}, false,
			[]string{"run=run lane=integration timeout=300s pkgs=" + a + " " + c}, ""},
		{"mixed failures in one package are never rerun",
			map[string]string{a: "mixed pass", c: "pass"}, false,
			[]string{"run=run lane=integration timeout=300s pkgs=" + a + " " + c}, ""},
		{"a pgtest panic with FAIL output is rerun once and its passing retry is green",
			map[string]string{a: "pgpanic pass", c: "pass"}, true,
			[]string{"run=run lane=integration timeout=300s pkgs=" + a + " " + c, "run=run-rerun-integration-1 lane=integration timeout=300s pkgs=" + a}, `{"` + a + `":"PASS"}`},
		{"a completed failure before a pgtest panic is never rerun",
			map[string]string{a: "pgpanic-mixed pass", c: "pass"}, false,
			[]string{"run=run lane=integration timeout=300s pkgs=" + a + " " + c}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, out, err := runGateStep(t, "test_integration", "", tc.outcomes, a, c)
			if (err == nil) != tc.wantOK {
				t.Fatalf("test_integration: err=%v, want ok=%v:\n%s", err, tc.wantOK, out)
			}
			log, _ := os.ReadFile(filepath.Join(dir, "state", "log"))
			if got := strings.TrimSpace(string(log)); got != strings.Join(tc.wantLog, "\n") {
				t.Fatalf("invocations:\n%s\nwant:\n%s\noutput:\n%s", got, strings.Join(tc.wantLog, "\n"), out)
			}
			b, _ := os.ReadFile(filepath.Join(dir, "L", "go-reruns"))
			if got := strings.TrimSpace(string(b)); got != tc.reruns {
				t.Errorf("go-reruns = %q, want %q", got, tc.reruns)
			}
		})
	}
}

// test_e2e (the e2e step) judges a lost shared test Postgres as
// test_integration does: e2e/stories lost it at main b6da5bfd4 (57P03 in
// every failed story) and the step went red unrerun.
func TestReleaseGateE2ERerunsALostPostgres(t *testing.T) {
	testkit.Slow(t, "runs release-gate.sh's test_e2e in bash against a fake task",
		testkit.Inputs("scripts/release-gate.sh"))
	const a = "example.com/e2e/stories"
	for _, tc := range []struct {
		name    string
		outcome string
		wantOK  bool
		wantLog []string
		reruns  string
	}{
		{"green: nothing is rerun", "pass", true,
			[]string{"run=run lane=e2e timeout=300s pkgs=" + a}, ""},
		{"a lost Postgres is rerun once, and its passing rerun is green", "pglost pass", true,
			[]string{"run=run lane=e2e timeout=300s pkgs=" + a, "run=run-rerun-e2e-1 lane=e2e timeout=300s pkgs=" + a}, `{"` + a + `":"PASS"}`},
		{"a lost Postgres whose rerun fails stays red", "pglost fail", false,
			[]string{"run=run lane=e2e timeout=300s pkgs=" + a, "run=run-rerun-e2e-1 lane=e2e timeout=300s pkgs=" + a}, `{"` + a + `":"FAIL"}`},
		{"a real failure is never rerun", "mixed pass", false,
			[]string{"run=run lane=e2e timeout=300s pkgs=" + a}, ""},
		{"a pgtest panic with FAIL output is rerun once and its passing retry is green", "pgpanic pass", true,
			[]string{"run=run lane=e2e timeout=300s pkgs=" + a, "run=run-rerun-e2e-1 lane=e2e timeout=300s pkgs=" + a}, `{"` + a + `":"PASS"}`},
		{"a completed failure before a pgtest panic is never rerun", "pgpanic-mixed pass", false,
			[]string{"run=run lane=e2e timeout=300s pkgs=" + a}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// test_e2e takes no arguments: fakeTask runs every package in
			// state/names, as `task test:e2e` runs ./e2e/stories/.
			dir, out, err := runGateStep(t, "test_e2e", "", map[string]string{a: tc.outcome}, a)
			if (err == nil) != tc.wantOK {
				t.Fatalf("test_e2e: err=%v, want ok=%v:\n%s", err, tc.wantOK, out)
			}
			log, _ := os.ReadFile(filepath.Join(dir, "state", "log"))
			if got := strings.TrimSpace(string(log)); got != strings.Join(tc.wantLog, "\n") {
				t.Fatalf("invocations:\n%s\nwant:\n%s\noutput:\n%s", got, strings.Join(tc.wantLog, "\n"), out)
			}
			b, _ := os.ReadFile(filepath.Join(dir, "L", "go-reruns"))
			if got := strings.TrimSpace(string(b)); got != tc.reruns {
				t.Errorf("go-reruns = %q, want %q", got, tc.reruns)
			}
		})
	}
}
