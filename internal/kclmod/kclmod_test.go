package kclmod

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func writeFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

const pkgHeader = "[package]\nname = \"p\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n"

// noCLI fails the test if anything asks for the KCL CLI.
func noCLI(t *testing.T) {
	t.Helper()
	prev := ensureKCL
	ensureKCL = func(context.Context) (string, error) {
		t.Error("the KCL CLI was asked for, but every dependency is a local path")
		return "", errors.New("no CLI in this test")
	}
	t.Cleanup(func() { ensureKCL = prev })
}

func TestFindRoot(t *testing.T) {
	root := writeFiles(t, map[string]string{
		"deploy/kcl/kcl.mod":        pkgHeader,
		"deploy/kcl/dev/main.k":     "",
		"deploy/kcl/inner/kcl.mod":  pkgHeader,
		"deploy/kcl/inner/env/a.k":  "",
		"unrelated/leaf/.gitignore": "",
	})
	for _, tc := range []struct{ name, path, want string }{
		{"env without its own kcl.mod walks up", "deploy/kcl/dev", "deploy/kcl"},
		{"a .k file walks up from its directory", "deploy/kcl/dev/main.k", "deploy/kcl"},
		{"the nearest kcl.mod wins", "deploy/kcl/inner/env", "deploy/kcl/inner"},
		{"a dir holding the kcl.mod is its own root", "deploy/kcl", "deploy/kcl"},
	} {
		got := FindRoot(filepath.Join(root, filepath.FromSlash(tc.path)))
		if want := filepath.Join(root, filepath.FromSlash(tc.want)); got != want {
			t.Errorf("%s: FindRoot = %q, want %q", tc.name, got, want)
		}
	}
	// With no kcl.mod above, the walk ends at the filesystem root and says "".
	// An ancestor of the temp dir holding a kcl.mod would make that wrong, so
	// that is a broken fixture.
	for dir := filepath.Dir(root); ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, FileName)); err == nil {
			t.Fatalf("fixture broken: %s holds a kcl.mod above the temp dir", dir)
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	if got := FindRoot(filepath.Join(root, "unrelated", "leaf")); got != "" {
		t.Errorf("FindRoot with no kcl.mod above = %q, want \"\"", got)
	}
}

func TestLoadReadsTheProfile(t *testing.T) {
	root := writeFiles(t, map[string]string{
		"kcl.mod": pkgHeader + "\n[profile]\nentries = [\"main.k\", \"base.yaml\"]\nsort_keys = true\narguments = [\"a=1\"]\n",
	})
	m, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if m.Profile == nil || m.Profile.Entries == nil || !reflect.DeepEqual(*m.Profile.Entries, []string{"main.k", "base.yaml"}) {
		t.Fatalf("profile entries = %+v", m.Profile)
	}
	if m.Profile.SortKeys == nil || !*m.Profile.SortKeys || m.Profile.Options == nil || (*m.Profile.Options)[0] != "a=1" {
		t.Errorf("profile = %+v", m.Profile)
	}
	if m.Profile.DisableNone != nil {
		t.Errorf("disable_none was not set but reads %v", *m.Profile.DisableNone)
	}
}

func TestLoadRejectsAKclModThatIsNotTOML(t *testing.T) {
	root := writeFiles(t, map[string]string{"kcl.mod": "[package\nname = \n"})
	if _, err := Load(root); err == nil || !strings.Contains(err.Error(), "kcl.mod") {
		t.Fatalf("Load = %v, want a parse error naming kcl.mod", err)
	}
}

func TestResolveDepsWithNoDependencies(t *testing.T) {
	noCLI(t)
	for name, files := range map[string]map[string]string{
		"no kcl.mod":                  {"main.k": ""},
		"no [dependencies] table":     {"kcl.mod": pkgHeader},
		"an empty [dependencies]":     {"kcl.mod": pkgHeader + "\n[dependencies]\n"},
		"[forge_projects] is forge's": {"kcl.mod": pkgHeader + "\n[dependencies]\n\n[forge_projects]\nreliant = { module = \"github.com/reliant-labs/reliant\" }\n"},
	} {
		deps, err := ResolveDeps(context.Background(), writeFiles(t, files), nil)
		if err != nil || len(deps) != 0 {
			t.Errorf("%s: ResolveDeps = %v, %v; want none", name, deps, err)
		}
	}
}

// Path dependencies resolve without the CLI, relative to the kcl.mod that
// declares each, transitively, under kpm's import alias ('-' made '_').
func TestResolveDepsResolvesPathDependenciesLocally(t *testing.T) {
	noCLI(t)
	root := writeFiles(t, map[string]string{
		"deploy/kcl/kcl.mod":         pkgHeader + "\n[dependencies]\nshared-lib = { path = \"../../shared\" }\n",
		"shared/kcl.mod":             "[package]\nname = \"shared-lib\"\n\n[dependencies]\nleaf = { path = \"vendor/leaf\" }\n",
		"shared/vendor/leaf/kcl.mod": "[package]\nname = \"leaf\"\n",
		"elsewhere/x.k":              "",
	})
	abs := filepath.Join(root, "elsewhere")
	if err := os.WriteFile(filepath.Join(root, "deploy", "kcl", "kcl.mod"),
		[]byte(pkgHeader+"\n[dependencies]\nshared-lib = { path = \"../../shared\" }\nabs = { path = "+tomlString(abs)+" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	deps, err := ResolveDeps(context.Background(), filepath.Join(root, "deploy", "kcl"), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []Dep{
		{Name: "abs", Path: abs},
		{Name: "leaf", Path: filepath.Join(root, "shared", "vendor", "leaf")},
		{Name: "shared_lib", Path: filepath.Join(root, "shared")},
	}
	if !reflect.DeepEqual(deps, want) {
		t.Errorf("ResolveDeps =\n %+v\nwant\n %+v", deps, want)
	}
	if got := deps[2].ExternalPkgArg(); got != "shared_lib="+filepath.Join(root, "shared") {
		t.Errorf("ExternalPkgArg = %q", got)
	}
}

// A name declared by the root module wins over the same name declared
// deeper, whatever the alphabetical order of the path that leads there.
func TestResolveDepsKeepsTheRootModulesDeclaration(t *testing.T) {
	noCLI(t)
	root := writeFiles(t, map[string]string{
		"kcl.mod":    pkgHeader + "\n[dependencies]\na = { path = \"a\" }\nz = { path = \"z-root\" }\n",
		"a/kcl.mod":  "[package]\nname = \"a\"\n\n[dependencies]\nz = { path = \"../z-deep\" }\n",
		"z-root/x.k": "",
		"z-deep/x.k": "",
	})
	deps, err := ResolveDeps(context.Background(), root, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []Dep{{Name: "a", Path: filepath.Join(root, "a")}, {Name: "z", Path: filepath.Join(root, "z-root")}}
	if !reflect.DeepEqual(deps, want) {
		t.Errorf("ResolveDeps = %+v, want %+v", deps, want)
	}
}

func tomlString(s string) string { return "'" + s + "'" }

func TestResolveDepsRefusesAMissingPathDependency(t *testing.T) {
	noCLI(t)
	root := writeFiles(t, map[string]string{
		"kcl.mod": pkgHeader + "\n[dependencies]\nghost = { path = \"../ghost\" }\n",
	})
	_, err := ResolveDeps(context.Background(), root, nil)
	if err == nil || !strings.Contains(err.Error(), "ghost") || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("ResolveDeps = %v, want an error naming the missing dependency", err)
	}
}

// fakeKCL installs a stand-in KCL CLI that records its arguments and working
// directory, and prints stdout.
func fakeKCL(t *testing.T, stdout string, exit int) (record string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake KCL CLI is a shell script")
	}
	dir := t.TempDir()
	record = filepath.Join(dir, "record")
	out := filepath.Join(dir, "stdout")
	if err := os.WriteFile(out, []byte(stdout), 0o644); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho \"$PWD $*\" > '" + record + "'\necho 'resolving…' >&2\ncat '" + out + "'\nexit " + string(rune('0'+exit)) + "\n"
	bin := filepath.Join(dir, "kcl")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	prev := ensureKCL
	ensureKCL = func(context.Context) (string, error) { return bin, nil }
	t.Cleanup(func() { ensureKCL = prev })
	return record
}

// A git, OCI or registry dependency anywhere in the graph hands the whole
// module to `kcl mod metadata --update`, run in the module root, and its
// document is the answer.
func TestResolveDepsDelegatesRemoteDependenciesToTheKCLCLI(t *testing.T) {
	root := writeFiles(t, map[string]string{
		"kcl.mod":     pkgHeader + "\n[dependencies]\nk8s = \"1.31.2\"\nlocal = { path = \"lib\" }\n",
		"lib/kcl.mod": "[package]\nname = \"local\"\n\n[dependencies]\nhelper = { git = \"https://example.com/helper.git\", tag = \"v1\" }\n",
	})
	for _, kclMod := range []string{
		// direct: a registry version
		pkgHeader + "\n[dependencies]\nk8s = \"1.31.2\"\nlocal = { path = \"lib\" }\n",
		// transitive: only the path dependency's own kcl.mod has a git one
		pkgHeader + "\n[dependencies]\nlocal = { path = \"lib\" }\n",
		// an oci one
		pkgHeader + "\n[dependencies]\nk8s = { oci = \"oci://ghcr.io/kcl-lang/k8s\", tag = \"1.31.2\" }\n",
	} {
		if err := os.WriteFile(filepath.Join(root, FileName), []byte(kclMod), 0o644); err != nil {
			t.Fatal(err)
		}
		record := fakeKCL(t, `{"packages":{"k8s":{"name":"k8s","manifest_path":"/home/u/.kcl/kpm/k8s_1.31.2"},"fake_dep":{"name":"fake_dep","manifest_path":"/cache/fake-dep_v1"}}}`+"\n", 0)
		var stderr strings.Builder
		deps, err := ResolveDeps(context.Background(), root, &stderr)
		if err != nil {
			t.Fatal(err)
		}
		want := []Dep{{Name: "fake_dep", Path: filepath.Clean("/cache/fake-dep_v1")}, {Name: "k8s", Path: filepath.Clean("/home/u/.kcl/kpm/k8s_1.31.2")}}
		if !reflect.DeepEqual(deps, want) {
			t.Errorf("ResolveDeps = %+v, want %+v", deps, want)
		}
		got, err := os.ReadFile(record)
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(string(got)) != root+" mod metadata --update" {
			t.Errorf("the CLI ran as %q, want %q", strings.TrimSpace(string(got)), root+" mod metadata --update")
		}
		if !strings.Contains(stderr.String(), "resolving") {
			t.Errorf("the CLI's progress did not reach stderr: %q", stderr.String())
		}
	}
}

func TestResolveDepsReportsAFailingCLI(t *testing.T) {
	root := writeFiles(t, map[string]string{"kcl.mod": pkgHeader + "\n[dependencies]\nk8s = \"1.31.2\"\n"})
	fakeKCL(t, "", 1)
	_, err := ResolveDeps(context.Background(), root, &strings.Builder{})
	if err == nil || !strings.Contains(err.Error(), "kcl mod metadata --update") || !strings.Contains(err.Error(), "resolving") {
		t.Fatalf("ResolveDeps = %v, want the failure with the CLI's own output", err)
	}
}

func TestResolveDepsNamesTheFixWhenTheCLIIsUnavailable(t *testing.T) {
	root := writeFiles(t, map[string]string{"kcl.mod": pkgHeader + "\n[dependencies]\nk8s = \"1.31.2\"\n"})
	prev := ensureKCL
	ensureKCL = func(context.Context) (string, error) { return "", errors.New("offline") }
	t.Cleanup(func() { ensureKCL = prev })
	_, err := ResolveDeps(context.Background(), root, nil)
	if err == nil || !strings.Contains(err.Error(), "forge tools install kcl") || !strings.Contains(err.Error(), `"k8s"`) {
		t.Fatalf("ResolveDeps = %v, want the dependency named and `forge tools install kcl` offered", err)
	}
}

func TestParseMetadata(t *testing.T) {
	for name, out := range map[string]string{
		"one line":              `{"packages":{"a":{"name":"a","manifest_path":"/a"}}}`,
		"pretty-printed":        "{\n  \"packages\": {\n    \"a\": {\"name\": \"a\", \"manifest_path\": \"/a\"}\n  }\n}\n",
		"after a progress line": "downloading 'a'...\n" + `{"packages":{"a":{"name":"a","manifest_path":"/a"}}}` + "\n",
	} {
		md, err := parseMetadata([]byte(out))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if p := md.Packages["a"]; p.ManifestPath != "/a" {
			t.Errorf("%s: parsed %+v", name, md)
		}
	}
	if _, err := parseMetadata([]byte("no document here\n")); err == nil {
		t.Error("parseMetadata accepted output with no document")
	}
}
