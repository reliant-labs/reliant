package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The daemon's git and gh calls go through gitutil (Command, CommandEnv,
// IndexCommand, GHCommand), which keeps them to the programs the user's own git
// config names. A call made with os/exec does not, so each one left is listed
// here with how many the file makes and why it need not. Adding one means
// showing the same for it.
//
// It sees a program named by a literal. mergequeue/gitport names git by a
// variable; it runs with a config of its own in the daemon's bare repositories.
func TestGitRunsThroughGitutil(t *testing.T) {
	t.Parallel()

	audited := map[string]struct {
		calls int
		why   string
	}{
		"cmd/reliant/cmd/daemon_instance.go":                        {1, "a CLI command a person runs in their own checkout"},
		"cmd/reliant/cmd/workflow_trigger_breaks.go":                {1, "a CLI command a person runs in their own checkout"},
		"internal/gitutil/own.go":                                   {7, "makes the calls, and reads the config they are built from"},
		"internal/mergequeue/candidate/git.go":                      {1, "HermeticEnv, in the daemon's own bare repository"},
		"internal/mergequeue/candidate/prune.go":                    {1, "HermeticEnv, in the daemon's own bare repository"},
		"internal/mergequeue/fakegithub/git.go":                     {1, "test support"},
		"internal/mergequeue/gaterun/gatehost/fetch.go":             {1, "in a directory the runner has just made empty"},
		"internal/toolexec/daemonruntime/cmd_git.go":                {1, "clone reads no config of a repository around its working directory"},
		"internal/toolexec/daemonruntime/git_credential.go":         {4, "git config only, which starts no program"},
		"internal/toolexec/daemonruntime/git_recovery_transport.go": {1, "an environment of its own, hooks off, and the source's config checked first"},
		"internal/toolexec/toolexectest/stub.go":                    {1, "test support"},
		"internal/worktreereclaim/recovery_restore.go":              {1, "an environment of its own, hooks off, and the destination's config checked first"},
	}
	repo := root(t)
	fset := token.NewFileSet()
	found := map[string][]int{}
	for _, dir := range []string{"internal", "cmd", "pkg"} {
		err := filepath.WalkDir(filepath.Join(repo, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" || d.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, "_gen.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(repo, path)
			if lines := directGitCalls(fset, file); len(lines) > 0 {
				found[filepath.ToSlash(rel)] = lines
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for rel, lines := range found {
		if want := audited[rel].calls; len(lines) > want {
			t.Errorf("%s runs git or gh with os/exec at lines %v; this test lists %d. Use gitutil.Command, CommandEnv, IndexCommand or GHCommand, or list it here with the reason it need not.", rel, lines, want)
		}
	}
	for rel, a := range audited {
		if len(found[rel]) < a.calls {
			t.Errorf("%s is listed with %d direct git calls and makes %d; correct the list", rel, a.calls, len(found[rel]))
		}
	}
}

// directGitCalls are the lines where file builds a git or gh command with
// os/exec.
func directGitCalls(fset *token.FileSet, file *ast.File) []int {
	pkg := ""
	for _, imp := range file.Imports {
		if p, _ := strconv.Unquote(imp.Path.Value); p == "os/exec" {
			pkg = "exec"
			if imp.Name != nil {
				pkg = imp.Name.Name
			}
		}
	}
	var lines []int
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if id, ok := sel.X.(*ast.Ident); !ok || pkg == "" || id.Name != pkg {
			return true
		}
		program := map[string]int{"Command": 0, "CommandContext": 1}
		i, ok := program[sel.Sel.Name]
		if !ok || i >= len(call.Args) {
			return true
		}
		if lit, ok := call.Args[i].(*ast.BasicLit); ok && (lit.Value == `"git"` || lit.Value == `"gh"`) {
			lines = append(lines, fset.Position(call.Pos()).Line)
		}
		return true
	})
	return lines
}

func TestDirectGitCallsCheckerFlagsEveryCallShape(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		src  string
		want int
	}{
		"Command":         {"package p\nimport \"os/exec\"\nfunc f() { _ = exec.Command(\"git\", \"status\") }", 1},
		"CommandContext":  {"package p\nimport \"os/exec\"\nfunc f() { _ = exec.CommandContext(ctx,\n\"gh\", args...) }", 1},
		"renamed import":  {"package p\nimport x \"os/exec\"\nfunc f() { _ = x.Command(\"git\") }", 1},
		"another program": {"package p\nimport \"os/exec\"\nfunc f() { _ = exec.Command(\"go\", \"git\") }", 0},
		"another package": {"package p\nimport \"x/exec\"\nfunc f() { _ = exec.Command(\"git\") }", 0},
		"gitutil":         {"package p\nimport \"x/gitutil\"\nfunc f() { _ = gitutil.Command(ctx, dir, \"git\") }", 0},
	} {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "x.go", tc.src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := directGitCalls(fset, file); len(got) != tc.want {
			t.Errorf("%s: want %d call(s), got lines %v", name, tc.want, got)
		}
	}
}
