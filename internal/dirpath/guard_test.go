package dirpath

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/repowalk"
)

// projectRootNames are the names forge's code gives the project's directory.
var projectRootNames = []string{"projectDir", "projectRoot", "root", "rootDir"}

// notAProject lists the walks of a directory by one of those names that is never
// the project's own.
var notAProject = map[string]string{
	"internal/cli/cache_seed.go cacheSeedModules":                          "an export forge made",
	"internal/cli/debug/start.go hasSubcommand":                            "a package directory",
	"internal/cli/generate_orm.go hasProtoFilesInDir":                      "a proto directory",
	"internal/cli/generate_watch.go addWatchDirs":                          "proto/",
	"internal/cli/lint/lint_create_nullability.go protoSubdirsWithFiles":   "proto/",
	"internal/cli/storage_site_need.go treeBytes":                          "a build's output",
	"internal/codegen/descriptor_dir.go pruneDescriptorDir":                "a directory under gen/",
	"internal/codemod/configproto.go allGenerated":                         "a directory under gen/",
	"internal/codemod/internalpackages.go removeEmptyTree":                 "a directory the codemod emptied",
	"internal/generator/frontend_webruntime_devlink_dist.go newestModTime": "a package's src or dist",
	"internal/linter/forgeconv/forgeconv.go LintProtoTreeOpts":             "proto/",
	"internal/pkgguard/pkgguard.go Scan":                                   "forge's own tree, in tests",
	"internal/shellrun/grep_tree.go grepTree":                              "grep's operand, which grep does not follow",
	"internal/skillcatalog/catalog.go listDiskSkills":                      "a skills directory",
}

// filepath.WalkDir finds nothing in a project whose directory is a link, and a
// lint that walks nothing passes. This reads names, not types: a project's
// directory by another name gets by.
func TestProjectRootIsWalkedThroughDirpath(t *testing.T) {
	t.Parallel()
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	unused := map[string]bool{}
	for k := range notAProject {
		unused[k] = true
	}
	fset := token.NewFileSet()
	err = repowalk.WalkDir(repo, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(repo, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel != "." && !strings.Contains(rel, "/") && !slices.Contains([]string{"cli", "cmd", "internal", "pkg"}, rel) ||
				d.Name() == "testdata" || d.Name() == "node_modules" || rel == "internal/dirpath" || rel == "internal/repowalk" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !strings.Contains(string(src), "filepath.Walk") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			for _, call := range bareRootWalks(fn) {
				key := rel + " " + fn.Name.Name
				if _, ok := notAProject[key]; ok {
					delete(unused, key)
					continue
				}
				t.Errorf("%s:%d: %s walks the project's directory with filepath, which finds nothing when it is a link. Fix: dirpath.WalkDir (or dirpath.Walk); a directory that is never the project's goes in notAProject",
					rel, fset.Position(call.Pos()).Line, fn.Name.Name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for k := range unused {
		t.Errorf("notAProject lists %q, which has no such walk", k)
	}
}

// bareRootWalks returns fn's filepath walks of a variable or field named as a
// project's directory, unless fn itself set it to a path below another.
func bareRootWalks(fn *ast.FuncDecl) []*ast.CallExpr {
	joined := map[string]bool{}
	var calls []*ast.CallExpr
	ast.Inspect(fn, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			for i, l := range n.Lhs {
				if id, ok := l.(*ast.Ident); ok && i < len(n.Rhs) && isFilepathCall(n.Rhs[i], "Join") {
					joined[id.Name] = true
				}
			}
		case *ast.CallExpr:
			if !isFilepathCall(n, "WalkDir", "Walk") || len(n.Args) == 0 {
				return true
			}
			var name string
			switch arg := n.Args[0].(type) {
			case *ast.Ident:
				name = arg.Name
			case *ast.SelectorExpr:
				name = strings.ToLower(arg.Sel.Name[:1]) + arg.Sel.Name[1:]
			}
			if slices.Contains(projectRootNames, name) && !joined[name] {
				calls = append(calls, n)
			}
		}
		return true
	})
	return calls
}

func isFilepathCall(e ast.Expr, names ...string) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || !slices.Contains(names, sel.Sel.Name) {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "filepath"
}
