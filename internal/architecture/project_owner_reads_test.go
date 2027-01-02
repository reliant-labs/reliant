package architecture

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// A run acts as its chat's owner (authz.ChatMayUseMachine).
//
// Nothing under internal/workflow/runtime reads a
// project's .UserID: the person a tool, machine, checkout or workspace is used
// as is the chat's UserID, and whether the chat may use a machine for the
// project is the one function's to say. Nor does internal/repo, whose
// discovery acts as the user it is given.

// ownerKeyedWrites are reads that key a write of the project's own row, and
// name nobody who acts.
var ownerKeyedWrites = map[string]int{"internal/repo/adopt.go:AdoptFromDaemon": 1}

func TestRunsActAsTheChatsOwner(t *testing.T) {
	t.Parallel()

	repo := root(t)
	fset := token.NewFileSet()
	ix := newProjectTypeIndex()
	reads := map[string]int{}
	var runtimeFiles int
	index := func(top string, judge bool) {
		dir := filepath.Join(repo, top)
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && d.Name() == "testdata" {
				return filepath.SkipDir
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(repo, path)
			if err != nil {
				return err
			}
			if judge {
				runtimeFiles++
				ix.projectFieldReads(file, filepath.ToSlash(rel), "UserID", reads)
			} else {
				ix.indexProjectTypes(file, filepath.ToSlash(rel))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// What a value is comes from every declaration, the stores' among them.
	index("internal", false)
	index("internal/workflow/runtime", true)
	index("internal/repo", true)
	if runtimeFiles == 0 {
		t.Fatal("the guard read no file")
	}

	var problems []string
	for key, allowed := range ownerKeyedWrites {
		if reads[key] < allowed {
			problems = append(problems, fmt.Sprintf("ownerKeyedWrites allows %s %d read(s) and it has %d: remove the entry", key, allowed, reads[key]))
		}
	}
	for key, n := range reads {
		if n == ownerKeyedWrites[key] {
			continue
		}
		problems = append(problems, fmt.Sprintf("%s reads a project's .UserID %d time(s): act as the user who is acting (a run: chat.UserID); "+
			"authz.ChatMayUseMachine says whether a chat may use a machine for the project", key, n))
	}
	sort.Strings(problems)
	for _, p := range problems {
		t.Error(p)
	}
}

func TestProjectUserIDReads(t *testing.T) {
	t.Parallel()
	src := `package x
import "github.com/acme/app/internal/db"
type Reads interface { GetProject(id string) (*db.Project, error) }
func a(r Reads, existing *db.Project, chat *C) {
	got, _ := r.GetProject("x")
	send(got.UserID, existing.UserID, tec.project.UserID, chat.UserID, got.Path)
}
`
	file, err := parser.ParseFile(token.NewFileSet(), "internal/x/x.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	ix := newProjectTypeIndex()
	ix.indexProjectTypes(file, "internal/x/x.go")
	got := map[string]int{}
	ix.projectFieldReads(file, "internal/x/x.go", "UserID", got)
	if want := map[string]int{"internal/x/x.go:a": 3}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("reads = %v, want %v: the three projects' and not the chat's", got, want)
	}
}
