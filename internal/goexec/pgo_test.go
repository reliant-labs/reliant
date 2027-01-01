package goexec

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestWithPGOOff_KeepsTheUsersChoice(t *testing.T) {
	for _, tc := range []struct {
		name      string
		env       []string
		fileFlags string
		want      []string
	}{
		{name: "nothing set anywhere", env: []string{"HOME=/h"}, want: []string{"HOME=/h", "GOFLAGS=-pgo=off"}},
		{name: "other flags are kept", env: []string{"GOFLAGS=-trimpath"}, want: []string{"GOFLAGS=-trimpath -pgo=off"}},
		{name: "go env -w flags are carried over", env: []string{"HOME=/h"}, fileFlags: "-tags=x", want: []string{"HOME=/h", "GOFLAGS=-tags=x -pgo=off"}},
		{name: "the user's -pgo wins", env: []string{"GOFLAGS=-pgo=auto"}, want: []string{"GOFLAGS=-pgo=auto"}},
		{name: "the user's profile in go env -w wins", env: []string{"HOME=/h"}, fileFlags: "--pgo=/p.pgo", want: []string{"HOME=/h"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := withPGOOff(tc.env, func() string { return tc.fileFlags })
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("withPGOOff(%q, file=%q) = %q, want %q", tc.env, tc.fileFlags, got, tc.want)
			}
		})
	}
}

func TestPGOFlag_LastSettingWins(t *testing.T) {
	if v, set := PGOFlag([]string{"GOFLAGS=-pgo=auto -trimpath -pgo=off"}); !set || v != "off" {
		t.Errorf("PGOFlag = %q, %v; want off, true", v, set)
	}
	if v, set := PGOFlag([]string{"GOFLAGS=-trimpath"}); set {
		t.Errorf("PGOFlag = %q, true for a GOFLAGS with no -pgo", v)
	}
}

// TestCheckEnv_CompilesADependencyOnce is what -pgo=off is for, end to end: a
// main package with a default.pgo makes go list a second, profiled variant of
// its dependency beside the plain one, and under CheckEnv it lists one.
func TestCheckEnv_CompilesADependencyOnce(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go toolchain over a scratch module; runs in task test")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go on PATH")
	}
	t.Setenv("GOFLAGS", "")
	dir := t.TempDir()
	for file, body := range map[string]string{
		"go.mod":              "module example.com/m\n\ngo 1.22\n",
		"dep/dep.go":          "package dep\n\nfunc F() {}\n",
		"cmd/app/main.go":     "package main\n\nimport \"example.com/m/dep\"\n\nfunc main() { dep.F() }\n",
		"cmd/app/default.pgo": "",
	} {
		path := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	variants := func(env []string) int {
		t.Helper()
		cmd := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", "./...")
		cmd.Dir, cmd.Env = dir, env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go list: %v\n%s", err, out)
		}
		return strings.Count(string(out), "example.com/m/dep")
	}
	if n := variants(Env("GOFLAGS=-pgo=auto")); n != 2 {
		t.Fatalf("with -pgo=auto go lists %d variants of the dependency, want 2: this test proves nothing", n)
	}
	if n := variants(CheckEnv()); n != 1 {
		t.Errorf("under CheckEnv go lists %d variants of the dependency, want 1", n)
	}
}
