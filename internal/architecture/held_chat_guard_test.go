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

// ─── A held chat's runs start and go on nowhere (internal/chathold) ─────────

// heldChatChecks are the functions that start a chat's run, or send one a
// signal that lets it go on, with why each may.
var heldChatChecks = map[string]string{
	"internal/handlers/chat/thread_scope.go startChatRun":                        "asks chathold first",
	"internal/launch/launcher.go start":                                          "a new chat, or an existing one launchPending asked chathold about",
	"internal/workflow/pause_service.go SignalWithRecovery":                      "asks chathold first",
	"internal/workflow/pause_service.go ResumeExpiredWorkflow":                   "asks chathold first",
	"internal/workflow/pause_service.go resetInterruptedForResume":               "its callers asked chathold first",
	"internal/workflow/reset.go ResetExpiredWorkflow":                            "its callers asked chathold first",
	"internal/workflow/reset.go ResetInterruptedWorkflow":                        "its caller's callers asked chathold first",
	"internal/workflow/reconciliation/reconciler.go recoverStuckWorkflowByReset": "an open run is replayed, its pause included",
	"internal/temporal/stopnudge/stopnudge.go ResetWorkflowExecution":            "the client every caller here resets through",
}

// TestEveryStartOfAChatsRunAsksWhetherItIsHeld: a run of a chat is started
// (DynamicWorkflow), or an ended one reset into a new run, only where a held
// chat is refused. A new place has to ask, or say here why it need not.
func TestEveryStartOfAChatsRunAsksWhetherItIsHeld(t *testing.T) {
	t.Parallel()

	repo := root(t)
	var got []string
	err := filepath.WalkDir(filepath.Join(repo, "internal"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, "_gen.go") {
			return err
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !strings.Contains(string(src), "ExecuteWorkflow") && !strings.Contains(string(src), "ResetWorkflowExecution") &&
			!strings.Contains(string(src), "ResetExpiredWorkflow") && !strings.Contains(string(src), "ResetInterruptedWorkflow") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(repo, path)
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok && startsAChatsRun(call) {
					if at := filepath.ToSlash(rel) + " " + fn.Name.Name; !slices.Contains(got, at) {
						got = append(got, at)
					}
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range got {
		if heldChatChecks[at] == "" {
			t.Errorf("%s starts a chat's run or resets one: refuse a held chat there (chathold.Check), then list it in heldChatChecks", at)
		}
	}
	for at := range heldChatChecks {
		if !slices.Contains(got, at) {
			t.Errorf("heldChatChecks lists %s, which starts nothing any more", at)
		}
	}
}

// startsAChatsRun reports whether call starts a chat's workflow or resets a run.
func startsAChatsRun(call *ast.CallExpr) bool {
	switch lastName(call.Fun) {
	case "ExecuteWorkflow":
		return slices.ContainsFunc(call.Args, func(a ast.Expr) bool { return lastName(a) == "DynamicWorkflow" })
	case "ResetExpiredWorkflow", "ResetInterruptedWorkflow", "ResetWorkflowExecution":
		return true
	}
	return false
}
