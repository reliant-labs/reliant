// Copyright (c) 2026 Reliant Labs
package worktreereclaim

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// dataInside are the kinds of file that stay a person's data wherever they
// are. forge's internal/storage has the same table.
var dataInside = map[string]string{
	"query-records": ".forge/audit/prod.jsonl",
	"env":           ".env",
	"data":          "data/x",
	"db":            "x.db",
	"secrets":       "secrets/key",
}

// ignoreOutput ignores every directory the tests below put files in, whole, so
// git reports each as one entry.
func ignoreOutput(t *testing.T, f *fixture) {
	t.Helper()
	ignore(t, f, "tmp/\ndist/\ntest-results/\n.tools/\n.forge/\n")
}

// heldWithData fails unless got kept rel and, when it names a reason, says so.
func heldWithData(t *testing.T, got Result, path, rel string) {
	t.Helper()
	if got.Outcome != OutcomeHeld || got.Reason != ReasonData || !exists(filepath.Join(path, filepath.FromSlash(rel))) {
		t.Fatalf("%s: got %+v, want held/data and the file kept", rel, got)
	}
	if !strings.Contains(got.Detail, rel) {
		t.Fatalf("detail %q does not name %s", got.Detail, rel)
	}
}

// git reports a wholly ignored tmp/ as one entry, and the clean-up looks
// inside it: a person's data there holds the worktree, on the automatic path
// and on the confirmed one.
func TestReconcile_DataInsideAnIgnoredDirectoryHolds(t *testing.T) {
	t.Parallel()
	heavyUnderShort(t, "a git worktree per case; TestDataHold_LooksInsideRebuildableDirectories covers the rule")
	cases := map[string]string{
		// One of each other kind of directory the clean-up looks inside.
		"build-output": "dist/.env",
		"test-output":  "test-results/run/x.db",
		"tools":        ".tools/secrets/key",
		"forge-state":  ".forge/state/data/x",
	}
	for name, rel := range dataInside {
		cases["tmp-"+name] = "tmp/repo/" + rel
	}
	for path, play := range map[string]func(*fixture, Worktree) Result{"automatic": (*fixture).one, "confirmed": (*fixture).confirmed} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.idle()
			ignoreOutput(t, f)
			for name, rel := range cases {
				t.Run(name, func(t *testing.T) {
					w := f.worktree(name, "feat/"+name)
					write(t, filepath.Join(w.Path, filepath.FromSlash(rel)), "x")
					heldWithData(t, play(f, w), w.Path, rel)
				})
			}
		})
	}
}

// What is not data inside an ignored directory still lets the worktree go:
// notes, a file the source checkout has too, and a symlink, whose target is
// neither read nor touched.
func TestConfirmed_IgnoredDirectoryWithoutDataIsRemoved(t *testing.T) {
	t.Parallel()
	heavyUnderShort(t, "a git worktree per case")
	f := newFixture(t)
	f.idle()
	ignoreOutput(t, f)
	outside := filepath.Join(t.TempDir(), ".env")
	write(t, outside, "KEY=1\n")
	write(t, filepath.Join(f.project, "tmp", ".env"), "KEY=1\n")
	for name, fill := range map[string]func(dir string){
		"notes": func(dir string) { write(t, filepath.Join(dir, "notes.md"), "x") },
		"copy":  func(dir string) { write(t, filepath.Join(dir, ".env"), "KEY=1\n") },
		"symlink": func(dir string) {
			write(t, filepath.Join(dir, "notes.md"), "x")
			if err := os.Symlink(filepath.Dir(outside), filepath.Join(dir, "linked")); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := f.worktree(name, "feat/"+name)
			fill(filepath.Join(w.Path, "tmp"))
			if got := f.confirmed(w); got.Outcome != OutcomeRemoved || exists(w.Path) {
				t.Fatalf("got %+v, want removed", got)
			}
			if !exists(outside) || !exists(filepath.Join(f.project, "tmp", ".env")) {
				t.Fatal("a file outside the worktree was deleted")
			}
		})
	}
}

// A retirement that stopped part-way judges what remains again before it goes
// on, the inside of an ignored directory included.
func TestWholeRetirementResumeHoldsDataInsideAnIgnoredDirectory(t *testing.T) {
	t.Parallel()
	heavyUnderShort(t, "a git retirement interrupted and resumed")
	f := newFixture(t)
	manyFiles(t, f, 40)
	ignoreOutput(t, f)
	f.idle()
	w := f.worktree("resume", "feat/resume")
	q := interruptedRetirement(t, f, w)
	for name, rel := range dataInside {
		t.Run(name, func(t *testing.T) {
			full := filepath.Join(q, "tmp", filepath.FromSlash(rel))
			write(t, full, "x")
			if got := f.one(w); got.Outcome != OutcomeHeld || !exists(full) || !strings.Contains(got.Detail, "tmp/"+rel) {
				t.Fatalf("got %+v, want held naming tmp/%s", got, rel)
			}
			if err := os.RemoveAll(filepath.Join(q, "tmp")); err != nil {
				t.Fatal(err)
			}
		})
	}
	if got := f.one(w); got.Outcome != OutcomeRemoved {
		t.Fatalf("without data: got %+v, want removed", got)
	}
}

// The machine-wide clean-up keeps such a worktree too, whether it judges it
// for the first time or finishes a deletion that was interrupted.
func TestSweepHoldsDataInsideAnIgnoredDirectory(t *testing.T) {
	t.Parallel()
	heavyUnderShort(t, "a git worktree per case, twice")
	s := newSweepFixture(t)
	ignoreOutput(t, s.fixture)
	type kept struct{ orig, file string }
	var want []kept
	for name, rel := range dataInside {
		orig := s.plain(filepath.Join(s.tmp, name), "agent/"+name)
		write(t, filepath.Join(orig, "tmp", filepath.FromSlash(rel)), "x")
		want = append(want, kept{orig, filepath.Join(orig, "tmp", filepath.FromSlash(rel))})

		half := s.plain(filepath.Join(s.tmp, "half-"+name), "agent/half-"+name)
		write(t, filepath.Join(half, "tmp", filepath.FromSlash(rel)), "x")
		q, _ := parkMidDeletion(t, s, half)
		want = append(want, kept{half, filepath.Join(q, "tmp", filepath.FromSlash(rel))})
	}
	notes := s.plain(filepath.Join(s.tmp, "notes"), "agent/notes")
	write(t, filepath.Join(notes, "tmp", "notes.md"), "x")
	opts := s.opts(SweepOn)
	opts.Anchors = []string{s.project}
	rep := s.r.SweepMachine(context.Background(), opts)
	for _, k := range want {
		if e := entryFor(t, rep, k.orig); e.Outcome != OutcomeSweepHeld || !exists(k.file) {
			t.Errorf("%s: got %+v, want held and the file kept", k.file, e)
		}
	}
	if e := entryFor(t, rep, notes); e.Outcome != OutcomeReclaimed || exists(notes) {
		t.Errorf("notes only: got %+v, want reclaimed", e)
	}
}

// ignoredRepo is a repository whose .gitignore is patterns.
func ignoredRepo(t *testing.T, patterns string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run(t, dir, "init", "-q")
	write(t, filepath.Join(dir, ".gitignore"), patterns)
	return dir
}

// Every directory on the rebuildable list is looked inside, unless it is named
// as one only a tool fills.
func TestDataHold_LooksInsideRebuildableDirectories(t *testing.T) {
	t.Parallel()
	dir := ignoredRepo(t, "*\n!.gitignore\n")
	for _, pattern := range defaultRebuildable {
		rel := strings.ReplaceAll(strings.Trim(pattern, "/"), "*", "x")
		for name, file := range dataInside {
			p := rel + "/in/" + file
			write(t, filepath.Join(dir, filepath.FromSlash(p)), "x")
			v := dataHold(context.Background(), dir, nil)
			if want := !toolOnly(rel); want != (v.Reason == ReasonData) || (want && !strings.Contains(v.Detail, p)) {
				t.Errorf("%s in %s: got %+v, want held = %v", name, rel, v, want)
			}
			top, _, _ := strings.Cut(rel, "/")
			if err := os.RemoveAll(filepath.Join(dir, top)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// An empty directory holds nothing to lose: forge leaves .forge/tools and
// .forge/client-symbols/<env>/<app> behind empty. A never-listed one still
// holds, and so does a file beside an empty directory.
func TestDataHold_EmptyDirectoryIsNotData(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, dir, file, held string
	}{
		{"empty", ".forge/tools", "", ""},
		{"empty below others", ".forge/client-symbols/dev/shop", "", ""},
		{"a file beside it", ".forge/client-symbols/dev/shop", ".forge/client-symbols/dev/app.map", ".forge/client-symbols/dev/app.map"},
		{"never-listed", "secrets", "", "secrets/"},
		{"never-listed below others", ".forge/hostinfra/idp", "", ".forge/hostinfra/idp/"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := ignoredRepo(t, ".forge/\nsecrets/\n")
			if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(c.dir)), 0o755); err != nil {
				t.Fatal(err)
			}
			if c.file != "" {
				write(t, filepath.Join(dir, filepath.FromSlash(c.file)), "x")
			}
			v := dataHold(context.Background(), dir, nil)
			if c.held == "" && !v.safe() {
				t.Fatalf("got %+v, want not held", v)
			}
			if c.held != "" && (v.Reason != ReasonData || !strings.Contains(v.Detail, c.held)) {
				t.Fatalf("got %+v, want held for %s", v, c.held)
			}
		})
	}
}

func TestDataHold_ToolOnlyDirectoryInsideAnotherIsNotRead(t *testing.T) {
	t.Parallel()
	dir := ignoredRepo(t, "tmp/\n")
	write(t, filepath.Join(dir, "tmp", "app", "node_modules", "pkg", "data", "x.json"), "x")
	write(t, filepath.Join(dir, "tmp", "venv", "lib", "pkg", ".env"), "x")
	if v := dataHold(context.Background(), dir, nil); !v.safe() {
		t.Fatalf("got %+v, want not held", v)
	}
}

// A directory that cannot be read, or holds more than the walk may read, keeps
// the worktree and says so. Not parallel: it lowers the limit.
func TestDataHold_KeepsWhatItCannotCheck(t *testing.T) {
	dir := ignoredRepo(t, "tmp/\n")
	for _, name := range []string{"a", "b", "c"} {
		write(t, filepath.Join(dir, "tmp", "deep", name), "x")
	}
	limit := maxDataEntries
	t.Cleanup(func() { maxDataEntries = limit })
	maxDataEntries = 4 // deep, a, b, c
	if v := dataHold(context.Background(), dir, nil); !v.safe() {
		t.Fatalf("at the limit: got %+v, want not held", v)
	}
	maxDataEntries = 3
	if v := dataHold(context.Background(), dir, nil); v.Reason != ReasonUnverified || !strings.Contains(v.Detail, "more than 3") {
		t.Fatalf("over the limit: got %+v, want unverified", v)
	}
	maxDataEntries = limit
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory")
	}
	deep := filepath.Join(dir, "tmp", "deep")
	if err := os.Chmod(deep, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(deep, 0o755) })
	if v := dataHold(context.Background(), dir, nil); v.Reason != ReasonUnverified || !strings.Contains(v.Detail, "tmp/deep/ cannot be read") {
		t.Fatalf("unreadable: got %+v, want unverified", v)
	}
}

// The detail is what a person reads before they confirm: it names the first
// files and says when there are more.
func TestDataHold_DetailSaysWhenThereIsMore(t *testing.T) {
	t.Parallel()
	dir := ignoredRepo(t, "tmp/\n")
	for i, name := range []string{"a.db", "b.db", "c.db", "d.db"} {
		write(t, filepath.Join(dir, "tmp", name), "x")
		v := dataHold(context.Background(), dir, nil)
		if more := i == 3; v.Reason != ReasonData || !strings.Contains(v.Detail, "tmp/a.db") || strings.Contains(v.Detail, " and more") != more {
			t.Errorf("%d files: got %+v, want \"and more\" = %v", i+1, v, more)
		}
	}
}
