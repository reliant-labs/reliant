package slowtest

// The test-cache half of the family: a test whose result Go's test cache
// can replay after the files its child process reads have changed.
//
// # WHAT IS UNSOUND
//
// `go test` without -count=1 replays a package's cached pass while the test
// binary, the cacheable flags, and the files and env vars the TEST PROCESS
// read are unchanged. A child process's reads are invisible to it: a test
// that execs `go build`, `forge generate`, a script under scripts/ or a tool
// run over testdata/ replays `ok (cached)` after the edit that broke them.
// That is sound only when the test says what the child depends on:
//
//   - testkit.Slow(t, why, testkit.Inputs(globs...)) or
//     testkit.DeclareInputs(t, globs...): the test process opens those files,
//     so Go keys the result on them;
//   - testkit.Uncached(t, why): the result depends on something no file
//     names, and the package re-runs under every `forge test capture`.
//
// CacheAnalyzer reports a Test function whose body (function literals
// included), or a function of the same package it calls or references
// directly (one level, like the helper a test hands t.Run), execs a child
// process — os/exec.Command or CommandContext, started — when neither the
// test nor such a direct helper declares one of the above. testkit.Slow
// without Inputs is not a declaration: in the full tier the slow test runs,
// cached like any other.
//
// # WHAT IS NOT
//
// Precision over reach; each of these resolves to silence:
//
//   - a command never started (only its fields read: cmd.Args, cmd.Dir);
//   - the test binary re-executing itself (os.Args[0], os.Executable()), the
//     helper-process pattern: its code is the binary the cache keys on;
//   - a command whose Dir is a directory the test created (t.TempDir(),
//     os.MkdirTemp, and what tempdir.go follows from them; for git, its -C
//     too), including a helper's Dir parameter the call passes a temp dir
//     for: the child reads what the test wrote there;
//   - a command whose Dir the analyzer cannot place: a function literal's
//     parameter (`run := func(dir string, …)`) or a struct field it did not
//     see set (a fixture's repo). A Dir it can read — a constant, a repo-root
//     lookup — still counts, and so does a command with no Dir, which runs in
//     the package directory;
//   - a few commands that read no file (true, false, sleep, echo, printf,
//     yes, kill, flock, unshare, by name or exec.LookPath of it); a shell
//     running a script the test holds (`-c` with a script the test built or
//     a constant naming no path, a script on stdin, a script file under a
//     temp dir); docker / podman running a container from an image the test
//     names (not build, buildx or compose, which read the module);
//   - helpers in another package and code the test reaches deeper than one
//     call: the slow-test rule's reach, not this one's.

import (
	"fmt"
	"go/ast"
	"go/types"
	"slices"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/types/typeutil"
)

// RuleCacheUnsound is the rule id of a test that execs a child process and
// declares neither the files it reads nor that it must not be cached.
const RuleCacheUnsound = "forge-test-cache-unsound"

// CacheAnalyzer flags tests whose cached result can go stale.
var CacheAnalyzer = &analysis.Analyzer{
	Name: "testcache",
	Doc: "flags a test that execs a child process without declaring what the child reads (testkit.Inputs, " +
		"testkit.DeclareInputs) or that it must not be cached (testkit.Uncached), so Go's test cache can replay a stale pass",
	Run: runCache,
}

// cacheFacts is what one function's own body does, for the test that calls it.
type cacheFacts struct {
	execs    []execSite
	declares bool
}

// execSite is one started child process.
type execSite struct {
	what string // "execs `go` at a_test.go:12"
	// param is the index of the function's parameter the command's Dir is,
	// or -1: the exec reads the module unless the caller passes a temp dir.
	param int
}

// pureBinaries read no file a test could change.
var pureBinaries = map[string]bool{
	"true": true, "false": true, "sleep": true, "echo": true, "printf": true, "yes": true,
	"kill": true, "flock": true, "unshare": true,
}

func runCache(pass *analysis.Pass) (any, error) {
	// The same function model as the slow-test rule, for tempdir.go.
	nodes := map[types.Object]*node{}
	bodies := map[types.Object]ast.Node{}
	for _, file := range pass.Files {
		testCode := isTestFile(pass, file) || (importsTesting(file) && usesTestingAPI(pass, file))
		for _, decl := range file.Decls {
			d, ok := decl.(*ast.FuncDecl)
			if !ok || d.Body == nil {
				continue
			}
			obj := pass.TypesInfo.Defs[d.Name]
			if obj == nil {
				continue
			}
			nodes[obj] = &node{obj: obj, name: d.Name.Name, followed: testCode || takesTesting(obj)}
			bodies[obj] = d.Body
		}
	}
	retTemp := tempReturners(pass, nodes, bodies)
	facts := map[types.Object]*cacheFacts{}
	factsOf := func(obj types.Object) *cacheFacts {
		if f, ok := facts[obj]; ok {
			return f
		}
		f := &cacheFacts{}
		facts[obj] = f
		if n := nodes[obj]; n != nil && n.followed {
			scanCache(pass, obj, bodies[obj], retTemp, f)
		}
		return f
	}

	for _, file := range pass.Files {
		if !isTestFile(pass, file) || ast.IsGenerated(file) {
			continue
		}
		for _, decl := range file.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || fd.Recv != nil || fd.Body == nil || !isTestFunc(pass, fd) {
				continue
			}
			obj := pass.TypesInfo.Defs[fd.Name]
			own := factsOf(obj)
			declared := own.declares
			var unsound []string
			for _, e := range own.execs {
				unsound = append(unsound, e.what)
			}
			flow := newDirFlow(pass, obj, fd.Body, retTemp)
			for _, ref := range directCallees(pass, fd.Body, nodes, obj) {
				f := factsOf(ref.obj)
				declared = declared || f.declares
				for _, e := range f.execs {
					if e.param >= 0 {
						// The helper runs in a directory its caller picks:
						// unsound only where a call passes one not proven
						// temp. A reference (t.Run(name, helper)) passes
						// nothing the analyzer can see, so it stays silent.
						if !ref.passesNonTemp(flow, e.param) {
							continue
						}
					}
					unsound = append(unsound, "calls "+ref.obj.Name()+", which "+e.what)
				}
			}
			if declared || len(unsound) == 0 {
				continue
			}
			pass.Report(analysis.Diagnostic{
				Pos:      fd.Name.Pos(),
				Category: RuleCacheUnsound,
				Message: fmt.Sprintf("%s %s, and Go's test cache cannot see what a child process reads, so it can replay "+
					"a stale pass: declare the files it reads (testkit.Inputs on its testkit.Slow, or testkit.DeclareInputs), "+
					"or mark the test testkit.Uncached if it depends on outside state", fd.Name.Name, unsound[0]),
			})
		}
	}
	return nil, nil
}

// scanCache records what one body does itself.
func scanCache(pass *analysis.Pass, obj types.Object, root ast.Node, retTemp map[types.Object]bool, f *cacheFacts) {
	flow := newDirFlow(pass, obj, root, retTemp)
	unstarted := unstartedCommands(pass, root)
	litParams := funcLitParams(pass, root)
	ast.Inspect(root, func(x ast.Node) bool {
		call, ok := x.(*ast.CallExpr)
		if !ok {
			return true
		}
		fn, _ := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
		if fn == nil {
			return true
		}
		switch {
		case isFunc(fn, testkitPath, "DeclareInputs"), isFunc(fn, testkitPath, "Uncached"):
			f.declares = true
		case isFunc(fn, testkitPath, "Slow"):
			if slowDeclaresInputs(pass, call) {
				f.declares = true
			}
		}
		idx, ok := execCall(fn)
		if !ok || idx >= len(call.Args) || unstarted[call] || readsNothing(pass, flow, call, idx) {
			return true
		}
		var dirs []ast.Expr
		if v, ok := flow.cmdVar[call]; ok {
			dirs = flow.cmdDir[v]
		}
		dir := unknownDir
		if bin, ok := constString(pass, call.Args[idx]); ok && strings.TrimSuffix(lastSegment(bin), ".exe") == "git" {
			dir = flow.gitScope(call, idx) // `git -C <dir>` counts too
		} else if len(dirs) > 0 {
			classes := make([]dirClass, len(dirs))
			for i, d := range dirs {
				classes[i] = flow.classify(d)
			}
			dir = foldAll(classes)
		}
		if dir.temp || (dir.param < 0 && len(dirs) > 0 && slices.ContainsFunc(dirs, func(d ast.Expr) bool { return opaqueDir(pass, d, litParams) })) {
			return true
		}
		what := "execs a command"
		if base, ok := binaryName(pass, flow, call.Args[idx]); ok {
			what = fmt.Sprintf("execs %#q", base)
		}
		f.execs = append(f.execs, execSite{what: what + " at " + shortPos(pass, call.Pos()), param: dir.param})
		return true
	})
}

// funcLitParams are the parameters of root's function literals.
func funcLitParams(pass *analysis.Pass, root ast.Node) map[types.Object]bool {
	out := map[types.Object]bool{}
	ast.Inspect(root, func(x ast.Node) bool {
		if lit, ok := x.(*ast.FuncLit); ok {
			for _, field := range lit.Type.Params.List {
				for _, name := range field.Names {
					if obj := pass.TypesInfo.Defs[name]; obj != nil {
						out[obj] = true
					}
				}
			}
		}
		return true
	})
	return out
}

// opaqueDir reports a command Dir the analyzer cannot place: a parameter of
// a function literal (a `run := func(dir string, …)` helper, whose callers
// pick it) or a struct field it has not seen set (a fixture's repo). Either
// may well be a temp dir, so the exec resolves to silence; a Dir the analyzer
// can read — a constant, a repo-root lookup, a path built from them — does
// not.
func opaqueDir(pass *analysis.Pass, e ast.Expr, litParams map[types.Object]bool) bool {
	switch e := ast.Unparen(e).(type) {
	case *ast.Ident:
		return litParams[pass.TypesInfo.Uses[e]]
	case *ast.SelectorExpr:
		_, isField := pass.TypesInfo.Selections[e]
		return isField
	case *ast.CallExpr:
		if fn, _ := typeutil.Callee(pass.TypesInfo, e).(*types.Func); fn != nil && len(e.Args) > 0 &&
			(isFunc(fn, "path/filepath", "Join") || isFunc(fn, "path", "Join")) {
			return opaqueDir(pass, e.Args[0], litParams)
		}
	}
	return false
}

// execCall reports whether fn is os/exec.Command or CommandContext, and the
// index of the argument naming the binary.
func execCall(fn *types.Func) (int, bool) {
	if fn.Pkg() == nil || fn.Pkg().Path() != "os/exec" {
		return 0, false
	}
	if sig, _ := fn.Type().(*types.Signature); sig == nil || sig.Recv() != nil {
		return 0, false
	}
	switch fn.Name() {
	case "Command":
		return 0, true
	case "CommandContext":
		return 1, true
	}
	return 0, false
}

// readsNothing reports a child process that reads no file of the module: the
// test binary itself, or a command that reads no file at all.
func readsNothing(pass *analysis.Pass, flow *dirFlow, call *ast.CallExpr, idx int) bool {
	if isSelfBinary(pass, flow, call.Args[idx], map[types.Object]bool{}) {
		return true
	}
	base, ok := binaryName(pass, flow, call.Args[idx])
	if !ok {
		return false
	}
	if call.Ellipsis.IsValid() {
		return pureBinaries[base] // the arguments are a slice it cannot read
	}
	args := call.Args[idx+1:]
	switch {
	case pureBinaries[base]:
		return true
	case base == "sh" || base == "bash":
		return shellReadsNothing(pass, flow, args)
	case base == "docker" || base == "podman":
		// A container from an image the test names; building an image or
		// composing a stack reads files the module holds.
		for _, a := range args {
			if v, ok := constString(pass, a); ok && (v == "build" || v == "compose" || v == "buildx") {
				return false
			}
		}
		return true
	}
	return false
}

// shellReadsNothing reports a shell that runs a script the test process
// holds: `-c <script>` (a constant one naming no path, or one the test
// built), a script read from stdin (no operand), or a script file the test
// wrote under a temp dir.
func shellReadsNothing(pass *analysis.Pass, flow *dirFlow, args []ast.Expr) bool {
	for i, a := range args {
		v, isConst := constString(pass, a)
		switch {
		case isConst && v == "-c":
			if i+1 >= len(args) {
				return true
			}
			script, isConst := constString(pass, args[i+1])
			return !isConst || !strings.ContainsAny(script, "/.")
		case isConst && strings.HasPrefix(v, "-"):
			continue // -n, -e, -o pipefail's -o
		default:
			return flow.classify(a).temp // the script operand
		}
	}
	return true // no operand: the script comes on stdin
}

// binaryName is the base name of the binary e names: a constant, or a
// variable every assignment of which is exec.LookPath of the same constant.
func binaryName(pass *analysis.Pass, flow *dirFlow, e ast.Expr) (string, bool) {
	if bin, ok := constString(pass, e); ok {
		return strings.TrimSuffix(lastSegment(bin), ".exe"), true
	}
	id, ok := ast.Unparen(e).(*ast.Ident)
	if !ok {
		return "", false
	}
	name := ""
	exprs := flow.assigns[pass.TypesInfo.Uses[id]]
	for _, x := range exprs {
		call, ok := ast.Unparen(x).(*ast.CallExpr)
		if !ok || len(call.Args) != 1 {
			return "", false
		}
		fn, _ := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
		if fn == nil || !isFunc(fn, "os/exec", "LookPath") {
			return "", false
		}
		bin, ok := constString(pass, call.Args[0])
		if !ok || (name != "" && name != bin) {
			return "", false
		}
		name = bin
	}
	if name == "" {
		return "", false
	}
	return strings.TrimSuffix(lastSegment(name), ".exe"), true
}

// isSelfBinary reports whether e is the running test binary: os.Args[0], or
// a variable every assignment of which is it or os.Executable()'s path.
func isSelfBinary(pass *analysis.Pass, flow *dirFlow, e ast.Expr, seen map[types.Object]bool) bool {
	switch e := ast.Unparen(e).(type) {
	case *ast.IndexExpr:
		sel, ok := ast.Unparen(e.X).(*ast.SelectorExpr)
		if !ok {
			return false
		}
		v, ok := pass.TypesInfo.Uses[sel.Sel].(*types.Var)
		if !ok || v.Pkg() == nil || v.Pkg().Path() != "os" || v.Name() != "Args" {
			return false
		}
		tv := pass.TypesInfo.Types[e.Index]
		return tv.Value != nil && tv.Value.ExactString() == "0"
	case *ast.CallExpr:
		fn, _ := typeutil.Callee(pass.TypesInfo, e).(*types.Func)
		return fn != nil && isFunc(fn, "os", "Executable")
	case *ast.Ident:
		obj := pass.TypesInfo.Uses[e]
		exprs, ok := flow.assigns[obj]
		if !ok || len(exprs) == 0 || seen[obj] {
			return false
		}
		seen[obj] = true
		for _, x := range exprs {
			if x == nil || !isSelfBinary(pass, flow, x, seen) {
				return false
			}
		}
		return true
	}
	return false
}

// slowDeclaresInputs reports whether a testkit.Slow call passes
// testkit.Inputs with at least one glob.
func slowDeclaresInputs(pass *analysis.Pass, call *ast.CallExpr) bool {
	for _, arg := range call.Args[min(2, len(call.Args)):] {
		opt, ok := ast.Unparen(arg).(*ast.CallExpr)
		if !ok {
			continue
		}
		if fn, _ := typeutil.Callee(pass.TypesInfo, opt).(*types.Func); fn != nil && isFunc(fn, testkitPath, "Inputs") && len(opt.Args) > 0 {
			return true
		}
	}
	return false
}

// calleeRef is a function of the package a test calls or references, with
// the calls it makes to it.
type calleeRef struct {
	obj   types.Object
	calls []*ast.CallExpr
}

// passesNonTemp reports whether some call passes, for parameter param, a
// directory not proven temp.
func (r calleeRef) passesNonTemp(flow *dirFlow, param int) bool {
	sig, _ := r.obj.Type().(*types.Signature)
	for _, call := range r.calls {
		if sig == nil {
			return true
		}
		classes := flow.argClasses(sig, call)
		if param >= len(classes) || !classes[param].temp {
			return true
		}
	}
	return false
}

// directCallees are the package's functions body calls or references, in
// source order, each once.
func directCallees(pass *analysis.Pass, body ast.Node, nodes map[types.Object]*node, self types.Object) []calleeRef {
	index := map[types.Object]int{}
	var out []calleeRef
	add := func(obj types.Object) int {
		if i, ok := index[obj]; ok {
			return i
		}
		index[obj] = len(out)
		out = append(out, calleeRef{obj: obj})
		return len(out) - 1
	}
	ast.Inspect(body, func(x ast.Node) bool {
		switch x := x.(type) {
		case *ast.CallExpr:
			fn, _ := typeutil.Callee(pass.TypesInfo, x).(*types.Func)
			if fn == nil {
				return true
			}
			if obj := types.Object(fn.Origin()); obj != self && nodes[obj] != nil {
				i := add(obj)
				out[i].calls = append(out[i].calls, x)
			}
		case *ast.Ident:
			obj := pass.TypesInfo.Uses[x]
			if fn, ok := obj.(*types.Func); ok {
				obj = fn.Origin()
			}
			if obj != nil && obj != self && nodes[obj] != nil {
				add(obj)
			}
		}
		return true
	})
	return out
}

func lastSegment(p string) string {
	p = strings.ReplaceAll(p, `\`, "/")
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}
