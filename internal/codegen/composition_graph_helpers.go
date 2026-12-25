// File: internal/codegen/composition_graph_helpers.go
//
// Helpers a node's constructor reaches the graph through. compose.go is the
// author's, and a constructor need not name every accessor itself: it may
// call a *Graph method compose.go declares that constructs no node of its
// own —
//
//	func (g *Graph) newWorkerDomain() (*domain.Service, error) {
//		assets, err := g.workerAssets()
//		…
//	}
//
//	func (g *Graph) workerAssets() (*Assets, error) { return g.Assets(), nil }
//
// — or a package-level func of compose.go it hands the graph to
// (`workerAssets(g)`). What such a helper reads (the accessors it calls, the
// inputs and config it reads) is what the constructor reads: the edge
// newWorkerDomain → Assets is real, and with it every config field Assets'
// constructor reads is in the reach of a root that reaches WorkerDomain. Each
// analysis that reads a constructor's body (its edges, its input reads, its
// config reads) reads every body graphComposeHelpers.bodies returns, so a
// helper is followed transitively, through closures in its body as in the
// constructor's, each once.
//
// What forge cannot read — a call to a Graph method compose.go does not
// declare, or the graph handed to anything but a compose.go func — is never
// silently dropped: unresolvedGraphHelperWarnings names it, since the reach
// of every root over that constructor may then miss what it reads.

package codegen

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"
)

// graphComposeBody is one body a node's construction runs — its new<X>
// method's, or a helper's it reaches — with the name the graph goes by there.
type graphComposeBody struct {
	body *ast.BlockStmt
	recv string
	// lazy: reached only through a method value (`Peer: g.peer`, uncalled),
	// so nothing in it runs while the node is built.
	lazy bool
}

// graphComposeHelpers indexes the compose.go declarations a constructor can
// reach the graph through.
type graphComposeHelpers struct {
	methods map[string]*ast.FuncDecl // every *Graph method compose.go declares
	funcs   map[string]*ast.FuncDecl // every package-level func it declares
	isNode  map[string]bool          // node accessors: edges, never followed
}

func newGraphComposeHelpers(file *ast.File, isNode map[string]bool) *graphComposeHelpers {
	h := &graphComposeHelpers{methods: graphComposeMethods(file), funcs: map[string]*ast.FuncDecl{}, isNode: isNode}
	for _, decl := range file.Decls {
		if fd, ok := decl.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Body != nil {
			h.funcs[fd.Name.Name] = fd
		}
	}
	return h
}

// recvName is the name a *Graph method binds its receiver to; "" unnamed.
func recvName(fd *ast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) != 1 || len(fd.Recv.List[0].Names) != 1 {
		return ""
	}
	return fd.Recv.List[0].Names[0].Name
}

// bodies is fd's body and every helper body it reaches through its receiver,
// transitively, each once (a helper reached again — a cycle — ends there),
// plus what forge cannot follow, each a phrase for a warning.
func (h *graphComposeHelpers) bodies(fd *ast.FuncDecl) ([]graphComposeBody, []string) {
	type key struct {
		fd   *ast.FuncDecl
		recv string
		lazy bool
	}
	var out []graphComposeBody
	var unresolved []string
	seen := map[key]bool{}
	noted := map[string]bool{}
	note := func(s string) {
		if !noted[s] {
			noted[s] = true
			unresolved = append(unresolved, s)
		}
	}
	var visit func(fd *ast.FuncDecl, recv string, lazy bool)
	visit = func(fd *ast.FuncDecl, recv string, lazy bool) {
		if fd == nil || fd.Body == nil || recv == "" || recv == "_" {
			return
		}
		// Reached eagerly already: a lazy visit reads nothing new.
		if seen[key{fd, recv, lazy}] || seen[key{fd, recv, false}] {
			return
		}
		seen[key{fd, recv, lazy}] = true
		out = append(out, graphComposeBody{body: fd.Body, recv: recv, lazy: lazy})

		called := map[ast.Expr]bool{}
		selX := map[*ast.Ident]bool{}
		argOf := map[*ast.Ident]struct {
			call *ast.CallExpr
			i    int
		}{}
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				called[x.Fun] = true
				for i, a := range x.Args {
					if id, ok := a.(*ast.Ident); ok && id.Name == recv {
						argOf[id] = struct {
							call *ast.CallExpr
							i    int
						}{x, i}
					}
				}
			case *ast.SelectorExpr:
				if id, ok := x.X.(*ast.Ident); ok {
					selX[id] = true
				}
			}
			return true
		})
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				id, ok := x.X.(*ast.Ident)
				if !ok || id.Name != recv || h.isNode[x.Sel.Name] {
					return true
				}
				name := x.Sel.Name
				if m := h.methods[name]; m != nil {
					visit(m, recvName(m), lazy || !called[x])
				} else if called[x] {
					note(fmt.Sprintf("%s.%s(), a Graph method compose.go does not declare", recv, name))
				}
			case *ast.Ident:
				if x.Name != recv || selX[x] {
					return true
				}
				if a, ok := argOf[x]; ok {
					if fn, ok := a.call.Fun.(*ast.Ident); ok {
						if param := graphParam(h.funcs[fn.Name], a.i); param != "" {
							visit(h.funcs[fn.Name], param, lazy)
							return true
						}
					}
					note(fmt.Sprintf("%s handed to %s", recv, exprText(a.call.Fun)))
					return true
				}
				note(fmt.Sprintf("%s used as a value", recv))
			}
			return true
		})
	}
	visit(fd, recvName(fd), false)
	return out, unresolved
}

// graphParam is the name of fd's i'th parameter when it is a *Graph; "" else.
func graphParam(fd *ast.FuncDecl, i int) string {
	if fd == nil || fd.Type.Params == nil {
		return ""
	}
	at := 0
	for _, f := range fd.Type.Params.List {
		n := max(len(f.Names), 1)
		if i < at+n {
			star, ok := f.Type.(*ast.StarExpr)
			if !ok || len(f.Names) == 0 {
				return ""
			}
			if id, ok := star.X.(*ast.Ident); !ok || id.Name != "Graph" {
				return ""
			}
			return f.Names[i-at].Name
		}
		at += n
	}
	return ""
}

// exprText renders a call's function for a message: an identifier or a
// selector chain, "a func value" otherwise.
func exprText(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return exprText(x.X) + "." + x.Sel.Name
	}
	return "a func value"
}

// unresolvedGraphHelperWarnings names, for each built node, what its
// constructor (or a helper it reaches) does with the graph that forge cannot
// follow: what it reaches there is missing from the reach of every root over
// the node — its edges, and the config those roots' workloads are given.
func unresolvedGraphHelperWarnings(rel, src string, nodes []*graphNode) []string {
	file, err := parser.ParseFile(token.NewFileSet(), "compose.go", src, parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	isNode := map[string]bool{}
	for _, n := range nodes {
		isNode[n.Name] = true
	}
	h := newGraphComposeHelpers(file, isNode)
	var out []string
	for name, fd := range h.methods {
		x, ok := strings.CutPrefix(name, "new")
		if !ok || !isNode[x] {
			continue
		}
		_, unresolved := h.bodies(fd)
		if len(unresolved) == 0 {
			continue
		}
		out = append(out, fmt.Sprintf("%s: new%s reaches the graph through %s, which forge cannot read, so the nodes and config it reaches there are missing from the reach of every root over %s (its edges, roots_gen.go, config_gen.k's ROOTS): declare that helper in %s — a *Graph method, or a func taking the *Graph — or call the accessors in new%s itself",
			filepath.ToSlash(rel), x, strings.Join(unresolved, "; "), x, filepath.Base(rel), x))
	}
	sort.Strings(out)
	return out
}
