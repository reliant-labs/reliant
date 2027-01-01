package codemod

import (
	"regexp"
	"strings"

	"github.com/reliant-labs/forge/internal/templates"
)

// templatefix_testcache.go — let `task test` replay Go's cached results, in a
// Taskfile whose test lanes forge's tests-capture shape wrote.

func init() {
	registerTemplateFix(templateFix{
		name:    "taskfile-cacheable-test-lanes",
		version: "v1.35.0",
		short:   "Drop -count=1 from task test, so unchanged packages replay Go's cached results",
		long: `Let the scaffolded unit lane (task test) replay Go's test cache.

It ran 'go test -count=1', so every run re-ran every package, changed or not. A replay is sound once a test's result depends only on what Go's test
cache keys it on (its binary, its flags, and the files and env vars the test
process reads): since v1.35.0 testkit.Inputs and testkit.DeclareInputs open the
files a test's child processes read, testkit.Uncached opts a test out (it reads
FORGE_TEST_NONCE, which forge test capture sets afresh per run), forge lint
--slow-tests reports a test that execs a child with none of them
(forge-test-cache-unsound), and forge.yaml's ci.test.uncached runs the packages
not yet clean with -count=1.

This removes -count=1 from the 'go test' of the 'forge test capture' line
recording lane unit, and adds the template's explanation under its coverage
comment. test:integration and test:e2e keep -count=1: their tests talk to
services and a running stack over the network, which the cache cannot see. A
unit lane already without -count=1 is left alone.`,
		candidates: globCandidates("Taskfile.yml"),
		ready:      templateContains(templates.ProjectTemplates(), "Taskfile.yml.tmpl", "testkit.DeclareInputs"),
		tier2:      true,
		rewrite:    rewriteTaskfileCacheableTestLanes,
	})
}

// taskfileCachedLane matches a capture line recording the unit lane (not a
// project's own unit-* lane).
var taskfileCachedLane = regexp.MustCompile(`test capture .*--lane unit[ {'"]`)

// taskfileCacheAnchor is the last line of the unit lane's coverage comment,
// which the explanation follows.
const taskfileCacheAnchor = "      # results are recorded on every run; test:integration does the same.\n"

// taskfileCacheComment is the template's explanation of the missing -count=1.
const taskfileCacheComment = "      #\n" +
	"      # No -count=1: Go replays a package's cached pass only while its test\n" +
	"      # binary, its flags and every file and env var its tests read are\n" +
	"      # unchanged, so a replay is a real pass. A test whose child process\n" +
	"      # reads module files declares them (testkit.Inputs,\n" +
	"      # testkit.DeclareInputs), one that depends on outside state calls\n" +
	"      # testkit.Uncached, and `forge lint --slow-tests` names a test that\n" +
	"      # execs a child with neither (forge-test-cache-unsound). Until a package\n" +
	"      # is clean, list it in forge.yaml's ci.test.uncached. test:integration\n" +
	"      # keeps -count=1: its tests talk to services over the network, which\n" +
	"      # the cache cannot see and the lint does not check.\n"

func rewriteTaskfileCacheableTestLanes(_ string, src []byte) (out []byte, note, next string) {
	lines := strings.SplitAfter(string(src), "\n")
	changed := false
	for i, l := range lines {
		if !taskfileCachedLane.MatchString(l) {
			continue
		}
		if j := strings.Index(l, " go test "); j >= 0 && strings.Contains(l[j:], " -count=1") {
			lines[i] = l[:j] + strings.Replace(l[j:], " -count=1", "", 1)
			changed = true
		}
	}
	if !changed {
		return nil, "", ""
	}
	s := strings.Join(lines, "")
	if !strings.Contains(s, taskfileCacheComment) {
		s = strings.Replace(s, taskfileCacheAnchor, taskfileCacheAnchor+taskfileCacheComment, 1)
	}
	return []byte(s), "task test replays Go's cached results (no -count=1); see ci.test.uncached for a package that must not", ""
}
