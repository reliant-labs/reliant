package cli

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// A handler written ahead of its interface is the commonest compile failure
// in hand-written code during a generate: an author adds rpcs to a proto,
// writes their rpc_*.go handlers calling new methods on s.deps.Service, and
// runs `forge generate` before adding those methods to the package's
// consumer-declared interface (internal/handlers/<svc>/deps.go, a forge:deps
// file forge never writes). The validate step fails with
//
//	rpc_get_gtm_blog.go:22:26: s.deps.Service.GetBlog undefined (type ServiceService has no field or method GetBlog)
//
// and the run rolls back. The hint used to say "rpc_get_gtm_blog.go is
// hand-written: fix the compiler error in it" — the wrong file — so the
// author read the rollback as forge refusing to generate until the handler
// compiled, a loop with no way out, and stubbed the handlers to break it.
// The fix belongs in the interface's file, and that file is named here.

// undeclaredMethodErr matches the compiler's error for a method its
// receiver's type does not declare. The type is unqualified when it is
// declared in the failing file's own package, which is the case named
// here: another package's interface (`gtm.Service`) gets the generic hint.
var undeclaredMethodErr = regexp.MustCompile(`^(.+\.go):(\d+):\d+: .* undefined \(type \*?([A-Za-z_]\w*) has no field or method ([A-Za-z_]\w*)\b`)

// undeclaredMethod is one call to a method the package's own interface type
// does not declare.
type undeclaredMethod struct {
	// Interface and Method name what is missing: Interface.Method.
	Interface, Method string
	// CallSite is the file:line of the call, as the compiler cited it.
	CallSite string
	// DeclFile is the project-relative file declaring Interface.
	DeclFile string
}

// findUndeclaredMethods returns, for each compiler error in errOutput that
// calls a method an interface of the failing file's own package does not
// declare, where the call is and which hand-written file declares the
// interface. Errors against a struct type, a generated interface, or a type
// it cannot find are not returned: their fix is elsewhere.
func findUndeclaredMethods(projectDir, errOutput string) []undeclaredMethod {
	var out []undeclaredMethod
	seen := map[string]bool{}
	decls := map[string]map[string]string{} // package dir → interface name → declaring file
	for _, line := range compilerErrorLines(errOutput) {
		m := undeclaredMethodErr.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		file, iface, method := filepath.FromSlash(m[1]), m[3], m[4]
		if !filepath.IsAbs(file) {
			file = filepath.Join(projectDir, file)
		}
		dir := filepath.Dir(file)
		if decls[dir] == nil {
			decls[dir] = interfaceDecls(dir)
		}
		declFile, ok := decls[dir][iface]
		if !ok || goSourceOriginOf(declFile) != originHandWritten {
			continue
		}
		key := iface + "." + method
		if seen[key] {
			continue
		}
		seen[key] = true
		rel := declFile
		if r, err := filepath.Rel(projectDir, declFile); err == nil {
			rel = r
		}
		out = append(out, undeclaredMethod{
			Interface: iface,
			Method:    method,
			CallSite:  m[1] + ":" + m[2],
			DeclFile:  filepath.ToSlash(rel),
		})
	}
	return out
}

// interfaceDecls maps each interface type declared by dir's non-test Go
// files to the file declaring it. A file that does not parse is skipped.
func interfaceDecls(dir string) map[string]string {
	out := map[string]string{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		path := filepath.Join(dir, name)
		f, perr := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if perr != nil {
			continue
		}
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, spec := range gd.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok {
					if _, isIface := ts.Type.(*ast.InterfaceType); isIface {
						out[ts.Name.Name] = path
					}
				}
			}
		}
	}
	return out
}

// undeclaredMethodsHint is the fix for hand-written code calling methods its
// own package's interfaces do not declare yet: the methods, grouped by the
// file to add them in, and the flag that keeps this run's output meanwhile.
func undeclaredMethodsHint(missing []undeclaredMethod) string {
	byFile := map[string][]string{}
	for _, m := range missing {
		byFile[m.DeclFile] = append(byFile[m.DeclFile], fmt.Sprintf("%s.%s (called at %s)", m.Interface, m.Method, m.CallSite))
	}
	files := make([]string, 0, len(byFile))
	for f := range byFile {
		files = append(files, f)
	}
	sort.Strings(files)
	var groups []string
	for _, f := range files {
		groups = append(groups, strings.Join(byFile[f], ", ")+" — not declared in "+f)
	}
	return fmt.Sprintf("hand-written code calls %d method(s) its interface does not declare yet: %s. "+
		"That file is yours (forge never writes a package's consumer-declared interfaces; it only mocks them): "+
		"add each method to its interface there, then re-run '%s generate', which regenerates the mocks to match. "+
		"If the run rolled back (another error is in generated code), '%s generate --keep-on-build-failure' keeps its generated files while that code is unfinished",
		len(missing), strings.Join(groups, "; "), Name(), Name())
}
