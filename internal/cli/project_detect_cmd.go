// Package cli — `forge project detect`: what is in this repo, as the one
// stack detector reads it (internal/stackdetect).
//
// It is read-only and needs no forge.yaml: it names each build unit's
// framework, the build forge suggests for it and how it runs (static site,
// service, worker, tool, functions), with the port and start command it read
// or had to guess, and whether Reliant Cloud runs it with no further
// configuration today. `--json` is the `forge.detect/v1` document, which
// zero-config remote builds consume.
package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/cliutil"
	"github.com/reliant-labs/forge/internal/stackdetect"
	"github.com/reliant-labs/forge/internal/stackdocker"
)

func newProjectDetectCmd() *cobra.Command {
	var jsonOut, showDockerfile, writeDockerfile, force bool
	cmd := &cobra.Command{
		Use:   "detect [dir]",
		Short: "Name each build unit of a repo: its framework, the build forge suggests and how it runs (read-only, no forge.yaml needed)",
		Long: `Name each build unit of a repo — a Next.js, Astro, Vite, SvelteKit, Remix, Nuxt,
Eleventy, Hugo or plain HTML site, a Node, Django, FastAPI, Flask, Rails, Ruby, Go
or Rust service, anything with a Dockerfile, and the Supabase, Apple, Gradle and
Deno units --kind any records — with the build forge suggests for it and how it
runs: static site, service, worker, tool or functions.

A unit is the directory (default: the current one, or --project-dir) or a
top-level directory of it. A Dockerfile wins; otherwise the first manifest that
matches. Detection reads file names and small manifests: it runs no tool and
never emulates a build tool.

Ports and start commands that come from nothing in the repo are guesses, and
say so (port_source "framework_default_guess"). "hosted" is whether Reliant
Cloud runs the unit with no further configuration TODAY: a Dockerfile, a Next.js
static export, a Vite app. Anything else says what is missing.

  forge project detect                 one block per unit
  forge project detect ./web --json    the forge.detect/v1 document, for machines

A server with no Dockerfile (Next.js, Remix, SvelteKit, Nuxt, Astro on Node,
Express/Fastify/Koa/Hono/Nest, Django, FastAPI, Flask, Rails, Rack, Go, Rust)
builds from the Dockerfile forge maintains for its stack: build kind
"template". A workload declares it with forge.DockerBuild {stack = "<stack>"},
and forge renders it from the code at every build, writing nothing into the
repository.

  forge project detect --dockerfile          print each such unit's Dockerfile
  forge project detect --write-dockerfile    write it (and a .dockerignore)
                                             into the unit's directory, to own
                                             and edit (--force replaces one)

A monorepo's workspace members (package.json workspaces, pnpm-workspace.yaml,
Cargo [workspace], go.work, Nx, Lerna) are units too, at any depth.

Next, 'forge project new --in-place --kind any --dry-run' declares each unit
record-only, and 'forge skill load adopt/any-stack' is the playbook.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := ""
			if len(args) == 1 {
				dir = args[0]
			}
			if dir == "" {
				d, err := cmdutil.ResolutionRoot()
				if err != nil {
					return fmt.Errorf("resolving the directory: %w", err)
				}
				dir = d
			}
			root, err := filepath.Abs(dir)
			if err != nil {
				return fmt.Errorf("resolving %s: %w", dir, err)
			}
			if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
				return cliutil.UserErr(Name()+" project detect", fmt.Sprintf("%s is not a directory", dir), "",
					"pass the repository's root: "+Name()+" project detect <dir>")
			}
			units, skipped := stackdetect.Detect(root)
			if showDockerfile || writeDockerfile {
				return detectDockerfiles(cmd.OutOrStdout(), root, units, writeDockerfile, force)
			}
			rep := stackdetect.NewReport(root, units, skipped)
			if jsonOut {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(rep)
			}
			return writeDetectReport(cmd.OutOrStdout(), rep)
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Print the forge.detect/v1 document instead")
	cmd.Flags().BoolVar(&showDockerfile, "dockerfile", false, "Print the Dockerfile forge maintains for each unit that has none (build kind \"template\"), as a deploy builds it")
	cmd.Flags().BoolVar(&writeDockerfile, "write-dockerfile", false, "Write that Dockerfile and a .dockerignore into each such unit's directory, to own and edit; declare it with forge.DockerBuild {dockerfile = ...} afterwards")
	cmd.Flags().BoolVar(&force, "force", false, "With --write-dockerfile: replace a Dockerfile or .dockerignore already there")
	cmd.MarkFlagsMutuallyExclusive("json", "dockerfile", "write-dockerfile")
	return cmd
}

// detectDockerfiles prints, or writes into each unit's directory, the
// maintained Dockerfile of every unit with a template build.
func detectDockerfiles(w io.Writer, root string, units []stackdetect.Unit, write, force bool) error {
	cli := Name()
	n := 0
	for _, u := range units {
		if u.Build.Kind != stackdetect.BuildTemplate {
			continue
		}
		n++
		dir := filepath.Join(root, filepath.FromSlash(u.Dir))
		r, err := stackdocker.Render(root, u)
		if err != nil {
			return cliutil.WrapUserErr(cli+" project detect", fmt.Sprintf("rendering the %s Dockerfile for %s", u.Build.Template, unitWhere(u)), "",
				"fix what the error names, or write a Dockerfile by hand", err)
		}
		if !write {
			fmt.Fprintf(w, "# ----- %s: forge's %s Dockerfile (port %d) -----\n", unitWhere(u), r.Template, r.Port)
			for _, a := range r.Assumptions {
				fmt.Fprintf(w, "# assumed: %s\n", a)
			}
			if _, err := w.Write(r.Dockerfile); err != nil {
				return err
			}
			fmt.Fprintf(w, "# ----- %s: its .dockerignore -----\n%s\n", unitWhere(u), r.Dockerignore)
			continue
		}
		for name, body := range map[string][]byte{"Dockerfile": r.Dockerfile, ".dockerignore": r.Dockerignore} {
			path := filepath.Join(dir, name)
			if fileExists(path) && !force {
				fmt.Fprintf(w, "%s: %s exists, kept (--force replaces it)\n", unitWhere(u), name)
				continue
			}
			if err := atomicfile.WriteFile(path, body, 0o644); err != nil {
				return err
			}
			fmt.Fprintf(w, "%s: wrote %s\n", unitWhere(u), filepath.ToSlash(filepath.Join(u.Dir, name)))
		}
		for _, a := range r.Assumptions {
			fmt.Fprintf(w, "  assumed: %s\n", a)
		}
		fmt.Fprintf(w, "  declare it: build = forge.DockerBuild {dockerfile = %q, context = %q}; the image listens on %d\n",
			filepath.ToSlash(filepath.Join(u.Dir, "Dockerfile")), u.Dir, r.Port)
	}
	if n == 0 {
		return cliutil.UserErr(cli+" project detect", fmt.Sprintf("no unit in %s builds from a Dockerfile forge maintains (build kind \"template\")", root), "",
			cli+" project detect "+root+" names each unit's build: a unit with a Dockerfile of its own already has one")
	}
	return nil
}

// unitWhere names a unit's directory for a person.
func unitWhere(u stackdetect.Unit) string {
	if u.Dir == "." {
		return "the root"
	}
	return u.Dir + "/"
}

// writeDetectReport prints one block per unit.
func writeDetectReport(w io.Writer, rep stackdetect.Report) error {
	var b strings.Builder
	if len(rep.Units) == 0 {
		fmt.Fprintf(&b, "No build unit forge recognizes in %s (%s, at the root or in a top-level directory).\n", rep.Root, stackdetect.MarkerNames())
	}
	for i, u := range rep.Units {
		if i > 0 {
			b.WriteString("\n")
		}
		where := "the root"
		if u.Dir != "." {
			where = u.Dir + "/"
		}
		fmt.Fprintf(&b, "%s — %s (%s)\n", where, u.Stack.Framework, u.Stack.ID)
		fmt.Fprintf(&b, "  from      %s: %s\n", u.Marker, u.What)
		if u.Stack.Language != "" {
			fmt.Fprintf(&b, "  language  %s\n", u.Stack.Language)
		}
		fmt.Fprintf(&b, "  build     %s\n", u.Build.Summary())
		switch {
		case u.Build.Kind == stackdetect.BuildFrontend && u.Build.FrontendType == stackdetect.StaticFrontendType:
			fmt.Fprintf(&b, "            %s\n", stackdetect.StaticFrontendDecl(u.Build))
		case u.Build.Kind == stackdetect.BuildFrontend:
			fmt.Fprintf(&b, "            forge.Frontend {type = %q, public_dir = %q}\n", u.Build.FrontendType, u.Build.Output)
		case u.Build.Kind == stackdetect.BuildTemplate:
			fmt.Fprintf(&b, "            forge.DockerBuild {stack = %q, context = %q}\n", u.Build.Template, u.Build.Context)
		}
		if u.Workspace != nil {
			ws := u.Workspace.Kind + " workspace"
			if len(u.Workspace.Tools) > 0 {
				ws += " (" + strings.Join(u.Workspace.Tools, ", ") + ")"
			}
			fmt.Fprintf(&b, "  member of the %s at the root\n", ws)
		}
		fmt.Fprintf(&b, "  runtime   %s\n", u.Runtime.Summary())
		if u.Runtime.Start != "" {
			fmt.Fprintf(&b, "  start     %s (%s)\n", u.Runtime.Start, sourceLabel(u.Runtime.StartSource))
		}
		if u.Runtime.Port > 0 {
			fmt.Fprintf(&b, "  port      %d (%s)\n", u.Runtime.Port, sourceLabel(u.Runtime.PortSource))
		}
		if u.Runtime.Note != "" {
			fmt.Fprintf(&b, "  note      %s\n", u.Runtime.Note)
		}
		for _, n := range u.Notes {
			fmt.Fprintf(&b, "  note      %s\n", n)
		}
	}
	if len(rep.Skipped) > 0 {
		b.WriteString("\nLeft out:\n")
		for _, s := range rep.Skipped {
			fmt.Fprintf(&b, "  - %s\n", s)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// sourceLabel is where a detected value came from, for a person.
func sourceLabel(src string) string {
	switch src {
	case stackdetect.PortGuess:
		return "a guess: the framework's convention, read from nothing in the repo"
	case stackdetect.PortDockerfileExpose:
		return "the Dockerfile's EXPOSE"
	case stackdetect.PortDockerfileEnv:
		return "the Dockerfile's ENV PORT"
	case stackdetect.StartDockerfileCmd:
		return "the Dockerfile's CMD"
	case stackdetect.StartPackageScript:
		return "package.json's scripts.start"
	case stackdetect.StartPackageMain:
		return "package.json's main"
	case stackdetect.StartProcfile:
		return "the Procfile's web process"
	case stackdetect.StartCargoBin:
		return "the crate's name"
	}
	return src
}
