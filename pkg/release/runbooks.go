package release

import (
	"bytes"
	"encoding/json"
	"fmt"
	pathpkg "path"
	"strings"

	"github.com/reliant-labs/forge/pkg/runbook"
)

// The runbook pages a release carries (docs/proposals/runbooks.md, section 4).
//
// A release bundle holds, under runbooks/, every repo runbook page of the
// project (pkg/runbook.LoadRepo: docs/runbooks/**/*.md and the legacy
// docs/runbook.md), so the console shows the pages of the release that is
// running and a rollback restores the previous ones. It is the dashboards
// path (observability/dashboards/) with its own directory, in the same layer,
// never applied:
//
//	runbooks/index.json         BundleRunbookIndex: each page's file and where
//	                            it lives in the repo
//	runbooks/<name>_gen.md      a page forge generates (docs/runbooks/**/*_gen.md)
//	runbooks/<name>.md          a page the project owns, the legacy
//	                            docs/runbook.md included (as runbooks/runbook.md)
//
// THE CONTRACT A READER HOLDS:
//
//   - Every page file is runbook.Marshal's output: frontmatter, a blank line,
//     the body. runbook.Parse reads every one, legacy and frontmatter-less
//     notes included (forge writes the frontmatter LoadRepo inferred), and
//     the parsed name is the file's path under runbooks/ without ".md" or
//     "_gen.md" ([BundleRunbookPath]). A name appears once.
//   - The index lists every page file, in name order. Provenance that is not
//     frontmatter (the repo file, generated, legacy) lives there and only
//     there: frontmatter never carries it (pkg/runbook refuses such keys).
//   - A page's trust is its store's: a repo page was reviewed by the PR that
//     merged it. Hosted pages are not in a bundle; the control plane serves
//     them live, beside these.
//
// [ValidateManifestsLayer] holds every file to that: a page that runbook.Parse
// refuses, or whose name is not its path, fails the layer. The layer grammar
// admitted runbooks/ only from [BundleFeatureRunbooks], so forge writes it
// only to a reader that names the feature.
const (
	BundleRunbooksPath      = "runbooks"
	BundleRunbooksIndexPath = BundleRunbooksPath + "/index.json"
	// BundleRunbookIndexVersion is the index's version field.
	BundleRunbookIndexVersion = "forge.runbooks/v1"
)

// BundleRunbookIndex is runbooks/index.json.
type BundleRunbookIndex struct {
	Version string               `json:"version"`
	Pages   []BundleRunbookEntry `json:"pages"`
}

// BundleRunbookEntry is one page of the bundle's runbooks/.
type BundleRunbookEntry struct {
	// Name is the page's name (its frontmatter name).
	Name string `json:"name"`
	// File is the page's path inside the bundle ([BundleRunbookPath]).
	File string `json:"file"`
	// Path is the page's file in the project's repo, relative to its root
	// (docs/runbooks/alerts/error-rate_gen.md, docs/runbook.md): where an
	// edit goes.
	Path string `json:"path"`
	// Generated marks a page forge generate writes and rewrites.
	Generated bool `json:"generated,omitempty"`
	// Legacy marks the scaffolded docs/runbook.md that predates docs/runbooks/.
	Legacy bool `json:"legacy,omitempty"`
}

// BundleRunbookPath is the bundle path of the page named name.
func BundleRunbookPath(name string, generated bool) string {
	if generated {
		return BundleRunbooksPath + "/" + name + runbook.GeneratedSuffix
	}
	return BundleRunbooksPath + "/" + name + ".md"
}

// runbookNameOfPath returns a candidate page name, preferring the generated
// mapping, or "" when path is not a page file. An owned name ending in _gen
// also maps to a generated-looking path; validation checks both mappings.
func runbookNameOfPath(path string) string {
	rest, ok := strings.CutPrefix(path, BundleRunbooksPath+"/")
	if !ok {
		return ""
	}
	if name, ok := strings.CutSuffix(rest, runbook.GeneratedSuffix); ok {
		return name
	}
	name, _ := strings.CutSuffix(rest, ".md")
	if name == rest {
		return ""
	}
	return name
}

// ValidateBundleRunbook reports why data is not a valid page file at path
// under runbooks/ (the contract above), or nil.
func ValidateBundleRunbook(path string, data []byte) error {
	want := runbookNameOfPath(path)
	if want == "" || !runbook.ValidName(want) {
		return fmt.Errorf("not a runbook page path: runbooks/<name>.md or runbooks/<name>_gen.md, with <name> a page name")
	}
	p, err := runbook.Parse(data)
	if err != nil {
		return err
	}
	// An owned name may itself end in _gen. The page name disambiguates
	// the two legal mappings; only the index records generated provenance.
	if path != BundleRunbookPath(p.Name, false) && path != BundleRunbookPath(p.Name, true) {
		return fmt.Errorf("page is named %q, but its file says %q", p.Name, want)
	}
	return nil
}

// ValidateBundleRunbookIndex reports why data is not a valid runbooks/index.json.
func ValidateBundleRunbookIndex(data []byte) error {
	// Unknown fields are read past: a later forge may add one, and the index
	// is data a reader shows, not a document it must fully understand.
	var idx BundleRunbookIndex
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&idx); err != nil {
		return fmt.Errorf("runbook index: %w", err)
	}
	if idx.Version != BundleRunbookIndexVersion {
		return fmt.Errorf("runbook index: version %q, want %q", idx.Version, BundleRunbookIndexVersion)
	}
	seen := map[string]bool{}
	for _, e := range idx.Pages {
		if !runbook.ValidName(e.Name) || e.File != BundleRunbookPath(e.Name, e.Generated) || !repoRunbookPath(e.Path) {
			return fmt.Errorf("runbook index: entry %q: its name, file and path disagree (file %q, path %q)", e.Name, e.File, e.Path)
		}
		if seen[e.Name] {
			return fmt.Errorf("runbook index: page %q appears twice", e.Name)
		}
		seen[e.Name] = true
	}
	return nil
}

// repoRunbookPath reports whether p is where a repo page can live: the legacy
// file, or a clean .md path under runbook.Dir.
func repoRunbookPath(p string) bool {
	if p == runbook.LegacyFile {
		return true
	}
	rest, ok := strings.CutPrefix(p, runbook.Dir+"/")
	if !ok || !strings.HasSuffix(strings.ToLower(rest), ".md") || pathpkg.Clean(p) != p {
		return false
	}
	return !strings.Contains(p, "\\")
}
