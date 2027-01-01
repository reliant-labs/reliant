package checksums

// What a checkout has been told about its absent scaffolds.
//
// AbsentScaffoldsIfChanged turns the absent-scaffolds notice from a standing
// banner into an event: it reports the absent set only when it differs from
// the set the last run reported. That baseline has to persist, or every
// `forge generate` is a first run and the notice is a banner again.
//
// It used to persist in the COMMITTED ledger, as an `absent_reported` mark
// on each path's entry file. So the run that first noticed a deletion
// rewrote tracked files: a developer who replaced the scaffolded per-rpc
// tests (handlers_scaffold_<rpc>_test.go) with real ones, and committed
// that, found the next `forge generate` turning each test's entry from `{}`
// into `{"absent_reported":true}` — a second commit of pure bookkeeping, on
// whichever branch happened to run generate first (control-plane#5761).
//
// "Which notices this checkout has printed" is not a fact about the
// repository; it is a fact about one working copy's terminal history. So it
// lives in AbsentNoticedFile, beside the generate cache under the `.forge/*`
// ignore every scaffolded .gitignore carries, and the ledger is written only
// when a scaffold is born, declined or re-adopted.
//
// A checkout with no such file (a fresh clone, a new worktree, the first
// run of this forge) seeds it rather than reporting everything it finds:
// a deletion already COMMITTED is the repository's settled state, not news,
// so the seed is the absent paths git's HEAD has neither the file nor an
// uncommitted birth for. A deletion still in the working tree — the moment
// the notice exists for — is reported on that first run. Outside git, the
// seed is the legacy committed marks (ScaffoldEntry.AbsentReported).

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/atomicfile"
)

// AbsentNoticedFile is the per-checkout record of the absent set the last
// `forge generate` reported. Not committed: it is covered by the `.forge/*`
// line of the scaffolded .gitignore, like the generate cache.
const AbsentNoticedFile = ".forge/scaffolded-absent.json"

// absentNoticed is AbsentNoticedFile's shape.
type absentNoticed struct {
	Absent []string `json:"absent"`
}

// gitCommittedPaths reports which of paths (relative to root) HEAD's tree
// holds. An error means the answer is unknown: not a git work tree, no
// commit yet, or git missing. A seam for tests.
var gitCommittedPaths = func(root string, paths []string) (map[string]bool, error) {
	args := append([]string{"-C", root, "ls-tree", "-r", "-z", "--name-only", "HEAD", "--"}, paths...)
	cmd := exec.Command("git", args...)
	// A caller's GIT_DIR / GIT_WORK_TREE (a git hook) would point the query
	// at another repository.
	cmd.Env = withoutGitLocationEnv(os.Environ())
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	got := map[string]bool{}
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			got[filepath.ToSlash(p)] = true
		}
	}
	return got, nil
}

func withoutGitLocationEnv(env []string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if strings.HasPrefix(kv, "GIT_DIR=") || strings.HasPrefix(kv, "GIT_WORK_TREE=") || strings.HasPrefix(kv, "GIT_INDEX_FILE=") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// AbsentScaffoldsIfChanged returns the absent set only when it DIFFERS from
// the set this checkout last reported, and records the new set as reported
// in AbsentNoticedFile. Returns nil when the set is unchanged. It never
// writes a committed file.
//
// AbsentScaffolds answers "which scaffolds are deleted?", which is a
// standing fact and therefore a standing banner: control-plane printed the
// same 38-path list, plus five lines of explanation, on EVERY run. The
// notice exists for the moment a scaffold GOES missing — the run that
// deleted one and got a silent success. That is an event, and an event
// reported unconditionally is indistinguishable from wallpaper by the third
// run.
//
// Both directions count as a change. A path appearing is the original case.
// A path DISAPPEARING from the set (the user rescaffolded it, or restored it
// from git) is also worth one line, because the previous notice is now
// stale, and because silently continuing to suppress would mean the next
// deletion of that same path never reports.
//
// The standing fact remains available on demand — `forge project scaffolded`
// lists it whenever the user asks, which is the right shape for a fact that
// does not change.
func AbsentScaffoldsIfChanged(root string) []string {
	absent := AbsentScaffolds(root)
	abs, err := filepath.Abs(root)
	if err != nil {
		abs = root
	}
	baseline, ok := readAbsentNoticed(abs)
	if !ok {
		baseline = seedAbsentNoticed(abs, absent)
	}
	changed := !sameStringSet(baseline, absent)
	if changed || !ok {
		writeAbsentNoticed(abs, absent)
	}
	if !changed {
		return nil
	}
	if absent == nil {
		absent = []string{}
	}
	return absent
}

// readAbsentNoticed reads root's AbsentNoticedFile. ok is false when there
// is none (or it does not parse): the checkout has no baseline yet.
func readAbsentNoticed(abs string) (absent []string, ok bool) {
	data, err := os.ReadFile(filepath.Join(abs, filepath.FromSlash(AbsentNoticedFile)))
	if err != nil {
		return nil, false
	}
	var n absentNoticed
	if json.Unmarshal(data, &n) != nil {
		return nil, false
	}
	sort.Strings(n.Absent)
	return n.Absent, true
}

// writeAbsentNoticed records absent as the set this checkout was told
// about. Persist even an empty set: removing it would let a later deletion
// seed from HEAD or legacy marks again, forgetting an observed restoration.
// Best-effort: a baseline that cannot be written costs one repeated notice,
// never the run.
func writeAbsentNoticed(abs string, absent []string) {
	full := filepath.Join(abs, filepath.FromSlash(AbsentNoticedFile))
	if absent == nil {
		absent = []string{}
	}
	data, err := json.MarshalIndent(absentNoticed{Absent: absent}, "", "  ")
	if err != nil {
		return
	}
	data = append(data, '\n')
	if have, rerr := os.ReadFile(full); rerr == nil && bytes.Equal(have, data) {
		return
	}
	if os.MkdirAll(filepath.Dir(full), 0o755) != nil {
		return
	}
	_ = atomicfile.WriteFile(full, data, 0o644)
}

// seedAbsentNoticed is the baseline of a checkout that has none: the absent
// paths whose deletion the repository already settled, so that only a
// deletion still in the working tree reports.
//
// In git, a deletion is settled when HEAD records the path's birth (its
// entry file) and not the file itself. A path HEAD still has was deleted in
// this working tree; a path whose entry HEAD lacks was born and deleted
// since the last commit. Both are news. Outside git (or with no commit
// yet), the legacy committed marks are the only record of what was
// reported, so they seed it.
func seedAbsentNoticed(abs string, absent []string) []string {
	if len(absent) == 0 {
		return nil
	}
	query := make([]string, 0, 2*len(absent))
	for _, p := range absent {
		query = append(query, p, ScaffoldEntryPath(p))
	}
	var seed []string
	if inHead, err := gitCommittedPaths(abs, query); err == nil {
		for _, p := range absent {
			if !inHead[p] && inHead[ScaffoldEntryPath(p)] {
				seed = append(seed, p)
			}
		}
		return seed
	}
	scaffoldMu.Lock()
	led := loadScaffoldLedgerLocked(abs)
	for _, p := range absent {
		if led[p].AbsentReported {
			seed = append(seed, p)
		}
	}
	scaffoldMu.Unlock()
	return seed
}

// sameStringSet compares two SORTED string slices for equality. Both
// callers produce sorted input (AbsentScaffolds sorts; the persisted list
// is sorted on read), so this is a cheap element-wise compare rather than
// a set build.
func sameStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
