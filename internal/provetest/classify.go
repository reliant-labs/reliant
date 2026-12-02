// Copyright (c) 2025 Reliant Labs
package provetest

import (
	"regexp"
	"strings"
)

// Marker is an output line that identifies what kind of failure a run was.
type Marker struct {
	Kind string
	Line string
}

// compileMarkers recognise a run that failed to BUILD or LOAD the test, as
// opposed to running it and failing an assertion. A fix that adds a symbol
// the test calls makes the baseline fail exactly this way, and counting that
// as proof would certify a test that never ran against the old behaviour.
//
// These are heuristics over runner output and are reported as such — the
// matched line is shown so the reader can overrule it. They are deliberately
// specific: a pattern broad enough to catch every compiler would also catch
// a test that asserts on an error message.
// diagAtLineStart anchors a compiler diagnostic (path:line:col: …) to the
// start of its output line, where every compiler prints it, or to the start of
// a `go test -json` Output field. A test harness that quotes a diagnostic as
// fixture data in its failure message ("FAIL: … got 'foo.go:42:1: undefined:
// bar'") ran and failed an assertion; matching anywhere in the line read that
// as a build failure (bug report 25c7c73a).
const diagAtLineStart = `(?:^|"Output":")\s*`

// diagPath is the source path a compiler prints before :line:col. A rooted
// path (/, ~/, ./, ../ or a drive letter) is read up to the colon, so a
// directory with a space or an apostrophe in its name still counts
// ("/src/My Project/a.c:3:10: error: …"). An unrooted path is words joined by
// single spaces ("My Project/a.c:3:10: error: …"); a word holds no colon,
// quote, < > or |, and an apostrophe only inside it ("Bob's/x.go"). Those are
// what assertion prose quoting a diagnostic carries before it ("FAIL: … got
// 'foo.go:42:1: undefined: bar'", "expected -> x.go:3:4: …", "parses
// 'A.swift:7:12: …'"), so such a line still never counts. Unpunctuated prose
// ("got x.go:3:4: undefined: y") does count: it errs toward refusing a proof.
const diagPath = `(?:(?:/|~/|\.\.?/|[A-Za-z]:[\\/])[^":\n]*|` + diagWord + `(?: ` + diagWord + `)*)`

const diagWord = `[^\s"'<>|:]+(?:'[^\s"'<>|:]+)*`

var compileMarkers = []struct {
	kind string
	re   *regexp.Regexp
}{
	{"Go build failure", regexp.MustCompile(`\[build failed\]|\[setup failed\]`)},
	{"Go compile error", regexp.MustCompile(diagAtLineStart + `(?:vet: )?` + diagPath + `\.go:\d+:\d+: (undefined: |undefined \(type|cannot use |too many arguments|not enough arguments|missing return|declared and not used|"[^"]+" imported and not used|syntax error)`)},
	{"TypeScript compile error", regexp.MustCompile(`error TS\d+:`)},
	{"module failed to load", regexp.MustCompile(`Failed to resolve import|Cannot find module|Failed to load url|does not provide an export named|is not exported by|ERR_MODULE_NOT_FOUND|Test suite failed to run|Transform failed`)},
	{"Python import failure", regexp.MustCompile(`ModuleNotFoundError|ImportError: cannot import name|ERROR collecting|errors? during collection`)},
	{"Rust compile error", regexp.MustCompile(`error\[E\d{4}\]|could not compile`)},
	{"Java/Kotlin compile error", regexp.MustCompile(`COMPILATION ERROR|Compilation failed|error: cannot find symbol`)},
	{"C# compile error", regexp.MustCompile(`error CS\d{4}:`)},
	// clang/gcc diagnostics on a C-family source file, Objective-C and Logos
	// (.xm/.x) included: "src/Lock.xm:12:5: error: too many arguments to
	// function call". Anchored on a source extension and line:col so a test
	// that prints the word "error:" does not match. An Objective-C baseline
	// with 12 such errors was reported as proven (bug report 9b88de9a).
	{"C/C++/Objective-C compile error", regexp.MustCompile(diagAtLineStart + diagPath + `\.(c|cc|cpp|cxx|h|hh|hpp|m|mm|x|xm|xmi):\d+:\d+: (fatal )?error: `)},
	{"Swift compile error", regexp.MustCompile(diagAtLineStart + diagPath + `\.swift:\d+:\d+: error: `)},
}

// noTestsMarkers recognise a run that executed no test at all — usually a
// filter that matched nothing, which exits 0 under several runners and would
// otherwise read as "passes without the fix".
var noTestsMarkers = regexp.MustCompile(`no tests to run|No test files found|no tests ran|No tests found|Ran 0 tests`)

func findMarker(output string, re *regexp.Regexp) string {
	for _, line := range strings.Split(output, "\n") {
		if re.MatchString(line) {
			return strings.TrimSpace(line)
		}
	}
	return ""
}

func findCompileMarker(output string) *Marker {
	for _, m := range compileMarkers {
		if line := findMarker(output, m.re); line != "" {
			return &Marker{Kind: m.kind, Line: line}
		}
	}
	return nil
}

// classify sets the verdict, and the hints that go with it, from the runs and
// the restore. Order matters: a restore problem outranks every run result,
// because it means the working tree is not what the caller left.
func classify(r *Report) {
	before, after := r.Before, r.After
	switch {
	case hasRestoreOutcome(r.Restored, RestoreConflict):
		r.Verdict = VerdictConflict
	case hasRestoreOutcome(r.Restored, RestoreFailed):
		r.Verdict = VerdictRestoreFailed
	case !before.completed():
		r.Verdict = VerdictInconclusive
		if before != nil && before.TimedOut {
			r.Hints = append(r.Hints,
				"The before-run timed out. If the fix is for a hang or deadlock, put a timeout in the command itself (e.g. `go test -timeout 30s`) so the hang becomes an ordinary test failure; otherwise raise `timeout`.")
		}
	case after == nil:
		r.Verdict = VerdictInconclusive
	case after.TimedOut || (after.Err == nil && after.ExitCode != 0):
		r.Verdict = VerdictFailsWithFix
		if m := findCompileMarker(after.Output); m != nil {
			r.Hints = append(r.Hints, "The after-run failed to build ("+m.Kind+": "+m.Line+").")
		}
	case after.Err != nil:
		r.Verdict = VerdictInconclusive
	case before.ExitCode == 0:
		r.Verdict = VerdictPassesWithoutFix
	default:
		if m := findCompileMarker(before.Output); m != nil {
			r.CompileFailure = m
			r.Verdict = VerdictBaselineDoesNotCompile
		} else {
			r.Verdict = VerdictProven
		}
	}

	if before.completed() && before.ExitCode == 0 {
		if line := findMarker(before.Output, noTestsMarkers); line != "" {
			r.Hints = append(r.Hints, "The before-run executed no tests ("+line+"). Check the command's test filter, and that the test is not in a file listed in `files`.")
		}
	}
	if after.completed() {
		if line := findMarker(after.Output, noTestsMarkers); line != "" {
			r.Hints = append(r.Hints, "The after-run executed no tests ("+line+"). Check the command's test filter.")
		}
	}
}

func hasRestoreOutcome(results []RestoreResult, want RestoreOutcome) bool {
	for _, r := range results {
		if r.Outcome == want {
			return true
		}
	}
	return false
}
