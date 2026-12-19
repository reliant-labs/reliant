package codegen

import (
	"go/ast"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
)

// lossyGoSrc is a `go` that runs the real one ($FAKEGO_REAL) and, while
// $FAKEGO_FAILS (a file holding a count, -1 for every time) allows, points the
// export data `go list -export` reports for $FAKEGO_LOSE at a file that is not
// there: what go/packages meets when the build cache loses the file between
// go list naming it and the load opening it.
const lossyGoSrc = `package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

func lose() bool {
	path := os.Getenv("FAKEGO_FAILS")
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if n == 0 {
		return false
	}
	if n > 0 {
		_ = os.WriteFile(path, []byte(strconv.Itoa(n-1)), 0o644)
	}
	return true
}

func main() {
	args := os.Args[1:]
	cmd := exec.Command(os.Getenv("FAKEGO_REAL"), args...)
	cmd.Stdin, cmd.Stderr = os.Stdin, os.Stderr
	export := len(args) > 0 && args[0] == "list" && strings.Contains(strings.Join(args, " "), "-export")
	if !export || !lose() {
		cmd.Stdout = os.Stdout
		_ = cmd.Run()
		os.Exit(cmd.ProcessState.ExitCode())
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	_ = cmd.Run()
	dec, enc := json.NewDecoder(&out), json.NewEncoder(os.Stdout)
	for {
		var p map[string]any
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			os.Exit(3)
		}
		if p["ImportPath"] == os.Getenv("FAKEGO_LOSE") && p["Export"] != nil {
			p["Export"] = p["Export"].(string) + ".gone"
		}
		_ = enc.Encode(p)
	}
	os.Exit(cmd.ProcessState.ExitCode())
}
`

// relayProject is a project whose internal/app builds a relay from a package
// the graph load does not name, so it is typed from export data: the shape of
// reliant's webhook relay (internal/webhookout/delivery), whose Run the
// generated accessor supervises.
func relayProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":                    "module example.com/p\n\ngo 1.21\n",
		"internal/relay/relay.go":   "package relay\n\nimport \"context\"\n\n// Relay relays until its context ends.\ntype Relay struct{}\n\n// Run relays.\nfunc (*Relay) Run(context.Context) error { return nil }\n",
		"internal/app/providers.go": "package app\n\nimport \"example.com/p/internal/relay\"\n\n// NewRelay is the relay provider.\nfunc NewRelay() (*relay.Relay, error) { return &relay.Relay{}, nil }\n",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// lossyGo puts a `go` on PATH that loses relay's export data the next
// `fails` times go list reports it (-1: every time).
func lossyGo(t *testing.T, fails int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake go on PATH is a unix executable")
	}
	real, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go on PATH")
	}
	bin := t.TempDir()
	src := filepath.Join(bin, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"go.mod": "module lossygo\n\ngo 1.21\n", "main.go": lossyGoSrc} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	build := exec.Command(real, "build", "-o", filepath.Join(bin, "go"), ".")
	build.Dir = src
	build.Env = append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=local")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the fake go: %v\n%s", err, out)
	}
	count := filepath.Join(bin, "fails")
	if err := os.WriteFile(count, []byte(strconv.Itoa(fails)), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKEGO_REAL", real)
	t.Setenv("FAKEGO_FAILS", count)
	t.Setenv("FAKEGO_LOSE", "example.com/p/internal/relay")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
}

// TestGraphUniverseRetriesExportDataItCouldNotRead: a dependency's export
// data that go list named but the load could not open (the build cache lost
// it in between) left internal/app's use of that package untyped. On reliant
// the webhook relay lost its type and the Run graph_gen.go supervised, and a
// second generate was a no-op. The load retries, as it does a failed module
// fetch, so the relay keeps its type and its Run.
func TestGraphUniverseRetriesExportDataItCouldNotRead(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a fake go and execs go list; runs in task test")
	}
	shrinkGraphLoadBackoff(t)
	dir := relayProject(t)
	lossyGo(t, 1)

	u := loadGraphUniverse(dir, nil)
	if u.exportErr != nil {
		t.Fatalf("exportErr = %v; export data that failed to read once must be retried, not reported", u.exportErr)
	}
	if u.app == nil || u.app.Types == nil {
		t.Fatal("internal/app did not load")
	}
	if errs := u.app.Errors; len(errs) > 0 {
		t.Fatalf("internal/app loaded with errors after the retry: %v", errs)
	}
	got := constructedType(u.app.Types, "NewRelay")
	if got == nil || got.String() != "*example.com/p/internal/relay.Relay" {
		t.Fatalf("NewRelay produces %v, want *example.com/p/internal/relay.Relay", got)
	}
	if l := lifecycleOf(got); l.Run != "Run" {
		t.Fatalf("the relay's lifecycle is %+v; its Run must be supervised", l)
	}
}

// TestGraphUniverseReportsExportDataThatKeepsFailing: when every attempt
// fails to read the export data the universe names the package, and
// assembleGraph refuses to project a graph from it rather than writing one
// that drops what the package's types decide.
func TestGraphUniverseReportsExportDataThatKeepsFailing(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a fake go and execs go list; runs in task test")
	}
	shrinkGraphLoadBackoff(t)
	dir := relayProject(t)
	lossyGo(t, -1)

	u := loadGraphUniverse(dir, nil)
	if u.exportErr == nil {
		t.Fatal("exportErr = nil; export data that never reads must be reported")
	}
	if !strings.Contains(u.exportErr.Error(), "example.com/p/internal/relay") {
		t.Fatalf("exportErr does not name the package: %v", u.exportErr)
	}
	if u.fetchErr != nil {
		t.Fatalf("fetchErr = %v; nothing failed to download", u.fetchErr)
	}
}

func TestExportDataErrorIsOnlyAnUnreadableDependency(t *testing.T) {
	unreadable := packages.Error{Pos: "-", Msg: "open /cache/ab/ab12-d: no such file or directory", Kind: packages.UnknownError}
	typeErr := packages.Error{Pos: "dep.go:3:5", Msg: "undefined: x", Kind: packages.TypeError}
	versionNote := packages.Error{Pos: "-", Msg: "This application uses version go1.26 of the source-processing packages but runs version go1.27 of 'go list'.", Kind: packages.UnknownError}
	withDep := func(dep *packages.Package) []*packages.Package {
		return []*packages.Package{{PkgPath: "example.com/p/internal/app", Imports: map[string]*packages.Package{dep.PkgPath: dep}}}
	}
	for _, tc := range []struct {
		name string
		pkgs []*packages.Package
		want string
	}{
		{"a dependency typed from export data it could not read", withDep(&packages.Package{PkgPath: "example.com/p/internal/relay", Errors: []packages.Error{unreadable}}), "example.com/p/internal/relay"},
		{"a dependency mid-edit, typed from source with its errors", withDep(&packages.Package{PkgPath: "example.com/p/internal/relay", Syntax: []*ast.File{{}}, Errors: []packages.Error{typeErr}}), ""},
		{"a source-typed dependency's go version note", withDep(&packages.Package{PkgPath: "example.com/p/internal/relay", Syntax: []*ast.File{{}}, Errors: []packages.Error{typeErr, versionNote}}), ""},
		{"a package the load named", []*packages.Package{{PkgPath: "example.com/p/internal/app", Errors: []packages.Error{unreadable}}}, ""},
		{"a clean load", withDep(&packages.Package{PkgPath: "example.com/p/internal/relay"}), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := exportDataError(tc.pkgs)
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("exportDataError = %v, want nil", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("exportDataError = %v, want one naming %s", err, tc.want)
			}
		})
	}
}
