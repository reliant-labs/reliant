package scaffold

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/generator"
	"github.com/reliant-labs/forge/internal/naming"
)

// printWorkerPlan is `forge scaffold worker --dry-run`'s report: every file
// the run would write or edit, in the order it would, and the generate run
// between them. It reads the same sources the real run decides from
// (generator.PlanWorkerFiles, the composition mode, main.go's cmd.Execute
// call) and writes nothing. The deploy/kcl step is described rather than
// predicted exactly: the real run decides it from a discovery of the worker
// it has just written.
func printWorkerPlan(cfg *config.ProjectConfig, root, name, kind, schedule string, noGenerate bool) {
	noun := "worker"
	if kind == "cron" {
		noun = fmt.Sprintf("cron worker (schedule %q)", schedule)
	}
	fmt.Printf("Would add %s '%s':\n", noun, name)

	plan := generator.PlanWorkerFiles(root, name, kind)
	for _, f := range plan.Files {
		fmt.Printf("   write  %s (owned)\n", f)
	}
	if plan.GoModRequire != "" {
		fmt.Printf("   edit   go.mod: go get %s\n", plan.GoModRequire)
	}

	if noGenerate {
		fmt.Println("   skip   `forge generate` (--no-generate)")
	} else {
		fmt.Println("   run    `forge generate` (bootstrap-only step preset)")
	}

	bin := binaryName(cfg, root)
	comp := config.ComponentConfig{Name: name, Kind: config.ComponentKindWorker}
	if kind == "cron" {
		comp.Kind = config.ComponentKindCron
	}
	if codegen.GraphComposition(root) {
		fmt.Printf("   •      no subcommand and no cmd/%s/main.go edit: the worker joins the composition graph on `forge generate`, and `%s server` runs it\n", bin, bin)
	} else {
		printWorkerCmdPlan(cfg, root, bin, name)
	}

	if codegen.RunByGraphRoot(root, comp) {
		fmt.Printf("   •      %s: no workload of its own (`%s server` runs it); an env not yet running the server root gets it bound\n",
			codegen.WorkloadsKCLRelPath, bin)
	} else {
		fmt.Printf("   edit   %s: a '%s' workload appended, and bound in each env, unless one is declared or another workload runs it (otherwise the stanza is printed, not written)\n",
			codegen.WorkloadsKCLRelPath, name)
	}
	fmt.Println("--dry-run: nothing was written.")
}

// printWorkerCmdPlan is the pre-graph half of the plan: the owned
// subcommand, its accessor binding, and the cmd/<bin>/main.go edit
// wireComponentIntoTree would make.
func printWorkerCmdPlan(cfg *config.ProjectConfig, root, bin, name string) {
	const group = "workers"
	sub := filepath.ToSlash(filepath.Join("cmd", bin, "cmd", group, name+".go"))
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(sub))); err == nil {
		fmt.Printf("   keep   %s (already exists: left untouched)\n", sub)
	} else {
		fmt.Printf("   write  %s (owned subcommand)\n", sub)
	}
	fmt.Printf("   write  %s (generated accessor binding)\n", filepath.ToSlash(codegen.ComponentAccessorPath(bin, group, name)))

	ctor := "New" + naming.ToPascalCase(name) + "Cmd"
	mainGo := "cmd/" + bin + "/main.go"
	switch codegen.PlanComponentWireIntoMain(root, bin, cfg.ModulePath, group, ctor) {
	case codegen.WireApplied:
		fmt.Printf("   edit   %s: append %s.%s to cmd.Execute(...) (and its import)\n", mainGo, group, ctor)
	case codegen.WireAlreadyWired:
		fmt.Printf("   keep   %s (%s.%s already wired)\n", mainGo, group, ctor)
	default:
		fmt.Printf("   •      %s: no cmd.Execute(...) call forge can append to; the line to add is printed instead\n", mainGo)
	}
}
