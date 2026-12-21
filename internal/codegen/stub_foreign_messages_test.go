package codegen

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// crossPackageService is control-plane's daemon_admin shape: the service's
// file imports controlplane/v1/controller.proto and its rpcs take and
// return messages declared there, which protoc-gen-go puts in that file's
// package, not the service's.
func crossPackageService() ServiceDef {
	const own = "proto/services/daemon_admin/v1/daemon_admin.proto"
	const foreign = "proto/controlplane/v1/controller.proto"
	return ServiceDef{
		Name:       "DaemonAdminService",
		Package:    "controlplane.v1",
		GoPackage:  "github.com/test/cp/gen/services/daemon_admin/v1",
		PkgName:    "daemon_adminv1",
		ProtoFile:  own,
		ModulePath: "github.com/test/cp",
		Methods: []Method{
			{Name: "GetDaemonRollout", InputType: "GetDaemonRolloutRequest", OutputType: "GetDaemonRolloutResponse", InputProtoFile: foreign, OutputProtoFile: foreign},
			{Name: "Mixed", InputType: "MixedRequest", OutputType: "GetDaemonRolloutResponse", InputProtoFile: own, OutputProtoFile: foreign},
			{Name: "WatchRollout", InputType: "GetDaemonRolloutRequest", OutputType: "RolloutEvent", InputProtoFile: foreign, OutputProtoFile: own, ServerStreaming: true},
		},
	}
}

// importsAndUses returns a Go file's import aliases (sorted) and reports any
// that the file never references: an unused import does not compile, and a
// referenced alias with no import is `undefined`.
func importsAndUses(t *testing.T, path string) (aliases []string, unused, undefined []string) {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	imported := map[string]bool{}
	for _, imp := range f.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		name := filepath.Base(p)
		if imp.Name != nil {
			name = imp.Name.Name
		}
		imported[name] = true
	}
	used := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok {
				used[id.Name] = true
			}
		}
		return true
	})
	for name := range imported {
		aliases = append(aliases, name)
		if !used[name] {
			unused = append(unused, name)
		}
	}
	for _, name := range []string{"pb", "controlplanev1"} {
		if used[name] && !imported[name] {
			undefined = append(undefined, name)
		}
	}
	sort.Strings(aliases)
	return aliases, unused, undefined
}

// A stub for an rpc whose messages live in an imported proto file names them
// from that file's generated package. Before, every stub qualified them with
// the service's own `pb`, so it did not compile and generate rolled back.
func TestGenerateMissingHandlerStubs_MessagesFromAnImportedProtoFile(t *testing.T) {
	for _, v2 := range []bool{false, true} {
		t.Run(map[bool]string{false: "connect-v1", true: "connect-v2"}[v2], func(t *testing.T) {
			project := t.TempDir()
			if v2 {
				writeConnectV2GoMod(t, project)
			}
			dir := filepath.Join(project, "internal", "handlers", "daemon_admin")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "service.go"), []byte("package daemon_admin\n\ntype Service struct{}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			// The append arm: the rpc's file exists without the method.
			if err := os.WriteFile(filepath.Join(dir, RPCHandlerFileName("Mixed")), []byte("package daemon_admin\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := GenerateMissingHandlerStubs(crossPackageService(), project, dir, nil, nil); err != nil {
				t.Fatalf("GenerateMissingHandlerStubs: %v", err)
			}

			for _, tc := range []struct {
				file, wantType string
				want, notWant  []string
			}{
				{RPCHandlerFileName("GetDaemonRollout"), "controlplanev1.GetDaemonRolloutRequest", []string{"controlplanev1"}, []string{"pb"}},
				{RPCHandlerFileName("Mixed"), "pb.MixedRequest", []string{"controlplanev1", "pb"}, nil},
				{RPCHandlerFileName("WatchRollout"), "controlplanev1.GetDaemonRolloutRequest", []string{"controlplanev1"}, nil},
				{ScaffoldTestFileName("GetDaemonRollout"), "controlplanev1.GetDaemonRolloutRequest", []string{"controlplanev1"}, []string{"pb"}},
				{ScaffoldTestFileName("WatchRollout"), "controlplanev1.GetDaemonRolloutRequest", []string{"controlplanev1"}, []string{"pb"}},
			} {
				path := filepath.Join(dir, tc.file)
				body := readFile(t, path)
				if !strings.Contains(body, tc.wantType) {
					t.Errorf("%s does not name %s:\n%s", tc.file, tc.wantType, body)
				}
				if !strings.Contains(body, `controlplanev1 "github.com/test/cp/gen/controlplane/v1"`) {
					t.Errorf("%s does not import the messages' package:\n%s", tc.file, body)
				}
				aliases, unused, undefined := importsAndUses(t, path)
				if len(unused) > 0 || len(undefined) > 0 {
					t.Errorf("%s: unused imports %v, undefined qualifiers %v:\n%s", tc.file, unused, undefined, body)
				}
				have := map[string]bool{}
				for _, a := range aliases {
					have[a] = true
				}
				for _, a := range tc.want {
					if !have[a] {
						t.Errorf("%s does not import %s:\n%s", tc.file, a, body)
					}
				}
				for _, a := range tc.notWant {
					if have[a] {
						t.Errorf("%s imports %s, which names none of its messages:\n%s", tc.file, a, body)
					}
				}
			}
		})
	}
}

// A message from an imported proto whose go_package lies outside the
// project's gen/ tree — google.api.HttpBody, vendored as
// proto/google/api/httpbody.proto with go_package
// google.golang.org/genproto/googleapis/api/httpbody — is imported from that
// go_package. Before, the stub derived <module>/gen/google/api from the
// proto file's directory, a package that does not exist, so go mod tidy
// failed on the scaffolded handler.
func TestGenerateMissingHandlerStubs_ImportedMessageUsesItsGoPackage(t *testing.T) {
	const httpbody = "google.golang.org/genproto/googleapis/api/httpbody"
	svc := ServiceDef{
		Name:       "RunService",
		Package:    "acme.engine.v1",
		GoPackage:  "github.com/test/acme/gen/acme/engine/v1",
		PkgName:    "enginev1",
		ProtoFile:  "acme/engine/v1/run.proto",
		ModulePath: "github.com/test/acme",
		Methods: []Method{{
			Name: "StreamRunEvents", InputType: "StreamRunEventsRequest", OutputType: "HttpBody",
			InputProtoFile: "acme/engine/v1/run.proto", OutputProtoFile: "google/api/httpbody.proto",
			InputGoImportPath: "github.com/test/acme/gen/acme/engine/v1", OutputGoImportPath: httpbody,
			ServerStreaming: true,
		}},
	}
	for _, v2 := range []bool{false, true} {
		t.Run(map[bool]string{false: "connect-v1", true: "connect-v2"}[v2], func(t *testing.T) {
			project := t.TempDir()
			if v2 {
				writeConnectV2GoMod(t, project)
			}
			dir := filepath.Join(project, "internal", "handlers", "run")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "service.go"), []byte("package run\n\ntype Service struct{}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := GenerateMissingHandlerStubs(svc, project, dir, nil, nil); err != nil {
				t.Fatalf("GenerateMissingHandlerStubs: %v", err)
			}
			body := readFile(t, filepath.Join(dir, RPCHandlerFileName("StreamRunEvents")))
			if strings.Contains(body, "gen/google/api") {
				t.Errorf("stub imports a package derived from the proto directory, which does not exist:\n%s", body)
			}
			// A v2 server-streaming signature names only the request; the
			// response rides the per-rpc stream type.
			if !v2 && !strings.Contains(body, `"`+httpbody+`"`) {
				t.Errorf("stub does not import HttpBody from its go_package %s:\n%s", httpbody, body)
			}
			if _, unused, undefined := importsAndUses(t, filepath.Join(dir, RPCHandlerFileName("StreamRunEvents"))); len(unused) > 0 || len(undefined) > 0 {
				t.Errorf("unused imports %v, undefined qualifiers %v:\n%s", unused, undefined, body)
			}
		})
	}
}

// The mock resolves an imported message the same way: by its go_package
// when the descriptor carries one, by the proto directory only for a
// descriptor written by an older forge.
func TestMockTypeResolver_PrefersCompiledGoPackage(t *testing.T) {
	svc := ServiceDef{GoPackage: "github.com/test/acme/gen/acme/engine/v1", ProtoFile: "acme/engine/v1/run.proto", ModulePath: "github.com/test/acme"}
	r := newMockTypeResolver(svc)
	ref, imp := r.qualifyWithImport("HttpBody", "google/api/httpbody.proto", "google.golang.org/genproto/googleapis/api/httpbody")
	if imp.Path != "google.golang.org/genproto/googleapis/api/httpbody" || ref != imp.Alias+".HttpBody" {
		t.Errorf("with a go_package: got %q importing %+v", ref, imp)
	}
	_, legacy := newMockTypeResolver(svc).qualifyWithImport("HttpBody", "google/api/httpbody.proto", "")
	if legacy.Path != "github.com/test/acme/gen/google/api" {
		t.Errorf("without a go_package: got %+v, want the proto-directory fallback", legacy)
	}
	if ref, imp := newMockTypeResolver(svc).qualifyWithImport("Req", "acme/engine/v1/other.proto", svc.GoPackage); ref != "pb.Req" || imp != (GoImport{}) {
		t.Errorf("a message in the service's own go_package: got %q importing %+v, want pb", ref, imp)
	}
}
