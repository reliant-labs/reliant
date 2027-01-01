package generator

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/connectmajor"
	"github.com/reliant-labs/forge/internal/naming"

	"github.com/reliant-labs/forge/internal/atomicfile"
)

// ScaffoldMode controls how scaffolding functions handle pre-existing output
// files. It exists so `forge scaffold service --resume / --force` can re-run a
// partial scaffold without forcing the user to rm -rf and start over.
type ScaffoldMode int

const (
	// ScaffoldFail is the default: it writes every output file that is
	// missing and keeps every one that exists, saying which. The caller has
	// already refused a name the project declares as a service; a handler
	// directory that holds hand-written files is not such a service, and its
	// files are the author's — so each owned file is decided on its own,
	// never the directory as a whole, and nothing is overwritten.
	ScaffoldFail ScaffoldMode = iota
	// ScaffoldResume skips any output file that already exists on disk.
	// Use this to recover from a partial scaffold where buf generate (or a
	// later pipeline step) failed mid-flight and left some files written.
	// It writes what ScaffoldFail writes; the two differ only in the
	// caller's conflict check (--resume accepts a declared service).
	ScaffoldResume
	// ScaffoldForce overwrites every output file, even when present. The
	// proto file is included — the only file the default codepath
	// historically preserved — so users can fully re-stamp a scaffold.
	ScaffoldForce
)

// GenerateServiceFiles generates all files for a single Go service:
//   - handlers/<servicePackage>/service.go (from service/service.go.tmpl)
//   - proto/services/<servicePackage>/v1/<servicePackage>.proto (inline stub, skipped if exists)
//
// The display/CLI form of the service name (which may contain hyphens) is
// translated to a Go-package-safe form ("admin-server" -> "admin_server") for
// filesystem directories and Go/proto identifiers. Display strings keep the
// original spelling.
//
// Both the "new project" and "scaffold service" flows delegate here so the
// generated output is always identical.
//
// No handler file is emitted at scaffold time: with zero RPC methods there
// is nothing for one to contain. Once RPCs are added to the proto file,
// `forge generate` scaffolds each missing stub into its own user-owned
// rpc_<name>.go (codegen.GenerateMissingHandlerStubs).
//
// There is no per-service port: every service mounts onto the one Connect
// mux the binary serves, and the listener reads the AppConfig `port` field
// (env PORT, default 8080) set per environment in deploy/kcl/<env>/config.k.
func GenerateServiceFiles(root, modulePath, serviceName, projectName string) error {
	return GenerateServiceFilesWithMode(root, modulePath, serviceName, projectName, ScaffoldFail, nil)
}

// GenerateServiceFilesWithMode is the mode-aware form of GenerateServiceFiles.
// `mode` controls per-file overwrite/skip behavior so callers can support
// --resume (recover a partially-applied scaffold) and --force (re-stamp
// every output file). When non-nil, `progress` receives one human-readable
// line per scaffolding step so the CLI can render "skipped" / "overwriting"
// notices without re-implementing the existence check.
func GenerateServiceFilesWithMode(root, modulePath, serviceName, projectName string, mode ScaffoldMode, progress io.Writer) error {
	servicePackage := naming.ServicePackage(serviceName)
	svcDir := filepath.Join(root, "internal", "handlers", servicePackage)
	handlerName := naming.ToPascalCase(serviceName)
	defaultProtoRel := filepath.Join("proto", "services", servicePackage, "v1", servicePackage+".proto")

	// A proto the project already has for this service, in a layout of its
	// own, is the service's contract: build service.go against it and write
	// no second stub (findExistingServiceProto).
	existing, hasExisting, err := findExistingServiceProto(root, modulePath, handlerName+"Service", defaultProtoRel)
	if err != nil {
		return err
	}

	// Create directories
	dirs := []string{svcDir}
	if !hasExisting {
		dirs = append(dirs, filepath.Join(root, "proto", "services", servicePackage, "v1"))
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0755); err != nil {
			return fmt.Errorf("create directory %s: %w", d, err)
		}
	}

	// The proto below declares `service <handlerName>Service`; service.go
	// embeds and constructs the handler protoc-gen-connect-go generates for
	// it, which is spelled from the service's GoName, not the proto name
	// ("alphav1connect" → Alphav1connectService → Alphav1ConnectServiceHandler).
	connectService := naming.ConnectServiceGoName(handlerName + "Service")

	// -- service.go (via service/service.go.tmpl) --
	svcData := serviceGoData{
		ServiceName:         serviceName,
		ServicePackage:      servicePackage,
		Module:              modulePath,
		ProtoImportPath:     fmt.Sprintf("services/%s", servicePackage),
		ProtoConnectPackage: fmt.Sprintf("%sv1connect", servicePackage),
		ProtoFileSymbol:     fmt.Sprintf("File_services_%s_v1_%s_proto", servicePackage, servicePackage),
		HandlerName:         connectService,
		Methods:             []string{},
		HasConfig:           codegen.ProjectHasTypedConfig(root),
		ConfigImport:        config.GoLayoutFor(root).ConfigImport(modulePath),
		ConnectV2:           connectmajor.DetectOrDefault(root).IsV2(),
	}
	if hasExisting {
		svcData.ProtoImportPath = existing.ImportPath
		svcData.ProtoConnectPackage = existing.GoPackage + "connect"
		svcData.ProtoFileSymbol = existing.FileSymbol
	}

	svcPath := filepath.Join(svcDir, "service.go")
	if err := writeServiceGo(svcDir, svcPath, svcData, mode, progress); err != nil {
		return err
	}

	// No handler file is emitted at scaffold (zero RPC methods). See the
	// function docstring for details.

	// -- test templates --
	// None here, deliberately. The scaffold test is ONE FILE PER RPC
	// (handlers_scaffold_<rpc>_test.go), and this path runs before any RPC
	// exists, so there is nothing to write. Each file is born alongside its
	// RPC's Unimplemented stub, in GenerateMissingHandlerStubs.
	//
	// What used to be here was a file containing only a
	// `forge-unit-test-placeholder` comment, plus a rule elsewhere that
	// forge may rewrite the file while that comment survives. That made a
	// comment string in a user-owned file decide whether forge would
	// overwrite it — behavior you cannot trace to a call site. Absence is
	// now the whole ownership rule: no file, no RPC; a file that exists is
	// yours.
	//
	// No one-shot integration_test.go scaffold either: the unit scaffold
	// owns per-RPC self-destructing rows and handlers_crud_test.go owns the
	// DB-bound CRUD surface. A second per-RPC file that hardcodes
	// WantErr for every method goes stale the moment handlers are
	// implemented and teaches green-means-nothing.

	if hasExisting {
		fmt.Fprintf(progressOrDiscard(progress), "  ✓ kept: %s already declares %sService, so no proto stub was written and service.go imports gen/%s/v1\n",
			existing.Rel, handlerName, existing.ImportPath)
		return nil
	}

	// -- proto stub --
	// Historical behavior preserved the proto file even in ScaffoldFail mode
	// (the proto file is the user's API contract — clobbering it would erase
	// hand-written RPC definitions). ScaffoldForce overrides that guard for
	// users who explicitly asked to re-stamp the scaffold.
	protoPath := filepath.Join(root, "proto", "services", servicePackage, "v1", fmt.Sprintf("%s.proto", servicePackage))
	// The stub carries the (forge.v1.service) option block from birth. The
	// forge/v1/forge.proto import is load-bearing for the option extension;
	// emitting it now (rather than letting `forge scaffold entity`
	// back-fill it) keeps a fresh service buf-valid on its own.
	//
	// The stub carries no access-control annotations: access control is
	// app-owned handler logic.
	//
	// The proto PACKAGE follows the project (forge.yaml api.proto_package,
	// else the convention its existing service protos share, else
	// services.<svc>.v1 — see ResolveServiceProtoPackage). go_package does
	// NOT follow it: every service keeps its own gen/services/<svc>/v1 Go
	// package, which is where buf's paths=source_relative writes the stubs
	// and where the handler template imports them from, whether or not the
	// wire package is shared.
	protoPkg := ResolveServiceProtoPackage(root, serviceName)
	if protoPkg.Source != ProtoPackageDefault {
		fmt.Fprintf(progressOrDiscard(progress), "  ✓ %s\n", protoPkg.Describe())
	}
	protoContent := fmt.Sprintf(`syntax = "proto3";

package %s;

import "forge/v1/forge.proto";

option go_package = "%s/gen/services/%s/v1;%sv1";

// %sService defines the %s service RPCs.
service %sService {
  option (forge.v1.service) = {
    name: "%sService"
    version: "1.0.0"
    description: "%s service"
  };

  // TODO: Add your RPC methods here.
}
`, protoPkg.Package, modulePath, servicePackage, servicePackage,
		handlerName, serviceName, handlerName, handlerName, serviceName)
	if err := writeBytesWithMode(protoPath, []byte(protoContent), mode, progress); err != nil {
		return err
	}

	// Read the actual proto after --resume/preservation, not the inferred
	// candidate: an existing user-owned proto may declare another package.
	return reconcileSharedPackageBuf(root, protoPath, progress)
}

// writeServiceGo writes service.go unless the handler directory already
// holds it, or (short of --force) declares one of the symbols it would — a
// Service, Deps or New written by hand in another file, which the scaffold
// must not redeclare. A hand-written package started before the scaffold is
// thereby completed, not clobbered: the files it lacks are written and the
// ones it has are left alone.
func writeServiceGo(svcDir, svcPath string, data serviceGoData, mode ScaffoldMode, progress io.Writer) error {
	if mode != ScaffoldForce {
		if _, err := os.Stat(svcPath); os.IsNotExist(err) {
			if pkg, declared, derr := codegen.HandlerPackageDecls(svcDir, codegen.ServiceFileSymbols...); derr == nil {
				if len(declared) > 0 {
					fmt.Fprintf(progressOrDiscard(progress), "  ✓ kept: %s declares %s by hand, so service.go was not written\n",
						svcDir, codegen.DescribeDecls(declared))
					return nil
				}
				// Join the package the directory's files already declare.
				if pkg != "" {
					data.ServicePackage = pkg
				}
			}
		}
	}
	return renderAndWriteWithMode(svcPath, "service/service.go.tmpl", data, mode, progress)
}

// serviceGoData is service/service.go.tmpl's data.
type serviceGoData struct {
	ServiceName         string
	ServicePackage      string
	Module              string
	ProtoImportPath     string
	ProtoConnectPackage string
	ProtoFileSymbol     string
	HandlerName         string
	Methods             []string
	HasConfig           bool
	// ConfigImport is the project's config package (internal/config by
	// default), imported when HasConfig.
	ConfigImport string
	// ConnectV2 renders service.go for connect-go v2 (RegisterV2 on a
	// *connect.Server) — the project's go.mod requires connect/v2 directly.
	ConnectV2 bool
	// MountMethod names the v2 mount helper: empty (RegisterV2) here, since a
	// freshly scaffolded service declares no RPC yet. codegen's
	// ServiceTemplateData carries the resolved name once it does.
	MountMethod string
}

// renderAndWriteWithMode renders a service template then delegates the
// write decision to writeBytesWithMode.
func renderAndWriteWithMode(path, tmplName string, data any, mode ScaffoldMode, progress io.Writer) error {
	// Honor skip BEFORE rendering — rendering some templates depends on
	// codegen helpers that walk the project tree, so skipping early keeps
	// a re-run cheap.
	if mode != ScaffoldForce {
		if _, err := os.Stat(path); err == nil {
			emitProgress(progress, "skipped", path)
			return nil
		}
	}
	content, err := renderServiceTemplate(tmplName, data)
	if err != nil {
		return fmt.Errorf("render %s: %w", tmplName, err)
	}
	return writeBytesWithMode(path, content, mode, progress)
}

// writeBytesWithMode writes `content` to `path` honoring the scaffold mode:
//   - ScaffoldFail, ScaffoldResume: write a missing file; keep an existing
//     one and say so. A scaffold never overwrites a file it did not just
//     create — the proto carries hand-written rpcs, a handler file
//     hand-written logic.
//   - ScaffoldForce: always write; emit an "overwriting" notice when the
//     file already exists.
//
// Every file it writes is reported, so the caller can say which of the
// service's files this run created.
func writeBytesWithMode(path string, content []byte, mode ScaffoldMode, progress io.Writer) error {
	exists := false
	if _, err := os.Stat(path); err == nil {
		exists = true
	}
	switch {
	case exists && mode != ScaffoldForce:
		emitProgress(progress, "skipped", path)
		return nil
	case exists:
		emitProgress(progress, "overwriting", path)
	}
	if err := atomicfile.WriteFile(path, content, 0644); err != nil {
		return err
	}
	if !exists {
		emitProgress(progress, "wrote", path)
	}
	return nil
}

// progressOrDiscard lets a nil progress writer be passed straight to Fprintf.
func progressOrDiscard(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

// emitProgress writes a single human-readable status line to `w` if non-nil.
// The CLI uses this to surface --resume / --force decisions to the user.
func emitProgress(w io.Writer, kind, path string) {
	if w == nil {
		return
	}
	switch kind {
	case "wrote":
		fmt.Fprintf(w, "  ✓ wrote: %s\n", path)
	case "skipped":
		fmt.Fprintf(w, "  ✓ skipped: %s (exists; kept as it is)\n", path)
	case "overwriting":
		fmt.Fprintf(w, "  ⚠ overwriting: %s\n", path)
	}
}
