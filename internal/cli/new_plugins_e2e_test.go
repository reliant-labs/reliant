//go:build e2e

package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/internal/connectmajor"
)

// A new server project compiles whatever the machine's protoc-gen-connect-go
// is, and `project new` leaves the one that is there alone. It once took the
// connect-go major from the directory it ran in, installed v1 over the v2
// plugin the scaffold had just accepted, and generated stubs from it.
func TestE2EProjectNewKeepsTheInstalledConnectPlugin(t *testing.T) {
	forgeBin := buildforgeBinary(t)
	v2Plugin := buildConnectPlugin(t, connectmajor.V2, t.TempDir())
	for name, tc := range map[string]struct {
		plugin   bool // the v2 plugin is in the Go bin directory
		insideV1 bool // run from inside a connect-go v1 project
	}{
		"v2 plugin, run outside any project": {plugin: true},
		"v2 plugin, run inside a v1 project": {plugin: true, insideV1: true},
		"no plugin installed":                {},
	} {
		t.Run(name, func(t *testing.T) {
			gobin, dir := t.TempDir(), t.TempDir()
			installed := filepath.Join(gobin, "protoc-gen-connect-go"+exeSuffix())
			var before []byte
			if tc.plugin {
				var err error
				if before, err = os.ReadFile(v2Plugin); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(installed, before, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if tc.insideV1 {
				writeGoModIn(t, dir, v1ProjectGoMod)
				if err := os.WriteFile(filepath.Join(dir, "forge.yaml"), []byte("name: old\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("GOBIN", gobin)
			t.Setenv("PATH", pathWithoutProtoTools(gobin))

			runCmd(t, dir, forgeBin, "project", "new", "plugapp", "--mod", "example.com/plugapp", "--service", "item")
			project := filepath.Join(dir, "plugapp")
			addCorpusForgePkgReplace(t, project)
			runCmd(t, project, "go", "build", "./...")

			if !tc.plugin {
				return
			}
			after, err := os.ReadFile(installed)
			if err != nil || !bytes.Equal(after, before) {
				t.Errorf("project new replaced the installed protoc-gen-connect-go (err %v)", err)
			}
		})
	}
}
