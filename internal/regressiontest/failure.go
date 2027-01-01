package regressiontest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgerrcode"
	"golang.org/x/tools/go/packages"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/pkg/obsquery"
)

var (
	// goTypeRe is a type as %T or the OpenTelemetry SDK writes it: package
	// and name.
	goTypeRe = regexp.MustCompile(`^\*?(?:[A-Za-z0-9_.-]+/)*([A-Za-z_][A-Za-z0-9_]*)\.([A-Za-z_][A-Za-z0-9_]*)$`)
	// goFuncRe is a function as runtime names it: import path, receiver,
	// name, and the closures in it.
	goFuncRe   = regexp.MustCompile(`^([A-Za-z0-9_./-]+?)\.(?:(?:\(\*?([A-Za-z_][A-Za-z0-9_]*)\)|([A-Za-z_][A-Za-z0-9_]*))\.)?([A-Za-z_][A-Za-z0-9_]*)(?:\.func\d+|\.\d+|\[\.\.\.\])*$`)
	sqlStateRe = regexp.MustCompile(`\(SQLSTATE ([0-9A-Z]{5})\)`)
)

// failureOf reads what may be said about the error. A recorded type or
// function is kept only if g declares it: anything can be written in the form
// of a name, "jane.doe" included. A SQLSTATE is one postgres defines.
func failureOf(g goDecls, module string, issue obsbackend.GetIssueResult, c call) Failure {
	var f Failure
	attrs := map[string]string{}
	if issue.LatestEvent != nil {
		attrs = issue.LatestEvent.Attributes
	}
	typ := issue.Issue.ExceptionType
	if typ == "" {
		typ = attrs[obsquery.LogKeyExceptionType]
	}
	// Wrappers say nothing about the cause. A span spells a value type with
	// its import path, tdd.NoServerFault as %T does.
	m := goTypeRe.FindStringSubmatch(typ)
	switch {
	case typ == "string": // panic("…")
		f.Type = "string"
	case len(m) == 3 && m[1] != "svcerr" && !strings.HasPrefix(typ, "*fmt.wrap") && g.hasType(m[1], m[2]):
		f.Type = m[1] + "." + m[2]
		if strings.HasPrefix(typ, "*") {
			f.Type = "*" + f.Type
		}
	}

	texts := []string{attrs[obsquery.LogKeyExceptionMessage]}
	stacks := []string{attrs[obsquery.LogKeyExceptionStacktrace]}
	for _, s := range c.spans {
		for _, e := range s.Events {
			texts = append(texts, e.Attributes[obsquery.LogKeyExceptionMessage])
			stacks = append(stacks, e.Attributes[obsquery.LogKeyExceptionStacktrace])
		}
	}
	for _, text := range texts {
		if m := sqlStateRe.FindStringSubmatch(text); m != nil && f.SQLState == "" && pgerrcode.Name(m[1]) != "" {
			f.SQLState = m[1]
		}
	}
	for _, stack := range stacks {
		if f.Origin == "" {
			f.Origin = stackOrigin(g, module, stack)
		}
	}
	f.Match = f.match()
	return f
}

// genericTypes are the types most errors have, whatever went wrong.
var genericTypes = []string{"", "*errors.errorString", "*connect.Error"}

func (f Failure) match() string {
	switch {
	case f.Origin == "" && f.Type == "" && f.SQLState == "":
		return MatchNone
	case f.Origin != "" && (f.SQLState != "" || !slices.Contains(genericTypes, f.Type)):
		return MatchStrong
	}
	return MatchWeak
}

// stackOrigin is the innermost function of module in a Go stack; of a panic's
// stack, the innermost beneath the panic.
func stackOrigin(g goDecls, module, stack string) string {
	if _, after, ok := strings.Cut(stack, "\npanic("); ok {
		stack = after
	}
	for line := range strings.Lines(stack) {
		i := strings.LastIndex(line, "(")
		if i <= 0 || !strings.HasPrefix(line, module+"/") {
			continue
		}
		if m := goFuncRe.FindStringSubmatch(line[:i]); len(m) == 5 && g.hasFunc(strings.TrimPrefix(m[1], module+"/"), m[2]+m[3], m[4]) {
			return line[:i]
		}
	}
	return ""
}

// goDecls says what the project at root, and what the loaded packages import,
// declare.
type goDecls struct {
	root string
	// files are the source files of every loaded package, by package name.
	files map[string][]string
}

func newGoDecls(root string, loaded []*packages.Package) goDecls {
	g := goDecls{root: root, files: map[string][]string{}}
	packages.Visit(loaded, nil, func(p *packages.Package) { g.files[p.Name] = append(g.files[p.Name], p.GoFiles...) })
	return g
}

func (g goDecls) hasType(pkg, name string) bool {
	return declared(g.files[pkg], func(d ast.Decl) bool {
		gen, ok := d.(*ast.GenDecl)
		if !ok {
			return false
		}
		for _, s := range gen.Specs {
			if t, ok := s.(*ast.TypeSpec); ok && t.Name.Name == name {
				return true
			}
		}
		return false
	})
}

// hasFunc reports whether the package in dir declares the function, or recv's
// method, name.
func (g goDecls) hasFunc(dir, recv, name string) bool {
	if !filepath.IsLocal(dir) {
		return false
	}
	files, _ := filepath.Glob(filepath.Join(g.root, filepath.FromSlash(dir), "*.go"))
	return declared(files, func(d ast.Decl) bool {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != name || (fn.Recv != nil) != (recv != "") {
			return false
		}
		if recv == "" {
			return true
		}
		found := false
		ast.Inspect(fn.Recv, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			found = found || ok && id.Name == recv
			return true
		})
		return found
	})
}

func declared(files []string, match func(ast.Decl) bool) bool {
	for _, name := range files {
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		for _, d := range f.Decls {
			if match(d) {
				return true
			}
		}
	}
	return false
}
