// File: internal/cli/lint/lint_component_drift.go
//
// component-drift — reports disagreement between what the project's CODE
// declares and what `deploy/kcl/workloads.k` declares.
//
// forge does not regenerate workloads.k. It is scaffolded once, appended to
// by `forge scaffold <kind>`, and owned by the project from then on — because
// deploy is where hyper-customization per environment lives, and a generator
// that rewrote it would overwrite exactly the edits it exists to enable.
//
// The cost of that choice is drift: a service can be added to the protos (or
// a worker package created by hand, or a component deleted) without the
// deploy declaration following. This lint is what pays that cost. It REPORTS,
// naming the component and printing the literal stanza to paste — it never
// writes.
//
// WARNING, NOT ERROR, and the asymmetry is deliberate:
//
//   - A component in the code with no entry here is usually an oversight, but
//     it is also how you legitimately ship a component NO environment
//     deploys — one still being built, or one deployed by something outside
//     forge entirely.
//   - An entry here naming no component in the code is usually stale, but it
//     is also how you legitimately declare infrastructure forge did not
//     generate: NATS, a cache, a third-party sidecar. Those have no Go
//     package to discover and MUST NOT be reported as errors.
//
// Neither direction can be distinguished from a deliberate choice by reading
// the tree, so neither fails a build. Forge notices; the human decides.

package lint

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/naming"
)

// componentDriftFinding is one disagreement between the code and the deploy
// declaration. Undeclared is true when the code has a workload workloads.k
// does not (the paste-this-stanza case); false when workloads.k names one
// the code does not.
type componentDriftFinding struct {
	Name       string
	Kind       string
	Undeclared bool
	Stanza     string
	// NoCommand is set, with Args, when the workload runs the project binary
	// with args selecting no command it has: a project composed with the
	// graph has one command per root and none per component, so a
	// scaffolded `args = ["<service>"]` crash-loops on "unknown command".
	NoCommand bool
	Args      []string
}

// ruleComponentDriftNoCommand is a workload whose args select no command of
// the project binary.
const ruleComponentDriftNoCommand = "component-drift/no-such-command"

// workloadNameInKCL matches a `name = "<x>"` field — the component-name
// declaration inside a typed literal. Anchored on the field rather than a
// bare substring so a name appearing in a command path or an image reference
// does not read as a declaration.
var workloadNameInKCL = regexp.MustCompile(`(?m)^\s*name\s*=\s*"([^"]+)"\s*$`)

// declaredWorkloadNames returns every name a workloads.k gives something: a
// component any of them names is not undeclared. It is loose on purpose, so
// it does not say which entries ARE workloads (a forge.BuildVariant has a
// name too); codegen.DeclaredWorkloads does.
//
// Docstrings and comments are stripped first (codegen.StripKCLProse — the
// same rule the append path's duplicate check uses), because the scaffolded
// workloads.k DOCUMENTS the shape it expects, including a worked example
// declaring `name = "nats"`. Without this, that example reads as a real
// component and the lint reports an orphan entry for something nobody
// declared. Prose that teaches the format must not be mistaken for the format.
func declaredWorkloadNames(src string) map[string]bool {
	out := map[string]bool{}
	for _, m := range workloadNameInKCL.FindAllStringSubmatch(codegen.StripKCLProse(src), -1) {
		out[m[1]] = true
	}
	return out
}

// runsBuiltinCommand reports whether a declared workload is one of the
// project binary's OWN commands — the scaffolded `db migrate up` job, an
// all-in-one `server` — rather than a
// component. Such a workload is neither a component nor drift: nothing in
// the code is missing, and nothing about it is stale.
func runsBuiltinCommand(w codegen.DeclaredWorkload, projectName string) bool {
	return codegen.ProjectBinaryRuns(projectName, w.BuildCmd) && codegen.RunsBuiltinSubcommand(w.Args)
}

// runsBinaryCommand reports whether w runs a command the project binary
// declares (codegen.BinaryCommandWords): its first arg is one of commands.
func runsBinaryCommand(w codegen.DeclaredWorkload, projectName string, commands map[string]bool) bool {
	return len(w.Args) > 0 && commands[w.Args[0]] && codegen.ProjectBinaryRuns(projectName, w.BuildCmd)
}

// servesAnyOf reports whether w's `serves` names a component the code has. A
// workload running several components through one subcommand is named for
// the process (`admin-api`), not for any one component, so it matches none
// by name — what it serves is what makes it current rather than stale.
func servesAnyOf(w codegen.DeclaredWorkload, inCode map[string]bool) bool {
	for name := range inCode {
		if w.ServesComponent(name) {
			return true
		}
	}
	return false
}

// runsOwnSubcommandOfAny reports whether w runs some component's own
// subcommand under a name of its own (`workspace-controller` running
// `workspace`): that workload is the component's declaration, not an orphan.
func runsOwnSubcommandOfAny(w codegen.DeclaredWorkload, projectName string, components []config.ComponentConfig) bool {
	for _, c := range components {
		if codegen.RunsOwnSubcommand(w, projectName, c) {
			return true
		}
	}
	return false
}

// builtArtifact reports whether w is only built (`runtime = forge.BuildOnly
// {}`: an image another tool deploys, a CLI's downloads, a desktop app).
// Nothing runs it, so no component need match it. One building a Go command
// the project no longer has is still stale.
func builtArtifact(projectDir string, w codegen.DeclaredWorkload) bool {
	if !w.BuildOnly {
		return false
	}
	if w.BuildCmd == "" {
		return true
	}
	_, err := os.Stat(filepath.Join(projectDir, filepath.FromSlash(w.BuildCmd)))
	return err == nil
}

// collectComponentDrift compares the project's discovered components against
// the names declared in deploy/kcl/workloads.k.
//
// A project with no workloads.k yields NO findings: that is a project whose
// deploy is not scaffolded (features.deploy off, or a CLI/library kind), and
// reporting every component as undeclared there would be noise.
//
// A declared workload is judged by what it RUNS. One that runs a built-in
// command of the project binary (runsBuiltinCommand) matches no component by
// design, so it is never reported as an orphan — which is what kept every
// fresh scaffold warning about its own `migrate` job. Likewise a component
// another workload runs (codegen.ServingWorkload: its `serves`, an
// all-in-one `server`, or its own subcommand under another name) is not
// undeclared, and a workload whose `serves` names a live component is not an
// orphan. Nor, in a project that runs a kind of component in processes it
// composes itself (codegen.ComposedProcesses — control-plane's `public-api`),
// is a component of that kind undeclared or such a process an orphan: that
// is the reading that makes `forge scaffold` declare nothing for it. And a
// workload that runs a command the project binary really has (ranger's
// hand-written `extproc`) declares that command; it is not an orphan. Nor is
// one bound to a composition root (`config_gen.root_of("worker")`, which
// fails the render when there is no such root), or one that is only built
// (builtArtifact).
func collectComponentDrift(projectDir string, cfg *config.ProjectConfig) ([]componentDriftFinding, error) {
	if cfg == nil {
		return nil, nil
	}
	path := filepath.Join(projectDir, codegen.WorkloadsKCLRelPath)
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	declared := declaredWorkloadNames(string(raw))
	runs := codegen.DeclaredWorkloads(string(raw))
	// A component and its workload match in any spelling: `engine_shadow`
	// is declared `name = "engine-shadow"` (codegen.WorkloadName).
	declaredAs := map[string]bool{}
	for name := range declared {
		declaredAs[naming.KCLIdentifier(name)] = true
	}

	inCode := map[string]bool{}
	// composedBy names the workloads ComposedProcesses reads as the
	// project's own composed processes: those are not orphans.
	composedBy := map[string]bool{}
	var findings []componentDriftFinding
	components := codegen.DiscoverProjectComponents(projectDir, cfg.Name)
	for _, c := range components {
		inCode[naming.KCLIdentifier(c.Name)] = true
		if declaredAs[naming.KCLIdentifier(c.Name)] {
			continue
		}
		// Run by the composition graph's `server` root, which every env
		// binds as its `_api`: there is no subcommand to declare it with.
		if codegen.RunByGraphRoot(projectDir, c) {
			continue
		}
		// Run by another workload's process — named in its `serves`, one
		// `server` that runs everything, or its own subcommand under
		// another name. Declaring it again would deploy it twice, so its
		// absence is not drift.
		if _, served := codegen.ServingWorkload(runs, cfg.Name, c); served {
			continue
		}
		// The project runs this kind in processes it composes itself
		// (control-plane's `public-api`), not one workload each — the same
		// reading that makes `forge scaffold` declare nothing for it.
		if composed := codegen.ComposedProcesses(runs, cfg.Name, components, c); len(composed) > 0 {
			for _, name := range composed {
				composedBy[name] = true
			}
			continue
		}
		findings = append(findings, componentDriftFinding{
			Name:       c.Name,
			Kind:       c.EffectiveKind(),
			Undeclared: true,
			Stanza:     codegen.WorkloadStanza(cfg.ModulePath, cfg.Name, c),
		})
	}

	// The other direction. Entries with no Go component behind them are
	// reported far more gently: declaring infrastructure forge never
	// generated is a SUPPORTED use of this file, not a mistake.
	//
	// A project with no Go at all (an Express app adopted in place: a
	// forge.yaml and deploy/kcl/, no go.mod) has no component for ANY entry
	// to match, so every workload read as an orphan (report e623e539). There
	// is no drift to report between Go and KCL when one side does not exist.
	//
	// A workload of the project binary whose first arg is a command the
	// binary really has (a hand-written cobra command in commands.go —
	// ranger's `extproc`) is that command's declaration, not an orphan:
	// the no-command check below reads the same words and finds it.
	commands := codegen.BinaryCommandWords(projectDir, cfg.Name)
	var orphans []string
	for name, w := range runs {
		if cfg.ModulePath == "" && !hasGoModule(projectDir) {
			break
		}
		if inCode[naming.KCLIdentifier(name)] {
			continue
		}
		if composedBy[name] {
			continue
		}
		if w.Root != "" || builtArtifact(projectDir, w) || runsBuiltinCommand(w, cfg.Name) || servesAnyOf(w, inCode) ||
			runsOwnSubcommandOfAny(w, cfg.Name, components) || runsBinaryCommand(w, cfg.Name, commands) {
			continue
		}
		orphans = append(orphans, name)
	}
	sort.Strings(orphans)
	for _, name := range orphans {
		findings = append(findings, componentDriftFinding{Name: name})
	}

	// A workload of the project binary whose args select no command the
	// binary has. Only a project composed with the graph is judged, and
	// only once its cmd tree is on disk: its commands are its roots, the
	// built-ins and its own (commands.go), all literal cobra `Use:` fields.
	// Only a top-level binding is judged, and not one bound to a root, whose
	// args are the root's.
	if len(commands) > 0 && codegen.GraphComposition(projectDir) {
		names := make([]string, 0, len(runs))
		for name := range runs {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			w := runs[name]
			if !w.TopLevel || w.Root != "" || !codegen.ProjectBinaryRuns(cfg.Name, w.BuildCmd) || len(w.Args) == 0 ||
				codegen.RunsBuiltinSubcommand(w.Args) || commands[w.Args[0]] {
				continue
			}
			findings = append(findings, componentDriftFinding{Name: name, NoCommand: true, Args: w.Args})
		}
	}
	return findings, nil
}

// collectComponentDriftJSON is the JSON arm. Every finding is a warning and
// the step never gates, matching text mode.
func collectComponentDriftJSON(rc *lintRunCtx) ([]lintJSONFinding, bool, error) {
	findings, err := collectComponentDrift(rc.cwd, rc.cfg)
	if err != nil {
		return nil, false, err
	}
	out := make([]lintJSONFinding, 0, len(findings))
	for _, f := range findings {
		if f.NoCommand {
			out = append(out, lintJSONFinding{
				File:     codegen.WorkloadsKCLRelPath,
				Severity: "warning",
				Rule:     ruleComponentDriftNoCommand,
				Message: fmt.Sprintf("workload %q runs `%s %s`, but the binary has no %q command: its commands are the roots of its composition graph "+
					"(cmd/%s/cmd/roots_gen.go), never one per service or worker, so the process exits \"unknown command\" wherever it is deployed",
					f.Name, rc.cfg.Name, strings.Join(f.Args, " "), f.Args[0], rc.cfg.Name),
				FixHint: "a service or worker the `server` root runs needs no workload of its own — every env runs it as `_api`: delete the declaration and its entry in ALL " +
					"(and any `wl." + naming.KCLIdentifier(f.Name) + "` binding). To run it as a process of its own, declare a `//forge:root " + f.Args[0] + "` struct in internal/app, " +
					"run `forge generate`, and bind the workload with `config_gen.root_of(\"" + f.Args[0] + "\")`",
			})
			continue
		}
		if !f.Undeclared {
			out = append(out, lintJSONFinding{
				File:     codegen.WorkloadsKCLRelPath,
				Severity: "warning",
				Rule:     "component-drift/orphan-entry",
				Message: fmt.Sprintf("%s declares %q, which no Go component matches",
					codegen.WorkloadsKCLRelPath, f.Name),
				FixHint: "expected if it is infrastructure forge did not generate; if its subcommand runs several components, list them in its `serves`; otherwise delete the entry",
			})
			continue
		}
		out = append(out, lintJSONFinding{
			File:     codegen.WorkloadsKCLRelPath,
			Severity: "warning",
			Rule:     "component-drift/undeclared-component",
			Message: fmt.Sprintf("%s %q has no entry in %s, so no environment deploys it. %s",
				f.Kind, f.Name, codegen.WorkloadsKCLRelPath, codegen.ServesHint(f.Name)),
			FixHint: strings.TrimRight(f.Stanza, "\n"),
		})
	}
	return out, false, nil
}
