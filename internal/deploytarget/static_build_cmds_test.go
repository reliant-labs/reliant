package deploytarget

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The install and build a frontend's stage runs: the default `npm run build`
// for every frontend that declares none, the declared build_cmd otherwise
// (installing only where a package.json is), and nothing at all for a static
// folder that is already the site.
func TestFrontendBuildCmds(t *testing.T) {
	withManifest := t.TempDir()
	if err := os.WriteFile(filepath.Join(withManifest, "package.json"), []byte(`{"scripts":{"build":"astro build"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	bare := t.TempDir()
	npmBuild := []string{"npm", "run", "build"}
	cases := []struct {
		name        string
		dir         string
		declared    []string
		static      bool
		wantInstall bool
		wantBuild   []string
	}{
		{"a vite or next frontend: the default", withManifest, nil, false, true, npmBuild},
		{"a non-static frontend never skips its build", bare, nil, false, true, npmBuild},
		{"a static site with a package.json: the default", withManifest, nil, true, true, npmBuild},
		{"a folder of HTML: nothing", bare, nil, true, false, nil},
		{"hugo: the declared build, no install", bare, []string{"hugo", "--minify"}, true, false, []string{"hugo", "--minify"}},
		{"a declared build with a package.json installs", withManifest, []string{"npx", "@11ty/eleventy"}, true, true, []string{"npx", "@11ty/eleventy"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			install, build := frontendBuildCmds(c.dir, "npm", c.declared, c.static)
			if (len(install) > 0) != c.wantInstall {
				t.Errorf("install = %v, want install %v", install, c.wantInstall)
			}
			if !slices.Equal(build, c.wantBuild) {
				t.Errorf("build = %v, want %v", build, c.wantBuild)
			}
		})
	}
}

// A frontend that publishes its own directory (public_dir ".") never
// publishes the repository's files: forge's declarations, secrets, dotfiles,
// dependencies. A site's .well-known is published.
func TestAssemble_OwnDirectoryLeavesRepoFilesOut(t *testing.T) {
	site := t.TempDir()
	files := map[string]bool{ // path -> published
		"index.html":               true,
		"about/index.html":         true,
		".well-known/security.txt": true,
		"forge.yaml":               false,
		"secrets/dev.yaml":         false,
		"deploy/kcl/prod/main.k":   false,
		".env":                     false,
		".git/config":              false,
		".forge/state.json":        false,
		"node_modules/x/index.js":  false,
		"about/.DS_Store":          false,
		"docs/deploy/notes.html":   true, // only the top-level deploy/ is forge's
	}
	for rel := range files {
		p := filepath.Join(site, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(rel), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := buildStagePlan(StageInput{Name: "web", Path: site, Static: true, PublicDir: ".", ProjectDir: site, StagingRoot: filepath.Join(t.TempDir(), "out")})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.InstallCmd) != 0 || len(plan.BuildCmd) != 0 {
		t.Fatalf("a folder of HTML runs install %v and build %v, want neither", plan.InstallCmd, plan.BuildCmd)
	}
	if err := assembleStaging(plan); err != nil {
		t.Fatal(err)
	}
	for rel, published := range files {
		_, err := os.Stat(filepath.Join(plan.StagingDir, filepath.FromSlash(rel)))
		if (err == nil) != published {
			t.Errorf("%s published = %v, want %v", rel, err == nil, published)
		}
	}
}
