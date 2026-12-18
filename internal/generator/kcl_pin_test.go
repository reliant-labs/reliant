package generator

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"

	"github.com/reliant-labs/forge/internal/templates"
	"github.com/reliant-labs/forge/pkg/toolpins"
)

// TestKCLVersionIsPinnedEverywhere holds forge to its two KCL pins in every
// place that names one.
//
// templates.KCLRuntimeVersion is the KCL every render runs: the kcl-lang.io
// modules in go.mod (whose release assets toolfetch.LibKCL pins, held by
// internal/toolfetch and internal/libkcl) and pkg/toolpins.KCLRuntimeVersion.
//
// templates.KCLCLIVersion is the KCL CLI, which renders nothing (see
// internal/ciguard's TestNothingRendersWithTheKCLCLI) and only resolves a
// kcl.mod's remote dependencies: pkg/toolpins.KCLVersion, every workflow step
// that runs KCL's install-cli.sh or installs kcl through
// .github/actions/install-release-tool (whose pin TestReleaseToolPinsMatchForge
// holds), and scripts/bootstrap.sh. KCL can ship a runtime patch with no CLI
// release to match (v0.13.4 did), so the CLI may trail the runtime by
// patches, never by a minor: kcl.mod's format moves with the minor.
//
// The drift it prevents had already happened: go.mod embedded the v0.13.0
// runtime while CI installed a v0.11.2 CLI, so the tests that shelled out to
// `kcl` judged a different KCL than the one forge renders with.
//
// It also refuses an install with no pin. Left unset, install-cli.sh resolves
// "latest" through an unauthenticated api.github.com call, rate-limited to 60
// an hour per runner IP. Exhausted, the script gets an empty tag and fails the
// job for a reason unrelated to the commit, and a new KCL release changes
// the build with no commit at all.
func TestKCLVersionIsPinnedEverywhere(t *testing.T) {
	runtime, cli := templates.KCLRuntimeVersion, templates.KCLCLIVersion
	release := regexp.MustCompile(`^v(\d+\.\d+)\.\d+$`)
	rm, cm := release.FindStringSubmatch(runtime), release.FindStringSubmatch(cli)
	if rm == nil || cm == nil {
		t.Fatalf("templates.KCLRuntimeVersion = %q, KCLCLIVersion = %q: want explicit vX.Y.Z releases", runtime, cli)
	}
	if rm[1] != cm[1] || semver.Compare(cli, runtime) > 0 {
		t.Errorf("KCL CLI %s and runtime %s: the CLI must be the runtime's minor, at or behind its patch", cli, runtime)
	}
	if toolpins.KCLRuntimeVersion != runtime {
		t.Errorf("pkg/toolpins.KCLRuntimeVersion = %s, want templates.KCLRuntimeVersion %s", toolpins.KCLRuntimeVersion, runtime)
	}
	if toolpins.KCLVersion != cli || toolpins.KCL().Version != cli {
		t.Errorf("pkg/toolpins.KCLVersion = %s, want templates.KCLCLIVersion %s", toolpins.KCLVersion, cli)
	}
	root := forgeRepoRoot(t)

	gomod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	mf, err := modfile.ParseLax("go.mod", gomod, nil)
	if err != nil {
		t.Fatalf("parse go.mod: %v", err)
	}
	modules := map[string]string{"kcl-lang.io/kcl-go": "", "kcl-lang.io/lib": ""}
	for _, r := range mf.Require {
		if _, ok := modules[r.Mod.Path]; ok {
			modules[r.Mod.Path] = r.Mod.Version
		}
	}
	for path, got := range modules {
		if got != runtime {
			t.Errorf("go.mod: %s %q, want templates.KCLRuntimeVersion %s", path, got, runtime)
		}
	}

	// Workflows install no kcl today (nothing in CI renders with it); one
	// that does must pin the CLI.
	workflows, err := filepath.Glob(filepath.Join(root, ".github", "workflows", "*.yml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range workflows {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(root, path)
		checkWorkflowKCLPin(t, "forge repo: "+rel, raw, cli)
	}

	raw, err := os.ReadFile(filepath.Join(root, "scripts", "bootstrap.sh"))
	if err != nil {
		t.Fatal(err)
	}
	bootstrap := string(raw)
	m := regexp.MustCompile(`(?m)^KCL_VERSION=(\S+)$`).FindStringSubmatch(bootstrap)
	if m == nil {
		t.Errorf("scripts/bootstrap.sh: no top-level KCL_VERSION=<release> pin")
	} else if m[1] != cli {
		t.Errorf("scripts/bootstrap.sh: KCL_VERSION=%s, want templates.KCLCLIVersion %s", m[1], cli)
	}
	if n := checkScriptKCLInstalls(t, "forge repo: scripts/bootstrap.sh", bootstrap); n == 0 {
		t.Error("scripts/bootstrap.sh: no KCL install found — the pin guard inspected nothing")
	}
}

// checkWorkflowKCLPin checks every step of a workflow that runs install-cli.sh
// and returns how many it found. The pin is the step's `env: KCL_VERSION`,
// which is how the installer takes a version.
func checkWorkflowKCLPin(t *testing.T, site string, body []byte, want string) int {
	t.Helper()
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				Name string            `yaml:"name"`
				Run  string            `yaml:"run"`
				Uses string            `yaml:"uses"`
				With map[string]string `yaml:"with"`
				Env  map[string]string `yaml:"env"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(body, &wf); err != nil {
		t.Fatalf("%s: parse: %v", site, err)
	}
	installs := 0
	for job, j := range wf.Jobs {
		for _, s := range j.Steps {
			// Pinned by the action itself (TestReleaseToolPinsMatchForge).
			if s.Uses == releaseToolAction && s.With["tool"] == "kcl" {
				installs++
				continue
			}
			if !strings.Contains(s.Run, kclInstaller) {
				continue
			}
			installs++
			if got := s.Env["KCL_VERSION"]; got != want {
				t.Errorf("%s (job %s, step %q): env KCL_VERSION %q, want %s", site, job, s.Name, got, want)
			}
		}
	}
	return installs
}

// checkScriptKCLInstalls checks that every install-cli.sh pipe in a shell
// script passes KCL_VERSION to the installer, and returns how many it found.
func checkScriptKCLInstalls(t *testing.T, site, body string) int {
	t.Helper()
	installs := 0
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") || !strings.Contains(line, kclInstaller) {
			continue
		}
		installs++
		if !strings.Contains(line, `| KCL_VERSION="${KCL_VERSION}" bash`) {
			t.Errorf("%s: %q runs the installer without KCL_VERSION — it installs latest", site, strings.TrimSpace(line))
		}
	}
	return installs
}

const kclInstaller = "kcl-lang.io/script/install-cli.sh"

// releaseToolAction is the composite action forge's own CI installs Task, buf
// and KCL with: cached per version, fetched from GitHub releases with retries
// and an API fallback on a miss.
const releaseToolAction = "./.github/actions/install-release-tool"

// TestReleaseToolPinsMatchForge holds install-release-tool's buf and KCL pins
// to the releases forge itself pins (templates.BufVersion,
// templates.KCLCLIVersion), so CI runs the buf forge generates with and the
// kcl CLI forge resolves kcl.mod dependencies with.
func TestReleaseToolPinsMatchForge(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(forgeRepoRoot(t), ".github", "actions", "install-release-tool", "action.yml"))
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	for tool, want := range map[string]string{"buf": "v" + templates.BufVersion, "kcl": templates.KCLCLIVersion, "golangci-lint": templates.GolangciLintVersion} {
		m := regexp.MustCompile(`(?m)^\s*` + tool + `\)\s+set -- \S+ (\S+) `).FindStringSubmatch(body)
		if m == nil {
			t.Errorf("install-release-tool: no %s pin", tool)
			continue
		}
		if m[1] != want {
			t.Errorf("install-release-tool: %s pinned at %s, want %s", tool, m[1], want)
		}
	}
}
