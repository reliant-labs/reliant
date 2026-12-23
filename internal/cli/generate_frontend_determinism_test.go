// File: internal/cli/generate_frontend_determinism_test.go
//
// Every TypeScript file `forge generate` writes is committed, so it must be a
// pure function of the project's inputs: two runs over the same tree write the
// same bytes. A generator that ranges over a Go map and emits in that order
// (import groups, symbol lists, key factories, nav entries) breaks that one run
// in N, so the "generated code is up to date" check and every agent's
// "generate changed nothing" fixed point go red with no source change.
//
// Go randomizes map iteration on every range, so one process rendering the same
// input several times exposes an order leak with high probability. Each
// generator here renders a fixture built to reach its maps (several services,
// cross-file request and response types, a type name two modules share,
// entities, a paged read, the proto comment markers) into several fresh
// projects, plus a second run over the first, and requires identical trees.
//
// The day-of-week dependency of the mock fixtures is pinned separately, against
// a real seed projection, by TestGenerateFrontendMocks_OutputDoesNotDependOnTheDay.

package cli

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
)

// determinismRuns is how many fresh projects each generator renders into. An
// order leak through a two-entry map, the smallest that can leak, goes unseen
// by n renders with probability (1/2)^(n-1): 8 renders miss it under 1% of
// the time.
const determinismRuns = 8

// determinismProto is the TaskService proto source on disk: the hook
// generator reads its rpc comment markers from it.
const determinismProto = `syntax = "proto3";
package tasks.v1;

service TaskService {
  rpc ListTasks(ListTasksRequest) returns (ListTasksResponse);
  rpc GetTask(GetTaskRequest) returns (GetTaskResponse);
  rpc CreateTask(CreateTaskRequest) returns (CreateTaskResponse);
  rpc UpdateTask(UpdateTaskRequest) returns (UpdateTaskResponse);
  rpc DeleteTask(DeleteTaskRequest) returns (DeleteTaskResponse);
  // forge:mutation
  rpc IssueRefund(IssueRefundRequest) returns (IssueRefundResponse);
  // forge:query-scope Task
  rpc CountTasks(CountTasksRequest) returns (CountTasksResponse);
  rpc SearchTasks(SearchTasksRequest) returns (SearchTasksResponse);
  rpc GetSummary(GetSummaryRequest) returns (Summary);
  rpc ArchiveEverything(ArchiveEverythingRequest) returns (Summary);
}
`

// determinismFixture is two services over two entities, with every shape the
// generators key a map by.
func determinismFixture() (*config.ProjectConfig, []codegen.ServiceDef, []codegen.EntityDef) {
	method := func(name string) codegen.Method {
		return codegen.Method{Name: name, InputType: name + "Request", OutputType: name + "Response"}
	}
	const (
		tasksProto   = "proto/services/tasks/v1/tasks.proto"
		reportsProto = "proto/services/reports/v1/reports.proto"
		sharedProto  = "proto/shared/v1/shared.proto"
	)
	// GetSummary returns tasks.v1.Summary, ArchiveEverything shared.v1's
	// Summary: one name from two modules, which the hooks import as aliases.
	getSummary := codegen.Method{Name: "GetSummary", InputType: "GetSummaryRequest", OutputType: "Summary"}
	archive := codegen.Method{
		Name: "ArchiveEverything", InputType: "ArchiveEverythingRequest", OutputType: "Summary",
		InputProtoFile: sharedProto, OutputProtoFile: sharedProto,
	}
	fetchFeed := codegen.Method{
		Name: "FetchFeed", InputType: "FetchFeedRequest", OutputType: "FetchFeedResponse",
		InputProtoFile: sharedProto, OutputProtoFile: sharedProto,
	}
	services := []codegen.ServiceDef{
		{
			Name: "TaskService", Package: "tasks.v1", ProtoFile: tasksProto,
			Methods: []codegen.Method{
				method("ListTasks"), method("GetTask"), method("CreateTask"), method("UpdateTask"),
				method("DeleteTask"), method("IssueRefund"), method("CountTasks"), method("SearchTasks"),
				getSummary, archive,
			},
			Messages: map[string][]codegen.MessageFieldDef{
				"SearchTasksRequest":  {{Name: "page_token", ProtoType: "string"}, {Name: "query", ProtoType: "string"}},
				"SearchTasksResponse": {{Name: "next_page_token", ProtoType: "string"}},
				"ListTasksRequest":    {{Name: "page_size", ProtoType: "int32"}, {Name: "search", ProtoType: "string"}},
			},
		},
		{
			Name: "ReportService", Package: "reports.v1", ProtoFile: reportsProto,
			Methods: []codegen.Method{
				method("ListReports"), method("GetReport"), method("CreateReport"), fetchFeed,
			},
		},
	}
	field := func(name, goName, protoType string) codegen.EntityField {
		return codegen.EntityField{Name: name, GoName: goName, ProtoType: protoType, GoType: protoType, Kind: codegen.FieldKindScalar}
	}
	entities := []codegen.EntityDef{
		{
			Name: "Task", TableName: "tasks", PkField: "id", ProtoFile: tasksProto,
			Fields: []codegen.EntityField{
				field("id", "Id", "string"), field("title", "Title", "string"),
				field("priority", "Priority", "int32"), field("done", "Done", "bool"),
			},
		},
		{
			Name: "Report", TableName: "reports", PkField: "id", ProtoFile: reportsProto,
			Fields: []codegen.EntityField{
				field("id", "Id", "string"), field("name", "Name", "string"), field("task_id", "TaskId", "string"),
			},
		},
	}
	cfg := &config.ProjectConfig{
		Name: "demo",
		Frontends: []config.FrontendConfig{
			config.FrontendConfig{Name: "web", Type: "nextjs"}.WithDir("frontends/web"),
			config.FrontendConfig{Name: "admin", Type: "vite-spa"}.WithDir("frontends/admin"),
		},
	}
	return cfg, services, entities
}

// TestFrontendGenerators_SameInputSameBytes renders each TS generator's
// output into determinismRuns fresh projects and once more over the first, and
// requires every file to be byte-identical across all of them.
func TestFrontendGenerators_SameInputSameBytes(t *testing.T) {
	generators := []struct {
		name string
		run  func(cfg *config.ProjectConfig, services []codegen.ServiceDef, entities []codegen.EntityDef, dir string, cs *checksums.FileChecksums) error
	}{
		{"hooks", func(cfg *config.ProjectConfig, services []codegen.ServiceDef, _ []codegen.EntityDef, dir string, cs *checksums.FileChecksums) error {
			return generateFrontendHooks(cfg, services, dir, cs)
		}},
		{"pages", func(cfg *config.ProjectConfig, services []codegen.ServiceDef, entities []codegen.EntityDef, dir string, cs *checksums.FileChecksums) error {
			return generateFrontendPages(cfg, services, dir, entities, cs)
		}},
		{"nav", func(cfg *config.ProjectConfig, services []codegen.ServiceDef, entities []codegen.EntityDef, dir string, cs *checksums.FileChecksums) error {
			return generateFrontendNav(cfg, services, dir, entities, cs)
		}},
		{"mocks", func(cfg *config.ProjectConfig, services []codegen.ServiceDef, entities []codegen.EntityDef, dir string, cs *checksums.FileChecksums) error {
			return generateFrontendMocks(cfg, services, entities, dir, cs)
		}},
	}
	for _, g := range generators {
		t.Run(g.name, func(t *testing.T) {
			generate := func(dir string) map[string][]byte {
				t.Helper()
				cfg, services, entities := determinismFixture()
				writeHookFixture(t, filepath.Join(dir, "proto", "services", "tasks", "v1", "tasks.proto"), determinismProto)
				cs, err := checksums.Load(dir)
				if err != nil {
					t.Fatal(err)
				}
				if err := g.run(cfg, services, entities, dir, cs); err != nil {
					t.Fatalf("generate %s: %v", g.name, err)
				}
				return frontendTree(t, dir)
			}

			first := t.TempDir()
			want := generate(first)
			if len(want) == 0 {
				t.Fatalf("the %s generator wrote nothing under frontends/: the fixture does not reach it", g.name)
			}
			for i := 1; i < determinismRuns; i++ {
				requireSameTree(t, want, generate(t.TempDir()), "a fresh project")
			}
			requireSameTree(t, want, generate(first), "a second run over the first")
		})
	}
}

// frontendTree reads every file under dir/frontends, keyed by its slash path
// relative to dir.
func frontendTree(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	root := filepath.Join(dir, "frontends")
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return out
	}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = body
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// requireSameTree fails on every file want and got disagree on, naming the
// first line that moved.
func requireSameTree(t *testing.T, want, got map[string][]byte, what string) {
	t.Helper()
	paths := make([]string, 0, len(want)+len(got))
	for p := range want {
		paths = append(paths, p)
	}
	for p := range got {
		if _, ok := want[p]; !ok {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	for _, p := range paths {
		w, inWant := want[p]
		g, inGot := got[p]
		switch {
		case !inGot:
			t.Errorf("%s: %s was written by the first run but not by %s", p, p, what)
		case !inWant:
			t.Errorf("%s: written by %s but not by the first run", p, what)
		case !bytes.Equal(w, g):
			t.Errorf("%s differs on %s, from the same input:\n%s", p, what, firstDifferingLine(w, g))
		}
	}
}
