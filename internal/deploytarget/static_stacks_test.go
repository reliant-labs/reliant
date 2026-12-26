package deploytarget

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/stackdetect"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// The proof behind every static-site stack stackdetect reports as hosted
// zero-config (stackdetect.HostedStaticStacks): its fixture under
// testdata/static-stacks/<stack>/ is detected, declared the way `forge
// project new --kind site` declares it (type "static", the detected
// build_cmd and public_dir), and run through the same static stage every
// hosted, bucket and Firebase deploy runs — install, build, assemble. The
// assembled tree must hold an index.html, and nothing of the repository's
// own (forge's declarations, secrets, dotfiles) may reach it.

const staticStacksDir = "testdata/static-stacks"

// staticStackOf is the hostedStatic id a detected unit's stack proves.
func staticStackOf(u stackdetect.Unit) string {
	switch {
	case strings.Contains(u.What, "SPA mode") && u.Stack.ID == "remix":
		return "remix-spa"
	case strings.Contains(u.What, "SPA mode") && u.Stack.ID == "react-router":
		return "react-router-spa"
	}
	return u.Stack.ID
}

// TestHostedStaticStacksHaveFixtures keeps the hosted claim honest in the
// fast tier: a stack listed as proven has the fixture the slow lane builds.
func TestHostedStaticStacksHaveFixtures(t *testing.T) {
	for _, stack := range stackdetect.HostedStaticStacks() {
		if fi, err := os.Stat(filepath.Join(staticStacksDir, stack)); err != nil || !fi.IsDir() {
			t.Errorf("stackdetect claims %q is hosted, but %s/%s does not exist: add the fixture the slow lane builds, or take the claim back", stack, staticStacksDir, stack)
		}
	}
}

// Every fixture reads as the static stack it is named for, with a build the
// stage can run: the fast half of the proof, so a detector change that
// would make the slow lane build the wrong thing fails here first.
func TestStaticStackFixturesDetect(t *testing.T) {
	entries, err := os.ReadDir(staticStacksDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		units, skipped := stackdetect.Detect(filepath.Join(staticStacksDir, e.Name()))
		if len(units) != 1 {
			t.Errorf("%s: %d units (skipped %v), want one", e.Name(), len(units), skipped)
			continue
		}
		u := units[0]
		if got := staticStackOf(u); got != e.Name() {
			t.Errorf("%s reads as %q (%s), want %q", e.Name(), got, u.What, e.Name())
		}
		if u.Build.Kind != stackdetect.BuildFrontend || u.Build.FrontendType != stackdetect.StaticFrontendType || u.Build.Output == "" {
			t.Errorf("%s: build %+v, want a static frontend build with an output dir", e.Name(), u.Build)
		}
	}
}

// TestStaticStacksBuildAndPublish builds every fixture through the static
// stage. A stack that passes may be added to stackdetect's hostedStatic; one
// listed there must pass.
func TestStaticStacksBuildAndPublish(t *testing.T) {
	testkit.Slow(t, "npm install and a production build of every static-site fixture (Astro, SvelteKit, Nuxt, Eleventy, Remix and React Router SPA, Hugo)",
		testkit.Inputs("internal/deploytarget/testdata/static-stacks/**", "internal/stackdetect/**", "internal/deploytarget/staticstage.go"))
	if _, err := exec.LookPath("npm"); err != nil {
		t.Skip("npm is not installed")
	}
	entries, err := os.ReadDir(staticStacksDir)
	if err != nil {
		t.Fatal(err)
	}
	proven := stackdetect.HostedStaticStacks()
	for _, e := range entries {
		stack := e.Name()
		t.Run(stack, func(t *testing.T) {
			t.Parallel()
			if stack == "hugo" {
				if _, hugoErr := exec.LookPath("hugo"); hugoErr != nil {
					if slices.Contains(proven, stack) {
						t.Logf("hugo is not installed: the proof of a hosted claim cannot run here")
					}
					t.Skipf("hugo is not installed: %v", hugoErr)
				}
			}
			src, err := filepath.Abs(filepath.Join(staticStacksDir, stack))
			if err != nil {
				t.Fatal(err)
			}
			repo := t.TempDir()
			if err := copyDir(src, repo); err != nil {
				t.Fatal(err)
			}
			// What must never be published, beside the site.
			plant := map[string]string{"forge.yaml": "name: fixture\n", "secrets/dev.yaml": "token: do-not-publish\n", ".env": "SECRET=1\n", "deploy/kcl/dev/main.k": "# env\n"}
			for rel, body := range plant {
				p := filepath.Join(repo, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			units, _ := stackdetect.Detect(repo)
			if len(units) != 1 {
				t.Fatalf("units = %+v, want one", units)
			}
			u := units[0]
			// The declaration `forge project new --kind site` writes: build_cmd
			// only when it is not the default `npm run build`.
			var buildCmd []string
			if u.Build.Command != "npm run build" {
				buildCmd = stackdetect.BuildArgv(u.Build)
			}
			plan, err := buildStagePlan(StageInput{
				Name:        "web",
				Path:        repo,
				BuildCmd:    buildCmd,
				Static:      true,
				PublicDir:   u.Build.Output,
				ProjectDir:  repo,
				StagingRoot: filepath.Join(t.TempDir(), "site"),
				Sourcemaps:  SourcemapsOff,
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			start := time.Now()
			if _, err := runStagePlan(ctx, execRunner{}, plan); err != nil {
				t.Fatalf("stage %s (install %v, build %v, publish %s): %v", stack, plan.InstallCmd, plan.BuildCmd, u.Build.Output, err)
			}
			t.Logf("%s: built and assembled in %s (install %v, build %v, public_dir %s)", stack, time.Since(start).Round(time.Second), plan.InstallCmd, plan.BuildCmd, u.Build.Output)
			if _, err := os.Stat(filepath.Join(plan.StagingDir, "index.html")); err != nil {
				t.Fatalf("the published tree has no index.html: %v", err)
			}
			for rel := range plant {
				if _, err := os.Stat(filepath.Join(plan.StagingDir, filepath.FromSlash(rel))); err == nil {
					t.Errorf("%s was published", rel)
				}
			}
			if _, err := os.Stat(filepath.Join(plan.StagingDir, "node_modules")); err == nil {
				t.Errorf("node_modules was published")
			}
		})
	}
}

const workspaceStacksDir = "testdata/workspace-stacks"

// TestHostedWorkspaceFrontendsHaveFixtures: a workspace kind whose static
// members stackdetect claims as hosted has the fixture the slow lane builds.
func TestHostedWorkspaceFrontendsHaveFixtures(t *testing.T) {
	for _, kind := range stackdetect.HostedWorkspaceFrontends() {
		if fi, err := os.Stat(filepath.Join(workspaceStacksDir, kind)); err != nil || !fi.IsDir() {
			t.Errorf("stackdetect claims static members of %s workspaces are hosted, but %s/%s does not exist", kind, workspaceStacksDir, kind)
		}
	}
}

// TestWorkspaceStacksBuildAndPublish builds the static member of each
// workspace fixture from the member's own directory, the way a deploy of
// `path = "<member>"` does: the install there must resolve the workspace
// (the member imports a sibling package), and the build must publish.
func TestWorkspaceStacksBuildAndPublish(t *testing.T) {
	testkit.Slow(t, "npm install and a production build of a workspace member",
		testkit.Inputs("internal/deploytarget/testdata/workspace-stacks/**", "internal/stackdetect/**", "internal/deploytarget/staticstage.go"))
	if _, err := exec.LookPath("npm"); err != nil {
		t.Skip("npm is not installed")
	}
	entries, err := os.ReadDir(workspaceStacksDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		kind := e.Name()
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			src, err := filepath.Abs(filepath.Join(workspaceStacksDir, kind))
			if err != nil {
				t.Fatal(err)
			}
			repo := t.TempDir()
			if err := copyDir(src, repo); err != nil {
				t.Fatal(err)
			}
			units, _ := stackdetect.Detect(repo)
			var member *stackdetect.Unit
			for i := range units {
				if units[i].Build.Kind == stackdetect.BuildFrontend && units[i].Workspace != nil && units[i].Workspace.Kind == kind {
					member = &units[i]
				}
			}
			if member == nil {
				t.Fatalf("no static member of a %s workspace in %+v", kind, units)
			}
			var buildCmd []string
			if member.Build.Command != "npm run build" {
				buildCmd = stackdetect.BuildArgv(member.Build)
			}
			plan, err := buildStagePlan(StageInput{
				Name:        "site",
				Path:        member.Dir,
				BuildCmd:    buildCmd,
				Static:      member.Build.FrontendType == stackdetect.StaticFrontendType,
				PublicDir:   member.Build.Output,
				ProjectDir:  repo,
				StagingRoot: filepath.Join(t.TempDir(), "site"),
				Sourcemaps:  SourcemapsOff,
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			if _, err := runStagePlan(ctx, execRunner{}, plan); err != nil {
				t.Fatalf("stage %s member %s (install %v, build %v): %v", kind, member.Dir, plan.InstallCmd, plan.BuildCmd, err)
			}
			index, err := os.ReadFile(filepath.Join(plan.StagingDir, "index.html"))
			if err != nil {
				t.Fatalf("the published tree has no index.html: %v", err)
			}
			if !strings.Contains(string(index), "npm workspace member") {
				t.Errorf("index.html does not carry the sibling package's content: the workspace did not resolve\n%s", index)
			}
		})
	}
}
