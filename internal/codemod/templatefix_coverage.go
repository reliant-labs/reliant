package codemod

import (
	"regexp"
	"strings"

	"github.com/reliant-labs/forge/internal/templates"
)

// templatefix_coverage.go — record coverage only when the race detector is
// off, in a Taskfile whose test lanes forge's tests-capture shape wrote.

func init() {
	registerTemplateFix(templateFix{
		name:    "taskfile-coverage-off-under-race",
		version: "v1.20.0",
		short:   "Stop task test measuring coverage under -race, which made CPU-bound tests over ten times slower",
		long: `Record a test lane's coverage only when the race detector is off.

Since v1.12.0 the scaffolded test and test:integration lanes ran
'go test -race -covermode=atomic -coverprofile=…'. Under -race the coverage
counters must be atomic, and the race detector tracking every increment made
CPU-bound tests over ten times slower (one of ranger's went from 26s under
-race to past 300s with coverage too), far past the lane's -timeout. Since
v1.20.0 the coverage flags are wrapped in {{if not .GOTESTRACE}}: results are
recorded on every run, coverage on 'task test GOTESTRACE=' runs.

This wraps the coverage flags of every 'go test {{.GOTESTRACE}}' line that
records '-coverprofile="{{.RUN}}/<lane>/cover.out"', and replaces the unit
lane's old "records the results and -coverprofile in the run" comment line
with the template's explanation. A lane already wrapped is left alone.`,
		candidates: globCandidates("Taskfile.yml"),
		// The template escapes Task's braces from its own engine.
		ready:   templateContains(templates.ProjectTemplates(), "Taskfile.yml.tmpl", "{{if not .GOTESTRACE}}`}}-covermode=atomic"),
		tier2:   true,
		rewrite: rewriteTaskfileCoverageOffUnderRace,
	})
}

// taskfileCoverageGuard is the condition the lanes' coverage flags sit in.
const taskfileCoverageGuard = "{{if not .GOTESTRACE}}-covermode=atomic"

// taskfileRaceCoverage matches a race-capable lane's coverage flags that are
// not yet wrapped: the lane's go test runs {{.GOTESTRACE}} and records
// -coverprofile into the run's lane directory.
var taskfileRaceCoverage = regexp.MustCompile(`-covermode=atomic -coverprofile="\{\{\.RUN\}\}/[^"/]+/cover\.out" `)

// taskfileCoverageOldComment is the unit lane's comment line before v1.20.0,
// in the service Taskfile's spelling and the CLI and library one's.
var taskfileCoverageOldComment = regexp.MustCompile(`(?m)^      # and records the results and -coverprofile in the run( \(see test:report\))?\.\n`)

// taskfileCoverageComment is what replaces it (the template's lines; the
// parenthesis is carried over from the line it replaces).
func taskfileCoverageComment(seeReport string) string {
	return "      # and records the results and its coverage in the run" + seeReport + ".\n" +
		"      #\n" +
		"      # Coverage is recorded only when the race detector is off (`task test\n" +
		"      # GOTESTRACE=`; CI with ci.test.race false). Under -race the coverage\n" +
		"      # counters must be atomic, and the detector tracking every increment made\n" +
		"      # CPU-bound tests over ten times slower (one of ranger's went from 26s\n" +
		"      # under -race to past 300s with coverage as well), far past -timeout. The\n" +
		"      # results are recorded on every run; test:integration does the same.\n"
}

func rewriteTaskfileCoverageOffUnderRace(_ string, src []byte) (out []byte, note, next string) {
	lines := strings.SplitAfter(string(src), "\n")
	changed := false
	for i, l := range lines {
		if !strings.Contains(l, "go test {{.GOTESTRACE}}") || strings.Contains(l, taskfileCoverageGuard) {
			continue
		}
		if m := taskfileRaceCoverage.FindString(l); m != "" {
			lines[i] = strings.Replace(l, m, "{{if not .GOTESTRACE}}"+m+"{{end}}", 1)
			changed = true
		}
	}
	if !changed {
		return nil, "", ""
	}
	s := strings.Join(lines, "")
	s = taskfileCoverageOldComment.ReplaceAllStringFunc(s, func(old string) string {
		return taskfileCoverageComment(taskfileCoverageOldComment.FindStringSubmatch(old)[1])
	})
	return []byte(s), "test lanes record coverage only when the race detector is off (task test GOTESTRACE=)", ""
}
