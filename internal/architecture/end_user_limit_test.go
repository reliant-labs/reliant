// Copyright (c) 2026 Reliant Labs

package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// ─── what a run may do is asked of one function ──────────────────────────
//
// A run started from an end user's run is limited as an end user's own run is,
// and its chat names no end user. So code that decides what a run may do asks
// authz.LimitOf (or goes by RuntimeContext.EndUserRun), never
// authz.ChatEndUser, which says whom a chat is billed and attributed to.
//
// Every caller of ChatEndUser is listed here with why it is not such a
// decision.

var chatEndUserCallers = map[string]string{
	"internal/authz/run_limit.go":                                    "LimitOf itself",
	"internal/authz/attachments.go":                                  "whose files a chat takes, beside what it made itself",
	"internal/integrations/chatattach/chatattach.go":                 "stamps the end user a file is for",
	"internal/workflow/runtime/activities/handlers/action.go":        "stamps: tells the call whom the run is for",
	"internal/workflow/runtime/activities/handlers/execute_tools.go": "stamps: tells the call whom the run is for",
	"internal/workflow/runtime/activities/handlers/call_llm.go":      "adds to the limit it is handed, never replaces it",
	"internal/llm/tools/start_run.go":                                "attributes the run it starts",
	"internal/llm/tools/run_tools.go":                                "reads whose the other run is, against the caller's limit",
	"internal/handlers/chat/rpc_continue_chat_in_project.go":         "general chats only, which no limited run is in",
}

func TestOnlyListedCodeReadsAChatsEndUser(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	found := map[string]bool{}
	for _, dir := range []string{"internal", "pkg"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") ||
				strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, "_gen.go") {
				return err
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if err != nil {
				return err
			}
			rel := filepath.ToSlash(strings.TrimPrefix(path, root+string(filepath.Separator)))
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				switch fn := call.Fun.(type) {
				case *ast.SelectorExpr:
					if pkg, ok := fn.X.(*ast.Ident); ok && pkg.Name == "authz" && fn.Sel.Name == "ChatEndUser" {
						found[rel] = true
					}
				case *ast.Ident:
					if file.Name.Name == "authz" && fn.Name == "ChatEndUser" {
						found[rel] = true
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for file := range found {
		if chatEndUserCallers[file] == "" {
			t.Errorf("%s reads a chat's end user: to decide what a run may do use authz.LimitOf, or list it in chatEndUserCallers with why it decides nothing", file)
		}
	}
	for file := range chatEndUserCallers {
		if !found[file] {
			t.Errorf("%s no longer reads a chat's end user: remove it from chatEndUserCallers", file)
		}
	}
}
