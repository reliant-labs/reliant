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

// ─── every new chat says whose it is, and who reads it ───────────────────
//
// A chat's end user (chats.end_user_id) decides what its runs may do, and a
// chat created without it is treated as no end user's. Its visibility decides
// who else reads it. So each function that creates a chat is listed here with
// what it does about both.

var chatCreators = map[string]string{
	"internal/launch/launcher.go launchNew":                                        "end user from launch.Spec.EndUserID; visibility from authz.NewChatVisibility, private unless asked",
	"internal/handlers/chat/rpc_branch_chat.go BranchChat":                         "copies the source chat's end user; starts private",
	"internal/handlers/chat/rpc_continue_chat_in_project.go ContinueChatInProject": "refuses a source chat with an end user; starts private",

	"internal/store/chat_repo_ext.go InsertChat":  "stores the caller's chat as given",
	"internal/rowreads/chat_writes.go CreateChat": "stores the caller's chat as given",

	"internal/db/dbtest/toolcall.go SeedToolCall":                  "test seed: no end user, private",
	"internal/db/dbtest/transcript_bodies.go SeedTranscriptBodies": "test seed: no end user, private",
	"internal/pipeline/grants/grantstest/grantstest.go Seed":       "test seed: no end user, private",
	"internal/viewertest/started_run.go SeedStartedRun":            "test seed: no end user, private",
	"internal/viewertest/viewertest.go New":                        "test seed: no end user; shares its chat with SQL",
}

// chatSharers are the creators that may set a new chat's visibility. Every
// other one must leave it unset, which is private.
var chatSharers = map[string]bool{"internal/launch/launcher.go launchNew": true}

func TestEveryChatCreatorSaysWhatItDoesWithTheEndUser(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	found := map[string]bool{}
	shares := map[string]bool{}
	for _, dir := range []string{"cmd", "internal", "pkg"} {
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
			for _, decl := range file.Decls {
				if fn, ok := decl.(*ast.FuncDecl); ok && createsChat(fn) {
					found[rel+" "+fn.Name.Name] = true
					if setsVisibility(fn) {
						shares[rel+" "+fn.Name.Name] = true
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(found) == 0 {
		t.Fatal("found no chat creator: the guard is not reading what it guards")
	}
	for creator := range found {
		if chatCreators[creator] == "" {
			t.Errorf("%s creates a chat: give it the right end user (chats.end_user_id) or refuse a chat that has one, then list it in chatCreators with which it does", creator)
		}
	}
	for creator := range shares {
		if !chatSharers[creator] {
			t.Errorf("%s creates a chat and sets its visibility: a new chat is private unless authz.NewChatVisibility says otherwise (chatSharers)", creator)
		}
	}
	for creator := range chatSharers {
		if !shares[creator] {
			t.Errorf("%s no longer sets a new chat's visibility: remove it from chatSharers", creator)
		}
	}
	for creator := range chatCreators {
		if !found[creator] {
			t.Errorf("%s no longer creates a chat: remove it from chatCreators", creator)
		}
	}
}

// createsChat reports whether fn calls CreateChat or InsertChat.
func createsChat(fn *ast.FuncDecl) (creates bool) {
	ast.Inspect(fn, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		var name string
		switch fun := call.Fun.(type) {
		case *ast.SelectorExpr:
			name = fun.Sel.Name
		case *ast.Ident:
			name = fun.Name
		}
		creates = creates || name == "CreateChat" || name == "InsertChat"
		return true
	})
	return creates
}

// setsVisibility reports whether fn sets a Visibility or SharedAt field, in a
// composite literal or by assignment.
func setsVisibility(fn *ast.FuncDecl) (sets bool) {
	named := func(name string) bool { return name == "Visibility" || name == "SharedAt" }
	ast.Inspect(fn, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.KeyValueExpr:
			key, ok := n.Key.(*ast.Ident)
			sets = sets || ok && named(key.Name)
		case *ast.AssignStmt:
			for _, lhs := range n.Lhs {
				sel, ok := lhs.(*ast.SelectorExpr)
				sets = sets || ok && named(sel.Sel.Name)
			}
		}
		return true
	})
	return sets
}
