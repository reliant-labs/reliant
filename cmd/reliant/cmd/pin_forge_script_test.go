package cmd

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

func TestPinForgeBuildContract(t *testing.T) {
	testkit.Slow(t, "executes pin script with hermetic git/go/task stubs")
	script, err := os.ReadFile("../../../scripts/pin-forge.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, packages string
		fail           bool
		want           []string
	}{
		{name: "default", want: []string{"build", "./..."}},
		{name: "scope", packages: "./cmd/reliant ./internal/auth", want: []string{"build", "./cmd/reliant", "./internal/auth"}},
		{name: "failure", packages: "./cmd/reliant", fail: true, want: []string{"build", "./cmd/reliant"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "bin")
			if err := os.Mkdir(bin, 0755); err != nil {
				t.Fatal(err)
			}
			write := func(name, body string, mode os.FileMode) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), mode); err != nil {
					t.Fatal(err)
				}
			}
			write("pin.sh", string(script), 0755)
			write("go.mod", "module fixture\nrequire (\n github.com/reliant-labs/forge v1.3.1-0.20261109191431-de8e6d23783c\n)\n", 0644)
			write("forge.yaml", "forge_version: old\n", 0644)
			write("bin/git", "#!/bin/sh\ncase \"$1\" in rev-parse) printf '%s\\n' \"$FIXTURE\";; ls-remote) :;; status) :;; *) exit 19;; esac\n", 0755)
			write("bin/go", `#!/usr/bin/env python3
import os,sys,json
args=sys.argv[1:]
if args[:2]==['env','GOFLAGS']: print('-trimpath');sys.exit(0)
with open(os.environ['CALLS'],'a') as f: f.write(json.dumps({'args':args,'gowork':os.environ.get('GOWORK','')})+'\n')
if args and args[0]=='build' and os.environ.get('FAIL_BUILD')=='1': sys.exit(37)
`, 0755)
			write("bin/task", "#!/bin/sh\nprintf 'task-generation\\n' >> \"$CALLS\"\n", 0755)
			cmd := exec.Command("bash", filepath.Join(dir, "pin.sh"), "de8e6d23783c84ea1195b0f90ad2400e930363b4")
			for _, e := range os.Environ() {
				if !strings.HasPrefix(e, "PIN_BUILD_PACKAGES=") && !strings.HasPrefix(e, "GOFLAGS=") {
					cmd.Env = append(cmd.Env, e)
				}
			}
			calls := filepath.Join(dir, "calls")
			cmd.Env = append(cmd.Env, "PATH="+bin+":"+os.Getenv("PATH"), "FIXTURE="+dir, "CALLS="+calls, "PIN_BUILD_PACKAGES="+tc.packages, "FAIL_BUILD="+map[bool]string{true: "1", false: "0"}[tc.fail])
			out, err := cmd.CombinedOutput()
			if (err != nil) != tc.fail {
				t.Fatalf("exit=%v output=%s", err, out)
			}
			data, err := os.ReadFile(calls)
			if err != nil {
				t.Fatal(err)
			}
			builds := 0
			generated := false
			for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
				if line == "task-generation" {
					generated = true
					continue
				}
				var row struct {
					Args   []string `json:"args"`
					GoWork string   `json:"gowork"`
				}
				if err := json.Unmarshal([]byte(line), &row); err != nil {
					t.Fatal(err)
				}
				if len(row.Args) > 0 && row.Args[0] == "build" {
					builds++
					if !reflect.DeepEqual(row.Args, tc.want) || row.GoWork != "off" {
						t.Fatalf("build=%+v want %v GOWORK=off", row, tc.want)
					}
				}
				if len(row.Args) > 0 && row.Args[0] == "run" {
					generated = true
				}
			}
			if builds != 1 {
				t.Fatalf("build calls=%d", builds)
			}
			if generated == tc.fail {
				t.Fatalf("generation=%v failed-build=%v calls=%s", generated, tc.fail, data)
			}
		})
	}
}

// TestPinForgeAcceptsTheTagOfTheCommit: `go get forge@<sha>` records a tagged
// commit as its tag (reliant#4742: 9953ed11 was v1.37.0), which is the pinned
// commit, not a version MVS kept from the graph; a tag of another commit still
// fails the pin.
func TestPinForgeAcceptsTheTagOfTheCommit(t *testing.T) {
	testkit.Slow(t, "executes pin script with hermetic git/go/task stubs")
	script, err := os.ReadFile("../../../scripts/pin-forge.sh")
	if err != nil {
		t.Fatal(err)
	}
	const sha = "9953ed11d3ec46624f1383f1858603907080b136"
	for _, tc := range []struct {
		name, target, tagged string
		fail                 bool
	}{
		{name: "tag of the commit", target: sha, tagged: sha},
		{name: "tag of another commit", target: sha, tagged: "629d4abedfa6adfc26f19b1dfcbdc806c6a306ef", fail: true},
		{name: "tag of abbreviated commit", target: sha[:8], tagged: sha},
		{name: "tag of another abbreviated commit", target: sha[:8], tagged: "629d4abedfa6adfc26f19b1dfcbdc806c6a306ef", fail: true},
		{name: "tag sharing abbreviated prefix", target: sha[:8], tagged: sha[:8] + strings.Repeat("0", 32), fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "bin"), 0755); err != nil {
				t.Fatal(err)
			}
			write := func(name, body string, mode os.FileMode) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), mode); err != nil {
					t.Fatal(err)
				}
			}
			write("pin.sh", string(script), 0755)
			write("go.mod", "module fixture\nrequire (\n github.com/reliant-labs/forge v1.37.0\n)\n", 0644)
			write("forge.yaml", "forge_version: old\n", 0644)
			// ls-remote answers only the peeled tag the script asks for.
			write("bin/git", "#!/bin/sh\ncase \"$1\" in rev-parse) printf '%s\\n' \"$FIXTURE\";; ls-remote) for r in \"$@\"; do [ \"$r\" = 'refs/tags/v1.37.0^{}' ] && printf '%s\\t%s\\n' \"$TAGGED\" \"$r\"; done; :;; status) :;; *) exit 19;; esac\n", 0755)
			write("bin/go", `#!/bin/sh
case "$1" in
  env) echo -trimpath ;;
  list) [ "$*" = "list -m -f {{.Origin.Hash}} github.com/reliant-labs/forge@$TARGET" ] || exit 20
        printf '%s\n' "$RESOLVED" ;;
  get) [ "$2" = "github.com/reliant-labs/forge@$RESOLVED" ] || exit 21 ;;
esac
exit 0
`, 0755)
			write("bin/task", "#!/bin/sh\nexit 0\n", 0755)
			cmd := exec.Command("bash", filepath.Join(dir, "pin.sh"), tc.target)
			for _, e := range os.Environ() {
				if !strings.HasPrefix(e, "PIN_BUILD_PACKAGES=") && !strings.HasPrefix(e, "GOFLAGS=") {
					cmd.Env = append(cmd.Env, e)
				}
			}
			cmd.Env = append(cmd.Env, "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"), "FIXTURE="+dir, "TAGGED="+tc.tagged, "TARGET="+tc.target, "RESOLVED="+sha)
			out, err := cmd.CombinedOutput()
			if (err != nil) != tc.fail {
				t.Fatalf("exit=%v want fail=%v output=%s", err, tc.fail, out)
			}
			yaml, err := os.ReadFile(filepath.Join(dir, "forge.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			if pinned := strings.Contains(string(yaml), "forge_version: v1.37.0"); pinned == tc.fail {
				t.Fatalf("forge.yaml=%q after fail=%v: output=%s", yaml, tc.fail, out)
			}
		})
	}
}
