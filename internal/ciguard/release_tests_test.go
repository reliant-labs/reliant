package ciguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// TestReleaseRequiresExactFullGreen pins check-release-tests.sh's Actions
// record: with no main-gate note to read (an origin without
// refs/notes/ci-full), the newest full ci.yml run's full test jobs decide.
func TestReleaseRequiresExactFullGreen(t *testing.T) {
	testkit.Slow(t, "execs bash")
	body, err := os.ReadFile(filepath.Join("..", "..", "scripts", "check-release-tests.sh"))
	if err != nil {
		t.Fatal(err)
	}
	// The script and the fake gh are written ONCE, before any subtest runs.
	// Written inside the parallel subtests, one subtest's exec could fork
	// while another still held its freshly written gh open for writing; the
	// child inherits that fd until its own exec, so exec'ing that gh failed
	// with ETXTBSY ("text file busy"), the script refused before gh ran, and
	// the calls file never existed (forge#1699). Each subtest differs only
	// in its environment and its calls file.
	bin := t.TempDir()
	for name, content := range map[string]string{
		"check.sh": string(body),
		"gh": `#!/usr/bin/env bash
printf '%s\n' "$*" >> "$CALLS"
if [[ "$FIXTURE_RUN" == api-error ]]; then exit 1; fi
if [[ "$2" == list ]]; then echo "$FIXTURE_RUN"; else echo "$FIXTURE_JOBS"; fi
`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	noNotes := filepath.Join(bin, "no-notes.git")
	if out, err := exec.Command("git", "init", "-q", "--bare", noNotes).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	for _, tc := range []struct {
		name, run, jobs string
		wantPass        bool
	}{
		{"green", "123|completed|success|exact", "success", true},
		{"missing", "missing", "success", false},
		// Still running (the CI gate job queued for a runner) but the three
		// full Test jobs are done and green: releasable.
		{"running-tests-green", "123|in_progress||exact", "success", true},
		{"running-tests-not-done", "123|in_progress||exact", "failure", false},
		// A red Windows or Lint job fails the run; the verdict is the three
		// full Test jobs, so that run is releasable when they are green.
		{"failed-elsewhere", "123|completed|failure|exact", "success", true},
		{"failed-tests", "123|completed|failure|exact", "failure", false},
		{"cancelled", "123|completed|cancelled|exact", "success", false},
		{"other-sha", "123|completed|success|older", "success", false},
		{"waived-tests", "123|completed|success|exact", "failure", false},
		{"api-error", "api-error", "success", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			cmd := exec.Command("bash", filepath.Join(bin, "check.sh"), "owner/repo", "exact")
			cmd.Env = append(os.Environ(), "FORGE_RELEASE_GH="+filepath.Join(bin, "gh"), "FIXTURE_RUN="+tc.run, "FIXTURE_JOBS="+tc.jobs, "CALLS="+filepath.Join(root, "calls"), "FORGE_RELEASE_GIT_URL="+noNotes)
			out, err := cmd.CombinedOutput()
			if (err == nil) != tc.wantPass {
				t.Fatalf("pass=%v want %v: %v\n%s", err == nil, tc.wantPass, err, out)
			}
			calls, err := os.ReadFile(filepath.Join(root, "calls"))
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"--commit exact", "--workflow ci.yml", `.event == "push" or .event == "workflow_dispatch"`, `startswith("reliant-queue/") | not`} {
				if !strings.Contains(string(calls), want) {
					t.Errorf("query lost %q: %s", want, calls)
				}
			}
		})
	}
}

// TestReleaseAcceptsMainGateNote pins check-release-tests.sh's main-gate
// record: with no Actions run to fall back on (gh reports none), a commit is
// releasable only when its note on refs/notes/ci-full (written by
// control-plane's main-gate workflow) is a ci-full-note/v1 verdict for that
// exact sha whose result is pass. The origin is a local bare
// repository reached through FORGE_RELEASE_GIT_URL, and the script runs from
// a directory that is not a git checkout: it must not depend on its cwd.
func TestReleaseAcceptsMainGateNote(t *testing.T) {
	testkit.Slow(t, "execs bash and git")
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq is not installed; check-release-tests.sh needs it to read the note")
	}
	script := filepath.Join("..", "..", "scripts", "check-release-tests.sh")
	if abs, err := filepath.Abs(script); err == nil {
		script = abs
	}
	tmp := t.TempDir()
	env := append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	origin := filepath.Join(tmp, "origin.git")
	bare := filepath.Join(tmp, "bare.git")
	work := filepath.Join(tmp, "work")
	run(tmp, "git", "init", "-q", "--bare", origin)
	run(tmp, "git", "init", "-q", "--bare", bare)
	run(tmp, "git", "init", "-q", work)
	commit := func(msg string) string {
		run(work, "git", "commit", "-q", "--allow-empty", "-m", msg)
		return run(work, "git", "rev-parse", "HEAD")
	}
	note := func(sha, body string) {
		run(work, "git", "notes", "--ref=refs/notes/ci-full", "add", "-f", "-m", body, sha)
	}
	v1 := func(sha, result string) string {
		return `{"schema":"ci-full-note/v1","sha":"` + sha + `","result":"` + result + `","gate":"main-gate forge","steps":[]}`
	}
	shas := map[string]string{}
	for _, name := range []string{"pass", "fail", "unnoted", "other-sha", "schema", "not-json", "renoted"} {
		shas[name] = commit(name)
	}
	note(shas["pass"], v1(shas["pass"], "Pass"))
	note(shas["fail"], v1(shas["fail"], "fail"))
	note(shas["other-sha"], v1(shas["pass"], "pass"))
	note(shas["schema"], `{"schema":"ci-full-note/v0","sha":"`+shas["schema"]+`","result":"pass"}`)
	note(shas["not-json"], "pass")
	// A re-judged commit: the newest verdict is the note's last line.
	note(shas["renoted"], v1(shas["renoted"], "fail"))
	run(work, "git", "notes", "--ref=refs/notes/ci-full", "append", "-m", v1(shas["renoted"], "pass"), shas["renoted"])
	run(work, "git", "push", "-q", origin, "HEAD:refs/heads/main", "refs/notes/ci-full")
	run(work, "git", "push", "-q", bare, "HEAD:refs/heads/main")

	// noRun is a gh that knows no CI run: the note alone decides. green is
	// one whose newest run for any sha proved its full tests green; a gh
	// that is not there must not matter once the note passed.
	ghBin := t.TempDir()
	for name, body := range map[string]string{
		"no-run": "#!/usr/bin/env bash\necho missing\n",
		"green":  "#!/usr/bin/env bash\nif [[ $2 == list ]]; then echo \"123|completed|success|$SHA\"; else echo success; fi\n",
	} {
		if err := os.WriteFile(filepath.Join(ghBin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	noRun, green, absent := filepath.Join(ghBin, "no-run"), filepath.Join(ghBin, "green"), filepath.Join(ghBin, "absent")
	nowhere := t.TempDir() // not a git checkout
	for _, tc := range []struct {
		name, url, sha string
		wantPass       bool
		wantOut        string
		gh             string
	}{
		// The note comes first: a passing one needs no gh at all.
		{"pass-without-gh", origin, shas["pass"], true, "(refs/notes/ci-full)", absent},
		// Either record proves the tests: a failing note, a green Actions run.
		{"fail-note-actions-green", origin, shas["fail"], true, "(CI run 123)", green},
		{"pass", origin, shas["pass"], true, "Full release tests passed", ""},
		{"fail", origin, shas["fail"], false, "main gate result: fail", ""},
		{"no-note", origin, shas["unnoted"], false, "no note for", ""},
		{"no-notes-ref", bare, shas["pass"], false, "cannot fetch refs/notes/ci-full", ""},
		{"unreachable", filepath.Join(tmp, "missing.git"), shas["pass"], false, "cannot fetch refs/notes/ci-full", ""},
		{"note-for-another-sha", origin, shas["other-sha"], false, "not a ci-full-note/v1 verdict", ""},
		{"wrong-schema", origin, shas["schema"], false, "not a ci-full-note/v1 verdict", ""},
		{"not-json", origin, shas["not-json"], false, "note is not JSON", ""},
		{"last-line-wins", origin, shas["renoted"], true, "Full release tests passed", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command("bash", script, "owner/repo", tc.sha)
			cmd.Dir = nowhere
			gh := tc.gh
			if gh == "" {
				gh = noRun
			}
			cmd.Env = append(env, "FORGE_RELEASE_GIT_URL="+tc.url, "FORGE_RELEASE_GH="+gh, "SHA="+tc.sha)
			out, err := cmd.CombinedOutput()
			if (err == nil) != tc.wantPass {
				t.Fatalf("pass=%v want %v: %v\n%s", err == nil, tc.wantPass, err, out)
			}
			if !tc.wantPass {
				if code := cmd.ProcessState.ExitCode(); code != 1 {
					t.Fatalf("exit %d, want 1 (a refusal):\n%s", code, out)
				}
				if !strings.Contains(string(out), "refs/notes/ci-full") || !strings.Contains(string(out), "main-gate") {
					t.Errorf("refusal lost its hint:\n%s", out)
				}
			}
			if !strings.Contains(string(out), tc.wantOut) {
				t.Errorf("output lacks %q:\n%s", tc.wantOut, out)
			}
		})
	}
	entries, err := os.ReadDir(nowhere)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("the check wrote into its cwd: %v", entries)
	}
}

func TestReleaseChecksFullTestsBeforeEditing(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "scripts", "release-forge.sh"))
	if err != nil {
		t.Fatal(err)
	}
	check := strings.Index(string(body), "bash \"$RELEASE_SCRIPT_DIR/check-release-tests.sh\"")
	edit := strings.Index(string(body), "# ── 7. Edit the release files")
	if check < 0 || edit < 0 || check > edit {
		t.Fatal("release must prove full tests green before editing/tagging/pushing")
	}
}
