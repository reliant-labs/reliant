package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/pluginpb"

	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/codegen"
)

// unmanagedComment is one comment attached by SourceCodeInfo path. buf hands
// protogen the text with the `//` already stripped, which is the shape these
// carry. Paths: 4 = message_type, 6 = service, 2 = method (within a service).
type unmanagedComment struct {
	path     []int32
	leading  string
	trailing string
	detached []string
}

// buildUnmanagedPlugin compiles chat.v1 with two services (ChatService,
// BillingService, one rpc each) and one top-level message, with whatever
// comments the case attaches.
func buildUnmanagedPlugin(t *testing.T, comments ...unmanagedComment) *protogen.File {
	t.Helper()
	empty := &descriptorpb.DescriptorProto{Name: proto.String("Empty")}
	svc := func(name, rpc string) *descriptorpb.ServiceDescriptorProto {
		return &descriptorpb.ServiceDescriptorProto{
			Name: proto.String(name),
			Method: []*descriptorpb.MethodDescriptorProto{{
				Name:       proto.String(rpc),
				InputType:  proto.String(".chat.v1.Empty"),
				OutputType: proto.String(".chat.v1.Empty"),
			}},
		}
	}
	var locs []*descriptorpb.SourceCodeInfo_Location
	for _, c := range comments {
		l := &descriptorpb.SourceCodeInfo_Location{Path: c.path, Span: []int32{1, 0, 1}}
		if c.leading != "" {
			l.LeadingComments = proto.String(c.leading)
		}
		if c.trailing != "" {
			l.TrailingComments = proto.String(c.trailing)
		}
		l.LeadingDetachedComments = c.detached
		locs = append(locs, l)
	}
	file := &descriptorpb.FileDescriptorProto{
		Name:           proto.String("chat/v1/chat.proto"),
		Package:        proto.String("chat.v1"),
		Syntax:         proto.String("proto3"),
		Options:        &descriptorpb.FileOptions{GoPackage: proto.String("example.com/gen/chat/v1;chatv1")},
		MessageType:    []*descriptorpb.DescriptorProto{empty},
		Service:        []*descriptorpb.ServiceDescriptorProto{svc("ChatService", "SendMessage"), svc("BillingService", "GetInvoice")},
		SourceCodeInfo: &descriptorpb.SourceCodeInfo{Location: locs},
	}
	p, err := protogen.Options{}.New(&pluginpb.CodeGeneratorRequest{
		FileToGenerate: []string{file.GetName()},
		ProtoFile:      []*descriptorpb.FileDescriptorProto{file},
	})
	if err != nil {
		t.Fatalf("protogen.New: %v", err)
	}
	for _, f := range p.Files {
		if f.Generate {
			return f
		}
	}
	t.Fatal("no generated file in plugin")
	return nil
}

// The descriptor is the one place every service consumer learns a service is
// unmanaged, so the marker must survive the protogen round trip — from the
// attached comment AND from a detached block above it (a blank line under the
// marker must not quietly turn it off) — and touch only its own service.
func TestExtractService_UnmanagedMarker(t *testing.T) {
	cases := []struct {
		name    string
		comment unmanagedComment
	}{
		{"leading comment", unmanagedComment{path: []int32{6, 0}, leading: " forge:unmanaged\n"}},
		{"leading with prose", unmanagedComment{path: []int32{6, 0}, leading: " ChatService streams messages.\n forge:unmanaged — still in internal/grpc\n"}},
		{"detached block above", unmanagedComment{path: []int32{6, 0}, detached: []string{" forge:unmanaged\n"}, leading: " ChatService streams messages.\n"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := buildUnmanagedPlugin(t, c.comment)
			if err := checkUnmanagedMarkers(f); err != nil {
				t.Fatalf("checkUnmanagedMarkers: %v", err)
			}
			chat := extractService(f, f.Services[0])
			billing := extractService(f, f.Services[1])
			if !chat.Unmanaged {
				t.Error("ChatService: forge:unmanaged not read off the descriptor")
			}
			if billing.Unmanaged {
				t.Error("BillingService: carries no marker but came out unmanaged")
			}
		})
	}

	t.Run("prose mention is not the marker", func(t *testing.T) {
		f := buildUnmanagedPlugin(t, unmanagedComment{path: []int32{6, 0}, leading: " Unlike the legacy services (see forge:unmanaged), this one is ours.\n"})
		if extractService(f, f.Services[0]).Unmanaged {
			t.Error("a mid-sentence mention marked the service unmanaged")
		}
	})
}

// A marker that does nothing where it is written leaves a service the author
// meant to exclude fully managed, and generate scaffolds a stub for each of
// its rpcs. Descriptor extraction refuses each such spelling, naming the fix.
func TestCheckUnmanagedMarkers_RefusesMarkersThatWouldDoNothing(t *testing.T) {
	cases := []struct {
		name    string
		comment unmanagedComment
		want    []string
	}{
		{
			name:    "near-miss spelling on a service",
			comment: unmanagedComment{path: []int32{6, 0}, leading: " forge:unmanged\n"},
			want:    []string{"chat/v1/chat.proto", "ChatService", `"forge:unmanged"`, `did you mean "forge:unmanaged"`},
		},
		{
			name:    "on an rpc (leading)",
			comment: unmanagedComment{path: []int32{6, 1, 2, 0}, leading: " forge:unmanaged\n"},
			want:    []string{"rpc BillingService.GetInvoice", "whole service", "service BillingService {"},
		},
		{
			name:    "on an rpc (trailing)",
			comment: unmanagedComment{path: []int32{6, 0, 2, 0}, trailing: " forge:unmanaged\n"},
			want:    []string{"rpc ChatService.SendMessage"},
		},
		{
			name:    "on a message",
			comment: unmanagedComment{path: []int32{4, 0}, leading: " forge:unmanaged\n"},
			want:    []string{"message Empty", "does nothing on a message"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := checkUnmanagedMarkers(buildUnmanagedPlugin(t, c.comment))
			if err == nil {
				t.Fatal("want an error, got nil")
			}
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not mention %q", err, w)
				}
			}
		})
	}

	t.Run("other markers and prose pass", func(t *testing.T) {
		f := buildUnmanagedPlugin(t,
			unmanagedComment{path: []int32{6, 0}, leading: " forge:unmanaged\n"},
			unmanagedComment{path: []int32{6, 1, 2, 0}, leading: " forge:mutation\n"},
			unmanagedComment{path: []int32{6, 1}, leading: " Billing. See forge:entity for the tables.\n"},
		)
		if err := checkUnmanagedMarkers(f); err != nil {
			t.Fatalf("want nil, got %v", err)
		}
	})
}

// generateDescriptor is where the refusal has to fire: descriptor extraction
// is a hard gate in the pipeline, so failing here stops generate before any
// emitter reads a descriptor that silently kept the service managed.
func TestGenerateDescriptor_FailsOnMisplacedUnmanagedMarker(t *testing.T) {
	f := buildUnmanagedPlugin(t, unmanagedComment{path: []int32{6, 0, 2, 0}, leading: " forge:unmanaged\n"})
	p := &protogen.Plugin{Files: []*protogen.File{f}}
	out := filepath.Join(t.TempDir(), "gen")
	err := generateDescriptor(p, out)
	if err == nil || !strings.Contains(err.Error(), "forge:unmanaged") {
		t.Fatalf("generateDescriptor error = %v, want a forge:unmanaged placement refusal", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(out, descriptorStageDir)); len(entries) != 0 {
		t.Errorf("a refused extraction still wrote %d fragment(s)", len(entries))
	}
}

// stepParseServicesAndModule is where the pipeline splits the two sets: every
// service-scoped emitter reads ctx.Services, so an unmanaged service must be
// absent from it, while ctx.DeclaredServices keeps the whole contract.
func TestStepParseServices_SplitsManagedFromDeclared(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "gen"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeDesc := func(body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, "gen", "forge_descriptor"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "gen", "forge_descriptor", "fixture.json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeDesc(`{"services":[{"Name":"ChatService","Package":"chat.v1","Unmanaged":true},{"Name":"BillingService","Package":"chat.v1"}]}`)
	ctx := &pipelineContext{ProjectDir: dir, HasServices: true}
	if err := stepParseServicesAndModule(ctx); err != nil {
		t.Fatalf("stepParseServicesAndModule: %v", err)
	}
	if len(ctx.Services) != 1 || ctx.Services[0].Name != "BillingService" {
		t.Errorf("ctx.Services = %+v, want only BillingService", ctx.Services)
	}
	if len(ctx.DeclaredServices) != 2 {
		t.Errorf("ctx.DeclaredServices = %+v, want both services", ctx.DeclaredServices)
	}
	if ctx.ModulePath != "example.com/app" {
		t.Errorf("ModulePath = %q, want example.com/app", ctx.ModulePath)
	}

	// All unmanaged: the project still DECLARES services (the gates stay
	// open for the open-procedure set), and the module path still resolves.
	writeDesc(`{"services":[{"Name":"ChatService","Package":"chat.v1","Unmanaged":true}]}`)
	if !projectDefinesConnectServices(dir) {
		t.Error("a project whose only service is unmanaged still declares services")
	}
	ctx = &pipelineContext{ProjectDir: dir, HasServices: true}
	if err := stepParseServicesAndModule(ctx); err != nil {
		t.Fatalf("stepParseServicesAndModule (all unmanaged): %v", err)
	}
	if len(ctx.Services) != 0 || len(ctx.DeclaredServices) != 1 || ctx.ModulePath != "example.com/app" {
		t.Errorf("all-unmanaged ctx: services=%d declared=%d module=%q, want 0, 1, example.com/app",
			len(ctx.Services), len(ctx.DeclaredServices), ctx.ModulePath)
	}
}

// The open-procedure set reads DeclaredServices: whether an rpc is public is
// part of the contract, true whoever implements the handler, and a
// hand-mounted unmanaged handler behind forge's interceptor must not fail
// closed. Every other emitter reads Services, which excludes it.
func TestStepAuthProcedures_CoversUnmanagedServices(t *testing.T) {
	dir := t.TempDir()
	open := codegen.Method{Name: "GetStatus", AuthRequired: false}
	closed := codegen.Method{Name: "SendMessage", AuthRequired: true}
	unmanaged := codegen.ServiceDef{
		Name: "ChatService", Package: "chat.v1", PkgName: "chatv1",
		GoPackage: "example.com/app/gen/chat/v1", Methods: []codegen.Method{open, closed}, Unmanaged: true,
	}
	ctx := &pipelineContext{
		ProjectDir:       dir,
		ModulePath:       "example.com/app",
		Checksums:        &checksums.FileChecksums{},
		Services:         nil, // nothing managed
		DeclaredServices: []codegen.ServiceDef{unmanaged},
	}
	if err := stepAuthProcedures(ctx); err != nil {
		t.Fatalf("stepAuthProcedures: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "internal", "middleware", "procedures_gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "ChatServiceGetStatusProcedure") {
		t.Errorf("unmanaged service's public rpc missing from the open set:\n%s", got)
	}
	if strings.Contains(string(got), "ChatServiceSendMessageProcedure") {
		t.Errorf("an auth-required rpc landed in the open set:\n%s", got)
	}
}

// `// forge:unmanaged <Service>` in the file header — above `syntax` (path 12)
// or `package` (path 2) — marks the named service unmanaged without a comment
// on the service itself, which generators render into the service's API docs.
// Every placement protobuf may give a header comment reads the same.
func TestExtractService_UnmanagedMarkerInFileHeader(t *testing.T) {
	cases := []struct {
		name    string
		comment unmanagedComment
	}{
		{"above syntax, leading", unmanagedComment{path: []int32{12}, leading: " forge:unmanaged ChatService — served by the adapter process.\n"}},
		{"above syntax, detached", unmanagedComment{path: []int32{12}, detached: []string{" forge:unmanaged ChatService — served elsewhere.\n"}}},
		{"above package, leading", unmanagedComment{path: []int32{2}, leading: " forge:unmanaged ChatService\n"}},
		{"above package, detached", unmanagedComment{path: []int32{2}, detached: []string{" forge:unmanaged ChatService — why.\n"}}},
		{"syntax trailing", unmanagedComment{path: []int32{12}, trailing: " forge:unmanaged ChatService\n"}},
		// The documented form: no generator renders a trailing comment.
		{"package trailing", unmanagedComment{path: []int32{2}, trailing: " forge:unmanaged ChatService — served elsewhere.\n"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := buildUnmanagedPlugin(t, c.comment)
			if err := checkUnmanagedMarkers(f); err != nil {
				t.Fatalf("checkUnmanagedMarkers: %v", err)
			}
			if !extractService(f, f.Services[0]).Unmanaged {
				t.Error("ChatService: the header marker naming it was not read")
			}
			if extractService(f, f.Services[1]).Unmanaged {
				t.Error("BillingService: the header names only ChatService but came out unmanaged")
			}
		})
	}

	t.Run("names several services", func(t *testing.T) {
		f := buildUnmanagedPlugin(t, unmanagedComment{path: []int32{12}, leading: " forge:unmanaged ChatService — a.\n forge:unmanaged BillingService — b.\n"})
		if err := checkUnmanagedMarkers(f); err != nil {
			t.Fatal(err)
		}
		if !extractService(f, f.Services[0]).Unmanaged || !extractService(f, f.Services[1]).Unmanaged {
			t.Error("both named services should be unmanaged")
		}
	})

	t.Run("the service-attached form still works", func(t *testing.T) {
		f := buildUnmanagedPlugin(t,
			unmanagedComment{path: []int32{12}, leading: " forge:unmanaged ChatService\n"},
			unmanagedComment{path: []int32{6, 1}, leading: " forge:unmanaged\n"})
		if !extractService(f, f.Services[0]).Unmanaged || !extractService(f, f.Services[1]).Unmanaged {
			t.Error("header-named and service-attached markers should both apply")
		}
	})

	t.Run("prose after the marker is not a service name", func(t *testing.T) {
		f := buildUnmanagedPlugin(t, unmanagedComment{path: []int32{12}, leading: " Generated for the adapter; see forge:unmanaged on the service.\n"})
		if err := checkUnmanagedMarkers(f); err != nil {
			t.Fatalf("a mid-sentence mention was refused: %v", err)
		}
		if extractService(f, f.Services[0]).Unmanaged || extractService(f, f.Services[1]).Unmanaged {
			t.Error("a mid-sentence mention marked a service unmanaged")
		}
	})
}

// A header marker that would do nothing is refused, naming the fix: the
// service it manages-out is exactly the one the author believes forge leaves
// alone.
func TestCheckUnmanagedMarkers_RefusesBadHeaderMarkers(t *testing.T) {
	cases := []struct {
		name    string
		comment unmanagedComment
		want    []string
	}{
		{
			name:    "names a service the file does not declare",
			comment: unmanagedComment{path: []int32{12}, leading: " forge:unmanaged RouterService — why.\n"},
			want:    []string{"chat/v1/chat.proto", "file header", "forge:unmanaged RouterService", "does not declare", "ChatService, BillingService"},
		},
		{
			name:    "bare marker above package",
			comment: unmanagedComment{path: []int32{2}, leading: " forge:unmanaged\n"},
			want:    []string{"file header", "names no service", "forge:unmanaged <ServiceName>", "after `package …;`"},
		},
		{
			name:    "near-miss spelling",
			comment: unmanagedComment{path: []int32{12}, leading: " forge:unmanged ChatService\n"},
			want:    []string{"file header", `"forge:unmanged"`, `did you mean "forge:unmanaged"`},
		},
		{
			name:    "lower-case name is not a service",
			comment: unmanagedComment{path: []int32{12}, leading: " forge:unmanaged chatservice\n"},
			want:    []string{"names no service"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := checkUnmanagedMarkers(buildUnmanagedPlugin(t, c.comment))
			if err == nil {
				t.Fatal("want an error, got nil")
			}
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not mention %q", err, w)
				}
			}
		})
	}

	t.Run("generateDescriptor fails the build", func(t *testing.T) {
		f := buildUnmanagedPlugin(t, unmanagedComment{path: []int32{12}, leading: " forge:unmanaged RouterService\n"})
		err := generateDescriptor(&protogen.Plugin{Files: []*protogen.File{f}}, filepath.Join(t.TempDir(), "gen"))
		if err == nil || !strings.Contains(err.Error(), "does not declare") {
			t.Fatalf("generateDescriptor error = %v, want the unknown-service refusal", err)
		}
	})
}

// The raw scanner and the descriptor path read the same header marker to the
// same answer: one source, the scanner reading its text and the descriptor
// built with the comment protobuf would attach to it.
func TestHeaderUnmanagedMarker_TrailingScannersAgree(t *testing.T) {
	for _, tc := range []struct {
		name, header string
		path         []int32
	}{
		{"syntax inline", "syntax = \"proto3\"; // forge:unmanaged BillingService\n\npackage chat.v1;\n", []int32{12}},
		{"package inline", "syntax = \"proto3\";\npackage chat.v1; // forge:unmanaged BillingService\n", []int32{2}},
		{"syntax block", "syntax = \"proto3\";\n// forge:unmanaged BillingService\n\npackage chat.v1;\n", []int32{12}},
		{"package block", "syntax = \"proto3\";\npackage chat.v1;\n// forge:unmanaged BillingService\n\n", []int32{2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			src := tc.header + `service ChatService {
  rpc SendMessage(Empty) returns (Empty);
}
service BillingService {
  rpc GetInvoice(Empty) returns (Empty);
}
message Empty {}
`
			if err := os.WriteFile(filepath.Join(dir, "chat.proto"), []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}
			scan, err := codegen.ScanRawProtoDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			f := buildUnmanagedPlugin(t, unmanagedComment{path: tc.path, trailing: " forge:unmanaged BillingService\n"})
			for i, name := range []string{"ChatService", "BillingService"} {
				want := name == "BillingService"
				if raw, desc := scan.ServiceUnmanaged(name), extractService(f, f.Services[i]).Unmanaged; raw != want || desc != want {
					t.Errorf("%s: raw=%v descriptor=%v, want %v", name, raw, desc, want)
				}
			}
			rpcs := 0
			for _, s := range scanProtos(dir) {
				if s.Kind != "rpc" {
					continue
				}
				rpcs++
				want := strings.HasPrefix(s.Name, "BillingService.")
				if got := strings.Contains(s.Detail, "unmanaged"); got != want {
					t.Errorf("%s: shapes unmanaged=%v, want %v", s.Name, got, want)
				}
			}
			if rpcs != 2 {
				t.Fatalf("shapes found %d rpcs, want 2", rpcs)
			}
		})
	}
}

func TestGenerateDescriptor_RefusesMixedHeaderMarkerSpellings(t *testing.T) {
	for _, header := range []string{
		" forge:unmanaged ChatService\n forge:unmanged BillingService\n",
		" forge:unmanged BillingService\n forge:unmanaged ChatService\n",
	} {
		f := buildUnmanagedPlugin(t, unmanagedComment{path: []int32{12}, leading: header})
		err := generateDescriptor(&protogen.Plugin{Files: []*protogen.File{f}}, filepath.Join(t.TempDir(), "gen"))
		if err == nil || !strings.Contains(err.Error(), `did you mean "forge:unmanaged"`) {
			t.Fatalf("generateDescriptor error = %v, want near-miss refusal", err)
		}
	}
}

func TestHeaderUnmanagedMarker_RawScannerAgreesWithDescriptor(t *testing.T) {
	src := `// forge:unmanaged ChatService — served by ` + "`app adapter`" + `, not the server.

syntax = "proto3";

package chat.v1;

option go_package = "example.com/gen/chat/v1;chatv1";

// ChatService streams chat messages.
service ChatService {
  rpc SendMessage(Empty) returns (Empty);
}

service BillingService {
  rpc GetInvoice(Empty) returns (Empty);
}

message Empty {}
`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "chat.proto"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	scan, err := codegen.ScanRawProtoDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	f := buildUnmanagedPlugin(t, unmanagedComment{path: []int32{12}, detached: []string{" forge:unmanaged ChatService — served by `app adapter`, not the server.\n"}})
	for i, name := range []string{"ChatService", "BillingService"} {
		raw, desc := scan.ServiceUnmanaged(name), extractService(f, f.Services[i]).Unmanaged
		if raw != desc {
			t.Errorf("%s: raw scanner says unmanaged=%v, descriptor says %v", name, raw, desc)
		}
		if want := name == "ChatService"; raw != want {
			t.Errorf("%s: unmanaged = %v, want %v", name, raw, want)
		}
	}
}
