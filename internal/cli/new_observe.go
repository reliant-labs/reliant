package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/forge/internal/cliutil"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/envdoc"
)

// `forge project new --in-place --kind observe` — the zero-footprint entry:
// hosted monitoring and recorded deploys for an app in any language, built
// and deployed by whatever already does it.
//
// It writes one file per env and nothing else: the env document
// deploy/envs/<env>.yaml, through the writer `forge obs init` uses
// (monitoringDocument), plus the record-only `workloads:` that lets `forge
// release record` record the team's own deploys into it (one per build unit
// detectUnits finds, else one named after the project). No forge.yaml, no
// deploy/kcl, no Dockerfile, no Go; no network and no sign-in. `forge obs
// init` then picks the documents up: it registers each env, mints its
// ingest token and prints the OTEL_* variables, and writes nothing.

// projectKindObserve is the `--kind observe` value.
const projectKindObserve = "observe"

// newKindEnvs is --envs for `--kind observe` and `--kind any`: the envs the
// app deploys to, any env names (default prod). Set by the command; read by
// runNew.
var newKindEnvs []string

// resolveKindEnvs validates --envs for --kind observe and --kind any: env
// names (lowercase DNS labels), deduplicated in order; prod when not passed.
// Unlike a service project's, no env is required: these kinds declare where
// the app is deployed, and dev is not one of those.
func resolveKindEnvs(changed bool, values []string, kind string) ([]string, error) {
	if !changed {
		return []string{"prod"}, nil
	}
	seen := map[string]bool{}
	var out []string
	for _, v := range values {
		name := strings.ToLower(strings.TrimSpace(v))
		if name == "" || seen[name] {
			continue
		}
		if !config.ValidEnvName(name) {
			return nil, cliutil.UserErr("forge project new --kind "+kind,
				fmt.Sprintf("--envs %q is not an env name", v), "",
				"name the envs the app is deployed to as lowercase DNS labels, e.g. --envs staging,prod")
		}
		seen[name] = true
		out = append(out, name)
	}
	if len(out) == 0 {
		return nil, cliutil.UserErr("forge project new --kind "+kind, "--envs names no env", "",
			"name the envs the app is deployed to, e.g. --envs prod or --envs staging,prod")
	}
	return out, nil
}

// kindWriteCommand is the command a --dry-run of an in-place --kind prints as
// its first next step: the dry run's own flags, resolved — the name, the
// target path, explicit harness, envs (for observe and any), --force and
// --claimable when given — so pasting it writes exactly the files the dry run
// showed, not the defaults'.
func kindWriteCommand(kind, name, targetPath, harness string, envs []string, force, claimable bool) string {
	cmd := Name() + " project new --in-place --kind " + shellWord(kind) + " --name " + shellWord(name)
	cmd += " --path " + shellWord(targetPath)
	if harness != "" {
		cmd += " --harness " + shellWord(harness)
	}
	if len(envs) > 0 {
		cmd += " --envs " + shellWord(strings.Join(envs, ","))
	}
	if force {
		cmd += " --force"
	}
	if claimable {
		cmd += " --claimable"
	}
	return cmd
}

// newObserveInput carries what runNewObserve needs from the `project new` flags.
type newObserveInput struct {
	projectName string
	projectPath string
	inPlace     bool
	force       bool
	dryRun      bool
	envs        []string
	harness     string
}

// observeEnv is what --kind observe does with one env.
type observeEnv struct {
	env string
	// path is the env document's path, relative to the project.
	path string
	// keptBy names what already declares the env ("" when the document is
	// written). An env document is rewritten only with --force.
	keptBy string
	// inKCL is an env deploy/kcl declares: forge env deploy wires its
	// telemetry, and obs init refuses it.
	inKCL bool
}

func runNewObserve(in newObserveInput) error {
	if !in.inPlace {
		return cliutil.UserErr("forge project new --kind observe",
			"--kind observe declares monitoring for the app already in a directory, so it needs --in-place",
			"",
			"run it inside the app: cd <app> && "+Name()+" project new --in-place --kind observe [--name <name>] [--envs staging,prod] (--dry-run to see the files first)")
	}
	root, err := filepath.Abs(in.projectPath)
	if err != nil {
		return fmt.Errorf("failed to resolve path: %w", err)
	}
	cfg, err := observeProjectConfig(root)
	if err != nil {
		return err
	}
	project, err := observeProjectName(root, in.projectName, cfg)
	if err != nil {
		return err
	}
	units, _ := detectUnits(root, project)
	workloads := observeWorkloads(units, project)

	plan := make([]observeEnv, 0, len(in.envs))
	for _, env := range in.envs {
		oe := observeEnv{env: env, path: filepath.ToSlash(filepath.Join(envdoc.Dir, env+".yaml"))}
		decl, derr := declareEnv(root, cfg, env)
		if derr != nil {
			return cliutil.WrapUserErr("forge project new --kind observe", "env "+env+" is declared in a way forge cannot read", "",
				"fix what the error names, then run this again", derr)
		}
		switch decl.Source {
		case envDeclKCL:
			oe.keptBy, oe.inKCL = "deploy/kcl/"+env+"/main.k declares it (forge env deploy wires its telemetry)", true
		case envDeclYAML:
			oe.keptBy = "forge.yaml `envs:` declares it"
		case envDeclDocument:
			if !in.force {
				oe.keptBy = envDocumentRel(root, env) + " declares it (--force rewrites it)"
			}
		}
		plan = append(plan, oe)
	}

	writtenBy := "forge project new --kind observe"
	mon := config.MonitoringConfig{Enabled: true}
	if in.dryRun {
		fmt.Printf("Dry run: declaring monitoring for %s as project %q would write the files below. Nothing was written.\n\n", root, project)
		printObserveSummary(units, plan, workloads)
		for _, oe := range plan {
			if oe.keptBy != "" {
				continue
			}
			fmt.Printf("\n----- %s -----\n%s", oe.path, monitoringDocument(writtenBy, project, oe.env, mon, workloads))
		}
		harness := ""
		if newHarnessExplicit {
			harness = in.harness
		}
		printObserveNextSteps(root, plan, kindWriteCommand(projectKindObserve, project, root, harness, in.envs, in.force, false))
		return nil
	}

	for _, oe := range plan {
		if oe.keptBy != "" {
			continue
		}
		path := filepath.Join(root, filepath.FromSlash(oe.path))
		if err := writeEnvDocumentFile(path, monitoringDocument(writtenBy, project, oe.env, mon, workloads)); err != nil {
			return err
		}
		// Read it back through the loader: what was written is what every
		// later verb (obs init, release record, obs check) reads.
		if _, ok, err := readEnvDocumentDeclaration(root, oe.env); err != nil || !ok {
			return fmt.Errorf("the env document project new wrote does not load (a forge bug): %s: %v", path, err)
		}
	}
	fmt.Printf("✅ Monitoring declared for '%s' at %s\n", project, root)
	fmt.Println("   wrote only the env documents below — no forge.yaml, no deploy/kcl, no Dockerfile, none of the app's files changed")
	fmt.Println()
	printObserveSummary(units, plan, workloads)
	printObserveNextSteps(root, plan, "")
	return nil
}

// observeProjectConfig is the directory's forge.yaml, nil when it has none.
func observeProjectConfig(root string) (*config.ProjectConfig, error) {
	path := filepath.Join(root, defaultProjectConfigFile)
	if !fileExists(path) {
		return nil, nil
	}
	cfg, err := loadProjectConfigFrom(path)
	if err != nil {
		return nil, cliutil.WrapUserErr("forge project new --kind observe", "could not read "+path, "",
			"fix forge.yaml, then run this again", err)
	}
	return cfg, nil
}

// observeProjectName is the project the env documents name: --name, else
// forge.yaml's name, else the project env documents already name, else the
// directory's name made a project name. A --name that disagrees with
// forge.yaml or the existing documents is refused: every verb would then
// file the env under two projects.
func observeProjectName(root, flag string, cfg *config.ProjectConfig) (string, error) {
	flag = strings.TrimSpace(flag)
	existing := ""
	if cfg != nil && cfg.Name != "" {
		existing = cfg.Name
	} else if p := envDocumentsProject(root); p != "" {
		existing = p
	}
	if flag != "" {
		if !validProjectName(flag) {
			return "", cliutil.UserErr("forge project new --kind observe",
				fmt.Sprintf("--name %q is not a project name", flag), "",
				"use lowercase letters, digits and '-', starting with a letter")
		}
		if existing != "" && existing != flag {
			return "", cliutil.UserErr("forge project new --kind observe",
				fmt.Sprintf("--name %q disagrees with the project this directory already names (%q)", flag, existing), "",
				"drop --name, or make forge.yaml and deploy/envs/ name the same project")
		}
		return flag, nil
	}
	if existing != "" {
		return existing, nil
	}
	if name := projectNameFromDir(filepath.Base(root)); name != "" {
		return name, nil
	}
	return "", cliutil.UserErr("forge project new --kind observe",
		fmt.Sprintf("cannot make a project name of the directory %q", filepath.Base(root)), "",
		"name the project: --name <name> (lowercase letters, digits and '-')")
}

// observeWorkloads is the record-only workloads every document names: one
// per build unit, else the project itself.
func observeWorkloads(units []buildUnit, project string) []externalDocWorkload {
	if len(units) == 0 {
		return []externalDocWorkload{{Name: workloadName(project),
			Notes: []string{"no build unit found (no Dockerfile or build manifest at the root or in a top-level directory), so the app is one workload named after the project"}}}
	}
	out := make([]externalDocWorkload, 0, len(units))
	for _, u := range units {
		w := externalDocWorkload{Name: u.Name, Notes: []string{fmt.Sprintf("%s (%s), from %s; %s", u.What, u.Detected.Stack.Framework, u.Marker, u.Detected.Summary())}}
		if u.Kind == "worker" || u.Kind == "tool" {
			w.Kind = u.Kind
		}
		out = append(out, w)
	}
	return out
}

func printObserveSummary(units []buildUnit, plan []observeEnv, workloads []externalDocWorkload) {
	fmt.Println("Envs:")
	for _, oe := range plan {
		if oe.keptBy != "" {
			fmt.Printf("  - %s: kept, %s\n", oe.env, oe.keptBy)
			continue
		}
		fmt.Printf("  - %s: %s (monitoring on, telemetry to Reliant's control plane)\n", oe.env, oe.path)
	}
	fmt.Println("Workloads your pipeline deploys (record-only: forge builds and deploys none of them):")
	if len(units) == 0 {
		fmt.Printf("  - %s (no build unit found; the app is one workload)\n", workloads[0].Name)
		return
	}
	for _, u := range units {
		fmt.Println("  - " + unitSummary(u))
	}
}

func printObserveNextSteps(root string, plan []observeEnv, writeCmd string) {
	fmt.Println()
	for _, line := range observeNextSteps(root, plan, writeCmd) {
		fmt.Println(line)
	}
}

// observeNextSteps is what to do with the documents --kind observe wrote
// (or would): sign in, register the envs, send telemetry, record deploys,
// judge them. writeCmd is the command that writes them after a dry run (""
// once written). Every forge command in it resolves in the command tree
// (TestObserveNextStepsArePasteable).
func observeNextSteps(root string, plan []observeEnv, writeCmd string) []string {
	cli := Name()
	envs := make([]string, 0, len(plan))
	for _, oe := range plan {
		if !oe.inKCL {
			envs = append(envs, oe.env)
		}
	}
	// The env deploys are recorded into: the last one named (prod, of
	// staging,prod).
	first := plan[len(plan)-1].env
	if len(envs) > 0 {
		first = envs[len(envs)-1]
	}
	lines := []string{"Next steps:"}
	step := func(cmd, why string) { lines = append(lines, "  "+cmd, "      ↳ "+why) }
	if writeCmd != "" {
		step(writeCmd, "write these files; commit them")
	}
	step(cli+" login", "a person's sign-in (no account yet? it makes one)")
	if len(envs) > 0 {
		step(cli+" obs init "+strings.Join(envs, " "), "registers each env from its document, mints its ingest token and prints the OTEL_* variables (the token once); writes nothing")
	}
	lines = append(lines, "  set the OTEL_* variables where the app runs: the header as a secret, service.version=<what you deploy>")
	step(cli+" release record --env "+first+" --version \"$VERSION\"", "after your own deploy step, in CI with FORGE_CONTROL_PLANE_TOKEN (a deploy:write token from the web app): a deploy marker per release")
	if fi, err := os.Stat(filepath.Join(root, ".github", "workflows")); err == nil && fi.IsDir() {
		lines = append(lines, "    In GitHub Actions, after the job that deploys:")
		for _, l := range observeActionsSnippet(first) {
			lines = append(lines, "      "+l)
		}
	}
	step(cli+" obs check "+first+" --release \"$VERSION\" --wait", "its verdict: exit 0 good, 1 regressed, 2 not proven, 8 too early")
	step(cli+" skill load observability/monitoring-only", "the variables per language and the attribute contract; deploy/record for every CI")
	return lines
}

// observeActionsSnippet is the GitHub Actions job deploy/record's recipe
// gives, for env: record after the deploy job, then judge.
func observeActionsSnippet(env string) []string {
	return []string{
		"record:",
		"  needs: deploy                     # your existing deploy job",
		"  runs-on: ubuntu-latest",
		"  env:",
		"    FORGE_CONTROL_PLANE_TOKEN: ${{ secrets.FORGE_CONTROL_PLANE_TOKEN }}",
		"    FORGE_VERSION: \"<version>\"      # the exact version of forge, e.g. 1.10.0",
		"  steps:",
		"    - uses: actions/checkout@v4     # for deploy/envs/" + env + ".yaml",
		"    - run: npm install -g \"@reliantlabs/forge@${FORGE_VERSION}\"",
		"    - run: forge release record --env " + env + " --version \"${{ github.ref_name }}\"",
		"    - run: forge obs check " + env + " --release \"${{ github.ref_name }}\" --wait",
	}
}
