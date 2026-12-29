package runbook

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	// Dir is the repo store: every *.md under it is a page, except a
	// README.md (the team's conventions page).
	Dir = "docs/runbooks"
	// LegacyFile is the single runbook forge scaffolded before Dir existed.
	// It belongs to the project: nothing rewrites, moves or deletes it. It is
	// indexed as an unbound KindPage named LegacyName.
	LegacyFile = "docs/runbook.md"
	// LegacyName is LegacyFile's page name.
	LegacyName = "runbook"
	// GeneratedSuffix ends a page file forge generate owns and rewrites. A
	// file at the same path without it is the project's copy, and stops
	// forge writing the generated twin.
	GeneratedSuffix = "_gen.md"
)

// Problem is a repo page file that could not be indexed, or was shadowed.
type Problem struct {
	// Path is the file, relative to the project root.
	Path    string `json:"path"`
	Message string `json:"message"`
}

// LoadRepo reads the project's repo pages under root: every page under Dir
// and LegacyFile. A file that fails to parse is left out and reported as a
// Problem; err is only for a directory that cannot be read.
//
// A markdown file under Dir with no frontmatter is indexed as an unbound
// KindPage named for its path (a project's notes written before the format),
// with its first heading as the description.
//
// Names are unique. When a generated page and a hand-written one share a
// name, the hand-written one is the page (that is how a team takes a
// generated page over). Any other repeat is a Problem, and the first file in
// path order keeps the name; LegacyFile yields to a page under Dir.
//
// Pages come back in index order: by kind, then name.
func LoadRepo(root string) ([]Page, []Problem, error) {
	var (
		pages    []Page
		problems []Problem
	)
	dir := filepath.Join(root, filepath.FromSlash(Dir))
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && p == dir {
				return filepath.SkipDir
			}
			return err
		}
		if d.IsDir() || !strings.EqualFold(filepath.Ext(p), ".md") || strings.EqualFold(d.Name(), "README.md") {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		content, err := os.ReadFile(p)
		if err != nil {
			problems = append(problems, Problem{Path: rel, Message: err.Error()})
			return nil
		}
		page, err := ParseRepoFile(rel, content)
		if err != nil {
			problems = append(problems, Problem{Path: rel, Message: err.Error()})
			return nil
		}
		pages = append(pages, page)
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}
	if content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(LegacyFile))); err == nil {
		pages = append(pages, legacyPage(content))
	} else if !errors.Is(err, fs.ErrNotExist) {
		problems = append(problems, Problem{Path: LegacyFile, Message: err.Error()})
	}
	pages, dups := dedupe(pages)
	problems = append(problems, dups...)
	SortPages(pages)
	sort.SliceStable(problems, func(i, j int) bool { return problems[i].Path < problems[j].Path })
	return pages, problems, nil
}

// ParseRepoFile parses the repo page at rel (relative to the project root,
// forward slashes) from its content, setting Store, Path and Generated. A file
// with no frontmatter is an unbound KindPage named for its path under Dir.
func ParseRepoFile(rel string, content []byte) (Page, error) {
	page, err := Parse(content)
	if errors.Is(err, ErrNoFrontmatter) {
		page, err = untitledPage(rel, content)
	}
	if err != nil {
		return Page{}, err
	}
	page.Store = StoreRepo
	page.Path = rel
	page.Generated = strings.HasSuffix(rel, GeneratedSuffix)
	return page, nil
}

// NameForPath is the page name a file under Dir has when its frontmatter does
// not say: its path under Dir without ".md" or GeneratedSuffix, lowercased.
func NameForPath(rel string) string {
	rel = strings.TrimPrefix(path.Clean(filepath.ToSlash(rel)), Dir+"/")
	if strings.HasSuffix(rel, GeneratedSuffix) {
		rel = strings.TrimSuffix(rel, GeneratedSuffix)
	} else {
		rel = strings.TrimSuffix(rel, path.Ext(rel))
	}
	return strings.ToLower(rel)
}

// PathForName is the repo file of the hand-written page name.
func PathForName(name string) string { return Dir + "/" + name + ".md" }

// GeneratedPathForName is the repo file forge generate writes for name.
func GeneratedPathForName(name string) string { return Dir + "/" + name + GeneratedSuffix }

// untitledPage indexes a markdown file under Dir that has no frontmatter.
func untitledPage(rel string, content []byte) (Page, error) {
	p := Page{Name: NameForPath(rel), Kind: KindPage, Body: string(content)}
	p.Description = firstHeading(content)
	if p.Description == "" {
		p.Description = "Notes in " + rel + " (no frontmatter)."
	}
	if !ValidName(p.Name) {
		return Page{}, fmt.Errorf("no frontmatter, and the file name does not make a page name (%q): add frontmatter with a name", p.Name)
	}
	return p, p.Validate()
}

// legacyPage indexes LegacyFile.
func legacyPage(content []byte) Page {
	desc := firstHeading(content)
	if desc == "" {
		desc = "The project's runbook"
	}
	desc += " (" + LegacyFile + ", written before " + Dir + "/)"
	for len(desc) > MaxDescription {
		_, size := utf8.DecodeLastRuneInString(desc)
		desc = desc[:len(desc)-size]
	}
	return Page{
		Name:        LegacyName,
		Description: desc,
		Kind:        KindPage,
		Body:        string(content),
		Store:       StoreRepo,
		Path:        LegacyFile,
		Legacy:      true,
	}
}

// firstHeading is the text of the first markdown heading in content outside
// a fenced code block, or "".
func firstHeading(content []byte) string {
	sc := bufio.NewScanner(bytes.NewReader(content))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	fenced := false
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced || !strings.HasPrefix(line, "#") {
			continue
		}
		text := strings.TrimSpace(strings.TrimLeft(line, "#"))
		if text != "" {
			return text
		}
	}
	return ""
}

// dedupe keeps one page per name (see LoadRepo).
func dedupe(pages []Page) ([]Page, []Problem) {
	rank := func(p Page) int {
		switch {
		case p.Legacy:
			return 2
		case p.Generated:
			return 1
		}
		return 0
	}
	sort.SliceStable(pages, func(i, j int) bool {
		if pages[i].Name != pages[j].Name {
			return pages[i].Name < pages[j].Name
		}
		if rank(pages[i]) != rank(pages[j]) {
			return rank(pages[i]) < rank(pages[j])
		}
		return pages[i].Path < pages[j].Path
	})
	var (
		out      []Page
		problems []Problem
	)
	for _, p := range pages {
		if n := len(out); n > 0 && out[n-1].Name == p.Name {
			kept := out[n-1]
			if p.Generated && !kept.Generated && !kept.Legacy {
				continue // the project's copy of a generated page
			}
			problems = append(problems, Problem{Path: p.Path, Message: fmt.Sprintf("page name %q is already %s; a name is unique in a project", p.Name, kept.Path)})
			continue
		}
		out = append(out, p)
	}
	return out, problems
}

// SortPages orders pages for an index: by kind, then name.
func SortPages(pages []Page) {
	sort.SliceStable(pages, func(i, j int) bool {
		if ri, rj := pages[i].Kind.rank(), pages[j].Kind.rank(); ri != rj {
			return ri < rj
		}
		return pages[i].Name < pages[j].Name
	})
}

// Find is the page named name, if pages has one.
func Find(pages []Page, name string) (Page, bool) {
	for _, p := range pages {
		if p.Name == name {
			return p, true
		}
	}
	return Page{}, false
}
