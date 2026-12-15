package templates

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

var taskfileTemplates = []string{"Taskfile.yml.tmpl", "Taskfile.cli.yml.tmpl", "Taskfile.library.yml.tmpl"}

// TestTaskfilesRunThePinnedForge: every forge a scaffolded Taskfile runs is
// {{.FORGE}}, the project's pin — never `forge` off PATH, which is routinely
// another version (a bundled forge rejected reliant's forge.yaml with
// `unknown key "lint.tracing"`). The exceptions are two probes of commands
// that are pin-independent (forge_pin_skew.go's pinIndependentCommands: they
// never read forge.yaml, and every forge that has them behaves the same):
//
//   - SLOT: heavy slots are machine-wide, and the probe runs on every `task`
//     invocation.
//   - test:short's CAPTURE: `test capture` prints the inner loop's run, and a
//     `go run` of the pin costs about a second on every edit. The forge on
//     PATH is used only when FORGE is that `go run` and the probe proves the
//     PATH forge has `test capture --no-record`.
//
// And no task runs a bare `buf generate`: codegen is `forge generate`, which
// runs the pinned buf and plugins and everything else forge projects.
func TestTaskfilesRunThePinnedForge(t *testing.T) {
	for _, name := range taskfileTemplates {
		t.Run(name, func(t *testing.T) {
			rendered := renderProject(t, name, projectData())
			var doc struct {
				Vars map[string]any `yaml:"vars"`
			}
			if err := yaml.Unmarshal(rendered, &doc); err != nil {
				t.Fatal(err)
			}
			forge, _ := doc.Vars["FORGE"].(string)
			// The pin runs through scripts/forge.sh (its signed release
			// binary), never a compile of forge; Windows, which has no sh,
			// keeps `go run` of the pin.
			if !strings.Contains(forge, "forge_version") || !strings.Contains(forge, `{{else}}sh "{{.ROOT_DIR}}/scripts/forge.sh"{{end}}`) ||
				!strings.Contains(forge, `{{else if eq OS "windows"}}go run github.com/reliant-labs/forge/cmd/forge@{{$pin}}`) {
				t.Errorf("FORGE must run forge.yaml's forge_version through scripts/forge.sh (go run on Windows); got %q", forge)
			}
			slot, _ := doc.Vars["SLOT"].(map[string]any)
			slotSh, _ := slot["sh"].(string)
			var tasks struct {
				Tasks map[string]renderedTask `yaml:"tasks"`
			}
			if err := yaml.Unmarshal(rendered, &tasks); err != nil {
				t.Fatal(err)
			}
			capture, _ := tasks.Tasks["test:short"].Vars["CAPTURE"].(map[string]any)
			captureSh, _ := capture["sh"].(string)
			if captureSh == "" || !strings.Contains(captureSh, `f={{.FORGE | shellQuote}}; case "$f" in "go run "*)`) {
				t.Errorf("test:short's CAPTURE must fall back to the forge on PATH only in place of a `go run` FORGE; got %q", captureSh)
			}
			for _, snippet := range taskfileShellSnippets(t, rendered) {
				if snippet == slotSh || snippet == captureSh {
					continue
				}
				for _, cmd := range externalCommands(t, snippet) {
					if cmd == "forge" {
						t.Errorf("runs `forge` off PATH; use {{.FORGE}}, the pinned forge:\n%s", snippet)
					}
				}
				if strings.Contains(snippet, "buf generate") {
					t.Errorf("runs a bare `buf generate`; codegen is {{.FORGE}} generate:\n%s", snippet)
				}
			}
		})
	}
}

// TestServiceTaskfileFrontendsAreDiscovered: the frontend lanes loop over
// `forge project frontends` (KCL-declared paths such as web/, plus
// frontends/<name>), not a frontends/* glob or a directory baked in at
// scaffold time.
func TestServiceTaskfileFrontendsAreDiscovered(t *testing.T) {
	rendered := string(renderProject(t, "Taskfile.yml.tmpl", projectData()))
	if strings.Contains(rendered, "in frontends/*/") || strings.Contains(rendered, "FRONTEND_DIR") {
		t.Errorf("the service Taskfile still globs frontends/* or bakes in FRONTEND_DIR")
	}
	if !strings.Contains(rendered, "{{.FORGE}} project frontends") {
		t.Errorf("the service Taskfile never asks forge for the frontend inventory")
	}
}

// TestServiceTaskfileRunsUnderTask runs the rendered service Taskfile with the
// real `task` binary: FORGE resolves to `sh scripts/forge.sh` (or FORGE_BIN), and
// test:frontend runs npm in every directory forge reports — including one
// outside frontends/.
func TestServiceTaskfileRunsUnderTask(t *testing.T) {
	if testing.Short() {
		t.Skip("execs the task binary; runs in task test")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the fakes are POSIX shell scripts")
	}
	taskBin, err := exec.LookPath("task")
	if err != nil {
		t.Skip("task is not installed")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Taskfile.yml"), renderProject(t, "Taskfile.yml.tmpl", projectData()), 0o644); err != nil {
		t.Fatal(err)
	}
	const pin = "v0.1.47-0.20261022115939-abcdefabcdef"
	if err := os.WriteFile(filepath.Join(dir, "forge.yaml"), []byte("name: demo\nforge_version: "+pin+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	marks := filepath.Join(t.TempDir(), "npm.log")
	fake := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// The pinned forge reports two frontends, one at a KCL-declared path, and
	// answers `test begin` (test:frontend opens a recorded run with it) with a
	// run directory.
	runDir := t.TempDir()
	fake("pinned-forge", `case "$1 $2" in
"project frontends") printf 'npm:frontends/admin\nnpm:web\n' ;;
"test begin") echo `+runDir+` ;;
*) exit 1 ;;
esac
`)
	fake("npm", `echo "$(basename "$PWD") $*" >> `+marks+"\n")
	for _, fe := range []string{"frontends/admin", "web"} {
		if err := os.MkdirAll(filepath.Join(dir, fe), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run := func(env []string, args ...string) string {
		t.Helper()
		cmd := exec.Command(taskBin, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), append([]string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH")}, env...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("task %v: %v\n%s", args, err, out)
		}
		return string(out)
	}

	if out := run(nil, "--dry", "ci"); !strings.Contains(out, `sh "`+filepath.Join(dir, "scripts/forge.sh")+`" ci gate all`) {
		t.Errorf("task ci does not run the pinned forge:\n%s", out)
	}

	// test:short prints its run through `test capture --no-record`: the
	// pinned forge's (the forge on PATH stands in only for a `go run` FORGE,
	// which this is not), and FORGE_BIN's whenever it is set.
	const shortCmd = " test capture --no-record -- go test -short -json -timeout 60s ./..."
	for _, tc := range []struct {
		name, pathForge string
		env             []string
		want            string
	}{
		{"PATH forge lacks the flag", "exit 1", nil, `sh "` + filepath.Join(dir, "scripts/forge.sh") + `"` + shortCmd},
		{"PATH forge has the flag", `[ "$*" = "test capture --no-record --help" ]`, nil, `sh "` + filepath.Join(dir, "scripts/forge.sh") + `"` + shortCmd},
		{"FORGE_BIN", "exit 0", []string{"FORGE_BIN=" + filepath.Join(bin, "pinned-forge")}, filepath.Join(bin, "pinned-forge") + shortCmd},
	} {
		fake("forge", tc.pathForge+"\n")
		if out := run(tc.env, "--dry", "test:short"); !strings.Contains(out, "task: [test:short] "+tc.want+"\n") {
			t.Errorf("%s: task test:short does not run %q:\n%s", tc.name, tc.want, out)
		}
	}
	if err := os.Remove(filepath.Join(bin, "forge")); err != nil {
		t.Fatal(err)
	}

	// SLOT= : no host slot around the fake npm.
	run([]string{"FORGE_BIN=" + filepath.Join(bin, "pinned-forge")}, "test:frontend", "SLOT=")
	got, err := os.ReadFile(marks)
	if err != nil {
		t.Fatalf("npm never ran: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(got)), "\n")
	sort.Strings(lines)
	want := []string{"admin test -- --passWithNoTests", "web test -- --passWithNoTests"}
	if strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Errorf("npm ran in %q, want %q", lines, want)
	}
}

// TestTaskfileRunsTheBridgedForgeWhenLinked: a project bridged to a local forge
// checkout (go.work `use`, `forge project new --link-forge`) pins the newest
// RELEASE its forge descends from, but its Taskfile came from the checkout's
// templates and can call verbs that release lacks (`project frontends`
// against v0.1.46 made a fresh scaffold's `task test` fail). The workspace's
// forge is the one that wrote the project, so that is the one to run.
func TestTaskfileRunsTheBridgedForgeWhenLinked(t *testing.T) {
	if testing.Short() {
		t.Skip("execs the task binary; runs in task test")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the fakes are POSIX shell scripts")
	}
	taskBin, err := exec.LookPath("task")
	if err != nil {
		t.Skip("task is not installed")
	}
	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go is not installed")
	}
	const pin = "v0.1.46"
	for _, tc := range []struct {
		name, listOut, want, notWant string
	}{
		{"bridged", `{"Path": "github.com/reliant-labs/forge", "Main": true, "Dir": "/src/forge"}`,
			"go run github.com/reliant-labs/forge/cmd/forge ci gate all", "forge/cmd/forge@"},
		{"not bridged", `{"Path": "github.com/reliant-labs/forge", "Version": "` + pin + `"}`,
			"sh scripts/forge.sh ci gate all", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, bin := t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "Taskfile.yml"), renderProject(t, "Taskfile.yml.tmpl", projectData()), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "forge.yaml"), []byte("name: demo\nforge_version: "+pin+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			// Only `go list -m -json` is faked: the Taskfile asks it whether
			// the forge module is the workspace's main module.
			shim := "#!/bin/sh\nif [ \"$1\" = list ]; then cat <<'JSON'\n" + tc.listOut + "\nJSON\nexit 0; fi\nexec " + realGo + " \"$@\"\n"
			if err := os.WriteFile(filepath.Join(bin, "go"), []byte(shim), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(taskBin, "--dry", "ci")
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("task --dry ci: %v\n%s", err, out)
			}
			want := strings.ReplaceAll(tc.want, "sh scripts/forge.sh", `sh "`+filepath.Join(dir, "scripts/forge.sh")+`"`)
			if !strings.Contains(string(out), want) {
				t.Errorf("want %q in:\n%s", want, out)
			}
			if tc.notWant != "" && strings.Contains(string(out), tc.notWant) {
				t.Errorf("a bridged project must not run the pinned release (%q):\n%s", tc.notWant, out)
			}
		})
	}
}

// TestTaskfileRunsTheReleaseThroughForgeSh runs each rendered Taskfile with
// the real `task` and the real scripts/forge.sh: a released pin runs that
// release's binary, fetched and verified by the script (from a release laid
// out on disk), never a compile of forge.
func TestTaskfileRunsTheReleaseThroughForgeSh(t *testing.T) {
	if testing.Short() {
		t.Skip("execs the task binary; runs in task test")
	}
	taskBin, err := exec.LookPath("task")
	if err != nil {
		t.Skip("task is not installed")
	}
	for _, name := range taskfileTemplates {
		t.Run(name, func(t *testing.T) {
			f := newForgeShFixture(t, "v9.9.9")
			f.publish(true)
			f.write(filepath.Join(f.project, "Taskfile.yml"), renderProject(t, name, projectData()), 0o644)
			f.fake("go", "case \"$1\" in install|run|build) echo \"go $1 must not run\" >&2; exit 9 ;; esac\nexec \""+mustLookPath(t, "go")+"\" \"$@\"\n")
			cmd := exec.Command(taskBin, "ci")
			cmd.Dir = f.project
			cmd.Env = append(os.Environ(),
				"PATH="+f.bin+string(os.PathListSeparator)+os.Getenv("PATH"),
				"FORGE_BIN=", "FORGE_PINNED_CACHE="+f.cache,
				"FORGE_RELEASE_BASE_URL=file://"+f.releases,
				"FORGE_NPM_REGISTRY=file://"+f.registry)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("task ci: %v\n%s", err, out)
			}
			if !strings.Contains(string(out), "release forge ci gate all") {
				t.Fatalf("task ci did not run the pinned release:\n%s", out)
			}
			if _, err := os.Stat(f.cached()); err != nil {
				t.Fatalf("the release is not cached: %v", err)
			}
		})
	}
}

// Execute CAPTURE, not just a dry run: quotes must survive both shells.
func TestTaskfileShortInPathWithSpaces(t *testing.T) {
	if testing.Short() {
		t.Skip("execs task; runs in task test")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the launcher fixture is a POSIX shell script")
	}
	taskBin := mustLookPath(t, "task")
	for _, name := range taskfileTemplates {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "my project")
			if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o755); err != nil {
				t.Fatal(err)
			}
			files := map[string][]byte{
				"Taskfile.yml": renderProject(t, name, projectData()),
				"forge.yaml":   []byte("name: demo\nforge_version: v1.14.0\n"),
				"scripts/forge.sh": []byte(`#!/bin/sh
[ "$*" = "test capture --no-record -- go test -short -json -timeout 60s ./..." ] || exit 9
printf 'capture reached launcher\n'
`),
			}
			for path, body := range files {
				if err := os.WriteFile(filepath.Join(dir, path), body, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(taskBin, "test:short", "SLOT=")
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "FORGE_BIN=")
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(out), "capture reached launcher") {
				t.Fatalf("task test:short in a path with spaces: %v\n%s", err, out)
			}
		})
	}
}

func mustLookPath(t *testing.T, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s is not installed", name)
	}
	return p
}
