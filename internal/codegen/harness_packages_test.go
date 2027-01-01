// File: internal/codegen/harness_packages_test.go
//
// An internal package's harness fills every required collaborator it can
// build a double for, and names the ones it cannot.

package codegen

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/depsurface"
	"github.com/reliant-labs/forge/internal/generator/contract"
	"github.com/reliant-labs/forge/internal/goexec"
	"github.com/reliant-labs/forge/internal/scratchmod"
)

// harnessPackageFiles is a module of internal packages, one per shape a
// package's Deps takes:
//
//   - ledger: a role declared in service.go, which nothing mocks;
//   - approvals: roles in a marked deps.go, mocked in its own mock_gen.go;
//   - endusers: a New that returns no error, and an optional func;
//   - channel: a func no default exists for, plain values that are no
//     collaborator, an optional interface, a clock, and an interface another
//     package mocks.
func harnessPackageFiles() map[string]string {
	return map[string]string{
		"internal/runs/contract.go": `package runs

import "context"

type Service interface {
	Start(ctx context.Context, id string) error
}
`,
		"internal/ledger/contract.go": `package ledger

import "context"

type Service interface {
	Total(ctx context.Context) (int, error)
}
`,
		"internal/ledger/service.go": `package ledger

import (
	"context"
	"errors"
	"log/slog"
)

type Rows interface {
	Count(ctx context.Context) (int, error)
}

type Deps struct {
	Logger *slog.Logger
	Rows   Rows
}

type service struct{ deps Deps }

func New(deps Deps) (Service, error) {
	if deps.Rows == nil {
		return nil, errors.New("ledger: Deps.Rows is required")
	}
	return &service{deps: deps}, nil
}

func (s *service) Total(ctx context.Context) (int, error) { return s.deps.Rows.Count(ctx) }
`,
		"internal/approvals/contract.go": `package approvals

import "context"

type Service interface {
	Approve(ctx context.Context, id string) error
}
`,
		"internal/approvals/deps.go": depsurface.DepsFileMarker + `

package approvals

import "context"

type Rows interface {
	Insert(ctx context.Context, id string) error
}

type Activity interface {
	Announce(ctx context.Context, id string) error
}
`,
		"internal/approvals/service.go": `package approvals

import (
	"context"
	"errors"
)

type Deps struct {
	Rows     Rows
	Activity Activity
}

type service struct{ deps Deps }

func New(deps Deps) (Service, error) {
	if deps.Rows == nil || deps.Activity == nil {
		return nil, errors.New("approvals: Rows and Activity are required")
	}
	return &service{deps: deps}, nil
}

func (s *service) Approve(ctx context.Context, id string) error {
	if err := s.deps.Rows.Insert(ctx, id); err != nil {
		return err
	}
	return s.deps.Activity.Announce(ctx, id)
}
`,
		"internal/endusers/contract.go": `package endusers

import "context"

type Service interface {
	Resolve(ctx context.Context, id string) error
	Minted() bool
}

type Store interface {
	Insert(ctx context.Context, id string) error
}

type Deps struct {
	Store Store
	// forge:optional-dep
	NewID func() string
}

type service struct{ deps Deps }

func New(deps Deps) Service { return &service{deps: deps} }

func (s *service) Resolve(ctx context.Context, id string) error { return s.deps.Store.Insert(ctx, id) }

func (s *service) Minted() bool { return s.deps.NewID != nil }
`,
		"internal/channel/contract.go": `package channel

type Service interface {
	Ready() bool
}
`,
		"internal/channel/service.go": `package channel

import (
	"context"
	"errors"
	"time"

	"example.com/proj/internal/runs"
)

type Limits struct{ Max int }

type Actions interface {
	Resolve(ctx context.Context, name string) error
}

type Deps struct {
	Runner  runs.Service
	Members func(userID, orgID string) (string, error)
	Now     func() time.Time
	Timeout time.Duration
	Limits  Limits
	// forge:optional-dep
	Actions Actions
}

type service struct{ deps Deps }

func New(deps Deps) (Service, error) {
	if deps.Runner == nil || deps.Members == nil || deps.Now == nil {
		return nil, errors.New("channel: Runner, Members and Now are required")
	}
	return &service{deps: deps}, nil
}

func (s *service) Ready() bool { return s.deps.Actions == nil && s.deps.Timeout == 0 && !s.deps.Now().IsZero() }
`,
	}
}

func harnessPackages(names ...string) []BootstrapPackageData {
	var out []BootstrapPackageData
	for _, n := range names {
		out = append(out, BootstrapPackageData{Name: n, Package: n, ImportPath: n, FieldName: upperFirst(n), VarName: n, Fallible: n != "endusers"})
	}
	return out
}

// writeHarnessPackages writes files as a module that builds against this
// checkout, with the mock_gen.go of each contracts source forge would write.
func writeHarnessPackages(t *testing.T, files map[string]string, contracts ...string) string {
	t.Helper()
	forgeRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOFLAGS", "-mod=mod")
	t.Setenv("GOWORK", "off")
	root := writeHarnessFixture(t, files)
	if err := scratchmod.Write(forgeRoot, root, "example.com/proj"); err != nil {
		t.Fatal(err)
	}
	for _, src := range contracts {
		if err := contract.Generate(filepath.Join(root, filepath.FromSlash(src))); err != nil {
			t.Fatalf("contract.Generate(%s): %v", src, err)
		}
	}
	return root
}

func goTestFixture(root string, args ...string) (string, error) {
	cmd := exec.Command("go", append([]string{"test", "-count=1"}, args...)...)
	cmd.Dir = root
	cmd.Env = goexec.WithTrimpath(os.Environ())
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestGenerateBootstrapTesting_PackageHarnessFillsRequiredDeps generates the
// real harness of each package and runs tests against it. Without the doubles,
// NewTest<Pkg>(t) fails in New for ledger, approvals and channel, and
// endusers' first call dereferences a nil Store.
func TestGenerateBootstrapTesting_PackageHarnessFillsRequiredDeps(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: builds and runs a fixture module with go test; runs in task test")
	}
	files := harnessPackageFiles()
	files["internal/ledger/use_test.go"] = `package ledger

import (
	"context"
	"strings"
	"testing"
)

func TestDefaults(t *testing.T) {
	_, err := NewTestLedger(t).Total(context.Background())
	if err == nil || !strings.Contains(err.Error(), "StubRows") {
		t.Fatalf("an unset stub method must refuse and name itself, got %v", err)
	}
	rows := &StubRows{CountFunc: func(context.Context) (int, error) { return 7, nil }}
	if n, err := NewTestLedger(t, WithLedgerDeps(Deps{Rows: rows})).Total(context.Background()); n != 7 || err != nil {
		t.Fatalf("Total = %d, %v; want the programmed stub's 7", n, err)
	}
}

// TestIncomplete fails by design: the Deps a test passes reach New as given.
func TestIncomplete(t *testing.T) { NewTestLedger(t, WithLedgerDeps(Deps{})) }
`
	files["internal/approvals/use_test.go"] = `package approvals_test

import (
	"context"
	"strings"
	"testing"

	"example.com/proj/internal/approvals"
)

func TestDefaults(t *testing.T) {
	err := approvals.NewTestApprovals(t).Approve(context.Background(), "a")
	if err == nil || !strings.Contains(err.Error(), "MockRows.InsertFunc not set") {
		t.Fatalf("an unset mock method must answer MockNotSet, got %v", err)
	}
}
`
	files["internal/endusers/use_test.go"] = `package endusers

import (
	"context"
	"strings"
	"testing"
)

func TestDefaults(t *testing.T) {
	svc := NewTestEndusers(t)
	if err := svc.Resolve(context.Background(), "a"); err == nil || !strings.Contains(err.Error(), "MockStore.InsertFunc not set") {
		t.Fatalf("an unset mock method must answer MockNotSet, got %v", err)
	}
	if svc.Minted() {
		t.Fatal("an optional dep stays nil")
	}
}
`
	files["internal/channel/use_test.go"] = `package channel

import "testing"

func TestPlaceholders(t *testing.T) {
	if !NewTestChannel(t, WithPlaceholderDeps()).Ready() {
		t.Fatal("want the plain values at zero, the optional dep nil and a real clock")
	}
}

// TestBare fails by design: nothing can be built for Members.
func TestBare(t *testing.T) { NewTestChannel(t) }
`
	root := writeHarnessPackages(t, files,
		"internal/runs/contract.go", "internal/ledger/contract.go", "internal/approvals/contract.go",
		"internal/approvals/deps.go", "internal/endusers/contract.go", "internal/channel/contract.go")
	pkgs := harnessPackages("ledger", "approvals", "endusers", "channel")
	helpers := map[string]string{}
	for _, p := range pkgs {
		helpers[p.Name] = readHarness(t, root, "internal/"+p.Name, nil, pkgs)
	}

	for pkg, wants := range map[string][]string{
		"ledger":    {"deps.Rows = &StubRows{}"},
		"approvals": {"deps.Rows = &MockRows{}", "deps.Activity = &MockActivity{}"},
		"endusers":  {"deps.Store = &MockStore{}"},
		"channel": {"deps.Runner = &runs.MockService{}", "deps.Now = time.Now",
			"NOT FILLED: Members (func(userID, orgID string) (string, error))"},
	} {
		for _, want := range wants {
			if !strings.Contains(helpers[pkg], want) {
				t.Errorf("%s harness lacks %q:\n%s", pkg, want, helpers[pkg])
			}
		}
	}
	for pkg, absent := range map[string][]string{
		"approvals": {"type Stub", "NOT FILLED", "WithPlaceholderDeps"},
		"endusers":  {"deps.NewID", "NOT FILLED", "WithPlaceholderDeps"},
		"channel":   {"deps.Actions", "StubActions", "Timeout", "Limits"},
	} {
		for _, bad := range absent {
			if strings.Contains(helpers[pkg], bad) {
				t.Errorf("%s harness has %q:\n%s", pkg, bad, helpers[pkg])
			}
		}
	}

	if out, err := goTestFixture(root, "-run", "^(TestDefaults|TestPlaceholders)$", "./..."); err != nil {
		t.Fatalf("the harnesses do not build or construct their packages: %v\n%s", err, out)
	}
	out, err := goTestFixture(root, "-run", "^TestIncomplete$", "./internal/ledger/")
	if err == nil || !strings.Contains(out, "ledger: Deps.Rows is required") {
		t.Errorf("an incomplete WithLedgerDeps must reach New as given and be refused; err = %v\n%s", err, out)
	}
	out, err = goTestFixture(root, "-run", "^TestBare$", "./internal/channel/")
	if err == nil || !strings.Contains(out, "Deps.Members (func(userID, orgID string) (string, error))") ||
		!strings.Contains(out, "WithChannelDeps") || strings.Contains(out, "Deps.Runner (") {
		t.Errorf("the failure must name Members alone, and how to supply it; err = %v\n%s", err, out)
	}
}

// TestGenerateBootstrapTesting_PackageHarnessNamesDoNotCollide: a stub's
// import and type names give way to what the package, the harness file and
// NewTest<Pkg> already call something else, and one path keeps one alias.
func TestGenerateBootstrapTesting_PackageHarnessNamesDoNotCollide(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: builds a fixture module with go vet; runs in task test")
	}
	root := writeHarnessPackages(t, map[string]string{
		"internal/a/v1/types.go": "package v1\n\ntype Chat struct{ ID string }\n",
		"internal/b/v1/types.go": "package v1\n\ntype Chat struct{ ID string }\n",
		"internal/svc/types.go":  "package svc\n\ntype Row struct{ ID string }\n",
		"internal/widget/contract.go": `package widget

type Service interface{ Name() string }
`,
		"internal/widget/service.go": `package widget

import (
	av1 "example.com/proj/internal/a/v1"
	"example.com/proj/internal/b/v1"
	"example.com/proj/internal/svc"
)

type StubRows struct{}

type Rows interface {
	Left() (*av1.Chat, error)
	Right(c v1.Chat) error
	Row() (*svc.Row, error)
}

type More interface {
	Again() (*svc.Row, *v1.Chat, error)
}

type Deps struct {
	Rows Rows
	More More
}

type widget struct{}

func (widget) Name() string { return "widget" }

func New(deps Deps) (Service, error) { return widget{}, nil }
`,
	})
	helpers := readHarness(t, root, "internal/widget", nil, harnessPackages("widget"))
	if !strings.Contains(helpers, "deps.Rows = &StubRows_{}") {
		t.Errorf("the package's own StubRows must keep its name:\n%s", helpers)
	}
	cmd := exec.Command("go", "vet", "./internal/widget/")
	cmd.Dir = root
	cmd.Env = goexec.WithTrimpath(os.Environ())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the harness does not compile: %v\n%s\n%s", err, out, helpers)
	}
}

func TestUnimportable(t *testing.T) {
	for _, tc := range []struct {
		imp, from string
		want      bool
	}{
		{"example.com/proj/internal/runs", "example.com/proj/internal/ledger", false},
		{"example.com/proj/internal/runs/internal/wire", "example.com/proj/internal/ledger", true},
		{"example.com/proj/internal/runs/internal/wire", "example.com/proj/internal/runs/sub", false},
		{"example.com/other/internal/x", "example.com/proj/internal/ledger", true},
		{"internal/abi", "example.com/proj/internal/ledger", true},
		{"context", "example.com/proj/internal/ledger", false},
	} {
		if got := unimportable([]ExtraImport{{Path: tc.imp}}, tc.from) != ""; got != tc.want {
			t.Errorf("unimportable(%s from %s) = %v, want %v", tc.imp, tc.from, got, tc.want)
		}
	}
}

// TestRewriteStubAlias_WholeIdentifier: an alias that ends another one is not
// rewritten inside it.
func TestRewriteStubAlias_WholeIdentifier(t *testing.T) {
	stub := DepsAutoStub{InterfaceQualified: "v1.Store", Methods: []InterfaceMethod{{Params: "v1.Chat, examplev1.Chat", ParamTypes: []string{"*v1.Chat", "examplev1.Chat"}}}}
	rewriteStubAlias(&stub, "v1", "stubV1")
	if stub.InterfaceQualified != "stubV1.Store" || stub.Methods[0].Params != "stubV1.Chat, examplev1.Chat" ||
		stub.Methods[0].ParamTypes[0] != "*stubV1.Chat" || stub.Methods[0].ParamTypes[1] != "examplev1.Chat" {
		t.Errorf("rewrote %+v", stub)
	}
}
