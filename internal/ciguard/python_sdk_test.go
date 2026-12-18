package ciguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	yaml "gopkg.in/yaml.v3"
)

var pythonSDKScript = filepath.Join("..", "..", "scripts", "ci-python-sdk-test.sh")

// pythonSDKStep is ci.yml's run of the Python SDK's tests, in the checks job.
const pythonSDKStep = "scripts/ci-python-sdk-test.sh"

// pythonSDKExtras are the package extras both gates install: with any one
// missing, its tests (torch; the Hugging Face Trainer and PyTorch Lightning
// callbacks; the Ray Train run) skip and no gate drives them.
var pythonSDKExtras = []string{"test", "torch", "hf", "lightning", "ray"}

// premergePythonSDK is `task ci`'s python-sdk step (scripts/ci-premerge.sh),
// capturing the extras it installs.
var premergePythonSDK = regexp.MustCompile(`(?m)^python_sdk\(\) \{ PYTHON_SDK_EXTRAS=(\S+) scripts/ci-python-sdk-test\.sh "\$base"; \}$`)

// TestPythonSDKTestsRunInBothGates holds the Python SDK lane's wiring: ci.yml's
// checks job runs scripts/ci-python-sdk-test.sh with no base,
// so always, and `task ci` (scripts/ci-premerge.sh) runs it against its diff base
// as the python-sdk step: in the summary's order and started with the other
// checks. Both install every framework extra (pythonSDKExtras). Dropping it from
// either gate would let the Python helpers drift from the golden vectors the Go
// and web-runtime tests replay, and dropping an extra would skip its tests, with
// every other check still green. `task ci` is the gate a pull request is merged
// on (ci.yml's Linux jobs no longer run on a push to main, and main's gate,
// scripts/gate.sh, has no Python lane), so its extras are the ones that count.
func TestPythonSDKTestsRunInBothGates(t *testing.T) {
	if !slices.Contains(jobStepRuns(t, "checks"), pythonSDKStep) {
		t.Errorf("ci.yml's checks job does not run %q: CI would never run the Python SDK's tests", pythonSDKStep)
	}
	// With the framework extras, or the torch, Hugging Face Trainer and
	// PyTorch Lightning callback tests skip and CI never drives them.
	raw, err := os.ReadFile(ciWorkflow)
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				Run string            `yaml:"run"`
				Env map[string]string `yaml:"env"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	for _, s := range wf.Jobs["checks"].Steps {
		if strings.TrimSpace(s.Run) != pythonSDKStep {
			continue
		}
		extras := strings.Split(s.Env["PYTHON_SDK_EXTRAS"], ",")
		for _, want := range pythonSDKExtras {
			if !slices.Contains(extras, want) {
				t.Errorf("ci.yml's %s step sets PYTHON_SDK_EXTRAS=%q, without %q: its tests would skip in CI", pythonSDKStep, s.Env["PYTHON_SDK_EXTRAS"], want)
			}
		}
	}

	script := readText(t, premergeScript)
	if m := premergePythonSDK.FindStringSubmatch(script); m == nil {
		t.Errorf("%s has no python-sdk step matching %s: `task ci` would not run the Python SDK's tests with their extras", premergeScript, premergePythonSDK)
	} else {
		extras := strings.Split(m[1], ",")
		for _, want := range pythonSDKExtras {
			if !slices.Contains(extras, want) {
				t.Errorf("%s's python-sdk step sets PYTHON_SDK_EXTRAS=%s, without %q: its tests would skip in `task ci`, the gate a pull request merges on", premergeScript, m[1], want)
			}
		}
	}
	if !strings.Contains(script, "step python-sdk python_sdk &") {
		t.Errorf("%s does not start the python-sdk step: `task ci` would not run the Python SDK's tests", premergeScript)
	}
	m := regexp.MustCompile(`(?m)^order=\(([^)]*)\)`).FindStringSubmatch(script)
	if m == nil {
		t.Fatalf("%s declares no order=( ... ) array", premergeScript)
	}
	if !slices.Contains(strings.Fields(m[1]), "python-sdk") {
		t.Errorf("%s's order=( ... ) does not list python-sdk: the step's verdict would be missing from the summary table", premergeScript)
	}
}

// TestPythonSDKTestScript runs scripts/ci-python-sdk-test.sh in a throwaway
// repository with a fake python3 (whose `-m venv` makes a fake venv python that
// records each pip and pytest run): a diff touching neither sdk/python nor
// pkg/observe/genai is N/A (exit 4) and runs nothing; one touching either runs
// pip and then pytest in sdk/python; no base always runs; a pytest or pip
// failure fails the script with pytest skipped after a failed install; and no
// python3 is a SKIP (exit 3), never a pass.
func TestPythonSDKTestScript(t *testing.T) {
	if testing.Short() {
		t.Skip("runs scripts/ci-python-sdk-test.sh with real git over a throwaway repository; runs in task test")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal("bash not on PATH")
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal("git not on PATH")
	}
	dir := t.TempDir()
	write := func(rel, body string, mode os.FileMode) {
		t.Helper()
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	gitEnv := []string{"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t"}
	sh := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), gitEnv...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(rel, body string) string {
		t.Helper()
		write(rel, body, 0o644)
		sh("git", "add", "-A")
		sh("git", "commit", "-qm", rel)
		return sh("git", "rev-parse", "HEAD")
	}

	write("scripts/ci-python-sdk-test.sh", readText(t, pythonSDKScript), 0o755)
	write("sdk/python/pyproject.toml", "[project]\nname = \"x\"\n", 0o644)
	write("pkg/observe/genai/testdata/sdk_vectors.json", "{}\n", 0o644)
	write("README.md", "docs\n", 0o644)
	sh("git", "init", "-q", "-b", "main")
	sh("git", "add", "-A")
	sh("git", "commit", "-qm", "base")
	base := sh("git", "rev-parse", "HEAD")
	docs := commit("README.md", "more docs\n")
	sdk := commit("sdk/python/src/x.py", "x = 1\n")
	vectors := commit("pkg/observe/genai/testdata/sdk_vectors.json", "{\"v\": 1}\n")

	// The fakes. python3 -m venv DIR makes DIR/bin/python, which records its
	// pip and pytest runs (pytest's with the directory it runs in).
	bin := t.TempDir()
	calls := filepath.Join(t.TempDir(), "calls")
	venvPython := "#!/bin/sh\n" +
		"case \"$1 $2\" in\n" +
		"  '-m pip') echo \"pip $(echo \"$*\" | grep -o 'sdk/python\\[[^]]*\\]') $(echo \"$*\" | grep -c whl/cpu)\" >>\"$CALLS\"; [ \"$FAKE_FAIL\" = pip ] && exit 1; exit 0 ;;\n" +
		"  '-m pytest') echo \"pytest $(basename \"$PWD\")\" >>\"$CALLS\"; [ \"$FAKE_FAIL\" = pytest ] && exit 5; exit 0 ;;\n" +
		"esac\n" +
		"echo \"unexpected: $*\" >&2; exit 9\n"
	if err := os.WriteFile(filepath.Join(bin, "venv-python"), []byte(venvPython), 0o755); err != nil {
		t.Fatal(err)
	}
	python3 := "#!/bin/sh\n" +
		"[ \"$1 $2\" = '-m venv' ] || { echo \"unexpected: $*\" >&2; exit 9; }\n" +
		"echo venv >>\"$CALLS\"\n" +
		"mkdir -p \"$3/bin\" && cp \"" + filepath.Join(bin, "venv-python") + "\" \"$3/bin/python\" && chmod +x \"$3/bin/python\"\n"
	if err := os.WriteFile(filepath.Join(bin, "python3"), []byte(python3), 0o755); err != nil {
		t.Fatal(err)
	}

	run := func(path, fail string, env []string, args ...string) (string, int, string) {
		t.Helper()
		_ = os.Remove(calls)
		cmd := exec.Command(bash, append([]string{"scripts/ci-python-sdk-test.sh"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), gitEnv...)
		cmd.Env = append(cmd.Env, "PATH="+path, "CALLS="+calls, "FAKE_FAIL="+fail,
			"PYTHON_SDK_VENV="+filepath.Join(t.TempDir(), "venv"))
		cmd.Env = append(cmd.Env, env...)
		out, err := cmd.CombinedOutput()
		code := 0
		if err != nil {
			ee, ok := err.(*exec.ExitError)
			if !ok {
				t.Fatalf("run %v: %v", args, err)
			}
			code = ee.ExitCode()
		}
		got, _ := os.ReadFile(calls)
		return string(out), code, string(got)
	}
	withFakes := bin + string(os.PathListSeparator) + os.Getenv("PATH")
	const ran = "venv\npip sdk/python[test] 0\npytest python\n"

	for _, tc := range []struct {
		name, head, fail string
		args, env        []string
		code             int
		calls            string
	}{
		{name: "a diff touching neither path is N/A", head: docs, args: []string{base}, code: 4},
		{name: "a diff touching sdk/python runs", head: sdk, args: []string{docs}, calls: ran},
		{name: "a diff touching pkg/observe/genai runs", head: vectors, args: []string{sdk}, calls: ran},
		{name: "no base always runs", head: docs, calls: ran},
		{name: "a failing pytest fails with its exit", head: sdk, args: []string{base}, fail: "pytest", code: 5, calls: ran},
		{name: "a failing install fails before pytest", head: sdk, args: []string{base}, fail: "pip", code: 1, calls: "venv\npip sdk/python[test] 0\n"},
		{name: "extras install from the CPU torch index", head: docs, env: []string{"PYTHON_SDK_EXTRAS=test,lightning"},
			calls: "venv\npip sdk/python[test,lightning] 1\npytest python\n"},
	} {
		sh("git", "checkout", "-q", "--detach", tc.head)
		out, code, got := run(withFakes, tc.fail, tc.env, tc.args...)
		if code != tc.code || got != tc.calls {
			t.Errorf("%s: exit %d with calls %q, want exit %d with calls %q:\n%s", tc.name, code, got, tc.code, tc.calls, out)
		}
		if tc.code == 4 && !strings.Contains(out, "N/A") {
			t.Errorf("%s: says no N/A:\n%s", tc.name, out)
		}
	}

	// No python3 on PATH (it holds git alone): a SKIP, which the gate reports
	// and never counts as a pass.
	gitOnly := t.TempDir()
	if err := os.Symlink(git, filepath.Join(gitOnly, "git")); err != nil {
		t.Fatal(err)
	}
	sh("git", "checkout", "-q", "--detach", sdk)
	out, code, got := run(gitOnly, "", nil, base)
	if code != 3 || got != "" || !strings.Contains(out, "SKIP: python3 is not on PATH") {
		t.Errorf("no python3: exit %d with calls %q, want a SKIP (exit 3) that ran nothing:\n%s", code, got, out)
	}
}
