package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/generator"
)

// A "static" frontend (any site generator forge has no type for) runs its
// declared dev server, sets no framework variable in its build, and plans
// the build it really runs.

func TestBuildFrontendCmd_StaticDevCmd(t *testing.T) {
	fe := FrontendEntity{Name: "docs", Type: "static", Path: "docs", Port: 4100, EnvFile: "/does/not/exist",
		DevCmd: []string{"hugo", "server", "--port", "4100"}}
	cmd := buildFrontendCmd(context.Background(), fe, "dev", nil, []string{"--buildDrafts"}, "")
	if want := []string{"hugo", "server", "--port", "4100", "--buildDrafts"}; !slices.Equal(cmd.Args, want) {
		t.Errorf("dev argv = %v, want %v", cmd.Args, want)
	}
	if cmd.Dir != "docs" {
		t.Errorf("dev dir = %q, want docs", cmd.Dir)
	}
}

func TestFrontendBuildEnv_StaticSetsNoFrameworkVariables(t *testing.T) {
	env := frontendBuildEnv(FrontendEntity{Name: "docs", Type: "static", EnvVars: []KCLEnvVar{{Name: "SITE_TITLE", Value: "Docs"}}})
	for k := range env {
		if strings.HasPrefix(k, "NEXT_PUBLIC_") || strings.HasPrefix(k, "VITE_") || k == "MOCK_API" {
			t.Errorf("a static site's build env carries %s: forge names no framework variable for it", k)
		}
	}
	if env["SITE_TITLE"] != "Docs" {
		t.Errorf("env_vars are passed as named: %v", env)
	}
	if v := frontendVersionEnvVar("static"); v != "" {
		t.Errorf("version variable = %q, want none", v)
	}
	if got := frontendToStaticSite(FrontendEntity{Name: "docs", Type: "static", BuildCmd: []string{"hugo"}}); !got.Static || !slices.Equal(got.BuildCmd, []string{"hugo"}) {
		t.Errorf("static site projection = %+v, want Static with the build_cmd", got)
	}
}

func TestFrontendStageBuild(t *testing.T) {
	bare := t.TempDir()
	withManifest := t.TempDir()
	if err := os.WriteFile(filepath.Join(withManifest, "package.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		f        FrontendEntity
		dir      string
		want     string
		npmBuild bool
	}{
		{FrontendEntity{Type: "vite"}, withManifest, "npm run build", true},
		{FrontendEntity{Type: "static", BuildCmd: []string{"hugo", "--minify"}}, bare, "hugo --minify", false},
		{FrontendEntity{Type: "static"}, bare, "no build (the directory is the site)", false},
		{FrontendEntity{Type: "static"}, withManifest, "npm run build", true},
	}
	for _, c := range cases {
		got, npmBuild := frontendStageBuild(c.f, c.dir)
		if got != c.want || npmBuild != c.npmBuild {
			t.Errorf("%+v in %s = %q/%v, want %q/%v", c.f, c.dir, got, npmBuild, c.want, c.npmBuild)
		}
	}
}

// `--kind site` adopts any static site generator the detector reads, as a
// "static" frontend with the build and dev server it really uses — and a
// SvelteKit app (which depends on vite) is not mistaken for a Vite SPA.
func TestSiteFrontendAt_StaticGenerators(t *testing.T) {
	const stacks = "../deploytarget/testdata/static-stacks"
	cases := map[string]struct {
		publicDir string
		build     []string
		devFirst  string
	}{
		"hugo":             {"public", []string{"hugo", "--minify"}, "hugo"},
		"html":             {".", nil, "python3"},
		"astro":            {"dist", nil, "npx"},
		"sveltekit":        {"build", nil, "npx"},
		"nuxt":             {".output/public", nil, "npx"},
		"eleventy":         {"_site", nil, "npx"},
		"remix-spa":        {"build/client", nil, "npx"},
		"react-router-spa": {"build/client", nil, "npx"},
	}
	for name, want := range cases {
		fe, ok := siteFrontendAt(filepath.Join(stacks, name))
		if !ok {
			t.Errorf("%s: not adopted as a site", name)
			continue
		}
		if fe.Type != "static" || fe.PublicDir != want.publicDir || !slices.Equal(fe.BuildCmd, want.build) {
			t.Errorf("%s: %+v, want static, public_dir %s, build_cmd %v", name, fe, want.publicDir, want.build)
		}
		if len(fe.DevCmd) == 0 || fe.DevCmd[0] != want.devFirst || !slices.Contains(fe.DevCmd, generator.DevPortToken) {
			t.Errorf("%s: dev_cmd %v, want %s ... with the resolved port", name, fe.DevCmd, want.devFirst)
		}
	}
	if apps := detectExistingFrontendAppsIn(filepath.Join(stacks, "sveltekit"), []string{"."}); len(apps) != 0 {
		t.Errorf("a SvelteKit app reads as %+v: it is not a Vite SPA", apps)
	}
}
