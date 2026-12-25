package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/forge/internal/cliutil"
	"github.com/reliant-labs/forge/internal/envdoc"
	"github.com/reliant-labs/forge/internal/generator"
)

// `forge project new --in-place --kind any` — every build unit of a
// polyglot repo as a forge workload, record-only in every env; never a Go
// scaffold. The layout is generator.RenderAnyScaffold's; the units are
// detectUnits'. Like --kind app it stages the files and merges them into the
// repo (an existing file is kept and listed unless --force), and writes agent
// files only when --harness asks.

// projectKindAny is the `--kind any` value.
const projectKindAny = "any"

// newAnyInput carries what runNewAny needs from the `project new` flags.
type newAnyInput struct {
	projectName string
	projectPath string
	inPlace     bool
	force       bool
	harness     string
	dryRun      bool
	envs        []string
}

// anyDetection is what --kind any found, and the spec it makes of it.
type anyDetection struct {
	spec    generator.AnySpec
	units   []buildUnit
	skipped []string
}

func runNewAny(in newAnyInput) error {
	if !in.inPlace {
		return cliutil.UserErr("forge project new --kind any",
			"--kind any declares the build units already in a repo, so it needs --in-place",
			"",
			"run it inside the repo: cd <repo> && "+Name()+" project new --in-place --kind any [--name <name>] [--envs staging,prod] (--dry-run to see the files first)")
	}
	targetPath, name, err := resolveNewTargetPath(in.projectName, in.projectPath, true, in.force)
	if err != nil {
		return err
	}
	det := detectAny(targetPath, name, in.envs)
	if len(det.units) == 0 {
		return cliutil.UserErr("forge project new --kind any",
			fmt.Sprintf("%s has no build unit forge recognizes (%s, at the root or in a top-level directory). Nothing was written", targetPath, unitMarkerNames()),
			"",
			"for monitoring and recorded deploys with nothing to declare, run "+Name()+" project new --in-place --kind observe")
	}
	if err := refuseEnvDocuments(targetPath, in.envs); err != nil {
		return err
	}
	var harness generator.Harness
	if newHarnessExplicit && in.harness != "" {
		harness, err = generator.ParseHarness(in.harness)
		if err != nil {
			return err
		}
	}

	if in.dryRun {
		files, err := generator.RenderAnyScaffold(det.spec, harness)
		if err != nil {
			return err
		}
		fmt.Printf("Dry run: declaring the build units of %s as forge project %q would write the files below. Nothing was written.\n\n", targetPath, name)
		printAnyDetection(det)
		for _, f := range files {
			fmt.Printf("\n----- %s -----\n%s", f.Path, f.Content)
		}
		fmt.Printf("\n----- .gitignore (appended in a \"# --- forge ---\" block, only the lines it lacks) -----\n%s", generator.AppGitignore)
		fmt.Println()
		printAnyNextSteps(targetPath, det, kindWriteCommand(projectKindAny, name, targetPath, string(harness), in.envs, in.force, false))
		return nil
	}

	staging, err := os.MkdirTemp("", "forge-any-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging) //nolint:errcheck // best-effort cleanup of a temp dir
	if err := generator.WriteAnyScaffold(staging, det.spec, harness); err != nil {
		return err
	}
	merged, err := mergeScaffoldInto(staging, targetPath, in.force)
	if err != nil {
		return err
	}
	fmt.Printf("✅ Build units of '%s' declared at %s\n", name, targetPath)
	fmt.Printf("   wrote forge.yaml, deploy/kcl/kcl.mod (+ its empty kcl.mod.lock), deploy/kcl/workloads.k, deploy/kcl/{%s}/main.k — no Go, none of the repo's files changed\n", strings.Join(in.envs, ","))
	fmt.Println()
	printAnyDetection(det)
	for _, line := range inPlaceMergeSummary(merged) {
		fmt.Println(line)
	}
	printAnyNextSteps(targetPath, det, "")
	return nil
}

// refuseEnvDocuments refuses an env an env document already declares
// (deploy/envs/<env>.yaml, from --kind observe or obs init): --kind any
// declares every env in deploy/kcl/<env>/main.k, and an env declared in both
// places renders nowhere ("env declared twice"). An env whose main.k is
// already there is the merge's to keep, not this check's.
func refuseEnvDocuments(root string, envs []string) error {
	for _, env := range envs {
		doc, err := envdoc.Path(root, env)
		if err != nil {
			return err
		}
		if doc == "" || fileExists(filepath.Join(root, "deploy", "kcl", env, "main.k")) {
			continue
		}
		return cliutil.UserErr("forge project new --kind any",
			fmt.Sprintf("%s already declares env %s, and --kind any would declare it again in deploy/kcl/%s/main.k: an env is declared in ONE place, so neither would render. Nothing was written", envDocumentRel(root, env), env, env),
			"",
			"keep the env document (it already records deploys: "+Name()+" release record --env "+env+"); "+
				"or, for what only KCL declares (forge.platforms presets, builds), move the document aside, run this again, carry what it declared (observability, alerts, workloads) into deploy/kcl/"+env+"/main.k and delete it; "+
				"or name other envs with --envs")
	}
	return nil
}

// detectAny reads root's build units into a spec.
func detectAny(root, project string, envs []string) anyDetection {
	units, skipped := detectUnits(root, project)
	det := anyDetection{units: units, skipped: skipped, spec: generator.AnySpec{ProjectName: project, Envs: envs}}
	for _, u := range units {
		au := generator.AnyUnit{Name: u.Name, Ident: workloadIdent(u.Name), Kind: u.Kind, Port: u.Port, Hooks: u.Hooks, Preset: u.Preset}
		d := u.Detected
		if u.Dockerfile != "" {
			au.Build = &generator.AppBuild{Dockerfile: u.Dockerfile, Context: u.Dir}
			au.Notes = append(au.Notes, fmt.Sprintf("%s: forge can build and push its image (forge env build); your pipeline deploys it", u.Marker))
			if d.Stack.Language != "" {
				au.Notes = append(au.Notes, fmt.Sprintf("its base image reads as %s", d.Stack.Language))
			}
		} else {
			au.Notes = append(au.Notes,
				fmt.Sprintf("%s: %s (%s).", u.Marker, u.What, d.Stack.Framework),
				"forge does not build it: this workload records the version your pipeline",
				"shipped, nothing more. Your build, e.g.: "+u.Build,
				"forge would suggest: "+d.Summary())
			if d.Runtime.Note != "" {
				au.Notes = append(au.Notes, d.Runtime.Note)
			}
			au.Notes = append(au.Notes, d.Notes...)
		}
		det.spec.Units = append(det.spec.Units, au)
	}
	return det
}

// printAnyDetection prints what --kind any found and left out.
func printAnyDetection(det anyDetection) {
	fmt.Println("Detected (one workload each, record-only in every env; `" + Name() + " project detect` prints each unit's framework, suggested build and runtime):")
	for _, u := range det.units {
		fmt.Println("  - " + unitSummary(u))
	}
	fmt.Println("Where it runs:")
	fmt.Printf("  - %s: forge.OnExternal, no hooks — your pipeline deploys; forge records\n", strings.Join(det.spec.Envs, ", "))
	built := 0
	for _, u := range det.units {
		if u.Dockerfile != "" {
			built++
		}
	}
	fmt.Println("Assumed (each is a `# check:` line in deploy/kcl; review them):")
	if built > 0 {
		fmt.Println("  - a Dockerfile'd unit's image name: set the registry your pipeline pushes to")
	}
	if built < len(det.units) {
		fmt.Println("  - a unit with no Dockerfile is built by your own tooling; forge records its version only")
	}
	if len(det.skipped) > 0 {
		fmt.Println("Left out:")
		for _, s := range det.skipped {
			fmt.Println("  - " + s)
		}
	}
	if len(det.units) == 1 && built == 1 {
		fmt.Println()
		fmt.Println("One app with a Dockerfile: `" + Name() + " project new --in-place --kind app` instead gives forge-driven deploys")
		fmt.Println("(hosted dev/staging/prod, managed Postgres, secrets, build once and promote by digest), if that is what you want.")
	}
}

func printAnyNextSteps(root string, det anyDetection, writeCmd string) {
	fmt.Println()
	for _, line := range anyNextSteps(root, det, writeCmd) {
		fmt.Println(line)
	}
}

// anyNextSteps is what to do with the files --kind any wrote (or would):
// review, render, record each deploy from CI, monitor, judge. writeCmd is the
// command that writes them after a dry run ("" once written). Every forge
// command in it resolves in the command tree (TestAnyNextStepsArePasteable).
func anyNextSteps(root string, det anyDetection, writeCmd string) []string {
	cli := Name()
	env := det.spec.Envs[len(det.spec.Envs)-1]
	lines := []string{"Next steps:"}
	step := func(cmd, why string) { lines = append(lines, "  "+cmd, "      ↳ "+why) }
	if writeCmd != "" {
		step(writeCmd, "write these files; commit them (deploy/kcl/kcl.mod.lock too)")
	}
	lines = append(lines, "  review deploy/kcl/workloads.k and deploy/kcl/<env>/main.k: every `# check:` line is a guess")
	step(cli+" env render "+env, "what "+env+" declares: every workload external, nothing forge applies")
	step(cli+" login", "a person's sign-in; CI uses FORGE_CONTROL_PLANE_TOKEN (a deploy:write token from the web app)")
	step(cli+" release record --env "+env+" --version \"$VERSION\"", "after your own deploy step, in CI: a deploy marker per release (--workload/--image pairs record digests)")
	if fi, err := os.Stat(filepath.Join(root, ".github", "workflows")); err == nil && fi.IsDir() {
		lines = append(lines, "    In GitHub Actions, after the job that deploys:")
		for _, l := range observeActionsSnippet(env) {
			lines = append(lines, "      "+l)
		}
	}
	step(cli+" obs tokens create "+env+" --name app", "an ingest token for the app's OTEL_* variables, so it sends telemetry (shown once; store it as a secret)")
	step(cli+" obs check "+env+" --release \"$VERSION\" --wait", "its verdict: exit 0 good, 1 regressed, 2 not proven, 8 too early")
	step(cli+" skill load deploy/external", "hooks, when you want forge to drive a unit's deploy tool; deploy/record for every CI")
	return lines
}
