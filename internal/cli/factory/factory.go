// Package factory carries the shared dependency set ("the factory") threaded
// through forge's own CLI command tree, plus the command REGISTRY that lets
// dir-nested command-group subpackages (internal/cli/scaffold, internal/cli/lint,
// ...) attach to the root without a group↔root import cycle.
//
// This mirrors the devspace/argo-cd idiom we ship in generated apps
// (internal/templates/project/cmd-tree-root.go.tmpl): a small package that
// owns Deps + a registry of CmdFactory funcs. Group subpackages import THIS
// package for Deps and self-register their command constructor via init();
// the root package (internal/cli) blank-imports the groups so their init()
// runs, then ranges the registry to assemble the tree. The indirection is
// what keeps the dependency one-directional (group → factory), breaking the
// cycle that a direct group→root import would create.
//
// Why a dedicated package (not internal/cli itself): the group subpackages
// need to import the factory/registry, and they ALSO need shared logic
// helpers that live in internal/cli (loadProjectStore, runGeneratePipeline,
// ...). If the registry lived in internal/cli, the groups importing it would
// import internal/cli — and internal/cli blank-imports the groups, a cycle.
// Pulling Deps + registry into their own leaf package breaks it.
package factory

import (
	"context"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cli/audittype"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/generator"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/projectstore"
)

// Factory is the shared dependency set carried into command constructors so
// commands are testable (writers can be redirected) and root setup lives in
// one place. It is intentionally small: forge's command logic calls
// package-level helpers in internal/cli directly, so the factory carries the
// I/O surface and is the vehicle for the registration pattern rather than a
// god-object of injected collaborators.
type Factory struct {
	// Out is the writer for user-facing stdout output.
	Out io.Writer
	// Err is the writer for diagnostics / stderr output.
	Err io.Writer
	// In is the reader for interactive prompts.
	In io.Reader

	// LoadProjectStore loads forge.yaml (walking up from cwd) into a
	// ProjectStore — the single read+mutate surface. The heavy config-parsing
	// logic lives in internal/cli (config.go); the factory carries it as a
	// function value so group subpackages can read project config without
	// importing internal/cli (which would cycle: internal/cli blank-imports
	// the groups). internal/cli wires this in factory.New's caller via
	// SetProjectStoreLoader.
	LoadProjectStore func() (*projectstore.Store, error)

	// Gen is the clean, narrow surface over the generate pipeline + service
	// registry that the dir-nested `add` group calls. The heavy
	// implementation (the ~80-file generate pipeline, the services.go AST
	// parser) lives in internal/cli; the factory carries it as function
	// values so internal/cli/scaffold can trigger codegen and read the
	// registration view without importing internal/cli (which would cycle —
	// internal/cli blank-imports the groups). internal/cli registers the
	// concrete implementation via SetGenAPI from its init().
	Gen GenAPI

	// Audit is the narrow surface the dir-nested `audit` group calls for the
	// categories it cannot compute without package-cli internals — the
	// KCL-entity-typed ingress / external-builds categories (which depend on
	// the KCL render + entity structs shared by ~12 cli files), plus the
	// service-registry / env-discovery / drift / connect-service helpers.
	// Each field keeps the heavy impl in internal/cli; the group gets
	// neutral results (audittype.Category, []string, …). internal/cli
	// registers the concrete implementation via SetAuditAPI from its init().
	Audit AuditAPI

	// Debug is the env-resolution surface the debug group launches with.
	Debug DebugAPI

	// ReadIssue reads an issue of env and the trace of its newest event, for
	// `scaffold regression-test`. An empty trace is one that is not stored
	// any more.
	ReadIssue ReadIssueFunc
}

// ReadIssueFunc is Factory.ReadIssue.
type ReadIssueFunc func(cmd *cobra.Command, id, env string) (obsbackend.GetIssueResult, obsbackend.TraceResult, error)

// readIssue is the ReadIssueFunc internal/cli registers.
var readIssue ReadIssueFunc

// SetReadIssue registers the issue reader. internal/cli calls this from an
// init() so it is set before any Factory is built.
func SetReadIssue(fn ReadIssueFunc) { readIssue = fn }

// AuditAPI is the exported surface the `forge project audit` command group depends
// on. The KCL-entity-typed categories return a finished audittype.Category
// computed cli-side, so the group never touches the KCL entity structs (kept
// in internal/cli where build/deploy/dev/doctor also use them).
type AuditAPI struct {
	// Ingress computes the ingress category: renders the dev-env KCL and
	// cross-checks routes against forge.yaml backends.
	Ingress func(cfg *config.ProjectConfig, projectDir string) audittype.Category

	// ExternalBuilds computes the external-builds category: renders dev-env
	// KCL, enumerates build_cmd services, cross-checks cwd / env-key
	// conflicts / recorded build state.
	ExternalBuilds func(cfg *config.ProjectConfig, projectDir string) audittype.Category

	// Prerequisites computes the declared-external-prerequisites category:
	// renders dev-env KCL, enumerates forge.ExternalSecret / forge.DNSRecord
	// declarations, and surfaces the checklist + the cross-secret byte-match
	// group consistency.
	Prerequisites func(cfg *config.ProjectConfig, projectDir string) audittype.Category

	// Resources computes the resources category: the project's databases
	// and APIs — every env's declarations unioned, forge.yaml's database,
	// and the derived proto API — each with where it came from.
	Resources func(cfg *config.ProjectConfig, projectDir string) audittype.Category

	// Workloads inventories every declared workload: each env's render,
	// projected to name, kind, build, image and runtime per env. Nil leaves
	// the shape category without a workloads key.
	Workloads func(projectDir string) audittype.WorkloadInventory

	// ListEnvs lists the project's declared environments (deploy/kcl/<env>).
	ListEnvs func(projectDir string) ([]string, error)

	// ProjectDefinesConnectServices reports whether the project declares any
	// Connect service (drives whether the shape category parses RPC counts).
	ProjectDefinesConnectServices func(projectDir string) bool

	// ScanProjectDriftPaths returns the project-relative paths of forge-
	// certified files whose embedded hash no longer matches (user-edited gen
	// files), for the codegen category.
	ScanProjectDriftPaths func(projectDir string, cs *generator.FileChecksums) []string

	// LoadProjectStoreFrom loads a ProjectStore from an explicit forge.yaml
	// path (audit resolves the path itself rather than walking up).
	LoadProjectStoreFrom func(path string) (*projectstore.Store, error)
}

// auditAPI is the AuditAPI internal/cli registers. Injected (not imported)
// to keep the factory a leaf.
var auditAPI AuditAPI

// SetAuditAPI registers the audit surface. internal/cli calls this from an
// init() so it is set before any Factory is built.
func SetAuditAPI(a AuditAPI) { auditAPI = a }

// DebugAPI is what `forge debug start` needs from internal/cli: a local
// workload's configuration, resolved exactly as `forge env exec` resolves it.
type DebugAPI struct {
	// WorkloadEnv returns base with the declared configuration of the local
	// (OnHost / OnCompose) workload named workload in env layered on top —
	// the environment `forge env exec <env> --workload <workload>` gives its
	// child. It refuses a workload declared on any other runtime, and one
	// whose declared secrets the store cannot supply.
	WorkloadEnv func(ctx context.Context, projectDir, env, workload string, base []string) ([]string, error)

	// WorkloadNames lists the workloads env declares, by name.
	WorkloadNames func(ctx context.Context, projectDir, env string) ([]string, error)
}

// debugAPI is the DebugAPI internal/cli registers.
var debugAPI DebugAPI

// SetDebugAPI registers the debug surface. internal/cli calls this from an
// init() so it is set before any Factory is built.
func SetDebugAPI(a DebugAPI) { debugAPI = a }

// typedFrontendValues is internal/cli's config.k projection, registered.
var typedFrontendValues func(projectDir, env string) (map[string]map[string]any, error)

// SetTypedFrontendRuntimeValues registers the config.k projection. internal/cli
// calls this from an init().
func SetTypedFrontendRuntimeValues(fn func(projectDir, env string) (map[string]map[string]any, error)) {
	typedFrontendValues = fn
}

// TypedFrontendRuntimeValues is the typed layer of each frontend's runtime
// config document in env, by frontend name: its config.k values with proto
// defaults, as forge writes them into config.js. nil when none is registered.
func TypedFrontendRuntimeValues(projectDir, env string) (map[string]map[string]any, error) {
	if typedFrontendValues == nil {
		return nil, nil
	}
	return typedFrontendValues(projectDir, env)
}

// GenAPI is the exported codegen + service-registry surface the `add`
// command group depends on. Each field is a narrow, well-named entry into
// logic that stays in internal/cli; the group never reaches package cli
// internals directly. Mutex serialization of the pipeline (generateMu) is
// owned by the internal/cli-side closures, so callers here never touch a
// lock.
type GenAPI struct {
	// HoldProjectLock takes the project's cross-process generate lock
	// (.forge/forge.lock) and returns its release. It blocks — printing one
	// line naming the holder — while another forge generate or scaffold run
	// in the same project holds it. The scaffold group holds it for each
	// command's whole run, so the command's own writes and the pipeline run
	// it ends with never interleave with another run's. Not reentrant.
	HoldProjectLock func(projectDir string) (release func(), err error)

	// ObserveProjectLock is HoldProjectLock for a run that writes nothing
	// (--dry-run): it waits while a writer holds the lock and keeps writers
	// out until release, but creates no .forge/forge.lock and records no
	// holder, so the dry run leaves the tree byte-identical.
	ObserveProjectLock func(projectDir string) (release func(), err error)

	// RunPipeline runs the FULL generate pipeline for the project rooted at
	// projectDir (the equivalent of `forge generate`), serialized under the
	// internal/cli generate mutex. The caller must already hold
	// HoldProjectLock for projectDir — every scaffold command does. Used by
	// `scaffold service` / `scaffold operator`.
	//
	// A run that reached the end with failed steps returns a
	// *StepsFailedError: its writes stand, so a caller must not undo its
	// own writes as it would after a run that aborted and rolled back.
	RunPipeline func(projectDir string) error

	// RunPipelineBootstrapOnly runs the generate pipeline narrowed to the
	// "bootstrap-only" step preset (regenerates pkg/app/{bootstrap,testing,
	// migrate}.go and nothing else), serialized under the generate mutex.
	// Same lock contract as RunPipeline. Used by `scaffold worker`.
	RunPipelineBootstrapOnly func(projectDir string) error

	// LoadServiceRegistry parses the user-owned pkg/app/services.go and
	// returns the registration view. Used by `scaffold service` / `scaffold webhook` /
	// `scaffold rpc` to print accurate registration nudges and to gate the
	// types-only (tombstoned) case.
	LoadServiceRegistry func(projectDir string) (ServiceRegistry, error)

	// ServiceRegistryRelPath is the project-relative path of the user-owned
	// registration file (pkg/app/services.go), surfaced so the group's
	// messages name it without duplicating the constant.
	ServiceRegistryRelPath string

	// IsConnectServiceConfig reports whether a component is a Connect
	// service (vs worker/cron/operator/binary). Used by `scaffold webhook` to
	// gate the registration nudge to serving binaries.
	IsConnectServiceConfig func(c config.ComponentConfig) bool

	// WriteScenariosIndex regenerates the frontend mock-scenario barrel
	// (scenarios/index) at the project-relative scenariosRel inside root.
	// Used by `scaffold scenario`. The barrel is Tier-1 — regenerated
	// whenever the directory's contents change — so it is written through
	// the certification chokepoint and needs the project's ownership state.
	WriteScenariosIndex func(root, scenariosRel string, cs *generator.FileChecksums) error

	// RunPackageNew is the `forge package new` RunE, reused verbatim by
	// `scaffold package` and `scaffold adapter` (which pre-sets --type).
	RunPackageNew func(cmd *cobra.Command, args []string) error

	// ReportPackageWiring ends `scaffold package` / `scaffold adapter` after
	// their generate run: it prints the construction to write when nothing in
	// internal/app wires the new internal/<name> package.
	ReportPackageWiring func(projectDir, name string)
}

// ServiceRegistry is the narrow registration view the `add` group reads.
// It mirrors the relevant subset of internal/cli's serviceRegistry: a
// service is REGISTERED (this binary serves it), TOMBSTONED (deliberately
// retired — types-only), or neither (unlisted). The concrete value is
// adapted on the internal/cli side.
type ServiceRegistry interface {
	// Exists reports whether the registration file is present. When false,
	// every service reads as registered (fail-open pre-migration behavior).
	Exists() bool
	// Registered reports whether this binary serves the named service.
	Registered(name string) bool
	// Tombstoned reports whether the named service is deliberately retired
	// (mentioned in a comment but with no serviceRow reference).
	Tombstoned(name string) bool
}

// genAPI is the GenAPI internal/cli registers so New can populate every
// Factory it builds. Injected (not imported) to keep the factory a leaf.
var genAPI GenAPI

// SetGenAPI registers the codegen + registry surface. internal/cli calls
// this from an init() so it is set before any Factory is built.
func SetGenAPI(g GenAPI) { genAPI = g }

// projectStoreLoader is the loader internal/cli registers so New can populate
// every Factory it builds. Injected (rather than imported) to keep the
// factory package a leaf that the command groups can depend on.
var projectStoreLoader func() (*projectstore.Store, error)

// SetProjectStoreLoader registers the project-store loader. internal/cli calls
// this from an init() so the loader is set before any Factory is built.
func SetProjectStoreLoader(load func() (*projectstore.Store, error)) {
	projectStoreLoader = load
}

// LoadProjectStore invokes the registered project-store loader directly.
// Most group commands take the loader off their *Factory (the testable
// path), but the lint group has ~80 free helper functions that read project
// config without a Factory in scope; this package-level entry lets them
// reach the one registered loader without threading a Factory through every
// signature. It is the same loader SetProjectStoreLoader installs.
func LoadProjectStore() (*projectstore.Store, error) {
	return projectStoreLoader()
}

// New returns a Factory wired to the real process streams and the registered
// project-store loader. Tests construct a Factory literal with bytes.Buffer
// fields (and their own loader) instead.
func New() *Factory {
	return &Factory{
		Out:              os.Stdout,
		Err:              os.Stderr,
		In:               os.Stdin,
		LoadProjectStore: projectStoreLoader,
		Gen:              genAPI,
		Audit:            auditAPI,
		Debug:            debugAPI,
		ReadIssue:        readIssue,
	}
}

// CmdFactory builds one top-level command from the shared factory. Group
// subpackages register a CmdFactory (their newXCmd) via Register; the root
// ranges the registry to assemble the tree.
type CmdFactory func(f *Factory) *cobra.Command

// commandFactories is the registry the group subpackages populate at init().
var commandFactories []CmdFactory

// Register adds a top-level command factory to the registry. Group
// subpackages call this from their init() so a blank import of the group is
// enough to attach the command to the root.
func Register(c CmdFactory) { commandFactories = append(commandFactories, c) }

// Registered returns the registered command factories in registration order.
// The root command builder ranges this to AddCommand each one.
func Registered() []CmdFactory { return commandFactories }
