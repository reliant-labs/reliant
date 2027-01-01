package changesdecl

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	yamlFenceRE  = regexp.MustCompile("(?ms)^[ \t]*```ya?ml[^\n]*\n(.*?)^[ \t]*```")
	changesKeyRE = regexp.MustCompile(`(?m)^[ \t]*changes:[ \t]*(#.*)?$`)
	versionOneRE = regexp.MustCompile(`(?m)^[ \t]*version:[ \t]*1\b`)
	versionedRE  = regexp.MustCompile(`(?m)^version:`)
)

// TestNoDocumentedDeclarationUsesVersion1: a version 1 file publishes every
// change that does not say otherwise, so nothing forge documents or scaffolds
// may show one for a person to copy. Every complete example also parses.
func TestNoDocumentedDeclarationUsesVersion1(t *testing.T) {
	root := filepath.Join("..", "..")
	examples := 0
	for _, dir := range []string{"docs", filepath.Join("internal", "templates")} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			// A scaffolded declaration: the whole file is one.
			if strings.HasPrefix(d.Name(), FileName) {
				if versionOneRE.Match(data) {
					t.Errorf("%s scaffolds a version 1 declaration: use version: %d", path, Version)
				}
				return nil
			}
			if !strings.HasSuffix(path, ".md") && !strings.HasSuffix(path, ".tmpl") {
				return nil
			}
			for _, m := range yamlFenceRE.FindAllStringSubmatch(string(data), -1) {
				example := m[1]
				if !changesKeyRE.MatchString(example) {
					continue // another file's YAML
				}
				if versionOneRE.MatchString(example) {
					t.Errorf("%s shows a version 1 changes.yaml: use version: %d, and public: true only on a change a browser reads:\n%s", path, Version, example)
					continue
				}
				if versionedRE.MatchString(example) {
					examples++
					if _, err := Parse(path, []byte(example)); err != nil {
						t.Errorf("a documented example does not parse: %v", err)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if examples == 0 {
		t.Fatal("found no documented changes.yaml example: the walk or the fence pattern is broken")
	}
}
