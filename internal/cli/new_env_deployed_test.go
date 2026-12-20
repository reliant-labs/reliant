package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/generator"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// devOnlyProject scaffolds `forge project new --envs dev` (no service, so
// the env binds the migration job alone) and returns its root.
func devOnlyProject(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "shop")
	g := generator.NewProjectGenerator("shop", root, "example.com/shop")
	g.DeployedEnvs = []string{}
	if err := g.Generate(); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	return root
}

func readEnvFile(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, "deploy", "kcl", filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// captureEnvNewHints sends `forge env new`'s hints to a buffer for the test.
func captureEnvNewHints(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := envNewHintOut
	envNewHintOut = &buf
	t.Cleanup(func() { envNewHintOut = prev })
	return &buf
}

// stubSourceFrontends answers sourceEnvFrontends without rendering the
// source env (a bare scaffold has no generated config.k to render with).
func stubSourceFrontends(t *testing.T, fes []FrontendEntity) {
	t.Helper()
	prev := sourceEnvFrontends
	sourceEnvFrontends = func(context.Context, string, string, string) ([]FrontendEntity, error) { return fes, nil }
	t.Cleanup(func() { sourceEnvFrontends = prev })
}

// The invocation that existed before --shape is unchanged: deriving from a
// local env copies it, whatever the new env is named. A copy named like a
// deployed env gets a hint on stderr, and nothing fails; --shape copy says
// the copy is meant and silences it.
func TestNewEnv_LocalSourceStillCopies(t *testing.T) {
	testkit.Slow(t, "scaffolds a project")
	root := devOnlyProject(t)
	hints := captureEnvNewHints(t)
	withCwd(t, root, func() {
		if err := runNewEnvShaped(context.Background(), "prod", "dev", "", false, false, nil); err != nil {
			t.Fatalf("env new prod --from dev: %v", err)
		}
	})
	if !generator.LocalEnvLifecycle(readEnvFile(t, root, "prod/main.k")) {
		t.Error("env new --from dev no longer copies dev")
	}
	if _, err := os.Stat(filepath.Join(root, "deploy", "kcl", "base", "env.k")); err == nil {
		t.Error("the copy wrote deploy/kcl/base/env.k")
	}
	for _, want := range []string{"copied a local env; for a deployable env use --shape deployed", "--shape deployed --force"} {
		if !strings.Contains(hints.String(), want) {
			t.Errorf("hint lacks %q:\n%s", want, hints.String())
		}
	}

	hints.Reset()
	withCwd(t, root, func() {
		if err := runNewEnvShaped(context.Background(), "dev2", "dev", envShapeCopy, false, false, nil); err != nil {
			t.Fatalf("env new dev2 --shape copy: %v", err)
		}
	})
	if !generator.LocalEnvLifecycle(readEnvFile(t, root, "dev2/main.k")) {
		t.Error("--shape copy of dev did not copy it")
	}
	if hints.Len() != 0 {
		t.Errorf("--shape copy still hints:\n%s", hints.String())
	}
}

// --shape deployed renders the deployed shape from a local env: no local
// lifecycle, no k3d cluster, no host-process infra; hosted by default, with
// --bind moving a workload onto a cluster whose facts are placeholders.
func TestNewEnv_ShapeDeployedRendersTheDeployedShape(t *testing.T) {
	testkit.Slow(t, "scaffolds a project")
	root := devOnlyProject(t)
	stubSourceFrontends(t, nil)
	hints := captureEnvNewHints(t)
	withCwd(t, root, func() {
		// No --from: dev is the only env to derive from.
		if err := runNewEnvShaped(context.Background(), "staging", "", envShapeDeployed, false, false, nil); err != nil {
			t.Fatalf("env new staging --shape deployed: %v", err)
		}
		if err := runNewEnvShaped(context.Background(), "prod", "dev", envShapeDeployed, false, false, []string{"migrate=cluster"}); err != nil {
			t.Fatalf("env new prod --shape deployed: %v", err)
		}
	})
	if hints.Len() != 0 {
		t.Errorf("--shape deployed hints:\n%s", hints.String())
	}
	prod := readEnvFile(t, root, "prod/main.k")
	if generator.LocalEnvLifecycle(prod) || strings.Contains(prod, "forge.HostInfra {") || strings.Contains(prod, "_k3d") {
		t.Errorf("prod carries dev's local shape:\n%s", prod)
	}
	for _, want := range []string{"_on_cluster(wl.migrate)", `cluster = "REPLACE_ME_CLUSTER_CONTEXT"`, "control_plane = forge.ControlPlane {}", "import ..base.env as envbase"} {
		if !strings.Contains(prod, want) {
			t.Errorf("prod/main.k lacks %q", want)
		}
	}
	staging := readEnvFile(t, root, "staging/main.k")
	if !strings.Contains(staging, "_hosted(wl.migrate)") || generator.LocalEnvLifecycle(staging) {
		t.Errorf("staging is not the hosted deployed shape:\n%s", staging)
	}
	for _, rel := range []string{"base/env.k", "prod/ingress.k", "staging/ingress.k"} {
		readEnvFile(t, root, rel)
	}
}

// The shared base is the project's once it exists: a deployed env binds
// through it and never rewrites it.
func TestNewEnv_DeployedShapeKeepsTheProjectsBase(t *testing.T) {
	testkit.Slow(t, "scaffolds a project")
	root := devOnlyProject(t)
	stubSourceFrontends(t, nil)
	base := filepath.Join(root, "deploy", "kcl", "base", "env.k")
	if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(base, []byte("# mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	withCwd(t, root, func() {
		if err := runNewEnvShaped(context.Background(), "prod", "dev", envShapeDeployed, false, false, nil); err != nil {
			t.Fatalf("env new: %v", err)
		}
	})
	if got := readEnvFile(t, root, "base/env.k"); got != "# mine\n" {
		t.Errorf("base/env.k rewritten:\n%s", got)
	}
}

// The source env's frontend is what the deployed env declares; a frontend
// topology the template cannot carry is refused before anything is written.
func TestNewEnv_ShapeDeployedRefusesFrontendsItCannotCarry(t *testing.T) {
	testkit.Slow(t, "scaffolds a project")
	root := devOnlyProject(t)
	stubSourceFrontends(t, []FrontendEntity{{Name: "web", Path: "frontends/web"}, {Name: "admin", Path: "frontends/admin"}})
	withCwd(t, root, func() {
		err := runNewEnvShaped(context.Background(), "prod", "dev", envShapeDeployed, false, false, nil)
		if err == nil || !strings.Contains(err.Error(), "declares 2 frontends (web, admin)") {
			t.Fatalf("err = %v, want the two-frontend refusal", err)
		}
	})
	if _, err := os.Stat(filepath.Join(root, "deploy", "kcl", "prod")); err == nil {
		t.Error("a refused --shape deployed wrote deploy/kcl/prod")
	}
}

func TestDeployedFrontends(t *testing.T) {
	for _, tc := range []struct {
		name    string
		src     []FrontendEntity
		want    string // the one frontend's name, or "" for none
		wantErr string
	}{
		{name: "none", src: nil},
		{name: "the scaffold's frontend", src: []FrontendEntity{{Name: "web", Type: "nextjs", Path: "frontends/web", PublicDir: "out", Routes: []string{"orders"}}}, want: "web"},
		{name: "type and public_dir left to the defaults", src: []FrontendEntity{{Name: "web", Path: "frontends/web"}}, want: "web"},
		{name: "two frontends", src: []FrontendEntity{{Name: "web", Path: "frontends/web"}, {Name: "admin", Path: "frontends/admin"}}, wantErr: "declares 2 frontends (web, admin)"},
		{name: "vite", src: []FrontendEntity{{Name: "web", Type: "vite", Path: "frontends/web", PublicDir: "dist"}}, wantErr: `type "vite"`},
		{name: "custom path", src: []FrontendEntity{{Name: "web", Path: "apps/web"}}, wantErr: `at path "apps/web"`},
		{name: "public_dir", src: []FrontendEntity{{Name: "web", Path: "frontends/web", PublicDir: "build"}}, wantErr: `from "build"`},
		{name: "base path", src: []FrontendEntity{{Name: "web", Path: "frontends/web", BasePath: "/admin"}}, wantErr: `under "/admin"`},
		{name: "source pin", src: []FrontendEntity{{Name: "web", Source: &config.GitSource{}}}, wantErr: "another repository"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := deployedFrontends("dev", tc.src)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), "--shape deployed") {
					t.Fatalf("err = %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if (tc.want == "") != (len(got) == 0) || (tc.want != "" && got[0].Name != tc.want) {
				t.Errorf("frontends = %+v, want %q", got, tc.want)
			}
		})
	}
}

// A static site: its dev env is local too, and copying it is the whole story
// — the default copy works, with no hint toward a shape a site has not got,
// and --shape deployed is refused naming the copy.
func TestNewEnv_SiteFromDev(t *testing.T) {
	dir := t.TempDir()
	if err := generator.WriteSiteScaffold(dir, "landing", generator.HarnessNone, generator.SiteFrontend{Name: "web", Type: "vite", PublicDir: "dist"}); err != nil {
		t.Fatalf("WriteSiteScaffold: %v", err)
	}
	if !generator.LocalEnvLifecycle(readEnvFile(t, dir, "dev/main.k")) {
		t.Skip("the site's dev env no longer declares lifecycle = \"local\"; nothing to guard")
	}
	hints := captureEnvNewHints(t)
	withCwd(t, dir, func() {
		if err := runNewEnvShaped(context.Background(), "preview", "dev", "", false, false, nil); err != nil {
			t.Fatalf("env new preview --from dev on a site: %v", err)
		}
		err := runNewEnvShaped(context.Background(), "preview2", "dev", envShapeDeployed, false, false, nil)
		if err == nil || !strings.Contains(err.Error(), "no Go module") || !strings.Contains(err.Error(), "drop --shape deployed") {
			t.Fatalf("--shape deployed on a site: err = %v, want a refusal naming the copy", err)
		}
	})
	if readEnvFile(t, dir, "preview/main.k") == "" {
		t.Error("the site's preview env is empty")
	}
	if hints.Len() != 0 {
		t.Errorf("a site's copy hints toward --shape deployed:\n%s", hints.String())
	}
}

// From a deployable env, nothing changed: unnamed --shape is the copy, byte
// for byte what --shape copy writes.
func TestNewEnv_DeployableSourceStillCopies(t *testing.T) {
	render := func(shape string) string {
		dir := writeProjectFixture(t, "staging")
		withCwd(t, dir, func() {
			if err := runNewEnvShaped(context.Background(), "preview", "staging", shape, false, false, nil); err != nil {
				t.Fatalf("env new: %v", err)
			}
		})
		return readEnvFile(t, dir, "preview/main.k")
	}
	if auto, copied := render(""), render(envShapeCopy); auto != copied {
		t.Errorf("unnamed --shape from a deployable env is no longer the copy:\n--- auto\n%s\n--- copy\n%s", auto, copied)
	}
}

func TestValidateEnvShape(t *testing.T) {
	for shape, ok := range map[string]bool{"": true, "deployed": true, "copy": true, "hosted": false, "Deployed": false} {
		if err := validateEnvShape(shape); (err == nil) != ok {
			t.Errorf("validateEnvShape(%q) = %v", shape, err)
		}
	}
}
