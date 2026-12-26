// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/reliant-labs/forge/pkg/orm"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// TestEveryMessageWriterIsFenced: a message or mailbox row written under an
// answer fence (core.WithAnswerFence) is written only while the question is
// still pending under that claim. Every writer in this package refuses a lost
// claim with core.ErrAnswerFenceLost and writes nothing, on its own and inside
// a caller's transaction; it writes under the claim it holds; and no message
// or mailbox insert anywhere bypasses the fence (the source scan).
func TestEveryMessageWriterIsFenced(t *testing.T) {
	t.Parallel()
	f := newMsgFixture(t, "chat-fence")
	ctx := context.Background()
	user := reliantv1.MessageRole_MESSAGE_ROLE_USER
	q := &core.Question{ID: "fence-q", ChatID: f.chat, WorkflowID: "wf", ThreadID: f.main, StepID: "ask",
		Status: core.QuestionStatusPending, Async: true, CreatedAt: t0}
	if err := store.InsertQuestion(ctx, f.env.ORM, q); err != nil {
		t.Fatal(err)
	}
	token, err := store.ClaimAsyncAnswer(ctx, f.env.ORM, q.ID, "", sp(`{"answer":"yes"}`))
	if err != nil || token == "" {
		t.Fatalf("ClaimAsyncAnswer = %q, %v", token, err)
	}

	// Each writer writes the message or mailbox row named id.
	report := func(id string) *core.AgentMessage {
		m := mailMsg(id, f.chat, f.spawn, f.main, core.AgentMessageKindCompletion, t0)
		m.ToolCallID = sp("call-" + id)
		return m
	}
	seq := int64(100)
	nextSeq := func() int64 { seq++; return seq }
	writers := []struct {
		name    string
		mailbox bool
		write   func(ctx context.Context, id string) error
	}{
		{"InsertMessage", false, func(ctx context.Context, id string) error {
			return store.InsertMessage(ctx, f.env.ORM, f.msg(id, f.main, f.mainCW0, nextSeq(), user))
		}},
		{"InsertMessageOnce", false, func(ctx context.Context, id string) error {
			_, err := store.InsertMessageOnce(ctx, f.env.ORM, f.msg(id, f.main, f.mainCW0, nextSeq(), user))
			return err
		}},
		{"SaveMessageAtomic", false, func(ctx context.Context, id string) error {
			_, err := store.SaveMessageAtomic(ctx, f.env.ORM, atomicWrite(f, id, 1))
			return err
		}},
		{"EnqueueAgentMessage", true, func(ctx context.Context, id string) error {
			return store.EnqueueAgentMessage(ctx, f.env.ORM, mailMsg(id, f.chat, f.spawn, f.main, core.AgentMessageKindMessage, t0))
		}},
		{"EnqueueAgentMessageOnce", true, func(ctx context.Context, id string) error {
			_, err := store.EnqueueAgentMessageOnce(ctx, f.env.ORM, mailMsg(id, f.chat, f.spawn, f.main, core.AgentMessageKindMessage, t0))
			return err
		}},
		{"EnqueueAgentMessageIfAbsent", true, func(ctx context.Context, id string) error {
			_, err := store.EnqueueAgentMessageIfAbsent(ctx, f.env.ORM, report(id))
			return err
		}},
		{"EnqueueSpawnReport", true, func(ctx context.Context, id string) error {
			_, err := store.EnqueueSpawnReport(ctx, f.env.ORM, report(id))
			return err
		}},
	}
	written := func(t *testing.T, id string, mailbox bool) bool {
		t.Helper()
		if mailbox {
			m, err := store.GetAgentMessage(ctx, f.env.ORM, id)
			if err != nil {
				t.Fatal(err)
			}
			return m != nil
		}
		m, err := store.FindMessage(ctx, f.env.ORM, id)
		if err != nil {
			t.Fatal(err)
		}
		return m != nil
	}

	lost := core.WithAnswerFence(ctx, core.AnswerFence{QuestionID: q.ID, Token: "taken-over"})
	held := core.WithAnswerFence(ctx, core.AnswerFence{QuestionID: q.ID, Token: token})
	for _, w := range writers {
		t.Run(w.name, func(t *testing.T) {
			id := "lost-" + w.name
			if err := w.write(lost, id); !errors.Is(err, core.ErrAnswerFenceLost) {
				t.Fatalf("write under a lost claim = %v, want ErrAnswerFenceLost", err)
			}
			if written(t, id, w.mailbox) {
				t.Fatalf("a write under a lost claim left its row")
			}
			// Inside the caller's transaction the fence holds the same.
			id = "lost-tx-" + w.name
			err := f.env.ORM.RunTx(lost, orm.ReadCommitted, func(txCtx context.Context) error { return w.write(txCtx, id) })
			if !errors.Is(err, core.ErrAnswerFenceLost) {
				t.Fatalf("write in a transaction under a lost claim = %v, want ErrAnswerFenceLost", err)
			}
			if written(t, id, w.mailbox) {
				t.Fatalf("a write in a transaction under a lost claim left its row")
			}
		})
	}
	// The claim it holds admits a write. One writer per table is enough:
	// the slot and conflict writers would only collide with each other.
	for _, w := range []int{0, 2, 3} {
		id := "held-" + writers[w].name
		if err := writers[w].write(held, id); err != nil {
			t.Fatalf("%s under the held claim: %v", writers[w].name, err)
		}
		if !written(t, id, writers[w].mailbox) {
			t.Fatalf("%s under the held claim wrote nothing", writers[w].name)
		}
	}
	// Taking an answer back from a mailbox (a refused retry, a fresh
	// delivery's undelivered rows) is fenced too: under a lost claim it
	// deletes nothing.
	t.Run("reclaim", func(t *testing.T) {
		queued := mailMsg("reclaim-queued", f.chat, f.main, f.spawn, core.AgentMessageKindHumanMessage, t0)
		undelivered := mailMsg("reclaim-undelivered", f.chat, f.main, f.spawn, core.AgentMessageKindHumanMessage, t0)
		for _, m := range []*core.AgentMessage{queued, undelivered} {
			if err := store.EnqueueAgentMessage(ctx, f.env.ORM, m); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := f.env.SQL.Exec(`UPDATE agent_messages SET status = $1 WHERE id = $2`, int32(core.AgentMessageStatusUndelivered), undelivered.ID); err != nil {
			t.Fatal(err)
		}
		ids := []string{queued.ID, undelivered.ID}
		if _, _, err := store.ReclaimRefusedAsyncAnswer(lost, f.env.ORM, f.chat, f.spawn, ids); !errors.Is(err, core.ErrAnswerFenceLost) {
			t.Fatalf("ReclaimRefusedAsyncAnswer under a lost claim = %v, want ErrAnswerFenceLost", err)
		}
		if _, err := store.ClearUndeliveredAsyncAnswer(lost, f.env.ORM, f.chat, ids); !errors.Is(err, core.ErrAnswerFenceLost) {
			t.Fatalf("ClearUndeliveredAsyncAnswer under a lost claim = %v, want ErrAnswerFenceLost", err)
		}
		for _, id := range ids {
			if !written(t, id, true) {
				t.Fatalf("a delete under a lost claim took %s", id)
			}
		}
		deleted, delivered, err := store.ReclaimRefusedAsyncAnswer(held, f.env.ORM, f.chat, f.spawn, ids)
		if err != nil || deleted != 2 || delivered {
			t.Fatalf("ReclaimRefusedAsyncAnswer under the held claim = %d, %v, %v; want both unread rows taken back", deleted, delivered, err)
		}
	})
	// A claim resolved — the answer delivered — fences off a late write too.
	if ok, err := store.ResolveAsyncAnswerClaim(ctx, f.env.ORM, q.ID, token, sp(`{"answer":"yes"}`), "", t0); err != nil || !ok {
		t.Fatalf("ResolveAsyncAnswerClaim = %v, %v", ok, err)
	}
	if err := writers[0].write(held, "after-resolve"); !errors.Is(err, core.ErrAnswerFenceLost) {
		t.Fatalf("write after the claim resolved = %v, want ErrAnswerFenceLost", err)
	}

	t.Run("source", func(t *testing.T) { requireMessageInsertsFenced(t) })
}

// messageInsertRE matches an insert into the transcript or the mailbox.
var messageInsertRE = regexp.MustCompile(`(?is)INSERT\s+INTO\s+(messages|agent_messages)\b`)

// messageRowRE matches the model of a bun insert of a message row.
var messageRowRE = regexp.MustCompile(`\b(messageRow|agentMessageRow)\(|\b(Agent)?Message\b`)

// requireMessageInsertsFenced scans the source: in this package every
// function that inserts a message or mailbox row — its SQL, the generated
// CreateMessage / CreateAgentMessage, or a bun insert of a message row —
// calls withAnswerFence or holdAnswerFence; outside it nothing inserts one
// (it must go through this package's writers).
func requireMessageInsertsFenced(t *testing.T) {
	t.Helper()
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var parsed []*ast.File
	insertConsts := map[string]bool{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") || strings.HasSuffix(name, "_gen.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		parsed = append(parsed, file)
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || (gen.Tok != token.CONST && gen.Tok != token.VAR) {
				continue
			}
			for _, spec := range gen.Specs {
				vs := spec.(*ast.ValueSpec)
				for i, v := range vs.Values {
					if i < len(vs.Names) && messageInsertRE.MatchString(sourceOf(fset, name, v)) {
						insertConsts[vs.Names[i].Name] = true
					}
				}
			}
		}
	}
	var found int
	for _, file := range parsed {
		name := fset.Position(file.Pos()).Filename
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			inserts, fenced := false, false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.BasicLit:
					if messageInsertRE.MatchString(n.Value) {
						inserts = true
					}
				case *ast.Ident:
					if insertConsts[n.Name] {
						inserts = true
					}
				case *ast.CallExpr:
					switch callName(n) {
					case "CreateMessage", "CreateAgentMessage":
						inserts = true
					case "withAnswerFence", "holdAnswerFence":
						fenced = true
					case "Model":
						arg := ""
						if len(n.Args) == 1 {
							arg = sourceOf(fset, name, n.Args[0])
						}
						if strings.Contains(sourceOf(fset, name, n.Fun), "NewInsert()") &&
							messageRowRE.MatchString(arg) {
							inserts = true
						}
					}
				}
				return true
			})
			if inserts {
				found++
				if !fenced {
					t.Errorf("%s: %s inserts a message or mailbox row without withAnswerFence (answer_fence.go)", name, fn.Name.Name)
				}
			}
		}
	}
	// The scan must see the writers it guards; a rename that hid them all
	// would pass vacuously.
	if found < 7 {
		t.Fatalf("the scan found %d message writers in internal/store, want at least 7", found)
	}

	// Outside this package nothing inserts one directly.
	createRE := regexp.MustCompile(`\bstore\.Create(Agent)?Message\(`)
	for _, root := range []string{"..", filepath.Join("..", "..", "cmd")} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if filepath.Clean(path) == filepath.Clean(filepath.Join("..", "store")) {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, "_gen.go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if messageInsertRE.Match(src) || createRE.Match(src) {
				t.Errorf("%s inserts a message or mailbox row outside internal/store, past the answer fence", path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func callName(call *ast.CallExpr) string {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return fn.Name
	case *ast.SelectorExpr:
		return fn.Sel.Name
	}
	return ""
}

// sources caches the files sourceOf reads.
var sources sync.Map

// sourceOf is the source text of n, in the file name.
func sourceOf(fset *token.FileSet, name string, n ast.Node) string {
	cached, ok := sources.Load(name)
	if !ok {
		src, err := os.ReadFile(name)
		if err != nil {
			return ""
		}
		cached, _ = sources.LoadOrStore(name, src)
	}
	src := cached.([]byte)
	start, end := fset.Position(n.Pos()).Offset, fset.Position(n.End()).Offset
	if start < 0 || end > len(src) || start > end {
		return ""
	}
	return string(src[start:end])
}
