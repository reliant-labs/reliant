package architecture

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
)

// ─── A run is handed a session by one rule ─────────────────────────────────
//
// In a chat nobody attends, only the owner signed in as a person hands a run
// their session (auth.WithHandedSession). A function that takes the session
// from a request (auth.OwnerSession), or puts one into a run's start or into a
// signal, must ask the rule itself, before it does.

// handsBeforeAsking are the functions that hand a run a session without asking,
// and why each may. A function that no longer hands one must leave the list.
var handsBeforeAsking = map[string]string{
	"internal/agentruns/agentruns.go StartRun":                          "a run starting another passes on what its own context may read (withRunSession)",
	"internal/handlers/approval/approval.go ownerSession":               "only a person decides an approval (auth.RequireApprovalDecider)",
	"internal/handlers/approval/approval.go resolve":                    "ownerSession's",
	"internal/handlers/chat/chat_branch_continue.go startOnHeldMessage": "a branch is a chat a person starts, so it is attended",
	"internal/launch/launcher.go start":                                 "the spec's, which its caller handed it",
	"internal/workflow/pause_service.go resumeSignal":                   "the session WithResumeSession marked the context with",
}

// handedSessionRule are the names that ask the rule: the rule, and the chat
// service's wrappers over it.
var handedSessionRule = []string{"WithHandedSession", "withHandedSession", "handSession", "withResumeSession"}

func TestARunIsHandedASessionByOneRule(t *testing.T) {
	t.Parallel()

	repo := root(t)
	unused := map[string]bool{}
	for name := range handsBeforeAsking {
		unused[name] = true
	}
	err := filepath.WalkDir(filepath.Join(repo, "internal"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(repo, path)
		if d.IsDir() {
			// The runtime carries the session a run already has from one of its
			// steps to the next; auth defines the rule.
			if rel == filepath.Join("internal", "auth") || rel == filepath.Join("internal", "workflow", "runtime") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !strings.Contains(string(src), "OwnerSession") && !strings.Contains(string(src), "SessionSignalKey") && !strings.Contains(string(src), "UserJWT") {
			return nil
		}
		for _, u := range unaskedHandOvers(t, path, src) {
			name := filepath.ToSlash(rel) + " " + u.fn
			if _, ok := handsBeforeAsking[name]; ok {
				delete(unused, name)
				continue
			}
			t.Errorf("%s:%d: %s hands a run a session without asking whether the request may. "+
				"Call auth.WithHandedSession first and read the session from the context it returns.", rel, u.line, u.fn)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for name := range unused {
		t.Errorf("%s no longer hands a run a session without asking: remove it from handsBeforeAsking", name)
	}
}

type handOver struct {
	fn   string
	line int
}

// unaskedHandOvers are src's functions that hand a run a session at a point
// where they have not yet asked the rule, one entry each.
func unaskedHandOvers(t *testing.T, path string, src []byte) []handOver {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	var out []handOver
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		asked, handed := token.NoPos, token.NoPos
		first := func(at *token.Pos, pos token.Pos) {
			if *at == token.NoPos || pos < *at {
				*at = pos
			}
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				if name := lastName(n.Fun); slices.Contains(handedSessionRule, name) {
					first(&asked, n.Pos())
				} else if name == "OwnerSession" {
					first(&handed, n.Pos())
				}
			case *ast.KeyValueExpr:
				if key := lastName(n.Key); key == "UserJWT" || key == "SessionSignalKey" {
					first(&handed, n.Pos())
				}
			case *ast.AssignStmt:
				for _, left := range n.Lhs {
					if ix, ok := left.(*ast.IndexExpr); ok {
						left = ix.Index
						if lastName(left) != "SessionSignalKey" {
							continue
						}
					} else if _, field := left.(*ast.SelectorExpr); !field || lastName(left) != "UserJWT" {
						continue
					}
					first(&handed, n.Pos())
				}
			}
			return true
		})
		if handed != token.NoPos && (asked == token.NoPos || handed < asked) {
			out = append(out, handOver{fn: fn.Name.Name, line: fset.Position(handed).Line})
		}
	}
	return out
}

// lastName is x's own name: Sel of a selector, the name of an identifier.
func lastName(x ast.Expr) string {
	switch x := x.(type) {
	case *ast.SelectorExpr:
		return x.Sel.Name
	case *ast.Ident:
		return x.Name
	}
	return ""
}

func TestUnaskedHandOversFindsEveryShape(t *testing.T) {
	t.Parallel()
	for body, want := range map[string]bool{
		`_ = auth.OwnerSession(ctx, id)`:                                   true,
		`exec.UserJWT = jwt`:                                               true,
		`_ = Exec{UserJWT: jwt}`:                                           true,
		`signal[auth.SessionSignalKey] = jwt`:                              true,
		`_ = map[string]any{auth.SessionSignalKey: jwt}`:                   true,
		`_ = auth.OwnerSession(ctx, id); ctx, _ = s.withHandedSession()`:   true,
		`ctx, _ = s.withHandedSession(); _ = auth.OwnerSession(ctx, id)`:   false,
		`ctx, _ = auth.WithHandedSession(); exec.UserJWT = jwt`:            false,
		`s.handSession(ctx, chat, exec, inputs)`:                           false,
		`_, _ = auth.SessionFor(ctx, id)`:                                  false,
		`/* exec.UserJWT = jwt */ log("OwnerSession", "SessionSignalKey")`: false,
	} {
		got := unaskedHandOvers(t, "shape.go", []byte("package p\n\nfunc f() { "+body+" }\n"))
		if (len(got) == 1) != want {
			t.Errorf("%s: found %v, want one: %v", body, got, want)
		}
	}
}
