package codegen

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const mixedLintListener = `package app

import "github.com/reliant-labs/forge/pkg/serverkit"

type UserAuth struct{ serverkit.Authenticator }

type UserAuthDeps struct{}

//forge:audience user
func NewUserAuth(UserAuthDeps) (*UserAuth, error) { return &UserAuth{}, nil }

type UserChain struct{ *serverkit.Chain }

type UserChainDeps struct{ Auth *UserAuth }

func NewUserChain(UserChainDeps) (*UserChain, error) { return &UserChain{}, nil }

type PublicListener struct{ *serverkit.Listener }

type PublicListenerDeps struct {
	Chain  *UserChain
	Routes *ROUTES
}

func NewPublicListener(PublicListenerDeps) (*PublicListener, error) { return &PublicListener{}, nil }

// Shared is what the legacy composition builds itself.
type Shared struct{}

type SharedDeps struct{}

func NewShared(SharedDeps) (*Shared, error) { return &Shared{}, nil }
`

const mixedLintAdoptedRoot = `package app

// Public serves the public rpcs from the graph.
//
//forge:root public command=public adopt
type Public struct{ Listener *PublicListener }
`

const mixedLintIdle = "package app\n\ntype Idle struct{}\n\ntype IdleDeps struct{}\n\nfunc NewIdle(IdleDeps) (*Idle, error) { return &Idle{}, nil }\n"

// mixedLintProject is a legacy project that adopts one root, serving the
// route set routes: a user and a daemon service, a worker only the legacy
// composition runs, and a provider only it calls.
func mixedLintProject(t *testing.T, routes, roots string, extra map[string]string) string {
	t.Helper()
	forgeDir, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	// forge's own requirements and sums, so the package loads typed with no
	// tidy: untyped, no listener's chain can be read.
	forgeMod, err := os.ReadFile(filepath.Join(forgeDir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	goSum, err := os.ReadFile(filepath.Join(forgeDir, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	goMod := strings.Replace(string(forgeMod), "module github.com/reliant-labs/forge\n", "module example.com/test\n", 1) +
		fmt.Sprintf("\nrequire github.com/reliant-labs/forge v1.7.0\n\nreplace github.com/reliant-labs/forge => %s\n", filepath.ToSlash(forgeDir))
	descriptor, err := json.Marshal(ForgeDescriptor{Services: []ServiceDef{
		{Name: "AlphaService", Package: "services.alpha.v1", ProtoFile: "services/alpha/v1/alpha.proto", Audience: "user"},
		{Name: "ToolsService", Package: "services.tools.v1", ProtoFile: "services/tools/v1/tools.proto", Audience: "daemon"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	handler := func(pkg string) string {
		return fmt.Sprintf("package %s\n\ntype Deps struct{}\n\ntype Service struct{}\n\nfunc New(Deps) (*Service, error) { return &Service{}, nil }\n", pkg)
	}
	files := map[string]string{
		"go.mod":                               goMod,
		"go.sum":                               string(goSum),
		DescriptorDir + "/services.json":       string(descriptor),
		"internal/handlers/alpha/service.go":   handler("alpha"),
		"internal/handlers/tools/service.go":   handler("tools"),
		"internal/workers/legacyjob/worker.go": "package legacyjob\n\nimport \"context\"\n\ntype Deps struct{}\n\ntype Worker struct{}\n\nfunc New(Deps) *Worker { return &Worker{} }\n\nfunc (*Worker) Run(context.Context) error { return nil }\n",
		"internal/app/compose.go": `package app

type Infra struct{}

type Components struct{ Shared *Shared }

func NewComponents(*Infra) (*Components, error) {
	s, err := NewShared(SharedDeps{})
	return &Components{Shared: s}, err
}
`,
		"internal/app/listener.go": strings.ReplaceAll(mixedLintListener, "ROUTES", routes),
		"internal/app/roots.go":    roots,
	}
	for name, src := range extra {
		files[name] = src
	}
	return writeAppFiles(t, files)
}

func TestImportedAppNamesThroughLinkedProject(t *testing.T) {
	project := writeAppFiles(t, map[string]string{
		"cmd/test/serve.go": "package main\n\nimport wiring \"example.com/test/internal/app\"\n\nvar _ = wiring.NewIdle\n",
	})
	link := filepath.Join(t.TempDir(), "project")
	if err := os.Symlink(project, link); err != nil {
		t.Skipf("cannot create project symlink: %v", err)
	}
	for _, root := range []string{project, link} {
		got, err := importedAppNames(root, "example.com/test/internal/app")
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || !got["NewIdle"] {
			t.Errorf("%s: imported names = %v, want NewIdle", root, got)
		}
	}
}

// A mixed project is judged on its adopted roots: their audiences are
// proven, and what only the legacy composition builds — a worker, a service
// no adopted root serves, a provider NewComponents calls — is no finding.
func TestLintGraph_MixedJudgesOnlyTheAdoptedRoots(t *testing.T) {
	if testing.Short() {
		t.Skip("graph assembly loads Go packages; runs in task test")
	}
	for name, tc := range map[string]struct {
		routes string
		extra  map[string]string
		want   string
		says   string
	}{
		"clean": {routes: "UserRoutes"},
		"a daemon service behind the user chain": {
			routes: "DaemonRoutes",
			want:   "forge-graph-audience/error@internal/app/listener.go",
			says:   `(audience "daemon") through a chain authenticated by UserAuth (audience "user")`,
		},
		"a provider nothing takes or calls": {
			routes: "UserRoutes",
			extra:  map[string]string{"internal/app/idle.go": mixedLintIdle},
			want:   "forge-graph-unreachable/warn@internal/app/idle.go",
			says:   "provider NewIdle (*Idle) is reachable from no adopted root (Public), and nothing in the project calls it",
		},
		"a provider only the serve command calls": {
			routes: "UserRoutes",
			extra: map[string]string{
				"internal/app/idle.go":  mixedLintIdle,
				"cmd/test/cmd/serve.go": "package cmd\n\nimport wiring \"example.com/test/internal/app\"\n\nfunc serve() error {\n\t_, err := wiring.NewIdle(wiring.IdleDeps{})\n\treturn err\n}\n",
			},
		},
		"a provider only a test calls": {
			routes: "UserRoutes",
			extra: map[string]string{
				"internal/app/idle.go":       mixedLintIdle,
				"cmd/test/cmd/serve_test.go": "package cmd\n\nimport \"example.com/test/internal/app\"\n\nvar _ = app.NewIdle\n",
			},
			want: "forge-graph-unreachable/warn@internal/app/idle.go",
		},
		"a standby provider": {
			routes: "UserRoutes",
			extra:  map[string]string{"internal/app/idle.go": "package app\n\ntype Idle struct{}\n\ntype IdleDeps struct{}\n\n//forge:standby\nfunc NewIdle(IdleDeps) (*Idle, error) { return &Idle{}, nil }\n"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := LintGraph(mixedLintProject(t, tc.routes, mixedLintAdoptedRoot, tc.extra))
			if err != nil {
				t.Fatal(err)
			}
			if res.Mode != CompositionMixed || strings.Join(res.Roots, ",") != "Public" {
				t.Errorf("mode %v, roots %v: want the mixed project's adopted root", res.Mode, res.Roots)
			}
			if got := rulesOf(res.Findings); got != tc.want {
				t.Fatalf("findings = %q, want %q\n%+v", got, tc.want, res.Findings)
			}
			if tc.says != "" && !strings.Contains(res.Findings[0].Message, tc.says) {
				t.Errorf("message %q lacks %q", res.Findings[0].Message, tc.says)
			}
		})
	}
}

// A mixed graph that does not assemble names graph_compose.go, the file its
// constructors are in, never the legacy compose.go.
func TestLintGraph_MixedAssembleErrorNamesItsOwnComposeFile(t *testing.T) {
	if testing.Short() {
		t.Skip("graph assembly loads Go packages; runs in task test")
	}
	res, err := LintGraph(mixedLintProject(t, "UserRoutes", strings.Replace(mixedLintAdoptedRoot, "*PublicListener", "*Nowhere", 1), nil))
	if err != nil {
		t.Fatal(err)
	}
	if got := rulesOf(res.Findings); got != "forge-graph-assemble/error@internal/app/"+MixedComposeFile {
		t.Fatalf("findings = %q: %+v", got, res.Findings)
	}
}

// A project with no adopted root has no graph to judge: a root without
// adopt stays inert beside the legacy composition, whatever is wrong with it.
func TestLintGraph_LegacyIsNotJudged(t *testing.T) {
	for name, roots := range map[string]string{
		"no root":       "package app\n",
		"an inert root": strings.Replace(mixedLintAdoptedRoot, " adopt", "", 1),
	} {
		t.Run(name, func(t *testing.T) {
			res, err := LintGraph(mixedLintProject(t, "DaemonRoutes", roots, nil))
			if err != nil || res.Mode != CompositionLegacy || len(res.Findings) != 0 {
				t.Fatalf("a legacy project was judged: %+v, %v", res, err)
			}
		})
	}
}
