package cli

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/generator"
	"github.com/reliant-labs/forge/internal/stackdetect"
	"github.com/reliant-labs/forge/internal/stackdocker"
)

// `--kind app` for an app with no Dockerfile: each server the stack detector
// reads (Next.js, Remix, SvelteKit, Nuxt, Astro on Node, a Node service,
// Django, FastAPI, Flask, Python with a Procfile, Rails, Rack, Go, Rust)
// builds from the Dockerfile forge maintains for its stack. The workload
// declares forge.DockerBuild {stack = ...}, which forge renders at build time;
// with --write-dockerfile the Dockerfile is written into the app's directory
// instead and declared as the app's own.

// stackTemplateUnits are root's units that build from a maintained
// Dockerfile: the root and top-level directories, not workspace members
// (whose image needs the workspace, which a member's context lacks).
func stackTemplateUnits(root string) []stackdetect.Unit {
	units, _ := stackdetect.Detect(root)
	var out []stackdetect.Unit
	for _, u := range units {
		if u.Build.Kind == stackdetect.BuildTemplate && u.Workspace == nil {
			out = append(out, u)
		}
	}
	return out
}

// fromStackTemplates makes one workload per stack-template unit. write puts
// each rendered Dockerfile (and .dockerignore) into the unit's directory
// (dryRun reports it instead), and declares it as the app's own.
func (d *appDetection) fromStackTemplates(root string, units []stackdetect.Unit, write, dryRun bool) error {
	for _, u := range units {
		dir := u.Dir
		if dir == "." {
			dir = ""
		}
		name := "api"
		if dir != "" {
			name = workloadName(dir)
		}
		r, err := stackdocker.Render(root, u)
		if err != nil {
			d.skipped = append(d.skipped, fmt.Sprintf("%s (%s): forge's %s Dockerfile does not fit it: %v", emptyAs(dir, "the root"), u.Stack.Framework, u.Build.Template, err))
			continue
		}
		build := &generator.AppBuild{Stack: u.Build.Template, Context: dir}
		how := fmt.Sprintf("forge's %s Dockerfile, rendered at every build (no Dockerfile in the repository)", u.Build.Template)
		if write {
			dockerfile := filepath.ToSlash(filepath.Join(u.Dir, "Dockerfile"))
			build = &generator.AppBuild{Dockerfile: dockerfile, Context: dir}
			how = fmt.Sprintf("%s, forge's %s Dockerfile written into the repository (yours to edit)", dockerfile, u.Build.Template)
			if err := writeStackDockerfile(root, u, r, dryRun); err != nil {
				return err
			}
		}
		src := readAppSource(root, dir)
		w := generator.AppWorkload{Name: name, Ident: workloadIdent(name), Image: name, Env: map[string]string{},
			Build: build, DevDir: dir, Kind: "service", Expose: true,
			Port: r.Port, PortSource: fmt.Sprintf("forge's %s Dockerfile (ENV PORT)", u.Build.Template)}
		var fallback []string
		if u.Runtime.Start != "" {
			fallback = []string{"sh", "-c", u.Runtime.Start}
		}
		w.DevCommand, w.DevCommandSource = src.devCommand(fallback, u.Runtime.Start, r.Port)
		if strings.HasPrefix(w.DevCommandSource, "no dev command") {
			d.assumed = append(d.assumed, fmt.Sprintf("%s has no dev command forge could find: set it in deploy/kcl/dev/main.k", name))
		}
		for _, a := range r.Assumptions {
			d.assumed = append(d.assumed, fmt.Sprintf("%s: %s", name, a))
		}
		if !u.Runtime.Hosted {
			d.assumed = append(d.assumed, fmt.Sprintf("%s: no test builds and serves forge's %s Dockerfile yet; check `%s project detect %s --dockerfile` and a staging deploy", name, u.Build.Template, Name(), emptyAs(dir, ".")))
		}
		if pg, why := src.usesPostgres(root); pg {
			w.UsesDatabase = true
			d.assumed = append(d.assumed, fmt.Sprintf("%s uses Postgres (%s) and reads its URL from DATABASE_URL", name, why))
		}
		if cmd := src.installCommand(); cmd != "" {
			if src.dir != "" {
				cmd = fmt.Sprintf("(cd %s && %s)", src.dir, cmd)
			}
			d.installs = append(d.installs, cmd)
		}
		d.detected = append(d.detected, fmt.Sprintf("workload %s (service): %s, %s, port %d", name, u.Stack.Framework, how, r.Port))
		d.spec.Workloads = append(d.spec.Workloads, w)
	}
	if len(d.spec.Workloads) == 0 {
		return fmt.Errorf("no Dockerfile, and no app forge maintains a Dockerfile for")
	}
	d.dedupeNames()
	return nil
}

// writeStackDockerfile writes r into u's directory, keeping a file already
// there; dryRun reports what it would write.
func writeStackDockerfile(root string, u stackdetect.Unit, r stackdocker.Rendered, dryRun bool) error {
	for _, f := range []struct {
		name string
		body []byte
	}{{"Dockerfile", r.Dockerfile}, {".dockerignore", r.Dockerignore}} {
		path := filepath.Join(root, filepath.FromSlash(u.Dir), f.name)
		rel := filepath.ToSlash(filepath.Join(u.Dir, f.name))
		switch {
		case fileExists(path):
			fmt.Printf("%s exists: kept\n", rel)
		case dryRun:
			fmt.Printf("\n----- %s (forge's %s template) -----\n%s", rel, r.Template, f.body)
		default:
			if err := atomicfile.WriteFile(path, f.body, 0o644); err != nil {
				return err
			}
			fmt.Printf("wrote %s (forge's %s template)\n", rel, r.Template)
		}
	}
	return nil
}
