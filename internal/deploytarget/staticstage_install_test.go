package deploytarget

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/frontenddeps"
)

// A scaffolded frontend pins pnpm in package.json and declares no dev runner.
// The static build must install it with pnpm: `npm install` over the pnpm
// node_modules tree `forge project new` wrote crashes npm's arborist, which
// failed every first `forge env deploy prod` of a scaffolded project.
func TestFrontendInstallCmdFollowsTheOwningPackageManager(t *testing.T) {
	cases := []struct {
		name     string
		files    map[string]string
		declared string
		want     string
	}{
		{
			name:  "packageManager pin, no runner declared",
			files: map[string]string{"package.json": `{"packageManager": "pnpm@12.15.0"}`, "pnpm-lock.yaml": "lockfileVersion: '9.0'\n"},
			want:  "pnpm",
		},
		{
			name:     "pnpm lockfile beats an npm declaration",
			files:    map[string]string{"package.json": `{}`, "pnpm-lock.yaml": "lockfileVersion: '9.0'\n"},
			declared: "npm",
			want:     "pnpm",
		},
		{
			name:  "plain npm project",
			files: map[string]string{"package.json": `{}`, "package-lock.json": "{}"},
			want:  "npm",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, body := range tc.files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			argv := frontendInstallCmd(dir, tc.declared)
			if !containsArg(argv, tc.want) || !containsArg(argv, "install") {
				t.Fatalf("frontendInstallCmd = %q, want a %s install", argv, tc.want)
			}
			if tc.want == "pnpm" && argv[0] == "npm" && !containsArg(argv, "exec") {
				t.Fatalf("frontendInstallCmd = %q runs npm itself for a pnpm frontend", argv)
			}
		})
	}
}

func containsArg(argv []string, want string) bool {
	for _, a := range argv {
		if a == want || filepath.Base(a) == want || len(a) > len(want) && a[:len(want)+1] == want+"@" {
			return true
		}
	}
	return false
}

// A deploy reads the lockfile and leaves the checkout as it was: npm gets
// --no-save where a lockfile governs its install, and nowhere else, so a
// project without one still gets its first.
func TestDeployInstallLeavesNpmsLockfileAlone(t *testing.T) {
	const manifest = `{"name":"site"}`
	cases := []struct {
		name  string
		files map[string]string
		want  bool
	}{
		{"its own lockfile", map[string]string{"web/package.json": manifest, "web/package-lock.json": "{}"}, true},
		{"a shrinkwrap", map[string]string{"web/package.json": manifest, "web/npm-shrinkwrap.json": "{}"}, true},
		{"the workspace root's lockfile", map[string]string{"package.json": `{"workspaces":["web"]}`, "package-lock.json": "{}", "web/package.json": manifest}, true},
		{"a member's lockfile npm does not read", map[string]string{"package.json": `{"workspaces":["web"]}`, "web/package.json": manifest, "web/package-lock.json": "{}"}, false},
		{"no lockfile", map[string]string{"web/package.json": manifest}, false},
		{"pnpm has no such flag", map[string]string{"web/package.json": manifest, "web/pnpm-lock.yaml": "lockfileVersion: '9.0'\n"}, false},
		{"yarn has no such flag", map[string]string{"web/package.json": manifest, "web/yarn.lock": ""}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for name, body := range tc.files {
				writeFile(t, filepath.Join(root, filepath.FromSlash(name)), body)
			}
			if argv := frontendInstallCmd(filepath.Join(root, "web"), ""); slices.Contains(argv, "--no-save") != tc.want {
				t.Fatalf("install = %q, want --no-save %v", argv, tc.want)
			}
		})
	}
}

// The real npm: a lockfile another npm version wrote matches package.json and
// is still rewritten by a plain install, but not by the deploy's.
func TestDeployInstallKeepsALockfileAnotherNpmWrote(t *testing.T) {
	if _, err := exec.LookPath("npm"); err != nil {
		t.Skip("npm is not installed")
	}
	const lock = `{"name":"site","lockfileVersion":2,"requires":true,"packages":{"":{"name":"site"}}}`
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "package.json"), `{"name":"site","version":"1.0.0"}`)
	installed := func(argv []string) string {
		t.Helper()
		writeFile(t, filepath.Join(dir, "package-lock.json"), lock)
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "npm_config_offline=true", "npm_config_audit=false", "npm_config_update_notifier=false")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%q: %v\n%s", argv, err, out)
		}
		got, err := os.ReadFile(filepath.Join(dir, "package-lock.json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(got)
	}
	if got := installed([]string{"npm", "install"}); got == lock {
		t.Skip("this npm leaves the lockfile alone by itself")
	}
	if got := installed(frontendInstallCmd(dir, "")); got != lock {
		t.Errorf("the deploy's install rewrote the lockfile:\n%s", got)
	}
}

func TestDeployWarnsForTheEffectiveLockfile(t *testing.T) {
	const manifest = `{"name":"site","dependencies":{"dep":"^2.0.0"}}`
	const stale = `{"lockfileVersion":3,"packages":{"":{"dependencies":{"dep":"^1.0.0"}}}}`
	const matching = `{"lockfileVersion":3,"packages":{"":{"dependencies":{"dep":"^2.0.0"}}}}`
	const workspaceLock = "lockfileVersion: '9.0'\nimporters:\n  web:\n    dependencies:\n      dep:\n        specifier: ^1.0.0\n        version: 1.0.0\n"
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"shrinkwrap only", map[string]string{"web/npm-shrinkwrap.json": stale}, "npm-shrinkwrap.json"},
		{"shrinkwrap overrides matching package lock", map[string]string{"web/npm-shrinkwrap.json": stale, "web/package-lock.json": matching}, "npm-shrinkwrap.json"},
		{"matching shrinkwrap overrides stale package lock", map[string]string{"web/npm-shrinkwrap.json": matching, "web/package-lock.json": stale}, ""},
		{"pnpm workspace member", map[string]string{"pnpm-workspace.yaml": "packages: [web]\n", "pnpm-lock.yaml": workspaceLock}, "pnpm-lock.yaml"},
		{"pnpm nearest local workspace wins", map[string]string{"pnpm-workspace.yaml": "packages: [web]\n", "pnpm-lock.yaml": workspaceLock, "web/pnpm-workspace.yaml": "packages: []\n"}, ""},
		{"pnpm excluded member", map[string]string{"pnpm-workspace.yaml": "packages: ['*', '!web']\n", "pnpm-lock.yaml": workspaceLock}, ""},
		{"forge bridge excluded", map[string]string{"pnpm-workspace.yaml": frontenddeps.PnpmBridgeMarker + "\npackages: [web]\n", "pnpm-lock.yaml": workspaceLock}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			web := filepath.Join(root, "web")
			writeFile(t, filepath.Join(web, "package.json"), manifest)
			for name, body := range tc.files {
				writeFile(t, filepath.Join(root, filepath.FromSlash(name)), body)
			}
			runner := "npm"
			if _, ok := tc.files["pnpm-workspace.yaml"]; ok {
				runner = "pnpm"
			}
			plan, err := buildStagePlan(StageInput{Name: "web", Path: web, PublicDir: "dist", ProjectDir: root, StagingRoot: filepath.Join(root, "out"), DevRunner: runner})
			if err != nil {
				t.Fatal(err)
			}
			only, err := (FirebaseProvider{ProjectDir: root}).buildOnlyPlanFor(BuildOnlyFrontend{Name: "web", Path: "web", DevRunner: runner})
			if err != nil {
				t.Fatal(err)
			}
			if only.LockWarning != plan.LockWarning {
				t.Fatalf("build-only warning = %q, want %q", only.LockWarning, plan.LockWarning)
			}
			if tc.want == "" {
				if plan.LockWarning != "" {
					t.Fatalf("unexpected warning: %s", plan.LockWarning)
				}
				return
			}
			for _, want := range []string{"package.json and " + tc.want + " disagree", `dep: package.json declares "^2.0.0", the lockfile records "^1.0.0"`} {
				if !strings.Contains(plan.LockWarning, want) {
					t.Errorf("warning = %q, want %q", plan.LockWarning, want)
				}
			}
		})
	}
}

// A deploy past a lockfile that doesn't match goes on as before and says what
// it installs instead, in the dry run too.
func TestDeployWarnsOfALockfileThatDoesNotMatch(t *testing.T) {
	root := t.TempDir()
	web := filepath.Join(root, "web")
	lock := func(spec string) string {
		return `{"lockfileVersion":3,"packages":{"":{"name":"site","dependencies":{"dep":"` + spec + `"}}}}`
	}
	writeFile(t, filepath.Join(web, "package.json"), `{"name":"site","dependencies":{"dep":"^2.0.0"}}`)
	stage := func(body string, in StageInput) StagePlan {
		t.Helper()
		writeFile(t, filepath.Join(web, "package-lock.json"), body)
		in.Name, in.Path, in.PublicDir, in.ProjectDir, in.StagingRoot = "web", web, "dist", root, filepath.Join(root, "out")
		plan, err := buildStagePlan(in)
		if err != nil {
			t.Fatal(err)
		}
		return plan
	}
	if plan := stage(lock("^2.0.0"), StageInput{}); plan.LockWarning != "" {
		t.Errorf("a matching lockfile warns: %s", plan.LockWarning)
	}
	if plan := stage("not json", StageInput{}); plan.LockWarning != "" {
		t.Errorf("a lockfile that can't be read here is the install's to refuse, got: %s", plan.LockWarning)
	}

	plan := stage(lock("^1.0.0"), StageInput{})
	if !slices.Contains(plan.InstallCmd, "install") {
		t.Errorf("install = %q, want an install that goes on", plan.InstallCmd)
	}
	var out strings.Builder
	printStagePlanBuild(&out, plan)
	for _, want := range []string{"package.json and package-lock.json disagree", `dep: package.json declares "^2.0.0", the lockfile records "^1.0.0"`, "--package-lock-only"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the dry run does not say %q:\n%s", want, out.String())
		}
	}
	only, err := FirebaseProvider{ProjectDir: root}.buildOnlyPlanFor(BuildOnlyFrontend{Name: "web", Path: "web"})
	if err != nil {
		t.Fatal(err)
	}
	if only.LockWarning != plan.LockWarning {
		t.Errorf("a build-only frontend says %q, want %q", only.LockWarning, plan.LockWarning)
	}
}
