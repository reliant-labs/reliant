// Copyright (c) 2026 Reliant Labs

package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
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

// eachProductionFile parses the Go of internal and pkg that is neither a test
// nor generated, and hands each file to visit with its path from the root.
func eachProductionFile(t *testing.T, visit func(rel string, file *ast.File)) {
	t.Helper()
	root := filepath.Join("..", "..")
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
			visit(filepath.ToSlash(strings.TrimPrefix(path, root+string(filepath.Separator))), file)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// checkListed fails for what was found and is not listed, and for what is
// listed and no longer found.
func checkListed(t *testing.T, list string, listed map[string]string, found map[string]bool, unlisted string) {
	t.Helper()
	for place := range found {
		if listed[place] == "" {
			t.Errorf("%s %s", place, unlisted)
		}
	}
	for place := range listed {
		if !found[place] {
			t.Errorf("%s is no longer found: remove it from %s", place, list)
		}
	}
}

func TestOnlyListedCodeReadsAChatsEndUser(t *testing.T) {
	t.Parallel()
	found := map[string]bool{}
	eachProductionFile(t, func(rel string, file *ast.File) {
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
	})
	checkListed(t, "chatEndUserCallers", chatEndUserCallers, found,
		"reads a chat's end user: to decide what a run may do use authz.LimitOf, or list it in chatEndUserCallers with why it decides nothing")
}

// The same decision can be made without ChatEndUser, from the field itself or
// in SQL. A marked chat's end_user_id is NULL, so each place that asks either
// way is listed with why the mark does not change its answer.
//
// The source is not type-checked, so a comparison of any field called
// EndUserID is listed, a chat's or not.

var endUserIDComparisons = map[string]string{
	// Not a chat: a caller's token, a request, a filter or a recorded answer.
	"internal/accesstokenclient/end_user.go Client.ExchangeEndUserSessionToken":                                  "the exchanged token against the request",
	"internal/auth/authenticator.go Verified.EndUserID":                                                          "a token's claims",
	"internal/auth/machinetoken.go ClaimsForAccessToken":                                                         "a token's account",
	"internal/auth/run_attribution_sign.go SignRunAttribution":                                                   "who a run is billed to",
	"internal/authz/attachments.go HeldAttachment":                                                               "whose a file is",
	"internal/authz/attachments.go SameEndUser":                                                                  "whose a file is",
	"internal/handlers/approval/engine_decide.go EngineDecision.sameDecision":                                    "a repeated decision",
	"internal/handlers/approval/engine_decide.go recordedEngineDecision":                                         "a recorded decision",
	"internal/handlers/engine_run/rpc_get_run.go Service.readRunAndActivity":                                     "what an end user's own token may read",
	"internal/handlers/run/rpc_start_run.go Service.Start":                                                       "the request's options",
	"internal/handlers/run/rpc_start_run.go Service.startWithNewSession":                                         "the request's options",
	"internal/launch/launcher.go Launcher.launch":                                                                "the start of an end user's own chat",
	"internal/launch/launcher.go Launcher.launchNew":                                                             "the start of an end user's own chat",
	"internal/store/engine_run_repo_ext.go ListEnginePending":                                                    "a list filter",
	"internal/store/engine_run_repo_ext.go ListEngineRuns":                                                       "a list filter",
	"internal/tokenauthority/memory.go Memory.ExchangeEndUserSessionToken":                                       "the request",
	"internal/triggers/runevents/emit.go EndUserMark.With":                                                       "the mark itself",
	"internal/triggers/runevents/emit.go WriteEndUserMark":                                                       "the mark itself",
	"internal/workflow/runtime/written.go setRootWrittenInputs":                                                  "what the root load answered, which includes the mark",
	"internal/workflow/runtime/activities/handlers/load_workflow.go LoadWorkflowActivity.resolveWorkflowContext": "who the run is billed to; the mark is read beside it (endUserInputs)",

	// A chat's, where the mark cannot change the answer.
	"internal/handlers/chat/chat_collaboration.go Service.withStartAuthor":   "a branch's first send, and a marked chat cannot be branched",
	"internal/handlers/chat/chat_crud.go Service.startChat":                  "the start of an end user's own chat",
	"internal/handlers/chat/rpc_branch_chat.go Service.BranchChat":           "a marked chat is refused above",
	"internal/handlers/chat/rpc_move_chat_to_project.go Service.moveMachine": "the mark is read next to it",
	"internal/handlers/chat/rpc_set_chat_daemon.go Service.SetChatDaemon":    "the write under it checks the mark",
	"internal/launch/launcher.go Launcher.launchPending":                     "a branch's first send, and a marked chat cannot be branched",
	"internal/llm/tools/run_tools.go resolveRunWhere":                        "the other run's end user against the caller's limit",
	"internal/store/chat_repo_ext.go GetChatRow":                             "a machine placement, and a marked chat is stored with no machine",
	"internal/store/chat_repo_ext.go chatToRow":                              "a machine placement, and a marked chat is stored with no machine",
	"internal/store/attachment_repo_ext.go GetAttachmentsForChat":            "the mark is read where the chat names no end user",
	"internal/store/chats_with_activity_repo_ext.go chatFromView":            "a machine placement, and a marked chat is stored with no machine",

	// A chat's, where a marked chat is meant to answer as the owner's own.
	"internal/handlers/change_attribution/rpc_list_change_contributions.go teamMaySee": "lists no words of the chat, so a marked run's pull request is listed to the team like the owner's others",
}

func TestOnlyListedCodeComparesAnEndUserID(t *testing.T) {
	t.Parallel()
	found := map[string]bool{}
	eachProductionFile(t, func(rel string, file *ast.File) {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.BinaryExpr:
					if (x.Op == token.EQL || x.Op == token.NEQ) && (namesEndUserID(x.X) || namesEndUserID(x.Y)) {
						found[rel+" "+funcName(fn)] = true
					}
				case *ast.CallExpr:
					// hasEndUser is that comparison by another name.
					if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "hasEndUser" {
						found[rel+" "+funcName(fn)] = true
					}
				}
				return true
			})
		}
	})
	checkListed(t, "endUserIDComparisons", endUserIDComparisons, found,
		"compares an end user id: a chat's run may be limited with none (authz.LimitOf), so ask that, or list it in endUserIDComparisons with why the mark changes nothing")
}

// namesEndUserID reports whether e reads a field called EndUserID, itself or
// as what a call is handed.
func namesEndUserID(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.SelectorExpr:
		return x.Sel.Name == "EndUserID"
	case *ast.StarExpr:
		return namesEndUserID(x.X)
	case *ast.ParenExpr:
		return namesEndUserID(x.X)
	case *ast.CallExpr:
		return slices.ContainsFunc(x.Args, namesEndUserID)
	}
	return false
}

// funcName is fn's name, with its receiver's type.
func funcName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	typ := fn.Recv.List[0].Type
	if star, ok := typ.(*ast.StarExpr); ok {
		typ = star.X
	}
	if index, ok := typ.(*ast.IndexExpr); ok {
		typ = index.X
	}
	if id, ok := typ.(*ast.Ident); ok {
		return id.Name + "." + fn.Name.Name
	}
	return fn.Name.Name
}

// endUserIDSQL is each statement that asks whether a row has an end user and
// does not ask for the mark with it.
var endUserIDSQL = map[string]string{
	"internal/store/chat_repo_ext.go pinChatDaemonIfUnsetSQL":      "a marked chat is stored with no machine, which it also asks",
	"internal/store/chat_repo_ext.go PinChatDaemonIfUnset":         "reads back what pinChatDaemonIfUnsetSQL would not write",
	"internal/store/chat_repo_ext.go listChatsQueuedForMachineSQL": "a marked chat is stored with no machine",
	"internal/store/chat_repo_ext.go listChatsPausedForMachineSQL": "a marked chat is stored with no machine",
}

var (
	asksEndUserID = regexp.MustCompile(`(?i)\bend_user_id\s+IS\s+(NOT\s+)?NULL\b`)
	// markSQL are the store's fragments that ask for the mark.
	markSQL = []string{"launchedFromEndUserRunSQL", "launchMarkedSQL", "ownerChatSQL"}
)

func TestSQLThatAsksForAnEndUserAsksForTheMark(t *testing.T) {
	t.Parallel()
	found := map[string]bool{}
	eachProductionFile(t, func(rel string, file *ast.File) {
		// statement judges one whole string expression: its literals
		// together, and the fragments it joins.
		statement := func(name string, e ast.Expr) {
			var text strings.Builder
			var marked bool
			ast.Inspect(e, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.BasicLit:
					if x.Kind == token.STRING {
						text.WriteString(x.Value)
					}
				case *ast.Ident:
					marked = marked || slices.Contains(markSQL, x.Name)
				}
				return true
			})
			if asksEndUserID.MatchString(text.String()) && !marked {
				found[rel+" "+name] = true
			}
		}
		var walk func(name string, n ast.Node)
		walk = func(name string, n ast.Node) {
			ast.Inspect(n, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.BinaryExpr:
					if x.Op == token.ADD {
						statement(name, x)
						return false
					}
				case *ast.BasicLit:
					statement(name, x)
				}
				return true
			})
		}
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				walk(funcName(d), d)
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					if value, ok := spec.(*ast.ValueSpec); ok {
						walk(value.Names[0].Name, value)
					}
				}
			}
		}
	})
	checkListed(t, "endUserIDSQL", endUserIDSQL, found,
		"asks whether a row has an end user and not whether its run was started from one's: add the mark (ownerChatSQL, launchedFromEndUserRunSQL), or list it in endUserIDSQL with why it changes nothing")
}
