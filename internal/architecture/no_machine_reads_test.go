package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// A step that asks whether the chat has a machine (chats.no_machine) also asks
// whether it may use one for the project (authz.ChatMayUseMachine): a chat
// with a machine may still be refused it.
//
// Every function of the run activities that reads .NoMachine calls one of the
// functions that answer, or is listed here with why it needn't.

var noMachineReads = map[string]string{
	"chatDaemonSelector":                "names the chat's pin; its callers ask before they use it",
	"isGroupChat":                       "says what kind of chat it is",
	"launchRunMachine":                  "names the pin whose synced presets are read from the database",
	"resolveChatProjectsThreadWorktree": "looks a worktree up in the database",
	"resolveRunExecutorContext":         "carries the chat's fact to its callers, which ask",
	"threadContext":                     "marks the run's context; buildRequest asks",
	"threadHome":                        "reads which project a worktree is of",
	"worktreeAddSuggestion":             "words a hint after the command ran",
}

// machineRuleAnswers are the names a function asks by: the rule, its wrappers,
// and the answer carried in a field.
var machineRuleAnswers = map[string]bool{
	"ChatMayUseMachine": true, "ChatMayUseAMachine": true, "chatMayUseMachine": true,
	"runMayUseMachine": true, "machineRefusal": true, "MachineRefused": true,
}

func TestNoMachineReadersAskTheMachineRule(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(root(t), "internal/workflow/runtime/activities/handlers")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	reads, silent := 0, map[string]string{}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, e.Name()), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for name, asks := range noMachineReaders(file) {
			reads++
			if !asks {
				silent[name] = e.Name()
			}
		}
	}
	if reads == 0 {
		t.Fatal("the guard found no reader")
	}

	var problems []string
	for name, file := range silent {
		if noMachineReads[name] == "" {
			problems = append(problems, file+": "+name+" reads .NoMachine and doesn't ask authz.ChatMayUseMachine: "+
				"ask it for the project the step works in, or list the function with why it needn't")
		}
	}
	for name := range noMachineReads {
		if _, ok := silent[name]; !ok {
			problems = append(problems, "noMachineReads lists "+name+", which asks or no longer reads .NoMachine: remove the entry")
		}
	}
	sort.Strings(problems)
	for _, p := range problems {
		t.Error(p)
	}
}

// noMachineReaders are file's functions that read a .NoMachine, each with
// whether it asks the rule.
func noMachineReaders(file *ast.File) map[string]bool {
	out := map[string]bool{}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		var reads, asks bool
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				reads = reads || n.Sel.Name == "NoMachine"
				asks = asks || machineRuleAnswers[n.Sel.Name]
			case *ast.Ident:
				asks = asks || machineRuleAnswers[n.Name]
			}
			return true
		})
		if reads {
			out[fn.Name.Name] = asks
		}
	}
	return out
}

func TestNoMachineReaders(t *testing.T) {
	t.Parallel()
	file, err := parser.ParseFile(token.NewFileSet(), "x.go", `package x
func silent(c *C) bool { return c.NoMachine }
func asks(c *C) bool { return c.NoMachine || machineRefusal(c) != "" }
func carried(c *C, r R) bool { return !c.NoMachine && !r.MachineRefused }
func unrelated(c *C) bool { return c.Archived }
func sets() C { return C{NoMachine: true} }
`, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	got := noMachineReaders(file)
	if len(got) != 3 || got["silent"] || !got["asks"] || !got["carried"] {
		t.Fatalf("readers = %v, want silent false, asks and carried true", got)
	}
}
