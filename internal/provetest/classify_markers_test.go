// Copyright (c) 2025 Reliant Labs
package provetest

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A baseline that did not build is not proof. An Objective-C baseline whose
// helper took no argument failed with 12 clang errors and was reported as
// proven (bug report 9b88de9a), because no marker knew a C-family compiler.
func TestCompileMarkersRecogniseCFamilyAndSwift(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		output string
		kind   string
	}{
		"objective-c logos":               {"src/ApolloPortraitLock.xm:41:23: error: too many arguments to function call, expected 0, have 1\n12 errors generated.", "C/C++/Objective-C compile error"},
		"c++ fatal":                       {"lib/a.cpp:3:10: fatal error: 'missing.h' file not found", "C/C++/Objective-C compile error"},
		"swift":                           {"Sources/App/Lock.swift:7:12: error: cannot find 'lock' in scope", "Swift compile error"},
		"an assertion that prints error:": {"--- FAIL: TestX\n    x_test.go:12: got error: boom", ""},
		"a log line naming a source file": {"FAIL: expected error: bad input (from parser.c)", ""},
	} {
		m := findCompileMarker(tc.output)
		if tc.kind == "" {
			assert.Nil(t, m, name)
			continue
		}
		if assert.NotNil(t, m, name) {
			assert.Equal(t, tc.kind, m.Kind, name)
		}
	}

	r := &Report{Before: &RunOutcome{ExitCode: 1, Output: "src/ApolloPortraitLock.xm:41:23: error: too many arguments to function call"}, After: &RunOutcome{}}
	classify(r)
	assert.Equal(t, VerdictBaselineDoesNotCompile, r.Verdict)
}

// A harness that quotes a compiler diagnostic in its own failure message ran
// and failed an assertion: that is proof, not a build failure (bug report
// 25c7c73a, a bash self-test whose fixture was "foo.go:42:1: undefined: bar").
// A real diagnostic still counts at the start of a line, behind go vet's
// prefix, and inside a go test -json Output field.
func TestCompileMarkersIgnoreDiagnosticsQuotedInAssertions(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		output string
		kind   string
	}{
		"quoted go diagnostic":      {"FAIL: an independent compile (got 'before: foo.go:42:1: undefined: bar')\n2 case(s) failed", ""},
		"quoted after an arrow":     {"  expected -> internal/x.go:3:4: undefined: y", ""},
		"quoted swift diagnostic":   {"not ok 1 - parses 'A.swift:7:12: error: boom'", ""},
		"go compile error":          {"# example.com/calc\n./calc_test.go:6:9: undefined: Mul", "Go compile error"},
		"indented go compile error": {"\tinternal/a.go:1:2: undefined: b", "Go compile error"},
		"go vet prefix":             {"vet: internal/a.go:9:2: undefined: c", "Go compile error"},
		"go test -json":             {`{"ImportPath":"x [x.test]","Action":"build-output","Output":"x_test.go:6:9: undefined: Mul\n"}`, "Go compile error"},
		"absolute c path":           {"/src/lib/a.c:3:10: error: unknown type name 'foo'", "C/C++/Objective-C compile error"},
	} {
		m := findCompileMarker(tc.output)
		if tc.kind == "" {
			assert.Nil(t, m, name)
			continue
		}
		if assert.NotNil(t, m, name) {
			assert.Equal(t, tc.kind, m.Kind, name)
		}
	}

	r := &Report{Before: &RunOutcome{ExitCode: 1, Output: "FAIL: an independent compile (got 'before: foo.go:42:1: undefined: bar')"}, After: &RunOutcome{}}
	classify(r)
	assert.Equal(t, VerdictProven, r.Verdict)
}

// The line-start anchor must not cost a real diagnostic its path: a source
// directory with a space or an apostrophe in its name is still a compiler
// error, and a baseline that printed one did not compile (#4163 review B1).
func TestCompileMarkersKeepPathsWithSpacesAndApostrophes(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		output string
		kind   string
	}{
		"c path with a space":           {"/src/My Project/a.c:3:10: error: unknown type name 'foo'", "C/C++/Objective-C compile error"},
		"c path with an apostrophe":     {"/src/Bob's App/a.c:3:10: error: unknown type name 'foo'", "C/C++/Objective-C compile error"},
		"relative go path with a space": {"./My Pkg/calc_test.go:6:9: undefined: Mul", "Go compile error"},
		"go path with an apostrophe":    {"/home/me/Bob's Code/calc_test.go:6:9: undefined: Mul", "Go compile error"},
		"unrooted apostrophe token":     {"Bob's/calc_test.go:6:9: undefined: Mul", "Go compile error"},
		"go -json with a space":         {`{"Action":"build-output","Output":"/src/My Project/x_test.go:6:9: undefined: Mul\n"}`, "Go compile error"},
		"swift path with a space":       {"/Users/me/My App/Lock.swift:7:12: error: cannot find 'lock' in scope", "Swift compile error"},
		"windows path with a space":     {`C:\src\My Project\a.cpp:3:10: error: boom`, "C/C++/Objective-C compile error"},
		"unrooted c path with a space":  {"My Project/a.c:3:10: error: unknown type name 'foo'", "C/C++/Objective-C compile error"},
		"unrooted go path with spaces":  {"My Big Pkg/calc_test.go:6:9: undefined: Mul", "Go compile error"},
		"unrooted swift, (copy) dir":    {"My App (copy)/Lock.swift:7:12: error: boom", "Swift compile error"},
		"unrooted space and apostrophe": {"Bob's Project/a.c:3:10: error: boom", "C/C++/Objective-C compile error"},
		"rooted prose stops at a colon": {"/tmp/self-test.sh: line 4: got 'foo.go:42:1: undefined: bar'", ""},
		"prose quoting with a dash":     {"not ok 1 - parses 'A.swift:7:12: error: boom'", ""},
	} {
		m := findCompileMarker(tc.output)
		if tc.kind == "" {
			assert.Nil(t, m, name)
			continue
		}
		if assert.NotNil(t, m, name) {
			assert.Equal(t, tc.kind, m.Kind, name)
		}
	}

	for _, before := range []string{
		"/src/My Project/a.c:3:10: error: unknown type name 'foo'",
		"/src/Bob's App/a.c:3:10: error: unknown type name 'foo'",
		"My Project/a.c:3:10: error: unknown type name 'foo'",
	} {
		r := &Report{Before: &RunOutcome{ExitCode: 1, Output: before}, After: &RunOutcome{}}
		classify(r)
		assert.Equal(t, VerdictBaselineDoesNotCompile, r.Verdict, before)
	}
}
