package supabaseimport

import (
	"fmt"
	"strings"
	"unicode"
)

// EdgeStubsFile is the file name PortStubs writes into the handler package.
const EdgeStubsFile = "edge_functions.go"

// PortStubs renders one Go file for the handler package servicePkg: an HTTP
// handler stub per Edge Function, each answering 501 until it is ported, and
// RegisterEdgeFunctions, which mounts them at the paths Supabase served them
// on (/functions/v1/<name>) so clients keep their URLs. refDir is where the
// function sources were copied, for the stubs' comments.
func PortStubs(servicePkg string, fns []Function, refDir string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `package %s

// Edge Functions imported from Supabase by `+"`forge project import supabase --functions port`"+`.
// Each handler is a stub that answers 501 until its body is ported from the
// original source (copied under %s). Mount them by calling
// s.RegisterEdgeFunctions(mux, stack) from RegisterHTTP; they keep the paths
// Supabase served them on, so a client's URLs only change host.
//
// Porting notes: Deno.env.get(X) becomes a field on Deps filled from config
// (forge secret set <env> X); supabase-js calls against the database become
// queries through s.deps (the tables moved with the import); the caller's
// identity is middleware.GetUser(ctx), not the Supabase JWT.

import "net/http"

// RegisterEdgeFunctions mounts every imported Edge Function.
func (s *Service) RegisterEdgeFunctions(mux *http.ServeMux, stack func(http.Handler) http.Handler) {
`, servicePkg, refDir)
	for _, f := range fns {
		fmt.Fprintf(&b, "\tmux.Handle(%q, stack(http.HandlerFunc(s.%s)))\n", "/functions/v1/"+f.Name, edgeHandlerName(f.Name))
	}
	b.WriteString("}\n")
	for _, f := range fns {
		fmt.Fprintf(&b, "\n// %s ports the Supabase Edge Function %q (%s).\n", edgeHandlerName(f.Name), f.Name, refDir+"/"+f.Name)
		if len(f.Env) > 0 {
			fmt.Fprintf(&b, "// It read: %s.\n", strings.Join(f.Env, ", "))
		}
		if len(f.Imports) > 0 {
			fmt.Fprintf(&b, "// It imported: %s.\n", strings.Join(f.Imports, ", "))
		}
		if f.UsesSupabase {
			b.WriteString("// It called Supabase itself: those calls become queries through s.deps.\n")
		}
		if f.VerifyJWT != nil && !*f.VerifyJWT {
			b.WriteString("// Supabase served it with verify_jwt = false: it accepted unauthenticated calls.\n")
		}
		fmt.Fprintf(&b, "func (s *Service) %s(w http.ResponseWriter, r *http.Request) {\n", edgeHandlerName(f.Name))
		fmt.Fprintf(&b, "\thttp.Error(w, %q, http.StatusNotImplemented)\n}\n", "edge function "+f.Name+" is not ported yet")
	}
	return b.String()
}

// edgeHandlerName is handleEdge<PascalName>.
func edgeHandlerName(name string) string {
	var b strings.Builder
	b.WriteString("handleEdge")
	up := true
	for _, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			up = true
			continue
		}
		if up {
			r = unicode.ToUpper(r)
			up = false
		}
		b.WriteRune(r)
	}
	return b.String()
}
