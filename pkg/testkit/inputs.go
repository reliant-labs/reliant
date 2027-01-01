package testkit

// Declared inputs: what keys a test's cached result on the files its child
// processes read.
//
// # WHY A TEST DECLARES ITS INPUTS
//
// `go test` without -count=1 replays a package's last passing result when
// nothing it depends on changed. "Depends on" is the test binary, the
// cacheable flags, and what the TEST PROCESS itself read: every environment
// variable it looked up (os.Getenv, os.LookupEnv) and every file or
// directory it opened or stat'ed — for a file its size and modification
// time, for a directory its listing. What a CHILD process reads is
// invisible to it: a test that execs `go build ./...`, `forge generate` or
// `kcl run` over the module's files replays its old `ok (cached)` after the
// edit that broke them.
//
// So such a test says what its child reads, and testkit opens it in the test
// process, where Go's test cache sees it:
//
//	testkit.Slow(t, "renders prod through `forge env render`",
//		testkit.Inputs("deploy/kcl/**", "forge.yaml")) // a slow test
//	testkit.DeclareInputs(t, "db/migrations/*.sql")    // a fast one
//
// A test whose result depends on something no file names — a running
// service, the network, the clock — opts out of the cache instead:
//
//	testkit.Uncached(t, "asks the staging API what it serves")
//
// `forge lint --slow-tests` reports a test that execs a child process with
// none of the three (forge-test-cache-unsound), so a project can drop
// -count=1 from its full test lane and trust what it replays.

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
)

// NonceEnv is the environment variable [Uncached] reads. `forge test
// capture` sets it to a fresh value for every command it runs, so a package
// one of whose tests read it never replays a cached result there. Plain `go
// test` leaves it unset, and the read then keys the result on the empty
// value: it caches as it always has.
const NonceEnv = "FORGE_TEST_NONCE"

// DeclareInputs declares the files a FAST test depends on through a child
// process: globs relative to the module root, in the syntax of [Inputs]. It
// validates them and opens what they match at once (see [Inputs]), so Go's
// test cache keys the package's result on those files. Call it before the
// child process runs; a slow test passes [Inputs] to [Slow] instead.
//
// Unlike Inputs, its arguments need not be literals: no tool reads them
// from source.
func DeclareInputs(t testing.TB, globs ...string) {
	t.Helper()
	for _, glob := range globs {
		if err := validateInputGlob(glob); err != nil {
			t.Fatalf("testkit.DeclareInputs(%q): %v", glob, err)
			return
		}
	}
	openInputs(t, "testkit.DeclareInputs", globs)
}

// Uncached keeps a test's package from replaying a cached result under
// `forge test capture` (every scaffolded `task test` lane): the test's
// result depends on something Go's test cache cannot see and no file names
// — a running service, a remote API, a child process reading state outside
// the module. why names it, for the reader.
//
// It reads [NonceEnv], which capture sets to a fresh value for every run,
// and Go keys a package's cached result on every environment variable its
// tests read. That is the whole mechanism, so it costs nothing: the other
// packages of the run stay cached. Under plain `go test` (no capture) the
// variable is unset and the package caches as it would without the call;
// pass -count=1 there when it matters.
func Uncached(t testing.TB, why string) {
	t.Helper()
	if strings.TrimSpace(why) == "" {
		t.Fatalf("testkit.Uncached: why is empty; name what the test depends on that the test cache cannot see")
		return
	}
	_ = os.Getenv(NonceEnv)
}

// openInputs opens every file and directory globs match under the module
// root of the test's working directory.
func openInputs(t testing.TB, caller string, globs []string) {
	t.Helper()
	if len(globs) == 0 {
		return
	}
	root, err := moduleRoot()
	if err != nil {
		t.Fatalf("%s: %v", caller, err)
	}
	for _, glob := range globs {
		if err := visitInputs(root, glob, func(string) {}); err != nil {
			t.Fatalf("%s(%q): %v", caller, glob, err)
		}
	}
}

// moduleRoot is the nearest directory at or above the working directory
// holding a go.mod: where `go test` runs a package's test from.
func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if info, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil && !info.IsDir() {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("no go.mod at or above the working directory; inputs are relative to the module root")
		}
		dir = parent
	}
}

// visitInputs resolves glob under root, opening each path it reaches the way
// Go's test cache records it: a directory it lists (os.ReadDir opens it, so
// the listing is keyed: a file added or removed re-runs the test), a file
// it opens and closes (keyed on its size and modification time), and a path
// that does not exist it stats (keyed on its absence: creating it re-runs
// the test). visit receives each path opened, slash-separated and relative
// to root, for tests.
//
// `*` and the other path.Match syntax match within one segment; `**` matches
// any number of segments. A `**` walk does not descend into .git, which
// changes with every commit, nor follow symbolic links to directories.
func visitInputs(root, glob string, visit func(rel string)) error {
	segments := strings.Split(strings.TrimSuffix(glob, "/"), "/")
	return walkInputs(root, "", segments, visit)
}

func walkInputs(root, rel string, segments []string, visit func(string)) error {
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if len(segments) == 0 {
		return openInput(abs, rel, visit)
	}
	seg, rest := segments[0], segments[1:]
	if seg == "**" {
		// `**` as zero segments: the rest matched here. (A trailing `**`
		// needs no such step: the listing below records this directory.)
		if len(rest) > 0 {
			if err := walkInputs(root, rel, rest, visit); err != nil {
				return err
			}
		}
		entries, ok, err := listDir(abs, rel, visit)
		if err != nil || !ok {
			return err
		}
		for _, e := range entries {
			child := path.Join(rel, e.Name())
			switch {
			case e.IsDir():
				// One more segment: a real directory, never .git.
				if e.Name() == ".git" {
					continue
				}
				if err := walkInputs(root, child, segments, visit); err != nil {
					return err
				}
			case len(rest) == 0:
				// A trailing `**` matches every file below it.
				if err := openInput(filepath.Join(root, filepath.FromSlash(child)), child, visit); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if !hasMeta(seg) {
		return walkInputs(root, path.Join(rel, seg), rest, visit)
	}
	entries, ok, err := listDir(abs, rel, visit)
	if err != nil || !ok {
		return err
	}
	for _, e := range entries {
		if matched, _ := path.Match(seg, e.Name()); !matched {
			continue
		}
		if len(rest) > 0 && !e.IsDir() {
			continue
		}
		if err := walkInputs(root, path.Join(rel, e.Name()), rest, visit); err != nil {
			return err
		}
	}
	return nil
}

// listDir lists the directory at abs, recording the listing. ok is false
// when abs is not a directory (missing, or a file): the walk below it ends
// there, its stat already recorded.
func listDir(abs, rel string, visit func(string)) ([]fs.DirEntry, bool, error) {
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return nil, false, nil
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return nil, false, err
	}
	visit(rel)
	return entries, true, nil
}

// openInput records one matched path: a directory's listing, a file's
// open, a missing path's stat.
func openInput(abs, rel string, visit func(string)) error {
	info, err := os.Stat(abs)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case info.IsDir():
		_, _, err := listDir(abs, rel, visit)
		return err
	}
	f, err := os.Open(abs)
	if err != nil {
		return err
	}
	visit(rel)
	return f.Close()
}

func hasMeta(segment string) bool {
	return strings.ContainsAny(segment, `*?[`)
}
