package codemod

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/templates"
)

// A middleware.go scaffolded before GetOperator gains it, exactly as the
// template writes it, for both connect majors' templates and both package
// layouts; a second run changes nothing.
func TestTemplateFix_MiddlewareGetOperator(t *testing.T) {
	t.Parallel()
	for _, tmpl := range []string{"middleware.go.tmpl", "middleware_v2.go.tmpl"} {
		for _, rel := range []string{"internal/middleware/middleware.go", "pkg/middleware/middleware.go"} {
			t.Run(tmpl+" "+rel, func(t *testing.T) {
				t.Parallel()
				out, err := templates.ProjectTemplates().Render(tmpl, struct{ Name string }{Name: "fx"})
				if err != nil {
					t.Fatal(err)
				}
				render := string(out)
				old := oldify(t, render, middlewareGetOperatorBlock, "")
				assertConverges(t, "middleware-get-operator", rel, old, render)
			})
		}
	}
}

// A middleware.go with no GetUser forwarding to authn is listed with the edit
// to make, never rewritten; one that already has GetOperator is left alone.
func TestTemplateFix_MiddlewareGetOperatorLeavesOthers(t *testing.T) {
	t.Parallel()
	const rel = "internal/middleware/middleware.go"
	for name, src := range map[string]string{
		"no GetUser":   "package middleware\n\nimport \"github.com/reliant-labs/forge/pkg/authn\"\n\nvar _ = authn.GetUser\n",
		"no authn":     "package middleware\n\nimport \"context\"\n\nfunc GetUser(ctx context.Context) (any, error) { return nil, nil }\n",
		"already done": "package middleware\n\nimport (\n\t\"context\"\n\n\t\"github.com/reliant-labs/forge/pkg/authn\"\n)\n\nfunc GetUser(ctx context.Context) (*authn.Claims, error) { return authn.GetUser(ctx) }\n\nfunc GetOperator(ctx context.Context) (*authn.Operator, error) { return authn.GetOperator(ctx) }\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			tfWrite(t, dir, "go.mod", "module example.com/fx\n\ngo 1.24\n")
			tfWrite(t, dir, rel, src)
			rep := runFix(t, dir, "middleware-get-operator", true)
			if rep.Changed() {
				t.Fatalf("want no rewrite, got %+v", rep)
			}
			wantNext := name != "already done"
			if got := len(rep.Next) > 0; got != wantNext || (wantNext && !strings.Contains(rep.Next[0], "authn.GetOperator")) {
				t.Fatalf("Next = %v, want listed: %v", rep.Next, wantNext)
			}
			if tfRead(t, dir, rel) != src {
				t.Fatal("the file was written")
			}
		})
	}
}
