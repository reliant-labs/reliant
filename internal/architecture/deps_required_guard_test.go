package architecture

import (
	"archive/tar"
	"bytes"
	"cmp"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// ─── every construction of a service sets every required Deps field ───────
//
// A pull request adds a field to a service's Deps struct and wires every
// construction the merge gate runs: the affected packages' tests under
// -short. The constructions it does not run are left without the field: a
// slow test (testkit.Slow, or a testing.Short skip), a test behind a build tag
// (e2e, replayfixtures, integration) and the harnesses those tests share. The
// merge gate compiles them (scripts/test-build.sh) and they compile, because a
// missing field is a zero value, not an error. Main then goes red at the
// release gate with a nil dereference deep in the service:
//
//   - #3368 made chat.Deps.Chats and threads.Deps.Chats required; the e2e
//     stories harness, TestInterruptThread_ReadsOnlyLiveCalls (slow) and
//     replaytest's generate_interrupt (replayfixtures) did not set them
//     (fixed by #3589).
//   - #3599 added launch.Deps.Chats; TestReconcilerRecoversAFireStuckPending
//     (DB-backed, skipped under -short) did not set it (fixed by #3605).
//
// This test reads the source, so it sees every construction whatever its
// build tags and however slow its test is, and runs on every Go change
// (test-affected selects packages that walk every Go file). It reports only
// missing fields added relative to the queue base, so unrelated queued changes
// cannot fail this PR. A field is required unless marked `// forge:optional-dep`
// (forge's convention: an optional dep's consumer handles nil).
// Every composite literal of a Deps type
// outside its own package, and every one passed to a call inside it (directly
// or through local bindings and the returns of bare, package-qualified and method helpers), must name each required field. A literal inside the
// package that builds a Service by hand (`&Service{deps: Deps{Repo: r}}`) is
// a unit test of one method and is not judged.
//
// So a new Deps field is required everywhere at once: wire it at every
// construction this test names, or mark it `// forge:optional-dep` (its
// consumer must then handle nil), in the pull request that adds it.

func TestEveryConstructionSetsEveryRequiredDepsField(t *testing.T) {
	t.Parallel()

	repo := root(t)
	module := modulePath(t, repo)
	files := map[string][]byte{}
	err := filepath.WalkDir(repo, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p == repo {
				return nil
			}
			switch d.Name() {
			case ".git", "node_modules", "testdata", "vendor", "dist", ".reliant", ".forge":
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(p, "go.mod")); err == nil {
				return filepath.SkipDir // another module
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if !strings.Contains(string(src), "Deps") {
			return nil
		}
		rel, err := filepath.Rel(repo, p)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = src
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", repo, err)
	}

	findings, err := missingDepsFields(module, files)
	if err != nil {
		t.Fatal(err)
	}
	// Read the baseline through git, not the live main checkout.
	base, unavailable, err := resolveDepsGuardBase(repo, os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if unavailable != "" {
		t.Skipf("skip: %s, so the guard cannot read the baseline it compares against. Set DEPS_GUARD_BASE=<rev>, or run `task test` in a full clone with origin/main fetched.", unavailable)
	}
	baseline := map[string][]byte{}
	archive := tar.NewReader(bytes.NewReader(depsGit(t, repo, "archive", base)))
	for {
		header, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		// Use exactly the live walk's input set (including build-tagged files).
		if _, ok := files[header.Name]; !ok {
			continue
		}
		src, err := io.ReadAll(archive)
		if err != nil {
			t.Fatal(err)
		}
		baseline[header.Name] = src
	}
	previous, err := missingDepsFields(module, baseline)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range newDepsFindings(findings, previous) {
		t.Errorf("%s builds %s.Deps without %s (new relative to %s). Set every required dep, including in slow and build-tagged tests, or mark the field // forge:optional-dep if its consumer handles nil.",
			f.pos, path.Base(f.pkgDir), strings.Join(f.missing, ", "), base)
	}
}

func depsGit(t *testing.T, repo string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = repo
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

// Compare counts per file, type and field rather than line numbers, which move
// on unrelated edits. A new required field is absent from the baseline and
// therefore still checks every existing construction, not just edited files.
func newDepsFindings(current, baseline []depsFinding) []depsFinding {
	key := func(f depsFinding, field string) string { return f.file + " " + f.pkgDir + "." + field }
	remaining := map[string]int{}
	for _, f := range baseline {
		for _, field := range f.missing {
			remaining[key(f, field)]++
		}
	}
	var out []depsFinding
	for _, f := range current {
		var added []string
		for _, field := range f.missing {
			k := key(f, field)
			if remaining[k] > 0 {
				remaining[k]--
			} else {
				added = append(added, field)
			}
		}
		if len(added) > 0 {
			f.missing = added
			out = append(out, f)
		}
	}
	return out
}

// depsGuardBase is the revision the guard's baseline is read at, from the
// environment: DEPS_GUARD_BASE when set; in a GitHub merge group HEAD^1, the
// queue base; in a Reliant merge queue gate, whose checkout has no
// origin/main, the batch's base, GATE_BASE (or CI_BASE). "" means the
// branch's merge base with origin/main.
func depsGuardBase(getenv func(string) string) string {
	if base := getenv("DEPS_GUARD_BASE"); base != "" {
		return base
	}
	if getenv("GITHUB_EVENT_NAME") == "merge_group" {
		return "HEAD^1"
	}
	return cmp.Or(getenv("GATE_BASE"), getenv("CI_BASE"))
}

// resolveDepsGuardBase is the commit the baseline is read at: depsGuardBase's
// explicit revision when the environment names one, else the merge base of
// origin/main and HEAD. When the host cannot provide that history (not a git
// checkout, no origin/main ref, or a shallow clone missing the commit) it
// returns why in unavailable, and the guard skips: a missing resource, not a
// finding. Anything else that fails to resolve, in a full clone, is an error.
func resolveDepsGuardBase(repo string, getenv func(string) string) (base, unavailable string, err error) {
	out, err := depsGitOutput(repo, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return "", fmt.Sprintf("git history is unavailable (%s is not a git checkout: %v)", repo, err), nil
	}
	shallow := strings.TrimSpace(out) == "true"

	if base = depsGuardBase(getenv); base != "" {
		if _, err := depsGitOutput(repo, "rev-parse", "--verify", "--quiet", base+"^{commit}"); err != nil {
			if shallow {
				return "", fmt.Sprintf("git history is unavailable (shallow clone has no commit %s)", base), nil
			}
			return "", "", fmt.Errorf("deps guard baseline %q is not a commit: %w", base, err)
		}
		return base, "", nil
	}

	if _, err := depsGitOutput(repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/main^{commit}"); err != nil {
		return "", "the origin/main ref is unavailable", nil
	}
	out, err = depsGitOutput(repo, "merge-base", "origin/main", "HEAD")
	if err != nil {
		if shallow {
			return "", "git history is unavailable (shallow clone: no merge base of origin/main and HEAD)", nil
		}
		return "", "", fmt.Errorf("git merge-base origin/main HEAD: %w", err)
	}
	return strings.TrimSpace(out), "", nil
}

// depsGitOutput runs git in repo and returns its stdout; a failure carries
// git's stderr. GIT_DIR and its kin are dropped so a git hook's environment
// cannot point the command at another repository than repo.
func depsGitOutput(repo string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = repo
	for _, kv := range os.Environ() {
		switch k, _, _ := strings.Cut(kv, "="); k {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY":
		default:
			cmd.Env = append(cmd.Env, kv)
		}
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// The guard skips only when the host lacks the history; a base it can resolve
// is used, and an explicit base that is not a commit in a full clone fails.
func TestResolveDepsGuardBaseSkipsOnlyWithoutHistory(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("skip: git is not installed")
	}
	dir := t.TempDir()
	run := func(d string, args ...string) string {
		t.Helper()
		out, err := depsGitOutput(d, append([]string{
			"-c", "user.name=t", "-c", "user.email=t@example.com",
			"-c", "init.defaultBranch=main", "-c", "commit.gpgsign=false",
		}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	// upstream: c1 ← c2 on main, and c1 ← f1 on feature.
	upstream := filepath.Join(dir, "upstream")
	if err := os.Mkdir(upstream, 0o755); err != nil {
		t.Fatal(err)
	}
	run(upstream, "init", "-q")
	run(upstream, "commit", "-q", "--allow-empty", "-m", "c1")
	c1 := run(upstream, "rev-parse", "HEAD")
	run(upstream, "commit", "-q", "--allow-empty", "-m", "c2")
	run(upstream, "checkout", "-q", "-b", "feature", c1)
	run(upstream, "commit", "-q", "--allow-empty", "-m", "f1")
	url := "file://" + filepath.ToSlash(upstream)

	full := filepath.Join(dir, "full")
	run(dir, "clone", "-q", "--branch", "feature", url, full)
	// The fixer's checkout: the PR branch and origin/main, one commit each.
	shallow := filepath.Join(dir, "shallow")
	run(dir, "clone", "-q", "--depth", "1", "--branch", "feature", url, shallow)
	run(shallow, "fetch", "-q", "--depth", "1", "origin", "main:refs/remotes/origin/main")
	noOrigin := filepath.Join(dir, "no-origin")
	run(dir, "clone", "-q", "--branch", "feature", url, noOrigin)
	run(noOrigin, "update-ref", "-d", "refs/remotes/origin/main")
	notGit := filepath.Join(dir, "not-git")
	if err := os.Mkdir(notGit, 0o755); err != nil {
		t.Fatal(err)
	}

	env := func(kv ...string) func(string) string {
		return func(k string) string {
			for i := 0; i+1 < len(kv); i += 2 {
				if kv[i] == k {
					return kv[i+1]
				}
			}
			return ""
		}
	}
	for _, tc := range []struct {
		name, repo  string
		getenv      func(string) string
		wantBase    string
		unavailable string // substring of the skip reason; "" means resolved
		wantErr     bool
	}{
		{name: "full clone merge base", repo: full, getenv: env(), wantBase: c1},
		{name: "full clone explicit base", repo: full, getenv: env("DEPS_GUARD_BASE", "HEAD^1"), wantBase: "HEAD^1"},
		{name: "full clone bad explicit base fails", repo: full, getenv: env("DEPS_GUARD_BASE", "no-such-rev"), wantErr: true},
		{name: "shallow clone without merge base", repo: shallow, getenv: env(), unavailable: "shallow clone: no merge base"},
		{name: "shallow clone without explicit base", repo: shallow, getenv: env("DEPS_GUARD_BASE", "HEAD^1"), unavailable: "shallow clone has no commit HEAD^1"},
		{name: "shallow clone with explicit base", repo: shallow, getenv: env("DEPS_GUARD_BASE", "HEAD"), wantBase: "HEAD"},
		{name: "no origin/main ref", repo: noOrigin, getenv: env(), unavailable: "origin/main ref is unavailable"},
		{name: "not a git checkout", repo: notGit, getenv: env(), unavailable: "not a git checkout"},
	} {
		base, unavailable, err := resolveDepsGuardBase(tc.repo, tc.getenv)
		switch {
		case tc.wantErr:
			if err == nil {
				t.Errorf("%s: got base %q, skip %q, want an error", tc.name, base, unavailable)
			}
		case err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.unavailable != "":
			if !strings.Contains(unavailable, tc.unavailable) || base != "" {
				t.Errorf("%s: got base %q, skip %q, want a skip naming %q", tc.name, base, unavailable, tc.unavailable)
			}
		case unavailable != "" || base != tc.wantBase:
			t.Errorf("%s: got base %q, skip %q, want base %q", tc.name, base, unavailable, tc.wantBase)
		}
	}
}

func TestDepsGuardBaseHonoursTheQueueBase(t *testing.T) {
	for _, tc := range []struct {
		env  map[string]string
		want string
	}{
		{nil, ""},
		{map[string]string{"GATE_BASE": "g"}, "g"},
		{map[string]string{"CI_BASE": "c"}, "c"},
		{map[string]string{"GATE_BASE": "g", "CI_BASE": "c"}, "g"},
		{map[string]string{"GITHUB_EVENT_NAME": "merge_group", "GATE_BASE": "g"}, "HEAD^1"},
		{map[string]string{"DEPS_GUARD_BASE": "d", "GITHUB_EVENT_NAME": "merge_group", "GATE_BASE": "g"}, "d"},
	} {
		if got := depsGuardBase(func(k string) string { return tc.env[k] }); got != tc.want {
			t.Errorf("depsGuardBase(%v) = %q, want %q", tc.env, got, tc.want)
		}
	}
}

func TestDepsGuardIgnoresQueueBaselineButFindsRegressions(t *testing.T) {
	files := map[string][]byte{
		"svc/service.go":     []byte("package svc; type Deps struct { Repo any }; func New(Deps) {}"),
		"svc/queued_test.go": []byte("package svc; func queued() { New(Deps{}) }"),
	}
	baseline, err := missingDepsFields("example", files)
	if err != nil {
		t.Fatal(err)
	}
	if got := newDepsFindings(baseline, baseline); len(got) != 0 {
		t.Fatalf("unrelated queued construction failed: %v", got)
	}
	files["svc/new_test.go"] = []byte("//go:build integration\npackage svc; func added() { New(Deps{}) }")
	current, err := missingDepsFields("example", files)
	if err != nil {
		t.Fatal(err)
	}
	if got := newDepsFindings(current, baseline); len(got) != 1 || got[0].file != "svc/new_test.go" {
		t.Fatalf("new tagged construction not detected: %v", got)
	}
	delete(files, "svc/new_test.go")
	files["svc/service.go"] = []byte("package svc; type Deps struct { Repo any; Chats any }; func New(Deps) {}")
	current, err = missingDepsFields("example", files)
	if err != nil {
		t.Fatal(err)
	}
	if got := newDepsFindings(current, baseline); len(got) != 1 || strings.Join(got[0].missing, ",") != "Chats" {
		t.Fatalf("new field must check unchanged constructions: %v", got)
	}
}

// depsFinding is one Deps literal that leaves required fields unset.
type depsFinding struct {
	file    string   // module-relative file of the literal
	pos     string   // file:line of the literal
	pkgDir  string   // module-relative directory of the package declaring Deps
	missing []string // required fields it does not name, in declaration order
}

// depsStruct is a package's Deps struct: its fields in order, and which are
// marked `// forge:optional-dep`.
type depsStruct struct {
	fields   []string
	optional map[string]bool
}

// missingDepsFields finds, in files (module-relative path → source), every
// Deps literal that leaves a required field unset. Pure, so the rule itself
// is tested on fixtures (TestMissingDepsFieldsFindsTheShapesThatReddenedMain).
func missingDepsFields(module string, files map[string][]byte) ([]depsFinding, error) {
	fset := token.NewFileSet()
	parsed := map[string]*ast.File{}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		f, err := parser.ParseFile(fset, name, files[name], parser.ParseComments)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", name, err)
		}
		parsed[name] = f
	}

	// The Deps structs, keyed by the import path of their package.
	structs := map[string]*depsStruct{}
	for _, name := range names {
		f := parsed[name]
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, spec := range gd.Specs {
				ts := spec.(*ast.TypeSpec)
				st, ok := ts.Type.(*ast.StructType)
				if !ok || ts.Name.Name != "Deps" {
					continue
				}
				ds := &depsStruct{optional: map[string]bool{}}
				for _, field := range st.Fields.List {
					optional := field.Doc != nil && strings.Contains(field.Doc.Text(), "forge:optional-dep")
					for _, n := range fieldNames(field) {
						ds.fields = append(ds.fields, n)
						if optional {
							ds.optional[n] = true
						}
					}
				}
				structs[importPath(module, name)] = ds
			}
		}
	}

	toCall := depsLiteralsReachingCalls(module, parsed)
	var out []depsFinding
	for _, name := range names {
		f := parsed[name]
		self := importPath(module, name)
		imports := fileImports(f)
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			var decl string
			switch typ := lit.Type.(type) {
			case *ast.Ident:
				if typ.Name != "Deps" || !toCall[lit] {
					return true
				}
				decl = self
			case *ast.SelectorExpr:
				x, ok := typ.X.(*ast.Ident)
				if !ok || typ.Sel.Name != "Deps" {
					return true
				}
				decl = imports[x.Name]
			default:
				return true
			}
			ds := structs[decl]
			if ds == nil || decl == "" {
				return true
			}
			set := map[string]bool{}
			for _, elt := range lit.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					return true // positional: every field is named by construction
				}
				if id, ok := kv.Key.(*ast.Ident); ok {
					set[id.Name] = true
				}
			}
			var missing []string
			for _, field := range ds.fields {
				if ds.optional[field] || set[field] {
					continue
				}
				if decl != self && !ast.IsExported(field) {
					continue // another package cannot set it
				}
				missing = append(missing, field)
			}
			if len(missing) > 0 {
				p := fset.Position(lit.Pos())
				out = append(out, depsFinding{
					file:    name,
					pos:     fmt.Sprintf("%s:%d", p.Filename, p.Line),
					pkgDir:  strings.TrimPrefix(strings.TrimPrefix(decl, module), "/"),
					missing: missing,
				})
			}
			return true
		})
	}
	return out, nil
}

// depsLiteralsReachingCalls follows local bindings and helper return values.
// Index package functions across files too: parser object links are file-local.
// A helper may be called bare (`New(makeDeps())`), qualified by its package
// (`New(launch.MakeDeps())`, resolved through the calling file's imports) or as a
// method (`New(f.deps())`). Without type information a method's receiver is
// unknown, so a method call follows every method of that name whose results
// include the package's own Deps (`Deps` or `*Deps`). Visited expressions bound
// recursive helpers and cyclic aliases; nested function bodies are inspected only
// when called, not as returns of their enclosing helper.
func depsLiteralsReachingCalls(module string, files map[string]*ast.File) map[*ast.CompositeLit]bool {
	// helper is a function or method declaration with the package and the
	// imports of the file declaring it, which its return values resolve in.
	type helper struct {
		decl    *ast.FuncDecl
		pkg     string
		imports map[string]string
	}
	functions := map[string]helper{} // "<import path>.<name>"
	methods := map[string][]helper{} // "<name>", Deps-returning methods only
	for name, f := range files {
		pkg, imports := importPath(module, name), fileImports(f)
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			h := helper{decl: fn, pkg: pkg, imports: imports}
			if fn.Recv == nil {
				functions[pkg+"."+fn.Name.Name] = h
			} else if returnsDeps(fn) {
				methods[fn.Name.Name] = append(methods[fn.Name.Name], h)
			}
		}
	}
	toCall := map[*ast.CompositeLit]bool{}
	seen := map[ast.Expr]bool{}
	var follow func(ast.Expr, string, map[string]string)
	returns := func(body *ast.BlockStmt, pkg string, imports map[string]string) {
		if body == nil {
			return
		}
		ast.Inspect(body, func(n ast.Node) bool {
			if _, nested := n.(*ast.FuncLit); nested {
				return false
			}
			if ret, ok := n.(*ast.ReturnStmt); ok {
				for _, result := range ret.Results {
					follow(result, pkg, imports)
				}
			}
			return true
		})
	}
	follow = func(expr ast.Expr, pkg string, imports map[string]string) {
		if expr == nil || seen[expr] {
			return
		}
		seen[expr] = true
		switch e := expr.(type) {
		case *ast.CompositeLit:
			toCall[e] = true
		case *ast.UnaryExpr:
			follow(e.X, pkg, imports)
		case *ast.ParenExpr:
			follow(e.X, pkg, imports)
		case *ast.CallExpr:
			follow(e.Fun, pkg, imports)
		case *ast.FuncLit:
			returns(e.Body, pkg, imports)
		case *ast.SelectorExpr:
			// A package-qualified helper: the qualifier is an import of this file
			// (and not a local name that shadows it).
			if x, ok := e.X.(*ast.Ident); ok && x.Obj == nil {
				if p, ok := imports[x.Name]; ok {
					if h, ok := functions[p+"."+e.Sel.Name]; ok {
						returns(h.decl.Body, h.pkg, h.imports)
					}
					return
				}
			}
			for _, h := range methods[e.Sel.Name] {
				returns(h.decl.Body, h.pkg, h.imports)
			}
		case *ast.Ident:
			if e.Obj == nil {
				if h, ok := functions[pkg+"."+e.Name]; ok {
					returns(h.decl.Body, h.pkg, h.imports)
				}
				return
			}
			switch d := e.Obj.Decl.(type) {
			case *ast.FuncDecl:
				returns(d.Body, pkg, imports)
			case *ast.AssignStmt:
				for _, rhs := range d.Rhs {
					follow(rhs, pkg, imports)
				}
			case *ast.ValueSpec:
				for _, value := range d.Values {
					follow(value, pkg, imports)
				}
			}
		}
	}
	for name, f := range files {
		pkg, imports := importPath(module, name), fileImports(f)
		ast.Inspect(f, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				for _, arg := range call.Args {
					follow(arg, pkg, imports)
				}
			}
			return true
		})
	}
	return toCall
}

// returnsDeps reports whether a function's results include its package's own
// Deps, by value or by pointer.
func returnsDeps(fn *ast.FuncDecl) bool {
	if fn.Type.Results == nil {
		return false
	}
	for _, field := range fn.Type.Results.List {
		typ := field.Type
		if star, ok := typ.(*ast.StarExpr); ok {
			typ = star.X
		}
		if id, ok := typ.(*ast.Ident); ok && id.Name == "Deps" {
			return true
		}
	}
	return false
}

// fileImports maps each import's local name in f to its import path.
func fileImports(f *ast.File) map[string]string {
	imports := map[string]string{}
	for _, im := range f.Imports {
		p, err := strconv.Unquote(im.Path.Value)
		if err != nil {
			continue
		}
		local := path.Base(p)
		if im.Name != nil {
			local = im.Name.Name
		}
		imports[local] = p
	}
	return imports
}

// fieldNames is a struct field's names; an embedded field's is its type's.
func fieldNames(field *ast.Field) []string {
	if len(field.Names) > 0 {
		out := make([]string, 0, len(field.Names))
		for _, n := range field.Names {
			out = append(out, n.Name)
		}
		return out
	}
	typ := field.Type
	if star, ok := typ.(*ast.StarExpr); ok {
		typ = star.X
	}
	switch t := typ.(type) {
	case *ast.Ident:
		return []string{t.Name}
	case *ast.SelectorExpr:
		return []string{t.Sel.Name}
	}
	return nil
}

// importPath is the import path of the package holding the module-relative
// file name.
func importPath(module, name string) string {
	dir := path.Dir(name)
	if dir == "." {
		return module
	}
	return module + "/" + dir
}

// modulePath reads the module path from repo's go.mod.
func modulePath(t *testing.T, repo string) string {
	t.Helper()
	for _, line := range strings.Split(readFile(t, filepath.Join(repo, "go.mod")), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.TrimSpace(rest)
		}
	}
	t.Fatalf("no module line in %s/go.mod", repo)
	return ""
}

// The shapes behind #3589 and #3605, on fixtures: a slow or build-tagged
// test that builds a service without a Deps field its pull request added.
func TestMissingDepsFieldsFindsTheShapesThatReddenedMain(t *testing.T) {
	t.Parallel()
	const module = "example.com/m"
	launchPkg := `package launch

type Deps struct {
	Store Store
	// Chats reads the chat a launch starts.
	Chats ChatReader
	// Pinner pins a chat. Nil pins nothing.
	// forge:optional-dep
	Pinner ChatPinner
	internal int
}

func New(d Deps) *Launcher { return nil }
`
	files := map[string][]byte{
		"internal/launch/launch.go": []byte(launchPkg),
		// #3605: a DB-backed test skipped under -short builds launch without
		// the Chats #3599 added.
		"internal/reconciliation/stranded_test.go": []byte(`package reconciliation

import "example.com/m/internal/launch"

func TestStuck(t *testing.T) {
	if testing.Short() { t.Skip("needs a database") }
	_ = launch.New(launch.Deps{Store: repo})
}
`),
		// #3589: an e2e-tagged harness, under an import alias.
		"e2e/stories/harness_test.go": []byte(`//go:build e2e

package stories

import l "example.com/m/internal/launch"

var deps = &l.Deps{Store: repo}
`),
		// Wired: Chats set, the optional Pinner and the unexported field left out.
		"internal/app/compose.go": []byte(`package app

import "example.com/m/internal/launch"

var _ = launch.New(launch.Deps{Store: repo, Chats: chats})
`),
		// Inside the package: New's literal is judged, a hand-built Service's is not.
		"internal/launch/launch_test.go": []byte(`package launch

var a = New(Deps{Store: s, Chats: c, internal: 1})
var b = New(Deps{Chats: c})
var c = &Launcher{deps: Deps{Store: s}}
func variable() {
	d := Deps{Store: s}
	New(d)
}
func wrapper(d Deps) { New(d) }
var wrapped = wrapper(Deps{Store: s})
func wiredVariable() {
	d := Deps{Store: s, Chats: c, internal: 1}
	New(d)
}
var fromHelper = New(makeDeps())
func makeDeps() Deps { return Deps{Store: s} }
var fromOtherFile = New(otherFileDeps())
var fromClosure = New(func() Deps { return Deps{Store: s} }())
var fromAlias = New(aliasDeps())
func aliasDeps() Deps { d := Deps{Store: s}; return d }
var recursive = New(recursiveDeps())
func recursiveDeps() Deps { if condition { return recursiveDeps() }; return Deps{Store: s} }
func unusedHelper() Deps { return Deps{Store: s} }
func wiredHelper() Deps { return Deps{Store: s, Chats: c, internal: 1} }
var wiredReturn = New(wiredHelper())
type fixture struct{}
func (fixture) deps() Deps { return Deps{Store: s} }
var fromMethod = New(fixture{}.deps())
func (*fixture) wiredDeps() *Deps { return &Deps{Store: s, Chats: c, internal: 1} }
var wiredMethod = New(*(&fixture{}).wiredDeps())
func (fixture) unusedDeps() Deps { return Deps{Store: s} }
`),
		"internal/launch/helpers_test.go": []byte(`package launch
func otherFileDeps() Deps { return Deps{Store: s} }
`),
		// Helpers of the launch package called package-qualified from another
		// package: MakeDeps reaches New, WiredDeps sets every field, and
		// UnusedDeps is never passed to a call.
		"internal/launch/factory.go": []byte(`package launch

func MakeDeps() Deps { return Deps{Store: s} }
func WiredDeps() Deps { return Deps{Store: s, Chats: c, internal: 1} }
func UnusedDeps() Deps { return Deps{Store: s} }
`),
		"internal/other/qualified_test.go": []byte(`package other

import ln "example.com/m/internal/launch"

var _ = ln.New(ln.MakeDeps())
var _ = ln.New(ln.WiredDeps())
`),
	}
	findings, err := missingDepsFields(module, files)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range findings {
		got[f.pos] = f.pkgDir + ": " + strings.Join(f.missing, ",")
	}
	want := map[string]string{
		"internal/reconciliation/stranded_test.go:7": "internal/launch: Chats",
		"e2e/stories/harness_test.go:7":              "internal/launch: Chats",
		"internal/launch/launch_test.go:4":           "internal/launch: Store,internal",
		"internal/launch/launch_test.go:7":           "internal/launch: Chats,internal",
		"internal/launch/launch_test.go:11":          "internal/launch: Chats,internal",
		"internal/launch/launch_test.go:17":          "internal/launch: Chats,internal",
		"internal/launch/launch_test.go:19":          "internal/launch: Chats,internal",
		"internal/launch/launch_test.go:21":          "internal/launch: Chats,internal",
		"internal/launch/launch_test.go:23":          "internal/launch: Chats,internal",
		"internal/launch/launch_test.go:28":          "internal/launch: Chats,internal",
		"internal/launch/helpers_test.go:2":          "internal/launch: Chats,internal",
		"internal/launch/factory.go:3":               "internal/launch: Chats,internal",
	}
	if len(got) != len(want) {
		t.Fatalf("findings = %v, want %v", got, want)
	}
	for pos, w := range want {
		if got[pos] != w {
			t.Errorf("finding at %s = %q, want %q (all: %v)", pos, got[pos], w, got)
		}
	}
}
