package architecture

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// ─── a built-in workflow is only a workflow ────────────────────────────────
//
// The daily brief ships with Reliant and is on by default, and it is nothing
// but internal/workflow/builtin/daily-brief.yaml (owner, 2026-12-24). It once
// had its own rpc, settings page, onboarding step, sign-in hook, billing check
// and time zone repair, so it proved nothing about workflows: what it needed,
// nobody else could have. Each of those is now something any workflow can use
// (enabled_by_default, acting_identity, `timezone: owner`, the payability
// check).
//
// So no server, proto or app source may name it. If it needs something, add
// that for every workflow. The one exception is the file that keeps the tag and
// key of memory.apply_consolidation@1's daily_note for workflows people saved.
func TestNoCodeKnowsTheDailyBrief(t *testing.T) {
	t.Parallel()
	named := regexp.MustCompile(`(?i)daily[-_ ]?briefs?\b|\bbriefdefault\b|["'\x60]brief[:-]`)
	exts := map[string]bool{".go": true, ".proto": true, ".ts": true, ".tsx": true}
	repo := root(t)
	for _, tree := range []string{"cmd", "internal", "pkg", "proto", "frontends/web/src", "electron"} {
		dir := filepath.Join(repo, tree)
		if _, err := os.Stat(dir); err != nil {
			continue
		}
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(repo, path)
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if d.Name() == "node_modules" || d.Name() == "__tests__" || rel == "internal/workflow/builtin" {
					return filepath.SkipDir
				}
				return nil
			}
			if rel == "internal/memory/daily_note_legacy.go" {
				return nil
			}
			if !exts[filepath.Ext(path)] || strings.HasSuffix(path, "_test.go") || strings.Contains(d.Name(), ".test.") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for i, line := range strings.Split(string(src), "\n") {
				if named.MatchString(line) {
					t.Errorf("%s:%d names the daily brief: %s\n\tIt is only a workflow. Add what it needs for every workflow.", rel, i+1, strings.TrimSpace(line))
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
