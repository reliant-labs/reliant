package opindex

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/testkit"
)

const todoProto = "proto/todo/v1/todo.proto"

// edited is the fixture with edits applied; a nil edit deletes the file.
func edited(edits map[string]func(string) string) map[string]string {
	out := maps.Clone(fixture)
	for path, edit := range edits {
		if edit == nil {
			delete(out, path)
			continue
		}
		out[path] = edit(out[path])
	}
	return out
}

func swap(old, now string) func(string) string {
	return func(s string) string {
		if !strings.Contains(s, old) {
			panic("the fixture has no " + old)
		}
		return strings.ReplaceAll(s, old, now)
	}
}

func buildTree(t *testing.T, files map[string]string) *Index {
	t.Helper()
	dir := t.TempDir()
	writeTree(t, dir, files)
	ix, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	return ix
}

func changesOf(rs []RemovedRPC) []string {
	out := []string{}
	for _, r := range rs {
		s := r.Name + " " + r.Change
		if r.RenamedTo != "" {
			s += " " + r.RenamedTo
		}
		out = append(out, s)
	}
	return out
}

func TestRemovedRPCs(t *testing.T) {
	const (
		create     = "todo.v1.TodoService/CreateTodo"
		list       = "todo.v1.TodoService/ListTodos"
		createLine = "  rpc CreateTodo(CreateTodoRequest) returns (CreateTodoResponse);\n"
	)
	for _, c := range []struct {
		name  string
		edits map[string]func(string) string
		want  []string
	}{
		{"nothing", nil, []string{}},
		{"an rpc added", map[string]func(string) string{todoProto: swap(createLine, createLine+"  rpc Extra(A) returns (B);\n")}, []string{}},
		{"an rpc removed", map[string]func(string) string{todoProto: swap(createLine, "")}, []string{create + " rpc_removed"}},
		{"an rpc renamed", map[string]func(string) string{todoProto: swap("rpc CreateTodo(", "rpc AddTodo(")},
			[]string{create + " rpc_renamed todo.v1.TodoService/AddTodo"}},
		{"an rpc renamed with its messages", map[string]func(string) string{todoProto: swap("CreateTodo", "AddTodo")},
			[]string{create + " rpc_renamed todo.v1.TodoService/AddTodo"}},
		// Two candidates: which one it became is a guess, so none is named.
		{"an ambiguous rename", map[string]func(string) string{todoProto: swap(createLine, "  rpc A(X) returns (Y);\n  rpc B(X) returns (Y);\n")},
			[]string{create + " rpc_removed"}},
		{"the service renamed", map[string]func(string) string{todoProto: swap("service TodoService", "service TaskService")},
			[]string{create + " rpc_renamed todo.v1.TaskService/CreateTodo", list + " rpc_renamed todo.v1.TaskService/ListTodos"}},
		{"the package renamed", map[string]func(string) string{todoProto: swap("package todo.v1;", "package todo.v2;")},
			[]string{create + " rpc_renamed todo.v2.TodoService/CreateTodo", list + " rpc_renamed todo.v2.TodoService/ListTodos"}},
		{"the proto deleted", map[string]func(string) string{todoProto: nil}, []string{create + " service_removed", list + " service_removed"}},
		{"the proto moved", map[string]func(string) string{todoProto: nil, "proto/todo/v1/moved.proto": func(string) string { return fixture[todoProto] }}, []string{}},
		{"a handler removed", map[string]func(string) string{"internal/handlers/todo/rpc_create_todo.go": nil}, []string{create + " handler_removed"}},
		{"an unrelated service with a same-named rpc", map[string]func(string) string{todoProto: swap(createLine, ""),
			"proto/other/v1/other.proto": func(string) string {
				return "syntax = \"proto3\";\npackage other.v1;\nservice OtherService {\n  rpc CreateTodo(P) returns (Q);\n}\n"
			}}, []string{create + " rpc_removed"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := changesOf(removedRPCs(buildTree(t, fixture), buildTree(t, edited(c.edits)))); !reflect.DeepEqual(got, c.want) {
				t.Errorf("removed = %q\nwant      %q", got, c.want)
			}
		})
	}
}

func TestParseProtoDeprecated(t *testing.T) {
	pf := parseProto([]byte(`package a.v1;
service Old {
  option deprecated = true;
  rpc One(A) returns (B);
}
service Live {
  rpc Two(A) returns (B) { option deprecated = true; }
  rpc Three(A) returns (B) {
    // option deprecated = true;
    option idempotency_level = NO_SIDE_EFFECTS;
  }
  rpc Four(A) returns (B) {
    option deprecated = true;
  }
}
message A { string x = 1 [deprecated = true]; }
`))
	got := map[string]bool{}
	for _, r := range pf.RPCs {
		got[r.Name] = r.Deprecated
	}
	if want := map[string]bool{"One": true, "Two": true, "Three": false, "Four": true}; !reflect.DeepEqual(got, want) {
		t.Errorf("deprecated = %v, want %v", got, want)
	}
}

// DiffRPCs compares the two ends, so it sees what a commit walk cannot: a
// removal behind more commits than a range maps, and not an rpc the branch
// itself added and dropped.
func TestDiffRPCsGit(t *testing.T) {
	testkit.Slow(t, "execs git")
	ctx := context.Background()
	r := newDiffRepo(t)
	r.write(fixture)
	base := r.commit("base")

	r.write(map[string]string{todoProto: strings.Replace(fixture[todoProto], "  rpc ListTodos", "  rpc Tmp(A) returns (B);\n  rpc ListTodos", 1)})
	r.commit("add Tmp")
	noCreate := strings.Replace(fixture[todoProto], "  rpc CreateTodo(CreateTodoRequest) returns (CreateTodoResponse);\n", "", 1)
	r.write(map[string]string{todoProto: noCreate})
	r.commit("drop Tmp and CreateTodo")
	for i := range release.MaxRangeCommits + 1 {
		r.git("commit", "-q", "--allow-empty", "-m", fmt.Sprintf("later %d", i))
	}
	head := r.git("rev-parse", "HEAD")

	d, err := DiffRPCs(ctx, r.dir, base, head)
	if err != nil {
		t.Fatal(err)
	}
	if got := changesOf(d.Removed); d.Base != base || d.Head != head || fmt.Sprint(got) != "[todo.v1.TodoService/CreateTodo rpc_removed]" {
		t.Errorf("base %s head %s removed %q", d.Base, d.Head, got)
	}
	if d.Removed[0].File != "internal/handlers/todo/rpc_create_todo.go" || d.Removed[0].ProtoFile != todoProto {
		t.Errorf("located at the base side: %+v", d.Removed[0].Op)
	}

	// The working tree puts it back, deprecated, uncommitted.
	r.write(map[string]string{todoProto: strings.Replace(fixture[todoProto], "returns (CreateTodoResponse);", "returns (CreateTodoResponse) { option deprecated = true; }", 1)})
	d, err = DiffRPCs(ctx, r.dir, base, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Removed) != 0 || d.Head != "" || len(d.Deprecated) != 1 || d.Deprecated[0].Name != "todo.v1.TodoService/CreateTodo" {
		t.Errorf("removed %q deprecated %v", changesOf(d.Removed), names(d.Deprecated))
	}
	if s := r.git("status", "--porcelain"); s != "M "+todoProto && s != " M "+todoProto {
		t.Errorf("the checkout changed: %q", s)
	}
}

// A project in a subdirectory of its repository is read from there.
func TestDiffRPCsInASubdirectory(t *testing.T) {
	testkit.Slow(t, "execs git")
	r := newDiffRepo(t)
	sub := map[string]string{}
	for p, s := range fixture {
		sub["app/"+p] = s
	}
	r.write(sub)
	base := r.commit("base")
	r.git("rm", "-q", "app/"+todoProto)
	head := r.commit("drop the service")
	d, err := DiffRPCs(context.Background(), r.dir+"/app", base, head)
	if err != nil {
		t.Fatal(err)
	}
	if got := changesOf(d.Removed); len(got) != 2 || !strings.HasSuffix(got[0], "service_removed") {
		t.Errorf("removed = %q", got)
	}
}

// A binary's reach is every package it is built from, tests aside; one that
// cannot be followed is left out, never answered in part.
func TestImportReachGit(t *testing.T) {
	testkit.Slow(t, "execs git")
	r := newDiffRepo(t)
	r.write(map[string]string{
		"cmd/api/main.go":                 "package main\n\nimport _ \"example.com/shop/internal/app\"\n",
		"cmd/api/main_test.go":            "package main\n\nimport _ \"example.com/shop/internal/handlers/bill\"\n",
		"cmd/tool/main.go":                "package main\n\nimport _ \"fmt\"\n",
		"cmd/broken/main.go":              "package main\n\nimport _ \"example.com/shop/internal/broken\"\n",
		"cmd/dangling/main.go":            "package main\n\nimport _ \"example.com/shop/gen/none\"\n",
		"internal/app/app.go":             "package app\n",
		"internal/app/app_linux.go":       "//go:build linux\n\npackage app\n\nimport _ \"example.com/shop/internal/handlers/item\"\n",
		"internal/broken/broken.go":       "package\n",
		"internal/handlers/item/item.go":  "package item\n",
		"internal/handlers/bill/other.go": "package bill\n",
	})
	base := r.commit("base")
	r.write(map[string]string{"internal/app/app_linux.go": "package app\n"}) // the change unmounts it
	got, err := ImportReach(context.Background(), r.dir, base, "example.com/shop", []string{"cmd/api", "cmd/tool", "cmd/broken", "cmd/dangling", "cmd/none"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]map[string]bool{
		"cmd/api":  {"cmd/api": true, "internal/app": true, "internal/handlers/item": true},
		"cmd/tool": {"cmd/tool": true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("reach = %v\nwant    %v", got, want)
	}
}
