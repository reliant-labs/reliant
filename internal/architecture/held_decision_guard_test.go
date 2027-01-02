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

// ─── A held chat's open questions and approvals are decided nowhere ─────────

// underTheLock marks a function that saves a person's decision through
// workflow.PauseService.SaveDecision, which the test checks that it calls.
const underTheLock = "through SaveDecision"

// decisionWriters are the functions that resolve an approval or a question,
// with why each may. An async question whose answer is a message is claimed,
// not resolved, and the send of that message asks.
var decisionWriters = map[string]string{
	"internal/handlers/approval/approval.go resolve":                      underTheLock,
	"internal/handlers/question/rpc_resolve_question.go resolvePending":   underTheLock,
	"internal/handlers/question/node_answer.go resolveNodeContinueAnswer": underTheLock,
	"internal/handlers/question/async_answer.go recordAsyncAnswer":        underTheLock,

	"internal/handlers/chat/chat_collaboration.go resolveQuestionAsSender": "a send has the run-control lock and asked chathold under it",
	"internal/connectiongrants/cards.go closeCard":                         "no run waits for the card of an access request",
	"internal/secretrequests/decide.go closeCard":                          "no run waits for the card of a secret request",
	"internal/runs/service.go voidPendingQuestions":                        "the run is being ended, which a hold allows",
	"internal/workflow/runtime/activities/handlers/question.go Execute":    "the run itself, at the question's time limit",

	"internal/approvalwrite/service.go UpdateApprovalStatus": "the writer the others call",
	"internal/approvalwrite/service.go DecideApproval":       "the writer the others call",
	"internal/questions/questions.go ResolveQuestion":        "the writer the others call",
}

// resolvesADecision reports whether call resolves an approval or a question.
func resolvesADecision(call *ast.CallExpr) bool {
	if _, ok := call.Fun.(*ast.SelectorExpr); !ok {
		return false
	}
	return slices.Contains([]string{"DecideApproval", "UpdateApprovalStatus", "ResolveQuestion", "AnswerQuestion", "AnswerQuestionOwingDelivery"}, lastName(call.Fun))
}

// TestEveryDecisionIsSavedUnderTheChatsLock: a person's decision is saved only
// where no hold can begin beside it. A new place saves through SaveDecision, or
// says here why it need not.
func TestEveryDecisionIsSavedUnderTheChatsLock(t *testing.T) {
	t.Parallel()

	repo := root(t)
	locked := map[string]bool{} // by function, whether it calls SaveDecision
	err := filepath.WalkDir(filepath.Join(repo, "internal"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, "_gen.go") {
			return err
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if text := string(src); !strings.Contains(text, "Approval") && !strings.Contains(text, "Question") {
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
			writes, locks := false, false
			ast.Inspect(fn, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					writes = writes || resolvesADecision(call)
					locks = locks || lastName(call.Fun) == "SaveDecision"
				}
				return true
			})
			if writes {
				locked[filepath.ToSlash(rel)+" "+fn.Name.Name] = locks
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for at, locks := range locked {
		switch why := decisionWriters[at]; {
		case why == "":
			t.Errorf("%s resolves an approval or a question: save a person's decision through SaveDecision, then list it in decisionWriters", at)
		case why == underTheLock && !locks:
			t.Errorf("%s no longer calls SaveDecision, so a hold can begin beside the decision it saves", at)
		}
	}
	for at := range decisionWriters {
		if _, ok := locked[at]; !ok {
			t.Errorf("decisionWriters lists %s, which resolves nothing any more", at)
		}
	}
}
