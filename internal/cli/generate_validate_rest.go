package cli

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/forge/internal/config"
)

// googleapisBufDep is the BSR module that holds google/api/annotations.proto,
// the import every google.api.http annotation needs.
const googleapisBufDep = "buf.build/googleapis/googleapis"

var httpAnnotation = regexp.MustCompile(`\(\s*google\.api\.http\s*\)`)

// restWiringWarnings reports, for a project with `api.rest: true`, each piece
// of REST wiring that is missing, naming the manual edit that adds it.
//
// Every piece lives in a file the project owns: the server's REST switch
// (internal/app/providers.go, cmd/<bin>/cmd/serve.go in a project that
// predates the composition graph, or the project's own listener elsewhere
// under internal/) is scaffolded once with the api.rest value
// of its birth, buf.yaml is Tier-2 (hand edits respected), and the
// annotations are the user's proto. Flipping api.rest on after scaffold
// therefore changes none of them, and forge does not rewrite them — so
// generate says what to change instead of claiming REST is on (obs 4e9ce6c3).
//
// hasServices says whether the caller's service metadata lists any; when it
// lists none (the directory-scan fallback), a service proto anywhere in the
// workspace's buf modules counts, so missing metadata never silences the
// warnings.
//
// Advisory: a check that cannot read its file reports nothing.
func restWiringWarnings(projectDir string, cfg *config.ProjectConfig, hasServices bool) []string {
	if cfg == nil || !cfg.API.REST || !(hasServices || hasServiceProtos(projectDir)) {
		return nil
	}
	var warnings []string
	if w := restServerWarning(projectDir); w != "" {
		warnings = append(warnings, w)
	}
	if w := restBufDepWarning(projectDir); w != "" {
		warnings = append(warnings, w)
	}
	if w := restAnnotationWarning(projectDir); w != "" {
		warnings = append(warnings, w)
	}
	return warnings
}

// hasServiceProtos reports whether the workspace's protos hold a service
// (see serviceProto).
func hasServiceProtos(projectDir string) bool {
	found := false
	walkWorkspaceProtos(projectDir, func(rel string, src []byte) bool {
		found = serviceProto(rel, src)
		return !found
	})
	return found
}

var protoServiceDecl = regexp.MustCompile(`(?m)^\s*service\s+\w+`)

// serviceProto reports whether a workspace proto describes the project's
// services: it lives under proto/services/ (forge's layout, which counted
// before the rest of the workspace did), or it declares a service. The
// second keeps a vendored google/api/http.proto, whose comments are full of
// `(google.api.http)` examples, from passing for an annotated service.
func serviceProto(rel string, src []byte) bool {
	return strings.HasPrefix(rel, "proto/services/") || protoServiceDecl.Match(src)
}

// protoWorkspaceRoots are the directories, relative to the project, that hold
// the workspace's protos: each module path buf.yaml declares (v2
// `modules[].path`, "." included), or proto/ — forge's default module — when
// buf.yaml declares none or is absent.
func protoWorkspaceRoots(projectDir string) []string {
	var roots []string
	if data, err := os.ReadFile(filepath.Join(projectDir, "buf.yaml")); err == nil {
		var doc struct {
			Modules []struct {
				Path string `yaml:"path"`
			} `yaml:"modules"`
		}
		if yaml.Unmarshal(data, &doc) == nil {
			for _, m := range doc.Modules {
				if p := strings.TrimSpace(m.Path); p == "." || p == "./" {
					roots = append(roots, ".")
				} else if p := cleanProjectRel(m.Path); p != "" {
					roots = append(roots, p)
				}
			}
		}
	}
	if len(roots) == 0 {
		roots = []string{"proto"}
	}
	return dedupeSorted(roots)
}

// walkWorkspaceProtos calls fn with each .proto under the workspace's roots
// (its project-relative slash path and its source) until fn returns false.
// Hidden, node_modules and vendor directories are skipped, so a module at
// the project root does not walk a frontend's dependencies.
func walkWorkspaceProtos(projectDir string, fn func(rel string, src []byte) bool) {
	stop := false
	seen := map[string]bool{}
	for _, root := range protoWorkspaceRoots(projectDir) {
		rootDir := filepath.Join(projectDir, filepath.FromSlash(root))
		_ = filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, err error) error {
			if stop {
				return filepath.SkipAll
			}
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if n := d.Name(); p != rootDir && (n == "node_modules" || n == "vendor" || strings.HasPrefix(n, ".")) {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(p, ".proto") {
				return nil
			}
			rel, relErr := filepath.Rel(projectDir, p)
			if relErr != nil {
				return nil
			}
			rel = filepath.ToSlash(rel)
			if seen[rel] {
				return nil
			}
			seen[rel] = true
			src, readErr := os.ReadFile(p)
			if readErr != nil {
				return nil
			}
			if !fn(rel, src) {
				stop = true
				return filepath.SkipAll
			}
			return nil
		})
	}
}

// restServerWarning reads the server wiring as Go syntax (so a comment or a
// string never counts): first the PRIMARY server's own files — the Go files
// of internal/app/ and of the primary binary's cmd/<bin>/cmd/ — then the rest
// of internal/, where a project that builds its listener outside the
// composition root keeps it (reliant's internal/grpc/api_listener.go). REST
// is on when a serverkit.ListenerDeps literal sets REST to true (or to an
// expression forge cannot evaluate, which is the project's own choice), or
// when a serverkit.RESTHandler result is assigned to a server's Handler. It
// is unwired when a literal sets `REST: false` and nothing turns it on, or
// when neither appears (a legacy serve.go born without the swap). Another
// binary's cmd/ never counts: it is not the server api.rest describes.
//
// Outside the primary files only a file whose text names ListenerDeps or
// RESTHandler is parsed, so a large internal/ costs a read per file, not a
// parse.
func restServerWarning(projectDir string) string {
	appDir := filepath.Join(projectDir, "internal", "app")
	dirs := []string{appDir}
	if bin := bootstrapBinaryName(projectDir); bin != "" {
		dirs = append(dirs, filepath.Join(projectDir, "cmd", bin, "cmd"))
	}
	var on bool
	offAt := ""
	fset := token.NewFileSet()
	// src is nil (read the file) or the bytes already read; an `any`, because
	// a nil []byte in the interface would parse as an empty file.
	scan := func(p string, src any) {
		f, err := parser.ParseFile(fset, p, src, parser.SkipObjectResolution)
		if err != nil {
			return
		}
		fileOn, offPos := restWiring(f)
		on = on || fileOn
		if offPos.IsValid() && offAt == "" {
			rel, _ := filepath.Rel(projectDir, p)
			offAt = fmt.Sprintf("%s:%d", filepath.ToSlash(rel), fset.Position(offPos).Line)
		}
	}
	isGoSource := func(p string) bool {
		return strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go")
	}
	for _, dir := range dirs {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !isGoSource(p) {
				return nil
			}
			scan(p, nil)
			return nil
		})
	}
	if !on {
		_ = filepath.WalkDir(filepath.Join(projectDir, "internal"), func(p string, d fs.DirEntry, err error) error {
			if on {
				return filepath.SkipAll
			}
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if n := d.Name(); p == appDir || n == "testdata" || n == "vendor" || n == "node_modules" ||
					strings.HasPrefix(n, ".") || strings.HasPrefix(n, "_") {
					return filepath.SkipDir
				}
				return nil
			}
			if !isGoSource(p) {
				return nil
			}
			src, err := os.ReadFile(p)
			if err != nil || !(bytes.Contains(src, []byte("ListenerDeps")) || bytes.Contains(src, []byte("RESTHandler"))) {
				return nil
			}
			scan(p, src)
			return nil
		})
	}
	switch {
	case on:
		return ""
	case offAt != "":
		return fmt.Sprintf("api.rest: true, but the server does not serve REST: %s sets `REST: false` in serverkit.ListenerDeps. "+
			"Set it to `REST: true` (the file is yours; forge never rewrites it).", offAt)
	default:
		return "api.rest: true, but nothing under cmd/<bin>/cmd/ or internal/ serves REST. " +
			"In cmd/<bin>/cmd/serve.go, after the services are mounted, add " +
			"`if rest := serverkit.RESTHandler(srv.Mux, mounted, logger); rest != nil { srv.Handler = rest }` " +
			"(or `REST: true` in internal/app/providers.go's serverkit.ListenerDeps, in a composition-graph project)."
	}
}

// restWiring reads one file: whether it turns REST on, and the position of a
// ListenerDeps `REST: false`, if any.
func restWiring(f *ast.File) (on bool, off token.Pos) {
	isCall := func(e ast.Expr, name string) bool {
		c, ok := e.(*ast.CallExpr)
		if !ok {
			return false
		}
		sel, ok := c.Fun.(*ast.SelectorExpr)
		return ok && sel.Sel.Name == name
	}
	isHandler := func(e ast.Expr) bool {
		sel, ok := e.(*ast.SelectorExpr)
		return ok && sel.Sel.Name == "Handler"
	}
	restVars := map[string]bool{} // idents a RESTHandler result is bound to
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CompositeLit:
			sel, ok := n.Type.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "ListenerDeps" {
				return true
			}
			for _, el := range n.Elts {
				kv, ok := el.(*ast.KeyValueExpr)
				if k, isIdent := kv.Key.(*ast.Ident); !ok || !isIdent || k.Name != "REST" {
					continue
				}
				if v, isIdent := kv.Value.(*ast.Ident); isIdent && v.Name == "false" {
					if !off.IsValid() {
						off = kv.Pos()
					}
				} else {
					on = true
				}
			}
		case *ast.AssignStmt:
			for i, rhs := range n.Rhs {
				if !isCall(rhs, "RESTHandler") || i >= len(n.Lhs) {
					continue
				}
				if isHandler(n.Lhs[i]) {
					on = true
				} else if id, ok := n.Lhs[i].(*ast.Ident); ok {
					restVars[id.Name] = true
				}
			}
		}
		return true
	})
	// A bound result counts once it reaches a server's Handler.
	ast.Inspect(f, func(n ast.Node) bool {
		if a, ok := n.(*ast.AssignStmt); ok {
			for i, rhs := range a.Rhs {
				if id, isIdent := rhs.(*ast.Ident); isIdent && restVars[id.Name] && i < len(a.Lhs) && isHandler(a.Lhs[i]) {
					on = true
				}
			}
		}
		return true
	})
	return on, off
}

// restBufDepWarning: google/api/annotations.proto resolves when a module of
// the workspace vendors it (proto/google/api/annotations.proto under
// `modules: - path: proto`), or when buf.yaml declares the googleapis dep and
// buf.lock pins it.
func restBufDepWarning(projectDir string) string {
	data, err := os.ReadFile(filepath.Join(projectDir, "buf.yaml"))
	if err != nil {
		return ""
	}
	for _, root := range protoWorkspaceRoots(projectDir) {
		if fileExists(filepath.Join(projectDir, filepath.FromSlash(root), "google", "api", "annotations.proto")) {
			return ""
		}
	}
	var buf struct {
		Deps []string `yaml:"deps"`
	}
	if yaml.Unmarshal(data, &buf) != nil {
		return ""
	}
	for _, d := range buf.Deps {
		if strings.TrimSpace(strings.SplitN(d, ":", 2)[0]) == googleapisBufDep {
			if fileExists(filepath.Join(projectDir, "buf.lock")) {
				return ""
			}
			return "api.rest: true, and buf.yaml declares " + googleapisBufDep + ", but there is no buf.lock: " +
				"run `buf dep update` so `import \"google/api/annotations.proto\"` resolves."
		}
	}
	return "api.rest: true, but buf.yaml has no " + googleapisBufDep + " dep and no module vendors google/api/annotations.proto, so `import \"google/api/annotations.proto\"` cannot resolve. " +
		"Add `deps: [" + googleapisBufDep + "]` to buf.yaml (yours; forge does not rewrite an edited buf.yaml), then run `buf dep update` to write buf.lock " +
		"(or vendor google/api/annotations.proto and google/api/http.proto into a module, e.g. proto/google/api/)."
}

// restAnnotationWarning: vanguard routes only rpcs that carry a
// google.api.http option; with none, REST serves no routes. Every service
// proto of the workspace's modules counts, wherever it lives.
func restAnnotationWarning(projectDir string) string {
	services, annotated := false, false
	walkWorkspaceProtos(projectDir, func(rel string, src []byte) bool {
		if !serviceProto(rel, src) {
			return true
		}
		services = true
		annotated = httpAnnotation.Match(src)
		return !annotated
	})
	if annotated || !services {
		return ""
	}
	return "api.rest: true, but no rpc in the workspace's protos (" + strings.Join(protoWorkspaceRoots(projectDir), ", ") +
		") has a `google.api.http` option, so REST serves no routes. " +
		"Add `option (google.api.http) = { get: \"/v1/<entities>/{id}\" };` (and so on) to each rpc to expose, " +
		"with `import \"google/api/annotations.proto\";` — `forge skill load api-rest` lists the CRUD defaults."
}
