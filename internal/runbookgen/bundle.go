package runbookgen

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/runbook"
)

// BundleFile is one file of a release bundle's runbooks/ directory.
type BundleFile struct {
	Path string
	Data []byte
}

// BundleFiles are the project's repo runbook pages as the files a release
// bundle carries under runbooks/ (the contract is pkg/release's runbooks.go):
// one file per page, runbook.Marshal's output at release.BundleRunbookPath,
// and the index, in path order. A project with no page carries none.
//
// A page file that does not parse, or a name two files claim, is an error
// naming every such file: a page that fails in the console is found by
// whoever is on call, so it fails the release instead.
func BundleFiles(projectDir string) ([]BundleFile, error) {
	pages, problems, err := runbook.LoadRepo(projectDir)
	if err != nil {
		return nil, err
	}
	if len(problems) > 0 {
		lines := make([]string, 0, len(problems))
		for _, p := range problems {
			lines = append(lines, fmt.Sprintf("  %s: %s", p.Path, p.Message))
		}
		return nil, fmt.Errorf("runbook pages do not validate (fix them, or run `forge runbook list` to see every page):\n%s", strings.Join(lines, "\n"))
	}
	if len(pages) == 0 {
		return nil, nil
	}
	sort.Slice(pages, func(i, j int) bool { return pages[i].Name < pages[j].Name })
	idx := release.BundleRunbookIndex{Version: release.BundleRunbookIndexVersion, Pages: []release.BundleRunbookEntry{}}
	var files []BundleFile
	for _, p := range pages {
		file := release.BundleRunbookPath(p.Name, p.Generated)
		data, err := runbook.Marshal(p)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p.Path, err)
		}
		// What ships must pass what the control plane asks of it.
		if err := release.ValidateBundleRunbook(file, data); err != nil {
			return nil, fmt.Errorf("%s: the bundle copy is invalid (a forge bug): %w", p.Path, err)
		}
		files = append(files, BundleFile{Path: file, Data: data})
		idx.Pages = append(idx.Pages, release.BundleRunbookEntry{Name: p.Name, File: file, Path: p.Path, Generated: p.Generated, Legacy: p.Legacy})
	}
	raw, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return nil, err
	}
	raw = append(raw, '\n')
	if err := release.ValidateBundleRunbookIndex(raw); err != nil {
		return nil, errors.Join(errors.New("the bundle's runbook index is invalid (a forge bug)"), err)
	}
	files = append(files, BundleFile{Path: release.BundleRunbooksIndexPath, Data: raw})
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}
