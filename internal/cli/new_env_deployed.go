package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/cliutil"
	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/generator"
	"github.com/reliant-labs/forge/internal/kclrender"
)

// The --shape values of `forge env new`.
const (
	envShapeDeployed = "deployed"
	envShapeCopy     = "copy"
)

func validateEnvShape(shape string) error {
	switch shape {
	case "", envShapeDeployed, envShapeCopy:
		return nil
	}
	return cliutil.UserErr("forge env new", fmt.Sprintf("--shape %q", shape), "",
		"--shape deployed (the shape 'forge project new' gives staging and prod) or --shape copy (a copy of the --from env)")
}

// sourceIsLocal reports whether the env at srcDir declares itself the local
// loop (lifecycle = "local").
func sourceIsLocal(srcDir string) bool {
	body, err := os.ReadFile(filepath.Join(srcDir, "main.k"))
	return err == nil && generator.LocalEnvLifecycle(string(body))
}

// envNewHintOut is where `forge env new` writes its non-failing hints.
var envNewHintOut io.Writer = os.Stderr

// deployedShapeApplies reports whether --shape deployed can render this
// project's envs: a Go service project's (deployedShapeRefusal).
func deployedShapeApplies(projectDir string) bool {
	cfg, err := loadProjectConfigFrom(filepath.Join(projectDir, defaultProjectConfigFile))
	return err == nil && deployedShapeRefusal(cfg) == ""
}

// deployedShapeRefusal is why --shape deployed cannot render cfg's project,
// or "" when it can. The deployed shape is a Go service project's: its API,
// built from ./cmd/<bin>, its database and its frontend. A static site or an
// app adopted in place (`forge project new --kind site|app`) declares a
// deploy tree, so it loads as service-kind, but has no Go module; its envs
// are copied, which is the whole story for it.
func deployedShapeRefusal(cfg *config.ProjectConfig) string {
	switch {
	case cfg.EffectiveKind() != config.ProjectKindService:
		return "this project is --kind " + cfg.EffectiveKind()
	case !cfg.HasGoModule():
		return "this project has no Go module (a static site, or an app adopted in place)"
	}
	return ""
}

// hintLocalCopy says, once and without failing, that the env just written is
// a copy of a local one: another env on this machine's k3d cluster with its
// infrastructure as host processes. That is right for a second local env and
// almost never for a staging or a prod, which is what --shape deployed is for.
func hintLocalCopy(w io.Writer, name, template string) {
	fmt.Fprintf(w, "\nhint: copied a local env; for a deployable env use --shape deployed.\n"+
		"  %s declares lifecycle = \"local\", so %s runs on this machine like it. To deploy %s instead:\n"+
		"    %s env new %s --from %s --shape deployed --force [--bind <workload>=hosted|cluster]\n"+
		"  (--shape copy keeps this copy and silences this hint.)\n", template, name, name, Name(), name, template)
}

// scaffoldDeployedEnv writes a new deployed env rendered from the project's
// tree (generator.RenderDeployedEnv), with the frontend the source env
// declares, applies --bind to its bindings, and prints what to do next.
func scaffoldDeployedEnv(ctx context.Context, projectDir, kclDir, srcDir, envDir, template, name string, binds []string) error {
	cfg, err := loadProjectConfigFrom(filepath.Join(projectDir, defaultProjectConfigFile))
	if err != nil {
		return cliutil.WrapUserErr("forge env new", "read forge.yaml", "", "", err)
	}
	if why := deployedShapeRefusal(cfg); why != "" {
		return cliutil.UserErr("forge env new",
			"--shape deployed renders the deployed env of a Go service project (its API, database and frontend); "+why, "",
			fmt.Sprintf("drop --shape deployed: 'forge env new %s --from <env>' copies an env of this project, with its per-env knobs as placeholders", name))
	}
	if name == codegen.DevEnvName {
		return cliutil.UserErr("forge env new", "--shape deployed renders a deployed env, and dev is the local loop", "",
			"name the deployed env something else (staging, prod, preview)")
	}
	srcFrontends, err := sourceEnvFrontends(ctx, projectDir, srcDir, template)
	if err != nil {
		return cliutil.WrapUserErr("forge env new",
			fmt.Sprintf("--shape deployed reads the frontends %s declares, and deploy/kcl/%s does not render", template, template), "",
			fmt.Sprintf("fix '%s env render %s' first (run '%s generate' if config.k is missing)", Name(), template, Name()), err)
	}
	frontends, err := deployedFrontends(template, srcFrontends)
	if err != nil {
		return err
	}
	files, err := generator.RenderDeployedEnv(projectDir, cfg, name, frontends)
	if err != nil {
		return cliutil.WrapUserErr("forge env new", fmt.Sprintf("render env %s", name), "", "", err)
	}
	mainRel := filepath.Join(name, "main.k")
	for i, f := range files {
		if f.Rel != mainRel || len(binds) == 0 {
			continue
		}
		bound, err := bindEnvContent(projectDir, name, string(f.Content), binds)
		if err != nil {
			return err
		}
		files[i].Content = []byte(bound)
	}

	var written, kept []string
	for _, f := range files {
		dst := filepath.Join(kclDir, f.Rel)
		if f.Shared {
			if _, err := os.Stat(dst); err == nil {
				kept = append(kept, dst)
				continue
			}
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return fmt.Errorf("create %s: %w", filepath.Dir(dst), err)
		}
		if err := atomicfile.WriteFile(dst, f.Content, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", dst, err)
		}
		written = append(written, dst)
	}

	rel := func(p string) string { r, _ := filepath.Rel(projectDir, p); return r }
	fmt.Printf("Scaffolded environment %q in the deployed shape 'forge project new' gives staging and prod (--shape deployed; its workloads and frontend are %s's):\n", name, template)
	for _, f := range written {
		fmt.Printf("  %s\n", rel(f))
	}
	for _, f := range kept {
		fmt.Printf("  %s (kept: the project's own)\n", rel(f))
	}
	fmt.Println("\nEvery workload binds hosted (Reliant cloud) unless --bind moved it; rebinding one is editing its line in `_workloads`.")
	if len(binds) > 0 {
		printHostedLeftovers(envDir, name, "the deployed shape declares")
	}
	placeholders := countPlaceholders(envDir)
	if placeholders > 0 {
		fmt.Printf("\n%d REPLACE_ME_* placeholder(s) need values before this env can deploy.\n", placeholders)
		fmt.Println("Each carries an inline '# check:' comment explaining what to set.")
	}

	n := Name()
	fmt.Println("\nNext steps:")
	step := 1
	if placeholders > 0 {
		fmt.Printf("  %d. Edit deploy/kcl/%s/main.k and replace every REPLACE_ME_* with the real value.\n", step, name)
		step++
	}
	fmt.Printf("  %d. Run '%s generate' to scaffold deploy/kcl/%s/config.k and the CI that deploys it.\n", step, n, name)
	fmt.Printf("  %d. Run '%s env render %s', then '%s env new %s --check'.\n", step+1, n, name, n, name)
	return nil
}

// printHostedLeftovers names the hosted declarations an env with --bind still
// carries when it binds no workload hosted (hostedLeftovers).
func printHostedLeftovers(envDir, name, origin string) {
	body, err := os.ReadFile(filepath.Join(envDir, "main.k"))
	if err != nil {
		return
	}
	if left := hostedLeftovers(string(body)); len(left) > 0 {
		fmt.Printf("\nnote: %s binds no workload hosted, but still declares the hosted parts %s: %s.\n"+
			"  They are published (and billed) on the control plane while no cluster workload reads them;\n"+
			"  a cluster workload reads DATABASE_URL from its namespace's Secret (deploy/kcl/base/env.k on_cluster).\n"+
			"  Remove them from deploy/kcl/%s/main.k unless you keep them on purpose.\n",
			name, origin, strings.Join(left, "; "), name)
	}
}

// sourceEnvFrontends renders the env at srcDir and returns the frontends it
// declares. A seam so unit tests need not render a full project.
var sourceEnvFrontends = func(_ context.Context, projectDir, srcDir, env string) ([]FrontendEntity, error) {
	raw, err := kclrender.Run(projectDir, srcDir, []string{"env=" + env})
	if err != nil {
		return nil, err
	}
	e, err := parseKCLEntities(raw)
	if err != nil {
		return nil, err
	}
	return e.Frontends, nil
}

// deployedFrontends is the source env's frontends as the deployed env
// template declares them, or a refusal naming what the template cannot
// carry. The template declares at most one frontend, the scaffold's own:
// a static Next.js export at frontends/<name>, published from out/, at the
// site root, from this repository. Anything else would be silently dropped
// or published from the wrong directory, so it is refused rather than
// guessed at; copying a deployed env that already declares it keeps it.
func deployedFrontends(template string, src []FrontendEntity) ([]generator.DeployedFrontend, error) {
	refuse := func(what string) error {
		return cliutil.UserErr("forge env new",
			fmt.Sprintf("--shape deployed renders the scaffold's one-frontend shape (a static Next.js export at frontends/<name>, published from out/), and %s %s", template, what), "",
			"copy an env that already deploys these frontends ('forge env new <name> --from <env>'), or declare the deployed env by hand ('forge skill load deploy/model')")
	}
	if len(src) > 1 {
		names := make([]string, 0, len(src))
		for _, f := range src {
			names = append(names, f.Name)
		}
		return nil, refuse(fmt.Sprintf("declares %d frontends (%s)", len(src), strings.Join(names, ", ")))
	}
	var out []generator.DeployedFrontend
	for _, f := range src {
		switch {
		case f.Source != nil:
			return nil, refuse(fmt.Sprintf("pins frontend %s to another repository (source)", f.Name))
		case f.Type != "" && f.Type != "nextjs":
			return nil, refuse(fmt.Sprintf("declares frontend %s as type %q", f.Name, f.Type))
		case filepath.ToSlash(filepath.Clean(f.Path)) != "frontends/"+f.Name:
			return nil, refuse(fmt.Sprintf("declares frontend %s at path %q", f.Name, f.Path))
		case f.PublicDir != "" && f.PublicDir != "out":
			return nil, refuse(fmt.Sprintf("publishes frontend %s from %q", f.Name, f.PublicDir))
		case f.BasePath != "":
			return nil, refuse(fmt.Sprintf("mounts frontend %s under %q", f.Name, f.BasePath))
		}
		out = append(out, generator.DeployedFrontend{Name: f.Name, Routes: f.Routes})
	}
	return out, nil
}
