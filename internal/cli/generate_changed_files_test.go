// The closing summary names the files the run changed, not only how many:
// a Ranger agent read "5 changed (2 new, 3 updated)" and had to grep hashes
// to learn whether its package's contract_gen.go and mock_gen.go were among
// them.
package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/checksums"
)

func TestGenerateOutcome_NamesEveryChangedFile(t *testing.T) {
	sum := checksums.WriteSummary{
		Touched: 64,
		Created: []string{".forge/scaffolded/x.json", "internal/assigner/mock_gen.go"},
		Updated: []string{"AGENTS.md", "internal/assigner/contract_gen.go"},
		Deleted: []string{"internal/old/old_gen.go"},
	}
	var b bytes.Buffer
	printGenerateOutcome(&b, sum, nil, nil, pipelineFlags{}, 10, 10, runCaveats{})
	got := b.String()
	if !strings.Contains(got, "64 file(s) written, 5 changed (2 new, 2 updated, 1 removed).") {
		t.Fatalf("the counts line changed:\n%s", got)
	}
	for _, want := range []string{
		"   new      internal/assigner/mock_gen.go\n",
		"   updated  AGENTS.md\n",
		"   updated  internal/assigner/contract_gen.go\n",
		"   removed  internal/old/old_gen.go\n",
		"   + 1 forge state file(s) under .forge/\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("summary does not name %q:\n%s", strings.TrimSpace(want), got)
		}
	}
	if strings.Contains(got, ".forge/scaffolded/x.json") {
		t.Errorf(".forge/ state is counted, not named, without --verbose:\n%s", got)
	}
	// `project new` reads the count off the closing line; the list under it
	// must not change what it reads.
	if s := generateSummary(got); s != "64 files written" {
		t.Errorf("generateSummary = %q, want %q", s, "64 files written")
	}
}

func TestPrintChangedFiles_CapsTheListUnlessVerbose(t *testing.T) {
	var created []string
	for i := range changedFilesShown + 5 {
		created = append(created, fmt.Sprintf("internal/p%02d/x_gen.go", i))
	}
	sum := checksums.WriteSummary{Created: created, Updated: []string{".forge/hashes.json"}}

	var b bytes.Buffer
	printChangedFiles(&b, sum, false)
	got := b.String()
	if n := strings.Count(got, "   new      "); n != changedFilesShown {
		t.Errorf("named %d paths, want the cap of %d:\n%s", n, changedFilesShown, got)
	}
	if !strings.Contains(got, "… and 5 more changed file(s) (--verbose lists every one)") {
		t.Errorf("the paths past the cap are not counted:\n%s", got)
	}

	b.Reset()
	printChangedFiles(&b, sum, true)
	got = b.String()
	if n := strings.Count(got, "   new      "); n != len(created) {
		t.Errorf("--verbose named %d new paths, want all %d:\n%s", n, len(created), got)
	}
	if !strings.Contains(got, "   updated  .forge/hashes.json\n") || strings.Contains(got, "more changed file(s)") {
		t.Errorf("--verbose names every path, .forge/ state included, and hides none:\n%s", got)
	}
}

func TestGenerateOutcome_UpToDateNamesNoFiles(t *testing.T) {
	var b bytes.Buffer
	printGenerateOutcome(&b, checksums.WriteSummary{Touched: 60}, nil, nil, pipelineFlags{}, 10, 10, runCaveats{})
	if got := b.String(); got != "✅ Code generation complete — 60 file(s) up to date, 0 changed.\n" {
		t.Errorf("an up-to-date run prints one line, got:\n%s", got)
	}
}

// TestGenerateOutcome_GitignoredFilesAreNotChanges pins the closing summary
// of a run that wrote gitignored files on purpose — the local secret store
// and a frontend's runtime config, rewritten by every run in a fresh
// worktree. git shows neither, so neither is listed as a change: they are
// counted on one line, and --verbose names them. A tracked file the ignore
// rules match is still a change (git shows it), and so is .forge/ state.
func TestGenerateOutcome_GitignoredFilesAreNotChanges(t *testing.T) {
	root := t.TempDir()
	initGitRepo(t, root, map[string]string{
		".gitignore":                            "secrets/*.yaml\n/frontends/web/public/config.js\n",
		"internal/handlers/api/handlers_gen.go": "package api\n",
	})
	tracked := filepath.Join(root, "secrets", "tracked.yaml")
	if err := os.MkdirAll(filepath.Dir(tracked), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tracked, []byte("a: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "add", "-f", "secrets/tracked.yaml")
	runGit(t, root, "-c", "user.email=forge-test@example.com", "-c", "user.name=forge test", "commit", "--quiet", "-m", "tracked")

	sum := checksums.WriteSummary{
		Touched: 40,
		Created: []string{"frontends/web/public/config.js", "internal/handlers/api/rpc_ping.go", "secrets/dev.yaml"},
		Updated: []string{".forge/hashes.json", "internal/handlers/api/handlers_gen.go", "secrets/tracked.yaml"},
	}
	shown, ignored, outside := withoutGitIgnored(root, sum, []string{"secrets/dev.yaml", "internal/handlers/api/handlers_gen.go"})
	if want := []string{"internal/handlers/api/handlers_gen.go"}; !slices.Equal(outside, want) {
		t.Errorf("outside = %v, want %v: an ignored file is not one of the changes", outside, want)
	}

	var b bytes.Buffer
	printGenerateOutcome(&b, shown, ignored, nil, pipelineFlags{}, 10, 10, runCaveats{})
	got := b.String()
	for _, want := range []string{
		"40 file(s) written, 4 changed (1 new, 3 updated).",
		"   new      internal/handlers/api/rpc_ping.go\n",
		"   updated  internal/handlers/api/handlers_gen.go\n",
		"   updated  secrets/tracked.yaml\n",
		"   + 1 forge state file(s) under .forge/\n",
		"   + 2 gitignored file(s), local to this checkout and in no diff (--verbose names them)\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("summary is missing %q:\n%s", strings.TrimSpace(want), got)
		}
	}
	for _, path := range []string{"secrets/dev.yaml", "public/config.js"} {
		if strings.Contains(got, path) {
			t.Errorf("summary names gitignored %s as a change:\n%s", path, got)
		}
	}

	b.Reset()
	printGenerateOutcome(&b, shown, ignored, nil, pipelineFlags{Verbose: true}, 10, 10, runCaveats{})
	for _, want := range []string{
		"   new      frontends/web/public/config.js (gitignored)\n",
		"   new      secrets/dev.yaml (gitignored)\n",
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("--verbose does not name %q:\n%s", strings.TrimSpace(want), b.String())
		}
	}

	// A run whose only changes are ignored files is up to date.
	onlyIgnored := checksums.WriteSummary{Touched: 40, Created: []string{"secrets/dev.yaml"}}
	shown, ignored, _ = withoutGitIgnored(root, onlyIgnored, nil)
	b.Reset()
	printGenerateOutcome(&b, shown, ignored, nil, pipelineFlags{}, 10, 10, runCaveats{})
	if want := "✅ Code generation complete — 40 file(s) up to date, 0 changed.\n" +
		"   + 1 gitignored file(s), local to this checkout and in no diff (--verbose names them)\n"; b.String() != want {
		t.Errorf("a run that changed only ignored files:\n got %q\nwant %q", b.String(), want)
	}

	// A file outside the repository (k8s.kcl_dir) is a change, and does not
	// keep git from answering for the rest.
	shown, ignored, _ = withoutGitIgnored(root, checksums.WriteSummary{Created: []string{"../infra/config_gen.k", "secrets/dev.yaml"}}, nil)
	if len(ignored) != 1 || !slices.Equal(shown.Created, []string{"../infra/config_gen.k"}) {
		t.Errorf("with a file outside the repository: ignored %v, shown %v", ignored, shown.Created)
	}

	// Outside a git repository nothing is ignored, and nothing is hidden.
	shown, ignored, _ = withoutGitIgnored(t.TempDir(), sum, nil)
	if len(ignored) != 0 || shown.Changed() != sum.Changed() {
		t.Errorf("outside git: ignored %v, shown %d of %d changes", ignored, shown.Changed(), sum.Changed())
	}
}
