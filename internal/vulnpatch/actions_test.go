package vulnpatch

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/reliant-labs/forge/internal/vulnscan"
)

// fakeActions answers from a map of "owner/repo@tag" to commit.
type fakeActions struct {
	mu      sync.Mutex
	commits map[string]string
	fail    map[string]bool
	calls   []string
}

func (f *fakeActions) CommitOf(_ context.Context, repo, tag string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, repo+"@"+tag)
	if f.fail[repo] {
		return "", errors.New("git ls-remote: exit status 128")
	}
	if sha, ok := f.commits[repo+"@"+tag]; ok {
		return sha, nil
	}
	return "", fmt.Errorf("%w: refs/tags/%s", ErrTagNotFound, tag)
}

func sha(c string) string { return strings.Repeat(c, 40) }

func tjActions() *fakeActions {
	return &fakeActions{commits: map[string]string{
		"tj-actions/changed-files@v35.3.1": sha("a"),
		"tj-actions/changed-files@v46.0.1": sha("b"),
		"tj-actions/changed-files@v35.9.3": sha("c"),
	}}
}

func actionFinding(id, name, version string, fixed ...string) vulnscan.Finding {
	return vulnscan.Finding{
		ID: id, Severity: vulnscan.SeverityHigh, FixState: vulnscan.FixStateFixed, FixedIn: fixed,
		Package:   vulnscan.Package{Name: name, Version: version, Type: "github-action", PURL: "pkg:github/" + name + "@" + version},
		Locations: []string{"/.github/workflows/ci.yml"},
	}
}

const ciWorkflow = `# CI
name:   ci
on: [push, pull_request]   # trailing   spaces kept

jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Changed files
        uses: tj-actions/changed-files@v35   # keep me
        with:
          files: |
            src/**
      - uses: ./.github/actions/local
      - uses: docker://alpine:3.19
`

func TestActionTagBumpedWithinMajorKeepsEveryOtherByte(t *testing.T) {
	t.Parallel()
	root := writeTree(t, map[string]string{".github/workflows/ci.yml": ciWorkflow})
	tags := tjActions()
	doc, fr := patch(t, root, []vulnscan.Finding{
		actionFinding("GHSA-mrrh-fwg8-r2c3", "tj-actions/changed-files", "v35", "35.3.1", "46.0.1"),
	}, Options{Actions: tags}, nil, nil)
	wantCmds(t, fr)
	if doc.ExitCode != ExitOK || doc.Summary.Bumped != 1 || !doc.Changed {
		t.Fatalf("exit %d summary %+v: %+v", doc.ExitCode, doc.Summary, doc.Findings)
	}
	want := strings.Replace(ciWorkflow, "changed-files@v35   # keep me", "changed-files@v35.3.1   # keep me", 1)
	if got := readFile(t, root, ".github/workflows/ci.yml"); got != want {
		t.Errorf("workflow =\n%s\nwant\n%s", got, want)
	}
	r := doc.Findings[0]
	if r.Ecosystem != EcosystemActions || r.Target != "v35.3.1" || len(r.Manifests) != 1 || r.Manifests[0] != ".github/workflows/ci.yml" {
		t.Errorf("result = %+v", r)
	}
	b := doc.Bumps[0]
	if b.Ecosystem != EcosystemActions || b.Package != "tj-actions/changed-files" || b.From != "v35" || b.To != "v35.3.1" || len(b.Commands) != 0 || len(b.Edits) != 1 {
		t.Errorf("bump = %+v", b)
	}
	if len(doc.Notes) != 1 || !strings.Contains(doc.Notes[0], "floating tag") {
		t.Errorf("notes = %q", doc.Notes)
	}
}

func TestActionExactTagFixedInSameMajor(t *testing.T) {
	t.Parallel()
	root := writeTree(t, map[string]string{".github/workflows/ci.yml": "steps:\n  - uses: tj-actions/changed-files@v35.1.0\n"})
	doc, _ := patch(t, root, []vulnscan.Finding{
		actionFinding("GHSA-x", "tj-actions/changed-files", "v35.1.0", "35.3.1"),
	}, Options{Actions: tjActions()}, nil, nil)
	if doc.Summary.Bumped != 1 || len(doc.Notes) != 0 {
		t.Fatalf("summary %+v notes %q: %+v", doc.Summary, doc.Notes, doc.Findings)
	}
	if got := readFile(t, root, ".github/workflows/ci.yml"); got != "steps:\n  - uses: tj-actions/changed-files@v35.3.1\n" {
		t.Errorf("workflow = %q", got)
	}
}

func TestActionMajorOnlyFixIsSkippedUnlessAllowed(t *testing.T) {
	t.Parallel()
	f := actionFinding("GHSA-mrrh-fwg8-r2c3", "tj-actions/changed-files", "v35", "46.0.1")
	root := writeTree(t, map[string]string{".github/workflows/ci.yml": ciWorkflow})
	tags := tjActions()
	doc, _ := patch(t, root, []vulnscan.Finding{f}, Options{Actions: tags}, nil, nil)
	if doc.ExitCode != ExitNothingToDo || doc.Changed || doc.Summary.Skipped != 1 {
		t.Fatalf("exit %d changed %v summary %+v", doc.ExitCode, doc.Changed, doc.Summary)
	}
	if r := doc.Findings[0]; !strings.Contains(r.Reason, "needs a major bump") || r.Ecosystem != EcosystemActions {
		t.Errorf("result = %+v", r)
	}
	if got := readFile(t, root, ".github/workflows/ci.yml"); got != ciWorkflow {
		t.Errorf("workflow changed:\n%s", got)
	}
	if len(tags.calls) != 0 {
		t.Errorf("the repository was read for a skipped finding: %v", tags.calls)
	}

	root = writeTree(t, map[string]string{".github/workflows/ci.yml": ciWorkflow})
	doc, _ = patch(t, root, []vulnscan.Finding{f}, Options{Actions: tjActions(), AllowMajor: true}, nil, nil)
	if doc.Summary.Bumped != 1 || doc.Findings[0].Target != "v46.0.1" {
		t.Fatalf("summary %+v: %+v", doc.Summary, doc.Findings)
	}
	if got := readFile(t, root, ".github/workflows/ci.yml"); !strings.Contains(got, "changed-files@v46.0.1   # keep me") {
		t.Errorf("workflow = %s", got)
	}
}

func TestActionNamedMajorFixIsRefused(t *testing.T) {
	t.Parallel()
	root := writeTree(t, map[string]string{".github/workflows/ci.yml": ciWorkflow})
	doc, _ := patch(t, root, []vulnscan.Finding{
		actionFinding("GHSA-mrrh-fwg8-r2c3", "tj-actions/changed-files", "v35", "46.0.1"),
	}, Options{Actions: tjActions(), Explicit: true}, nil, nil)
	if doc.ExitCode != ExitRefused || doc.Changed {
		t.Fatalf("exit %d changed %v refusals %q", doc.ExitCode, doc.Changed, doc.Refusals)
	}
}

func TestActionShaWithVersionCommentIsMovedToTheFixedCommit(t *testing.T) {
	t.Parallel()
	old := sha("1")
	body := "jobs:\n  a:\n    steps:\n      - uses: tj-actions/changed-files@" + old + " # v35.1.0\n      - uses: actions/checkout@" + sha("9") + " # v4.1.0\n"
	root := writeTree(t, map[string]string{".github/workflows/ci.yml": body})
	doc, _ := patch(t, root, []vulnscan.Finding{
		actionFinding("GHSA-x", "tj-actions/changed-files", old, "35.3.1", "46.0.1"),
	}, Options{Actions: tjActions()}, nil, nil)
	if doc.ExitCode != ExitOK || doc.Summary.Bumped != 1 {
		t.Fatalf("exit %d: %+v", doc.ExitCode, doc.Findings)
	}
	want := "jobs:\n  a:\n    steps:\n      - uses: tj-actions/changed-files@" + sha("a") + " # v35.3.1\n      - uses: actions/checkout@" + sha("9") + " # v4.1.0\n"
	if got := readFile(t, root, ".github/workflows/ci.yml"); got != want {
		t.Errorf("workflow =\n%s\nwant\n%s", got, want)
	}
	if r := doc.Findings[0]; r.Target != "v35.3.1" || r.Installed != old {
		t.Errorf("result = %+v", r)
	}
	if e := doc.Bumps[0].Edits; len(e) != 1 || !strings.Contains(e[0], sha("a")+" # v35.3.1") {
		t.Errorf("edits = %q", e)
	}
}

func TestActionShaWithoutAVersionCommentIsSkipped(t *testing.T) {
	t.Parallel()
	old := sha("1")
	body := "steps:\n  - uses: tj-actions/changed-files@" + old + "\n"
	root := writeTree(t, map[string]string{".github/workflows/ci.yml": body})
	doc, _ := patch(t, root, []vulnscan.Finding{
		actionFinding("GHSA-x", "tj-actions/changed-files", old, "35.3.1"),
	}, Options{Actions: tjActions()}, nil, nil)
	if doc.Summary.Skipped != 1 || !strings.Contains(doc.Findings[0].Reason, "which release it is is not known") {
		t.Fatalf("summary %+v: %+v", doc.Summary, doc.Findings)
	}
	if got := readFile(t, root, ".github/workflows/ci.yml"); got != body {
		t.Errorf("workflow changed: %s", got)
	}
}

func TestActionBumpedInEveryWorkflowAndCompositeAction(t *testing.T) {
	t.Parallel()
	root := writeTree(t, map[string]string{
		".github/workflows/ci.yml":              "steps:\n  - uses: tj-actions/changed-files@v35\n",
		".github/workflows/release.yaml":        "steps:\n  - uses: tj-actions/changed-files@v35\n  - uses: tj-actions/changed-files@v35\n",
		".github/workflows/other.yml":           "steps:\n  - uses: tj-actions/changed-files@v36\n",
		".github/actions/setup/action.yml":      "runs:\n  using: composite\n  steps:\n    - uses: tj-actions/changed-files@v35\n",
		"tools/ci/.github/workflows/nested.yml": "steps:\n  - uses: tj-actions/changed-files@v35\n",
	})
	doc, _ := patch(t, root, []vulnscan.Finding{
		actionFinding("GHSA-x", "tj-actions/changed-files", "v35", "35.3.1"),
	}, Options{Actions: tjActions()}, nil, nil)
	if doc.ExitCode != ExitOK || doc.Summary.Bumped != 1 || len(doc.Bumps) != 4 {
		t.Fatalf("exit %d summary %+v bumps %d: %+v", doc.ExitCode, doc.Summary, len(doc.Bumps), doc.Findings)
	}
	for rel, want := range map[string]string{
		".github/workflows/ci.yml":              "steps:\n  - uses: tj-actions/changed-files@v35.3.1\n",
		".github/workflows/release.yaml":        "steps:\n  - uses: tj-actions/changed-files@v35.3.1\n  - uses: tj-actions/changed-files@v35.3.1\n",
		".github/workflows/other.yml":           "steps:\n  - uses: tj-actions/changed-files@v36\n",
		".github/actions/setup/action.yml":      "runs:\n  using: composite\n  steps:\n    - uses: tj-actions/changed-files@v35.3.1\n",
		"tools/ci/.github/workflows/nested.yml": "steps:\n  - uses: tj-actions/changed-files@v35.3.1\n",
	} {
		if got := readFile(t, root, rel); got != want {
			t.Errorf("%s = %q, want %q", rel, got, want)
		}
	}
	if len(doc.Findings[0].Manifests) != 4 {
		t.Errorf("manifests = %v", doc.Findings[0].Manifests)
	}
}

func TestActionSubpathAndReusableWorkflowMatchTheirRepository(t *testing.T) {
	t.Parallel()
	body := "jobs:\n  a:\n    uses: octo/tools/.github/workflows/build.yml@v1\n  b:\n    steps:\n      - uses: Octo/Tools/sub/dir@v1 # pinned\n"
	root := writeTree(t, map[string]string{".github/workflows/ci.yml": body})
	tags := &fakeActions{commits: map[string]string{"octo/tools@v1.4.2": sha("d")}}
	doc, _ := patch(t, root, []vulnscan.Finding{
		actionFinding("GHSA-y", "octo/tools", "v1", "1.4.2"),
	}, Options{Actions: tags}, nil, nil)
	if doc.ExitCode != ExitOK || doc.Summary.Bumped != 1 {
		t.Fatalf("exit %d: %+v", doc.ExitCode, doc.Findings)
	}
	want := "jobs:\n  a:\n    uses: octo/tools/.github/workflows/build.yml@v1.4.2\n  b:\n    steps:\n      - uses: Octo/Tools/sub/dir@v1.4.2 # pinned\n"
	if got := readFile(t, root, ".github/workflows/ci.yml"); got != want {
		t.Errorf("workflow =\n%s\nwant\n%s", got, want)
	}
	if len(tags.calls) != 1 {
		t.Errorf("tag read once per repository and release, got %v", tags.calls)
	}
}

func TestActionMultipleFlowUsesOnOneLine(t *testing.T) {
	t.Parallel()
	body := "steps: [{uses: octo/tools@v1}, {uses: octo/tools@v1}]\n"
	root := writeTree(t, map[string]string{".github/workflows/ci.yml": body})
	tags := &fakeActions{commits: map[string]string{"octo/tools@v1.4.2": sha("d")}}
	doc, _ := patch(t, root, []vulnscan.Finding{
		actionFinding("GHSA-y", "octo/tools", "v1", "1.4.2"),
	}, Options{Actions: tags}, nil, nil)
	if doc.ExitCode != ExitOK || doc.Summary.Bumped != 1 {
		t.Fatalf("exit %d: %+v", doc.ExitCode, doc.Findings)
	}
	want := "steps: [{uses: octo/tools@v1.4.2}, {uses: octo/tools@v1.4.2}]\n"
	if got := readFile(t, root, ".github/workflows/ci.yml"); got != want {
		t.Errorf("workflow = %q, want %q", got, want)
	}
}

func TestActionLocalAndDockerUsesAreNeverTouched(t *testing.T) {
	t.Parallel()
	body := "steps:\n  - uses: ./tj-actions/changed-files@v35\n  - uses: docker://tj-actions/changed-files@v35\n  - run: echo uses tj-actions/changed-files@v35\n"
	root := writeTree(t, map[string]string{".github/workflows/ci.yml": body})
	doc, _ := patch(t, root, []vulnscan.Finding{
		actionFinding("GHSA-x", "tj-actions/changed-files", "v35", "35.3.1"),
	}, Options{Actions: tjActions()}, nil, nil)
	if doc.Summary.Skipped != 1 || doc.Changed || !strings.Contains(doc.Findings[0].Reason, "no workflow or action file") {
		t.Fatalf("summary %+v: %+v", doc.Summary, doc.Findings)
	}
	if got := readFile(t, root, ".github/workflows/ci.yml"); got != body {
		t.Errorf("workflow changed: %s", got)
	}
}

func TestActionMissingTagFailsTheBumpAndLeavesTheFile(t *testing.T) {
	t.Parallel()
	body := "steps:\n  - uses: tj-actions/changed-files@v35\n"
	root := writeTree(t, map[string]string{".github/workflows/ci.yml": body})
	doc, _ := patch(t, root, []vulnscan.Finding{
		actionFinding("GHSA-x", "tj-actions/changed-files", "v35", "35.7.0"),
	}, Options{Actions: tjActions()}, nil, nil)
	if doc.ExitCode != ExitVerify || doc.Summary.Failed != 1 || !strings.Contains(doc.Findings[0].Reason, "has no tag v35.7.0 or 35.7.0") {
		t.Fatalf("exit %d summary %+v: %+v", doc.ExitCode, doc.Summary, doc.Findings)
	}
	if got := readFile(t, root, ".github/workflows/ci.yml"); got != body {
		t.Errorf("workflow changed: %s", got)
	}
}

func TestActionRepositoryReadFailureFailsTheBump(t *testing.T) {
	t.Parallel()
	root := writeTree(t, map[string]string{".github/workflows/ci.yml": "steps:\n  - uses: tj-actions/changed-files@v35\n"})
	tags := tjActions()
	tags.fail = map[string]bool{"tj-actions/changed-files": true}
	doc, _ := patch(t, root, []vulnscan.Finding{
		actionFinding("GHSA-x", "tj-actions/changed-files", "v35", "35.3.1"),
	}, Options{Actions: tags}, nil, nil)
	if doc.Summary.Failed != 1 || !strings.Contains(doc.Findings[0].Reason, "ls-remote") {
		t.Fatalf("summary %+v: %+v", doc.Summary, doc.Findings)
	}
}

func TestActionTagWithoutVPrefixIsKept(t *testing.T) {
	t.Parallel()
	root := writeTree(t, map[string]string{".github/workflows/ci.yml": "steps:\n  - uses: octo/tools@1.2.0\n"})
	tags := &fakeActions{commits: map[string]string{"octo/tools@1.2.5": sha("e")}}
	doc, _ := patch(t, root, []vulnscan.Finding{
		actionFinding("GHSA-y", "octo/tools", "1.2.0", "1.2.5"),
	}, Options{Actions: tags}, nil, nil)
	if doc.Summary.Bumped != 1 {
		t.Fatalf("%+v", doc.Findings)
	}
	if got := readFile(t, root, ".github/workflows/ci.yml"); got != "steps:\n  - uses: octo/tools@1.2.5\n" {
		t.Errorf("workflow = %q", got)
	}
}

func TestActionVerifyRescansTheTreeOfTheChangedWorkflow(t *testing.T) {
	t.Parallel()
	root := writeTree(t, map[string]string{".github/workflows/ci.yml": ciWorkflow})
	f := actionFinding("GHSA-mrrh-fwg8-r2c3", "tj-actions/changed-files", "v35", "35.3.1")
	var scanned []string
	clean := func(_ context.Context, dir string) ([]vulnscan.Finding, error) {
		scanned = append(scanned, relTo(root, dir))
		return nil, nil
	}
	doc, _ := patch(t, root, []vulnscan.Finding{f}, Options{Actions: tjActions()}, nil, &VerifyOptions{Rescan: clean})
	if doc.Summary.Fixed != 1 || doc.ExitCode != ExitOK || len(scanned) != 1 || scanned[0] != "." {
		t.Fatalf("summary %+v scanned %v: %+v", doc.Summary, scanned, doc.Findings)
	}

	root = writeTree(t, map[string]string{".github/workflows/ci.yml": ciWorkflow})
	still := func(_ context.Context, _ string) ([]vulnscan.Finding, error) {
		g := f
		g.Package.Version = "v35.3.1"
		g.Package.PURL = "pkg:github/tj-actions/changed-files@v35.3.1"
		return []vulnscan.Finding{g}, nil
	}
	doc, _ = patch(t, root, []vulnscan.Finding{f}, Options{Actions: tjActions()}, nil, &VerifyOptions{Rescan: still})
	if doc.Summary.StillPresent != 1 || doc.ExitCode != ExitVerify {
		t.Fatalf("summary %+v: %+v", doc.Summary, doc.Findings)
	}
}

func TestActionsEcosystemFilter(t *testing.T) {
	t.Parallel()
	root := writeTree(t, map[string]string{".github/workflows/ci.yml": ciWorkflow})
	f := actionFinding("GHSA-x", "tj-actions/changed-files", "v35", "35.3.1")
	doc, _ := patch(t, root, []vulnscan.Finding{f}, Options{Ecosystems: []Ecosystem{EcosystemGo}, Actions: tjActions()}, nil, nil)
	if len(doc.Findings) != 0 || doc.Changed {
		t.Fatalf("--ecosystem go left a github-action finding in the plan: %+v", doc.Findings)
	}
	doc, _ = patch(t, root, []vulnscan.Finding{f}, Options{Ecosystems: []Ecosystem{EcosystemActions}, Actions: tjActions()}, nil, nil)
	if doc.Summary.Bumped != 1 {
		t.Fatalf("%+v", doc.Findings)
	}
}

func TestActionsDoNotShadowOtherManifests(t *testing.T) {
	t.Parallel()
	root := writeTree(t, map[string]string{
		".github/workflows/ci.yml": "steps:\n  - uses: tj-actions/changed-files@v35\n",
		".github/go.mod":           "module example.com/hidden\n",
		"go.mod":                   goModApp,
	})
	idx, _, err := scan(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.goMods) != 1 || len(idx.actions) != 1 {
		t.Fatalf("go.mods %d actions %d", len(idx.goMods), len(idx.actions))
	}
}

func TestLiveActionsReadsTheTagWithGitLsRemote(t *testing.T) {
	t.Parallel()
	var got []string
	run := func(_ context.Context, c vulnscan.Command) error {
		got = append([]string{c.Path}, c.Args...)
		_, _ = fmt.Fprintf(c.Stdout, "%s\trefs/tags/v35.3.1\n%s\trefs/tags/v35.3.1^{}\n", sha("f"), sha("a"))
		return nil
	}
	commit, err := LiveActions(run).CommitOf(context.Background(), "tj-actions/changed-files", "v35.3.1")
	if err != nil || commit != sha("a") {
		t.Fatalf("commit %q err %v (an annotated tag is read through to its commit)", commit, err)
	}
	if want := "git ls-remote https://github.com/tj-actions/changed-files refs/tags/v35.3.1 refs/tags/v35.3.1^{}"; strings.Join(got, " ") != want {
		t.Errorf("argv = %q, want %q", strings.Join(got, " "), want)
	}

	empty := func(context.Context, vulnscan.Command) error { return nil }
	if _, err := LiveActions(empty).CommitOf(context.Background(), "a/b", "v9"); !errors.Is(err, ErrTagNotFound) {
		t.Errorf("a repository without the tag: err = %v", err)
	}
	if _, err := LiveActions(run).CommitOf(context.Background(), "a/b", "--upload-pack=evil"); !errors.Is(err, ErrTagNotFound) {
		t.Errorf("an option-shaped tag must never reach git: err = %v", err)
	}
	failing := func(_ context.Context, c vulnscan.Command) error {
		_, _ = fmt.Fprint(c.Stderr, "fatal: repository not found")
		return errors.New("exit status 128")
	}
	if _, err := LiveActions(failing).CommitOf(context.Background(), "a/b", "v9"); err == nil || errors.Is(err, ErrTagNotFound) || !strings.Contains(err.Error(), "repository not found") {
		t.Errorf("a git failure is not a missing tag: err = %v", err)
	}
}

func TestVersionInComment(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ in, want string }{
		{" # v35.1.0", "v35.1.0"},
		{"  #v4", "v4"},
		{" # tag=v2.3.4", "v2.3.4"},
		{" # 1.2.3 (pinned)", "1.2.3"},
		{" # pinned for security", ""},
		{" # since 2024", ""},
		{"", ""},
	} {
		if got, _, _, ok := versionInComment(tc.in); got != tc.want || ok != (tc.want != "") {
			t.Errorf("versionInComment(%q) = %q, %v", tc.in, got, ok)
		}
	}
}

func TestActionVerifyRecognisesTheNewShaAsTheBumpedCopy(t *testing.T) {
	t.Parallel()
	old := sha("1")
	root := writeTree(t, map[string]string{".github/workflows/ci.yml": "steps:\n  - uses: tj-actions/changed-files@" + old + " # v35.1.0\n"})
	f := actionFinding("GHSA-x", "tj-actions/changed-files", old, "35.3.1")
	still := func(_ context.Context, _ string) ([]vulnscan.Finding, error) {
		g := f
		g.Package.Version = sha("a")
		g.Package.PURL = "pkg:github/tj-actions/changed-files@" + sha("a")
		return []vulnscan.Finding{g}, nil
	}
	doc, _ := patch(t, root, []vulnscan.Finding{f}, Options{Actions: tjActions()}, nil, &VerifyOptions{Rescan: still})
	if doc.Summary.StillPresent != 1 || doc.ExitCode != ExitVerify {
		t.Fatalf("summary %+v: %+v", doc.Summary, doc.Findings)
	}
}

func TestActionQuotedAndNonAsciiLinesAreRewrittenInPlace(t *testing.T) {
	t.Parallel()
	body := "name: \"café ✓\"\nsteps:\n  - {name: \"é\", uses: \"tj-actions/changed-files@v35\"}\n  - uses: 'tj-actions/changed-files@v35'  # q\r\n"
	root := writeTree(t, map[string]string{".github/workflows/ci.yml": body})
	doc, _ := patch(t, root, []vulnscan.Finding{
		actionFinding("GHSA-x", "tj-actions/changed-files", "v35", "35.3.1"),
	}, Options{Actions: tjActions()}, nil, nil)
	if doc.Summary.Bumped != 1 {
		t.Fatalf("%+v %q", doc.Findings, doc.Notes)
	}
	if got, want := readFile(t, root, ".github/workflows/ci.yml"), strings.ReplaceAll(body, "@v35", "@v35.3.1"); got != want {
		t.Errorf("workflow = %q, want %q", got, want)
	}
}

func TestActionResultTargetFollowsTheTagTheRepositoryHas(t *testing.T) {
	t.Parallel()
	root := writeTree(t, map[string]string{".github/workflows/ci.yml": "steps:\n  - uses: octo/tools@1.2.0\n"})
	tags := &fakeActions{commits: map[string]string{"octo/tools@1.2.5": sha("e")}}
	doc, _ := patch(t, root, []vulnscan.Finding{actionFinding("GHSA-y", "octo/tools", "1.2.0", "v1.2.5")}, Options{Actions: tags}, nil, nil)
	if doc.Summary.Bumped != 1 || doc.Findings[0].Target != "1.2.5" || doc.Bumps[0].To != "1.2.5" {
		t.Fatalf("%+v %+v", doc.Findings, doc.Bumps)
	}
}
