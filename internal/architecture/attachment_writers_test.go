// Copyright (c) 2026 Reliant Labs

package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// ─── every attachment a run makes is stamped from its chat ───────────────
//
// An attachment belongs to the end user its run acts for. chatattach.Stamp
// records that, with the chat's owner and org, and authz compares it wherever
// a chat asks for a file by id. A new writer that fills those columns itself
// (or not at all) would store a run's file as no end user's.
//
// So a function that builds an attachment row calls Stamp, or is listed here
// with why it is not a run's write.

var attachmentBuilders = map[string]string{
	"internal/handlers/attachment/rpc_upload_attachment.go":     "a signed-in caller's upload; no run and no chat",
	"internal/handlers/attachment/rpc_create_file_reference.go": "a signed-in caller's file reference; no run and no chat",
	"internal/store/attachment_repo_ext.go":                     "maps between a row and core.Attachment",
}

// attachmentTypes are the packages whose Attachment is the stored row.
var attachmentTypes = []string{"db", "core", "store"}

func TestAttachmentsARunMakesAreStamped(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	unstamped := map[string]bool{}
	stamped := 0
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
			for _, decl := range file.Decls {
				builds, stamps := attachmentUse(file.Name.Name, decl)
				switch {
				case builds && stamps:
					stamped++
				case builds:
					unstamped[rel] = true
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for file := range unstamped {
		if attachmentBuilders[file] == "" {
			t.Errorf("%s builds an attachment without chatattach.Stamp: stamp it from the run's chat, or list it in attachmentBuilders with why it is not a run's write", file)
		}
	}
	for file := range attachmentBuilders {
		if !unstamped[file] {
			t.Errorf("%s no longer builds an attachment: remove it from attachmentBuilders", file)
		}
	}
	if stamped == 0 {
		t.Error("found no stamped writer: the guard is not reading what it guards")
	}
}

// attachmentUse reports whether decl builds an attachment row and whether it
// calls chatattach.Stamp.
func attachmentUse(pkg string, decl ast.Decl) (builds, stamps bool) {
	ast.Inspect(decl, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CompositeLit:
			switch typ := n.Type.(type) {
			case *ast.SelectorExpr:
				x, ok := typ.X.(*ast.Ident)
				builds = builds || (ok && typ.Sel.Name == "Attachment" && slices.Contains(attachmentTypes, x.Name))
			case *ast.Ident:
				builds = builds || (typ.Name == "Attachment" && slices.Contains(attachmentTypes, pkg))
			}
		case *ast.CallExpr:
			switch fun := n.Fun.(type) {
			case *ast.SelectorExpr:
				x, ok := fun.X.(*ast.Ident)
				stamps = stamps || (ok && x.Name == "chatattach" && fun.Sel.Name == "Stamp")
			case *ast.Ident:
				stamps = stamps || (pkg == "chatattach" && fun.Name == "Stamp")
			}
		}
		return true
	})
	return builds, stamps
}

// chatattach.Stamp goes by whom the run was started for, which an activity
// learns from the RuntimeContext it is dispatched with. So every function that
// builds one puts the run's attribution on it.
func TestEveryRuntimeContextCarriesTheRunsAttribution(t *testing.T) {
	t.Parallel()
	dir := filepath.Join("..", "workflow", "runtime")
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	built := 0
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			literals, attributed := runtimeContexts(decl)
			built += len(literals)
			if len(literals) > attributed {
				t.Errorf("%s builds a types.RuntimeContext without the run's Attribution: set it (runAttributionFrom)",
					fset.Position(literals[0].Pos()))
			}
		}
	}
	if built == 0 {
		t.Error("found no RuntimeContext: the guard is not reading what it guards")
	}
}

// runtimeContexts is the RuntimeContext literals decl builds, and how many
// attributions it sets: in a literal, or by assigning the field.
func runtimeContexts(decl ast.Decl) (literals []*ast.CompositeLit, attributed int) {
	ast.Inspect(decl, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CompositeLit:
			if typ, ok := n.Type.(*ast.SelectorExpr); ok && typ.Sel.Name == "RuntimeContext" {
				literals = append(literals, n)
			}
		case *ast.KeyValueExpr:
			if key, ok := n.Key.(*ast.Ident); ok && key.Name == "Attribution" {
				attributed++
			}
		case *ast.AssignStmt:
			for _, lhs := range n.Lhs {
				if sel, ok := lhs.(*ast.SelectorExpr); ok && sel.Sel.Name == "Attribution" {
					attributed++
				}
			}
		}
		return true
	})
	return literals, attributed
}

// ─── which chat made a file, and who attached it ─────────────────────────
//
// A chat started from an end user's run takes by id only the files it made
// (attachments.made_in_chat_id) and those its history holds, unless a person
// attached them by hand. So Stamp alone says which chat made a file, and each
// place that says a person attached one is listed.

var madeInChatSetters = map[string]bool{
	"internal/integrations/chatattach/chatattach.go Stamp": true,
	// Maps between a row and core.Attachment.
	"internal/store/attachment_repo_ext.go InsertAttachment": true,
	"internal/store/attachment_repo_ext.go attachmentToCore": true,
}

var personAttachers = map[string]string{
	"internal/handlers/chat/chat_attachments.go Service.requireUsableAttachments": "a send's own check",
	"internal/messagewrite/service.go service.saveMessageToThread":                "a send, or a new chat's first message",
	"internal/threads/save_message.go Service.buildUserContentBlocks":             "a save marked AttachedByAPerson",
	"internal/workflow/runtime/activities/handlers/drain_agent_messages.go":       "a message a person queued",
}

func TestOnlyStampSaysWhichChatMadeAFile(t *testing.T) {
	t.Parallel()
	setters, persons := map[string]bool{}, map[string]bool{}
	eachProductionFile(t, func(rel string, file *ast.File) {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.KeyValueExpr:
					switch key, _ := x.Key.(*ast.Ident); {
					case key == nil:
					case key.Name == "MadeInChatID":
						setters[rel+" "+funcName(fn)] = true
					case key.Name == "AttachedByAPerson":
						persons[rel] = true
					}
				case *ast.AssignStmt:
					for _, lhs := range x.Lhs {
						switch sel, _ := lhs.(*ast.SelectorExpr); {
						case sel == nil:
						case sel.Sel.Name == "MadeInChatID":
							setters[rel+" "+funcName(fn)] = true
						case sel.Sel.Name == "AttachedByAPerson":
							persons[rel] = true
						}
					}
				case *ast.CallExpr:
					if sel, ok := x.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "WithPersonAttaching" {
						persons[rel+" "+funcName(fn)] = true
					}
				}
				return true
			})
		}
	})
	for place := range setters {
		if !madeInChatSetters[place] {
			t.Errorf("%s sets MadeInChatID: only chatattach.Stamp says which chat made a file", place)
		}
	}
	for place := range madeInChatSetters {
		if !setters[place] {
			t.Errorf("%s is no longer found: remove it from madeInChatSetters", place)
		}
	}
	checkListed(t, "personAttachers", personAttachers, persons,
		"says a person attached a file: a run's ids must not be read that way, so list it in personAttachers with why these are a person's")
}
