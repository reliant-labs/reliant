package cli

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"

	"github.com/reliant-labs/forge/internal/checksums"
)

// The closing line counts what the run changed ("64 file(s) written, 5
// changed (2 new, 3 updated)") and printChangedFiles names them under it.
//
// The counts alone left the one question an agent runs generate to answer —
// did MY package's contract_gen.go and mock_gen.go come out regenerated? —
// to a hash comparison: a Ranger agent changed a contract signature, ran
// generate, read "5 changed", and grepped hashes to find out which five. The
// per-step lines above do not answer it either: they announce what each step
// rendered, written or not, and scroll away on a long run.
//
// One path per line, so `| grep mock_gen.go` finds it. Forge's own .forge/
// state moves on most runs that write; it is one count at the end rather than
// paths that push the ones the reader is looking for off the list. The list
// is capped so a first run of a large project (hundreds of new files) does
// not bury what follows it; --verbose names every path.

// changedFilesShown caps the paths the closing summary names without
// --verbose.
const changedFilesShown = 20

// printChangedFiles names, one per line, the paths sum counts as changed:
// new, then updated, then removed, each sorted (WriteSummary's own order).
// verbose names every path, .forge/ state included; otherwise at most
// changedFilesShown are named and the rest counted.
func printChangedFiles(w io.Writer, sum checksums.WriteSummary, verbose bool) {
	type entry struct{ verb, path string }
	var shown []entry
	state, hidden := 0, 0
	for _, set := range []struct {
		verb  string
		paths []string
	}{{"new", sum.Created}, {"updated", sum.Updated}, {"removed", sum.Deleted}} {
		for _, p := range set.paths {
			switch {
			case verbose:
				shown = append(shown, entry{set.verb, p})
			case strings.HasPrefix(p, ".forge/"):
				state++
			case len(shown) < changedFilesShown:
				shown = append(shown, entry{set.verb, p})
			default:
				hidden++
			}
		}
	}
	for _, e := range shown {
		fmt.Fprintf(w, "   %-8s %s\n", e.verb, e.path)
	}
	if hidden > 0 {
		fmt.Fprintf(w, "   … and %d more changed file(s) (--verbose lists every one)\n", hidden)
	}
	if state > 0 {
		fmt.Fprintf(w, "   + %d forge state file(s) under .forge/\n", state)
	}
}

// An ignored file is not a change. secrets/dev.yaml and a frontend's
// public/config.js are written on purpose — the local secret store and the
// runtime config the dev server reads — but they are gitignored, so they
// appear in no diff, no commit and no PR. Naming them "new" on the run that
// writes them (every run, in a fresh worktree) told the reader generate had
// changed the project when git says it had not, and buried the files it had
// changed. They are counted on one line instead; --verbose names them.

// ignoredChange is a changed path git ignores, with what happened to it.
type ignoredChange struct{ verb, path string }

// withoutGitIgnored splits off sum's changed paths that git ignores in root,
// and drops them from outside too. .forge/ state keeps its own line
// (printChangedFiles) and is left in place. Outside a git repository, or
// when git cannot answer, nothing is ignored.
func withoutGitIgnored(root string, sum checksums.WriteSummary, outside []string) (checksums.WriteSummary, []ignoredChange, []string) {
	var candidates []string
	for _, set := range [][]string{sum.Created, sum.Updated, sum.Deleted} {
		for _, p := range set {
			if !strings.HasPrefix(p, ".forge/") {
				candidates = append(candidates, p)
			}
		}
	}
	isIgnored := gitIgnoredSet(root, candidates)
	if len(isIgnored) == 0 {
		return sum, nil, outside
	}
	var ignored []ignoredChange
	keep := func(verb string, paths []string) []string {
		var kept []string
		for _, p := range paths {
			if isIgnored[p] {
				ignored = append(ignored, ignoredChange{verb, p})
				continue
			}
			kept = append(kept, p)
		}
		return kept
	}
	shown := sum
	shown.Created = keep("new", sum.Created)
	shown.Updated = keep("updated", sum.Updated)
	shown.Deleted = keep("removed", sum.Deleted)
	var shownOutside []string
	for _, p := range outside {
		if !isIgnored[p] {
			shownOutside = append(shownOutside, p)
		}
	}
	return shown, ignored, shownOutside
}

// gitIgnoredSet is the subset of paths (slash-separated, relative to root)
// that git ignores. A tracked file is never ignored, whatever the rules say:
// git shows its changes. Exit status 1 means none is ignored.
func gitIgnoredSet(root string, paths []string) map[string]bool {
	if len(paths) == 0 {
		return nil
	}
	cmd := exec.Command("git", "-C", root, "check-ignore", "--stdin", "-z")
	cmd.Stdin = strings.NewReader(strings.Join(paths, "\x00") + "\x00")
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
			// git answers for no path at all when one is outside the
			// repository (k8s.kcl_dir can be).
			inside := slices.DeleteFunc(slices.Clone(paths), func(p string) bool { return strings.HasPrefix(p, "../") })
			if len(inside) < len(paths) {
				return gitIgnoredSet(root, inside)
			}
			return nil
		}
	}
	ignored := map[string]bool{}
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			ignored[p] = true
		}
	}
	return ignored
}

// printIgnoredChanges counts the gitignored files the run changed, under
// the changed ones; verbose names each.
func printIgnoredChanges(w io.Writer, ignored []ignoredChange, verbose bool) {
	if len(ignored) == 0 {
		return
	}
	if verbose {
		for _, c := range ignored {
			fmt.Fprintf(w, "   %-8s %s (gitignored)\n", c.verb, c.path)
		}
		return
	}
	fmt.Fprintf(w, "   + %d gitignored file(s), local to this checkout and in no diff (--verbose names them)\n", len(ignored))
}
