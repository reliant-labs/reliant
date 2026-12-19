package testcapture

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testreport"
)

const qpkg = "example.com/shop/billing"

// ev is one `go test -json` event line.
func ev(action, pkg, test, output string) string {
	m := map[string]string{"Action": action}
	if pkg != "" {
		m["Package"] = pkg
	}
	if test != "" {
		m["Test"] = test
	}
	if output != "" {
		m["Output"] = output
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// passing is a test that runs and passes.
func passing(pkg, test string) []string {
	return []string{ev("run", pkg, test, ""), ev("output", pkg, test, "=== RUN   "+test+"\n"), ev("pass", pkg, test, "")}
}

// failing is a test that runs and fails with output.
func failing(pkg, test string) []string {
	return []string{
		ev("run", pkg, test, ""),
		ev("output", pkg, test, "=== RUN   "+test+"\n"),
		ev("output", pkg, test, "    x_test.go:9: boom\n"),
		ev("output", pkg, test, "--- FAIL: "+test+" (0.00s)\n"),
		ev("fail", pkg, test, ""),
	}
}

// pkgFail is cmd/go's end of a failed package.
func pkgFail(pkg string) []string {
	return []string{ev("output", pkg, "", "FAIL\t"+pkg+"\t0.012s\n"), ev("fail", pkg, "", "")}
}

func pkgPass(pkg string) []string {
	return []string{ev("output", pkg, "", "ok  \t"+pkg+"\t0.01s\n"), ev("pass", pkg, "", "")}
}

func lines(parts ...[]string) []string {
	var out []string
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// subtestFail is TestA with a failing subtest x and a passing y: the parent
// fails only because x did.
func subtestFail(pkg string) []string {
	return lines(
		[]string{ev("run", pkg, "TestA", ""), ev("output", pkg, "TestA", "=== RUN   TestA\n")},
		failing(pkg, "TestA/x"),
		passing(pkg, "TestA/y"),
		[]string{ev("output", pkg, "TestA", "--- FAIL: TestA (0.00s)\n"), ev("fail", pkg, "TestA", "")},
	)
}

// panicIn is test panicking: cmd/go's own shape, the panic output attributed
// to the test, the binary ending the package.
func panicIn(pkg, test string) []string {
	return []string{
		ev("run", pkg, test, ""),
		ev("output", pkg, test, "=== RUN   "+test+"\n"),
		ev("output", pkg, test, "--- FAIL: "+test+" (0.00s)\n"),
		ev("output", pkg, test, "panic: boom [recovered, repanicked]\n"),
		ev("output", pkg, test, "goroutine 22 [running]:\n"),
		ev("fail", pkg, test, ""),
	}
}

func testQuarantine(expires time.Time, tests ...string) *Quarantine {
	var qs []QuarantinedTest
	for _, t := range tests {
		pkg, name, _ := strings.Cut(t, ":")
		qs = append(qs, QuarantinedTest{Package: pkg, Test: name, Owner: "ana@example.com", Issue: "https://example.com/i/1", ExpiresAt: expires})
	}
	return NewQuarantine(qs)
}

func TestQuarantineForgiveness(t *testing.T) {
	t.Parallel()
	future := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	q := testQuarantine(future, qpkg+":TestA")
	cases := []struct {
		name    string
		stream  []string
		code    int
		argv    []string
		q       *Quarantine
		forgive bool
		tests   int    // quarantined tests in the judgment
		reason  string // a substring of Reason when not forgiven
	}{
		{
			name:    "only a quarantined test failed",
			stream:  lines(failing(qpkg, "TestA"), passing(qpkg, "TestB"), pkgFail(qpkg)),
			code:    1,
			forgive: true, tests: 1,
		},
		{
			name:   "a quarantined and another test failed",
			stream: lines(failing(qpkg, "TestA"), failing(qpkg, "TestB"), pkgFail(qpkg)),
			code:   1,
			tests:  1, reason: "TestB failed and is not quarantined",
		},
		{
			name:   "another package's test failed",
			stream: lines(failing(qpkg, "TestA"), pkgFail(qpkg), failing("example.com/shop/cart", "TestA"), pkgFail("example.com/shop/cart")),
			code:   1,
			tests:  1, reason: "example.com/shop/cart TestA failed and is not quarantined",
		},
		{
			name:   "same name, other package, is not quarantined",
			stream: lines(failing("example.com/shop/cart", "TestA"), pkgFail("example.com/shop/cart")),
			code:   1,
			reason: "not quarantined",
		},
		{
			name: "a build failure",
			stream: lines(
				[]string{
					`{"ImportPath":"example.com/shop/cart [example.com/shop/cart.test]","Action":"build-output","Output":"cart.go:2:12: undefined: x\n"}`,
					`{"ImportPath":"example.com/shop/cart [example.com/shop/cart.test]","Action":"build-fail"}`,
					ev("output", "example.com/shop/cart", "", "FAIL\texample.com/shop/cart [build failed]\n"),
					ev("fail", "example.com/shop/cart", "", ""),
				},
				failing(qpkg, "TestA"), pkgFail(qpkg)),
			code:  1,
			tests: 1, reason: "did not build",
		},
		{
			name:    "a quarantined subtest failed, its parent with it",
			stream:  lines(subtestFail(qpkg), passing(qpkg, "TestB"), pkgFail(qpkg)),
			code:    1,
			forgive: true, tests: 1,
		},
		{
			name:   "an unquarantined test's subtest failed",
			stream: lines(failing(qpkg, "TestA"), subtestFail("example.com/shop/cart"), pkgFail("example.com/shop/cart"), pkgFail(qpkg)),
			code:   1,
			tests:  1, reason: "example.com/shop/cart TestA",
		},
		{
			// The panic ended the binary: the tests after TestA never ran.
			name:   "a panic in the quarantined test",
			stream: lines(passing(qpkg, "TestB"), panicIn(qpkg, "TestA"), pkgFail(qpkg)),
			code:   1,
			tests:  1, reason: "panicked in TestA, which ended its test binary",
		},
		{
			name:   "a panic attributed to another test",
			stream: lines(failing(qpkg, "TestA"), panicIn(qpkg, "TestB"), pkgFail(qpkg)),
			code:   1,
			tests:  1, reason: "TestB failed and is not quarantined",
		},
		{
			name: "a background panic in the quarantined test, which never finished",
			stream: lines(
				[]string{
					ev("run", qpkg, "TestA", ""),
					ev("output", qpkg, "TestA", "=== RUN   TestA\n"),
					ev("output", qpkg, "TestA", "panic: bg\n"),
				},
				pkgFail(qpkg)),
			code:  1,
			tests: 1, reason: "never forgiven, even in a quarantined test",
		},
		{
			name: "a parallel test was still running when the quarantined test panicked",
			stream: lines(
				[]string{ev("run", qpkg, "TestB", ""), ev("output", qpkg, "TestB", "=== RUN   TestB\n")},
				panicIn(qpkg, "TestA"), pkgFail(qpkg)),
			code:  1,
			tests: 1, reason: "panicked in TestA",
		},
		{
			name: "a panic outside any test",
			stream: lines(failing(qpkg, "TestA"),
				[]string{ev("output", qpkg, "", "panic: in TestMain\n")}, pkgFail(qpkg)),
			code:  1,
			tests: 1, reason: "panicked outside any test",
		},
		{
			name: "the quarantined test never finished and nothing says why",
			stream: lines(
				[]string{ev("run", qpkg, "TestA", ""), ev("output", qpkg, "TestA", "=== RUN   TestA\n")},
				pkgFail(qpkg)),
			code:  1,
			tests: 1, reason: "nothing says why",
		},
		{
			name: "a timeout while only the quarantined test ran",
			stream: lines(
				[]string{
					ev("run", qpkg, "TestA", ""),
					ev("run", qpkg, "TestA/deep", ""),
					ev("output", qpkg, "TestA/deep", "panic: test timed out after 1s\n"),
					ev("output", qpkg, "TestA/deep", "\trunning tests:\n"),
					ev("output", qpkg, "TestA/deep", "\t\tTestA (1s)\n"),
					ev("output", qpkg, "TestA/deep", "\t\tTestA/deep (1s)\n"),
					ev("output", qpkg, "TestA/deep", "\n"),
					ev("output", qpkg, "TestA/deep", "goroutine 18 [running]:\n"),
				},
				pkgFail(qpkg)),
			code:  1,
			tests: 1, reason: "timed out in TestA/deep",
		},
		{
			name: "a timeout that names another running test",
			stream: lines(
				[]string{
					ev("run", qpkg, "TestA", ""),
					ev("output", qpkg, "TestA", "panic: test timed out after 1s\n"),
					ev("output", qpkg, "TestA", "\trunning tests:\n"),
					ev("output", qpkg, "TestA", "\t\tTestA (1s)\n"),
					ev("output", qpkg, "TestA", "\t\tTestC (1s)\n"),
				},
				pkgFail(qpkg)),
			code:  1,
			tests: 1, reason: "timed out in TestA",
		},
		{
			name:   "TestMain failed the package after its tests passed",
			stream: lines(passing(qpkg, "TestB"), []string{ev("output", qpkg, "", "PASS\n")}, pkgFail(qpkg)),
			code:   1,
			reason: "failed with no failing test",
		},
		{
			name: "a leak check failed the package beside the quarantined test",
			stream: lines(failing(qpkg, "TestA"),
				[]string{ev("output", qpkg, "", "goleak: Errors on successful test run: found unexpected goroutines\n")}, pkgFail(qpkg)),
			code:  1,
			tests: 1, reason: "which no failed test explains",
		},
		{
			name:   "an exit status other than 1",
			stream: lines(failing(qpkg, "TestA"), pkgFail(qpkg)),
			code:   2,
			tests:  1, reason: "exit status 2",
		},
		{
			name:   "the stream stopped before the package finished",
			stream: failing(qpkg, "TestA"),
			code:   1,
			tests:  1, reason: "ended before package",
		},
		{
			name:   "the command failed and no package did",
			stream: lines(passing(qpkg, "TestB"), pkgPass(qpkg)),
			code:   1,
			reason: "no package failed",
		},
		{
			name:   "a failure line outside the stream",
			stream: lines(failing(qpkg, "TestA"), pkgFail(qpkg), []string{"FAIL\texample.com/shop/other [setup failed]"}),
			code:   1,
			tests:  1, reason: "outside the go test -json stream",
		},
		{
			name:   "-failfast",
			stream: lines(failing(qpkg, "TestA"), pkgFail(qpkg)),
			code:   1,
			argv:   []string{"go", "test", "-json", "-failfast", "./..."},
			tests:  1, reason: "-failfast",
		},
		{
			name:   "nothing is quarantined",
			stream: lines(failing(qpkg, "TestA"), pkgFail(qpkg)),
			code:   1,
			q:      NewQuarantine(nil),
			reason: "no test is quarantined",
		},
		{
			name:    "coverage lines and a passing package beside",
			stream:  lines(passing("example.com/shop/cart", "TestZ"), pkgPass("example.com/shop/cart"), failing(qpkg, "TestA"), []string{ev("output", qpkg, "", "coverage: 41.0% of statements\n")}, pkgFail(qpkg)),
			code:    1,
			forgive: true, tests: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			qq := tc.q
			if qq == nil {
				qq = q
			}
			j := newJudge(qq)
			for _, l := range tc.stream {
				var e Event
				if json.Unmarshal([]byte(l), &e) == nil && e.Action != "" {
					j.event(e)
				} else {
					j.text(l)
				}
			}
			argv := tc.argv
			if argv == nil {
				argv = []string{"go", "test", "-json", "./..."}
			}
			f := j.verdict(tc.code, argv)
			if f.Forgiven != tc.forgive {
				t.Fatalf("Forgiven = %v, want %v (reason %q)", f.Forgiven, tc.forgive, f.Reason)
			}
			if len(f.Tests) != tc.tests {
				t.Errorf("quarantined tests = %+v, want %d", f.Tests, tc.tests)
			}
			if tc.forgive {
				if f.Reason != "" {
					t.Errorf("a forgiven failure carries reason %q", f.Reason)
				}
			} else if !strings.Contains(f.Reason, tc.reason) {
				t.Errorf("Reason = %q, want it to contain %q", f.Reason, tc.reason)
			}
		})
	}
}

// A passing command is never judged: nothing to forgive.
func TestQuarantineForgivenessIgnoresAPass(t *testing.T) {
	t.Parallel()
	j := newJudge(testQuarantine(time.Time{}, qpkg+":TestA"))
	if f := j.verdict(0, nil); f.Forgiven || len(f.Tests) != 0 || f.Reason != "" {
		t.Fatalf("verdict(0) = %+v, want zero", f)
	}
}

func TestQuarantinedTestLine(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		e    QuarantinedTest
		want string
	}{
		{QuarantinedTest{Package: qpkg, Test: "TestA", Owner: "ana@example.com", ExpiresAt: now.Add(time.Hour)},
			"QUARANTINED FAIL example.com/shop/billing TestA (owner ana@example.com, expires 2026-12-15T01:00:00Z)"},
		{QuarantinedTest{Package: qpkg, Test: "TestA", ExpiresAt: now.Add(-time.Hour)},
			"QUARANTINED FAIL example.com/shop/billing TestA (owner none, expires 2026-12-14T23:00:00Z, OVERDUE)"},
		{QuarantinedTest{Package: qpkg, Test: "TestA", Owner: "bo"},
			"QUARANTINED FAIL example.com/shop/billing TestA (owner bo, expires never)"},
	} {
		if got := tc.e.Line(now); got != tc.want {
			t.Errorf("Line = %q, want %q", got, tc.want)
		}
	}
}

// TestCaptureForgivesAQuarantinedFailure runs the "stream" helper, whose only
// failure is example.com/p TestA, through a recorded capture with TestA
// quarantined: capture exits 0 and says why, and the record keeps the
// failure (the command's exit status, the fail event) beside the forgiven
// test.
func TestCaptureForgivesAQuarantinedFailure(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.opts("unit", "stream", nil)
	o.Now = func() time.Time { return time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC) }
	o.Quarantine = NewQuarantine([]QuarantinedTest{{Package: "example.com/p", Test: "TestA", Owner: "ana@example.com", Path: "ci/quarantine/go/p/TestA.yaml"}})
	res := Capture(context.Background(), o)
	if res.ExitCode != 0 || res.CommandExitCode != 1 || !res.Quarantine.Forgiven {
		t.Fatalf("Capture = %+v, want exit 0 forgiving the command's 1", res)
	}
	if !strings.Contains(h.stderr.String(), "QUARANTINED FAIL example.com/p TestA (owner ana@example.com, expires never)\n") {
		t.Fatalf("stderr:\n%s", h.stderr.String())
	}
	if strings.Contains(h.stdout.String(), QuarantinedMarker) {
		t.Fatalf("the marker went to stdout, where a raw stream is read:\n%s", h.stdout.String())
	}
	m, err := testreport.ReadLaneManifest(h.run, "unit")
	if err != nil {
		t.Fatal(err)
	}
	if m.ExitCode != 1 || len(m.Quarantined) != 1 || m.Quarantined[0].Test.String() != "go:example.com/p:TestA" ||
		m.Quarantined[0].Owner != "ana@example.com" || m.Quarantined[0].Path != "ci/quarantine/go/p/TestA.yaml" {
		t.Fatalf("capture.json = exit %d, quarantined %+v", m.ExitCode, m.Quarantined)
	}
	stored, err := os.ReadFile(filepath.Join(h.run, "unit", testreport.LaneResultsFile))
	if err != nil || !bytes.Contains(stored, []byte(`{"Action":"fail","Package":"example.com/p","Test":"TestA"}`)) {
		t.Fatalf("results.json lost the failure (%v):\n%s", err, stored)
	}
}

// The same failure with another test quarantined, or with nothing recorded,
// keeps the command's status; --no-record still forgives.
func TestCaptureForgivenessPaths(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		test  string
		tweak func(*CaptureOptions)
		want  int
	}{
		{"another test quarantined", "TestZ", nil, 1},
		{"no-record forgives too", "TestA", func(o *CaptureOptions) { o.NoRecord, o.Lane, o.RunDir = true, "", "" }, 0},
		{"FORGE_TESTS=off forgives too", "TestA", func(o *CaptureOptions) { o.Getenv = envOf(map[string]string{EnvTests: "off"}) }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			o := h.opts("unit", "stream", nil)
			o.Quarantine = NewQuarantine([]QuarantinedTest{{Package: "example.com/p", Test: tc.test}})
			if tc.tweak != nil {
				tc.tweak(&o)
			}
			if res := Capture(context.Background(), o); res.ExitCode != tc.want {
				t.Fatalf("exit %d, want %d; stderr:\n%s", res.ExitCode, tc.want, h.stderr.String())
			}
			if tc.want == 1 && strings.Contains(h.stderr.String(), QuarantinedMarker) {
				t.Fatalf("a refused failure printed the marker:\n%s", h.stderr.String())
			}
		})
	}
}

func TestQuarantineOff(t *testing.T) {
	t.Parallel()
	for v, want := range map[string]bool{"off": true, "OFF": true, " off ": true, "": false, "on": false, "0": false} {
		if got := QuarantineOff(envOf(map[string]string{EnvQuarantine: v})); got != want {
			t.Errorf("QuarantineOff(%q) = %v, want %v", v, got, want)
		}
	}
}
