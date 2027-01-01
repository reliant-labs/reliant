package kclrender

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	kcl "kcl-lang.io/kcl-go"
)

func writeTree(t *testing.T, files map[string]string) string {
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

const testPkg = "[package]\nname = \"p\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n"

func cliOpts(workDir string) *kcl.Option {
	o := kcl.NewOption()
	o.Merge(kcl.WithWorkDir(workDir), kcl.WithOptions("env=dev"), kcl.WithExternalPkgs("forge=/forge"))
	return o
}

func argNames(o *kcl.Option) []string {
	var out []string
	for _, a := range o.Args {
		out = append(out, a.Name+"="+a.Value)
	}
	return out
}

func pkgArgs(o *kcl.Option) []string {
	var out []string
	for _, p := range o.ExternalPkgs {
		out = append(out, p.PkgName+"="+p.PkgPath)
	}
	return out
}

// The common shape: an env package under deploy/kcl whose kcl.mod sits one
// level up. The env directory is compiled as given; the caller's options
// come through untouched.
func TestCompileOptionsForAnEnvUnderTheModule(t *testing.T) {
	root := writeTree(t, map[string]string{
		"deploy/kcl/kcl.mod":    testPkg + "\n[dependencies]\n",
		"deploy/kcl/dev/main.k": "",
	})
	env := filepath.Join(root, "deploy", "kcl", "dev")
	o, err := compileOptions(context.Background(), root, env, cliOpts(root), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(o.KFilenameList, []string{env}) {
		t.Errorf("KFilenameList = %v, want the env dir", o.KFilenameList)
	}
	if o.WorkDir != root {
		t.Errorf("WorkDir = %q, want %q", o.WorkDir, root)
	}
	if got := argNames(o); !reflect.DeepEqual(got, []string{"env=dev"}) {
		t.Errorf("Args = %v", got)
	}
	if got := pkgArgs(o); !reflect.DeepEqual(got, []string{"forge=/forge"}) {
		t.Errorf("ExternalPkgs = %v", got)
	}
}

// Rendering the module root itself compiles what the kcl.mod's [profile]
// names, anchored to the module, with its options before the caller's.
func TestCompileOptionsForTheModuleRootUsesTheProfile(t *testing.T) {
	root := writeTree(t, map[string]string{
		"kcl.mod": testPkg + "\n[profile]\nentries = [\"main.k\", \"${KCL_MOD}/other.k\", \"${my-lib:KCL_MOD}/x.k\"]\nsort_keys = true\narguments = [\"tier=gold\"]\n",
		"main.k":  "",
	})
	o, err := compileOptions(context.Background(), root, root, cliOpts(root), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(root, "main.k"), "${KCL_MOD}/other.k", "${my_lib:KCL_MOD}/x.k"}
	if !reflect.DeepEqual(o.KFilenameList, want) {
		t.Errorf("KFilenameList = %v, want %v", o.KFilenameList, want)
	}
	if !o.SortKeys {
		t.Error("the profile's sort_keys was dropped")
	}
	if got := argNames(o); !reflect.DeepEqual(got, []string{"tier=gold", "env=dev"}) {
		t.Errorf("Args = %v, want the profile's before the caller's", got)
	}
}

// A module root with no profile entries compiles the module directory.
func TestCompileOptionsForAModuleRootWithoutEntries(t *testing.T) {
	root := writeTree(t, map[string]string{"kcl.mod": testPkg, "main.k": ""})
	o, err := compileOptions(context.Background(), root, root, cliOpts(root), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(o.KFilenameList, []string{root}) {
		t.Errorf("KFilenameList = %v, want the module dir", o.KFilenameList)
	}
}

// A kcl.yaml in the module directory applies; the caller's source still wins
// the files to compile.
func TestCompileOptionsReadsKclYamlBesideTheModule(t *testing.T) {
	root := writeTree(t, map[string]string{
		"kcl.mod":   testPkg,
		"kcl.yaml":  "kcl_cli_configs:\n  file:\n    - main.k\n  sort_keys: true\n",
		"main.k":    "",
		"env/env.k": "",
	})
	env := filepath.Join(root, "env")
	o, err := compileOptions(context.Background(), root, env, cliOpts(root), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !o.SortKeys {
		t.Error("kcl.yaml's sort_keys was dropped")
	}
	if !reflect.DeepEqual(o.KFilenameList, []string{env}) {
		t.Errorf("KFilenameList = %v, want the source", o.KFilenameList)
	}
	o, err = compileOptions(context.Background(), root, root, cliOpts(root), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(o.KFilenameList, []string{filepath.Join(root, "main.k")}) {
		t.Errorf("KFilenameList = %v, want kcl.yaml's file anchored to its dir", o.KFilenameList)
	}
}

// No kcl.mod anywhere: the source is its own (virtual) package.
func TestCompileOptionsWithNoKclMod(t *testing.T) {
	root := writeTree(t, map[string]string{"env/main.k": ""})
	env := filepath.Join(root, "env")
	for _, src := range []string{env, filepath.Join(env, "main.k")} {
		o, err := compileOptions(context.Background(), root, src, cliOpts(root), nil)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(o.KFilenameList, []string{src}) {
			t.Errorf("source %s: KFilenameList = %v", src, o.KFilenameList)
		}
	}
}

// Path dependencies follow the caller's external packages.
func TestCompileOptionsAppendsPathDependencies(t *testing.T) {
	root := writeTree(t, map[string]string{
		"deploy/kcl/kcl.mod":    testPkg + "\n[dependencies]\nshared-lib = { path = \"../../shared\" }\n",
		"deploy/kcl/dev/main.k": "",
		"shared/kcl.mod":        "[package]\nname = \"shared-lib\"\n",
	})
	o, err := compileOptions(context.Background(), root, filepath.Join(root, "deploy", "kcl", "dev"), cliOpts(root), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"forge=/forge", "shared_lib=" + filepath.Join(root, "shared")}
	if got := pkgArgs(o); !reflect.DeepEqual(got, want) {
		t.Errorf("ExternalPkgs = %v, want %v", got, want)
	}
}
