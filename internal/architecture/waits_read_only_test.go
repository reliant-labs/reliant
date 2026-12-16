package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// ─── a wait only reads ─────────────────────────────────────────────────────
//
// A wait's conditions are evaluated in the worker, for days, as the chat
// owner, on events any tenant can cause (design: wait_for, §9). They are
// read-only by construction: internal/waits/... reaches GitHub through the
// conditions.GitHubReader port only, whose one implementation
// (internal/waits/ghread) issues GETs and nothing else.
//
// This guard holds every non-test file under internal/waits to that:
//
//   - no import of a write-capable GitHub client or token minter (writesWith);
//   - every http.NewRequest[WithContext] names the GET method, spelled
//     http.MethodGet or "GET" (a variable could be anything);
//   - no other http.Method* constant, no http.Post / http.PostForm, and no
//     assignment to a request's Method field.
func TestWaitsOnlyReadGitHub(t *testing.T) {
	t.Parallel()

	writesWith := map[string]string{
		reliantModule + "/internal/integrations/ghdelegated": "acts on GitHub as a run's owner, writes included",
		reliantModule + "/internal/integrations/httpaction":  "runs catalog actions, writes included",
		reliantModule + "/internal/integrations/ghmerge":     "merges pull requests",
		reliantModule + "/internal/mergequeue/ghrest":        "the merge queue's writing GitHub client",
		reliantModule + "/internal/mergequeue/queuetoken":    "mints the Queue App's installation tokens",
		reliantModule + "/internal/gitcredentialclient":      "mints installation tokens; reads use ghaccess.TokenSource",
		"github.com/google/go-github":                        "a full GitHub client, writes included",
		reliantModule + "/internal/controlplane":             "the control-plane client, writes included; releases are read through conditions.ReleaseReader",
	}
	repo := root(t)
	for imp := range writesWith {
		if rel, ok := strings.CutPrefix(imp, reliantModule+"/"); ok {
			if _, err := os.Stat(filepath.Join(repo, rel)); err != nil {
				t.Errorf("writesWith names %s, which no longer exists: remove or rename it", imp)
			}
		}
	}

	fset := token.NewFileSet()
	requests := 0
	err := filepath.WalkDir(filepath.Join(repo, "internal", "waits"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(repo, path)
		rel = filepath.ToSlash(rel)
		at := func(n ast.Node) string { return rel + ":" + strconv.Itoa(fset.Position(n.Pos()).Line) }

		httpName := ""
		for _, spec := range file.Imports {
			imp, _ := strconv.Unquote(spec.Path.Value)
			for bad, why := range writesWith {
				if imp == bad || strings.HasPrefix(imp, bad+"/") {
					t.Errorf("%s imports %s (%s): a wait only reads, through conditions.GitHubReader", at(spec), imp, why)
				}
			}
			if imp == "net/http" {
				httpName = "http"
				if spec.Name != nil {
					httpName = spec.Name.Name
				}
			}
		}
		if httpName == "" {
			return nil
		}
		isHTTP := func(e ast.Expr) (string, bool) {
			sel, ok := e.(*ast.SelectorExpr)
			if !ok {
				return "", false
			}
			x, ok := sel.X.(*ast.Ident)
			if !ok || x.Name != httpName {
				return "", false
			}
			return sel.Sel.Name, true
		}
		isGET := func(e ast.Expr) bool {
			if name, ok := isHTTP(e); ok {
				return name == "MethodGet"
			}
			lit, ok := e.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return false
			}
			s, _ := strconv.Unquote(lit.Value)
			return s == "GET"
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				name, ok := isHTTP(n.Fun)
				if !ok {
					return true
				}
				method := -1
				switch name {
				case "NewRequest":
					method = 0
				case "NewRequestWithContext":
					method = 1
				case "Post", "PostForm":
					t.Errorf("%s calls http.%s: a wait only reads", at(n), name)
				}
				if method >= 0 {
					requests++
					if len(n.Args) <= method || !isGET(n.Args[method]) {
						t.Errorf("%s builds a request whose method is not http.MethodGet: a wait only reads", at(n))
					}
				}
			case *ast.SelectorExpr:
				if name, ok := isHTTP(n); ok && strings.HasPrefix(name, "Method") && name != "MethodGet" && name != "MethodHead" {
					t.Errorf("%s names http.%s: a wait only reads", at(n), name)
				}
			case *ast.AssignStmt:
				for _, lhs := range n.Lhs {
					if sel, ok := lhs.(*ast.SelectorExpr); ok && sel.Sel.Name == "Method" {
						t.Errorf("%s assigns a request's Method: a wait only reads", at(n))
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if requests == 0 {
		t.Fatal("found no http.NewRequest under internal/waits: the guard no longer sees the reader; update it")
	}
}
