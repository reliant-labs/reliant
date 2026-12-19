package generator

import (
	"fmt"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/templates"
)

// `forge project new --in-place --kind any` — every build unit of a
// polyglot repo (a Dockerfile'd API, a Supabase project, an iOS app, a web
// frontend …) declared as a forge workload, RECORD-ONLY in every env:
// forge.OnExternal with no hooks. The team's own pipeline keeps building and
// deploying each one; `forge release record` records what it shipped. forge
// builds only what declares a build (a Dockerfile), and only when asked (`forge
// env build` / a deploy). A unit with no Dockerfile (an iOS app, a functions
// bundle) has no build here: its workload records the version the pipeline
// shipped, and nothing claims forge builds its artifact. Like --kind app it writes forge.yaml and deploy/kcl and nothing
// else; the CLI detects the units (internal/cli/new_units_detect.go).

// AnySpec is what a --kind any project's forge files declare.
type AnySpec struct {
	ProjectName string
	// Envs are the envs the repo is deployed to, each a deploy/kcl/<env>/main.k.
	Envs  []string
	Units []AnyUnit
}

// AnyUnit is one build unit's workload.
type AnyUnit struct {
	// Name is the workload name (DNS label); Ident its KCL identifier.
	Name  string
	Ident string
	Kind  string
	// Build is the Dockerfile build, nil for a unit forge does not build.
	Build *AppBuild
	// Port is the port its Dockerfile EXPOSEs (0: none declared).
	Port int
	// Notes are `# check:` lines written above its declaration.
	Notes []string
	// Hooks are commented forge.OnExternal hook examples for its binding.
	Hooks []string
	// Preset is a commented forge.platforms binding for its deploy tool, ""
	// when forge has none.
	Preset string
}

// RenderAnyScaffold lays out a --kind any project's files: forge.yaml,
// deploy/kcl/kcl.mod (+ its lock), deploy/kcl/workloads.k and one main.k per
// env. It writes nothing (`--dry-run` prints them).
func RenderAnyScaffold(spec AnySpec, harness Harness) ([]AppFile, error) {
	cfg := config.ProjectConfig{Name: spec.ProjectName, ForgeVersion: buildinfo.Version()}
	if harness != "" {
		cfg.Harness = string(harness.Normalized())
	}
	data, err := yaml.Marshal(config.NormalizeForWrite(&cfg))
	if err != nil {
		return nil, fmt.Errorf("marshal project config: %w", err)
	}
	header := "# Forge project manifest — see https://github.com/reliant-labs/forge.\n" +
		"# A repo of build units in any language: deploy/kcl/ declares each one\n" +
		"# (workloads.k) and where it is deployed (<env>/main.k), record-only — your\n" +
		"# own pipeline deploys. No Go module, so no module_path. `forge skill load adopt`.\n\n"
	kclMod, err := templates.DeployTemplates().Render("kcl/kcl.mod.tmpl", struct{ ProjectName string }{spec.ProjectName})
	if err != nil {
		return nil, fmt.Errorf("render kcl.mod template: %w", err)
	}
	files := []AppFile{
		{"forge.yaml", append([]byte(header), data...)},
		{"deploy/kcl/kcl.mod", kclMod},
		{kclModLockPath, nil},
		{"deploy/kcl/workloads.k", []byte(anyWorkloadsK(spec))},
	}
	for _, env := range spec.Envs {
		files = append(files, AppFile{"deploy/kcl/" + env + "/main.k", []byte(anyEnvMainK(spec, env))})
	}
	return files, nil
}

// WriteAnyScaffold writes RenderAnyScaffold's files into dir (a staging
// directory the caller merges into the repo), its .gitignore block, and the
// harness's agent files when one was asked for.
func WriteAnyScaffold(dir string, spec AnySpec, harness Harness) error {
	files, err := RenderAnyScaffold(spec, harness)
	if err != nil {
		return err
	}
	return writeAdoptionFiles(dir, spec.ProjectName, files, harness)
}

func anyWorkloadsK(spec AnySpec) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\"\"\"What %s builds and ships, declared once. Each env's main.k binds it.\n\n", spec.ProjectName)
	b.WriteString("Written by `forge project new --in-place --kind any` from the build units it\n" +
		"found in this repo, and yours from here: forge never rewrites it. Every env\n" +
		"binds every workload RECORD-ONLY (forge.OnExternal with no hooks): your own\n" +
		"pipeline builds and deploys it, and `forge release record` records what it\n" +
		"shipped. forge builds only a workload with a `build` (a Dockerfile), and only\n" +
		"when asked. A `# check:` line is something it assumed; read each one.\n\"\"\"\n")
	b.WriteString("import forge\nimport forge.workloads as fw\n")
	for _, u := range spec.Units {
		b.WriteString("\n")
		for _, n := range u.Notes {
			fmt.Fprintf(&b, "# check: %s\n", n)
		}
		fmt.Fprintf(&b, "%s = fw.Workload {\n", u.Ident)
		fmt.Fprintf(&b, "    name = %s\n", kclStr(u.Name))
		fmt.Fprintf(&b, "    kind = %s\n", kclStr(u.Kind))
		if u.Build != nil {
			b.WriteString("    # check: the image your pipeline pushes, registry included (ghcr.io/<owner>/" + u.Name + "):\n" +
				"    # the placeholder host belongs to nobody, so nothing is pushed until you set it.\n")
			fmt.Fprintf(&b, "    image = %s\n", kclStr(codegen.ScaffoldPlaceholderRegistry+"/"+spec.ProjectName+"/"+u.Name))
			fmt.Fprintf(&b, "    build = %s\n", kclDockerBuild(*u.Build))
		}
		if u.Port > 0 {
			fmt.Fprintf(&b, "    ports = [fw.Port {name = \"http\", port = %d}]  # the Dockerfile's EXPOSE\n", u.Port)
		}
		b.WriteString("}\n")
	}
	return b.String()
}

func anyEnvMainK(spec AnySpec, env string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\"\"\"%s: every workload RECORD-ONLY (forge.OnExternal, no hooks).\n\n", env)
	fmt.Fprintf(&b, "Your own pipeline builds and deploys each one, as it does today. After it\n"+
		"ships, `forge release record --env %s --version \"$VERSION\"` records the\n"+
		"release, and `forge obs check %s --release \"$VERSION\"` judges it once the app\n"+
		"sends telemetry. forge deploys nothing here until a workload's binding gets\n"+
		"hooks (`forge skill load deploy/external`): with a `deploy` hook, `forge env\n"+
		"deploy %s` builds what has a build, then runs your tool with the frozen digest.\n\"\"\"\n", env, env, env)
	b.WriteString("import forge\nimport ..workloads as wl\n\n")
	b.WriteString("_bundle = forge.Bundle {\n")
	fmt.Fprintf(&b, "    project = %s\n    workloads = [\n", kclStr(spec.ProjectName))
	for _, u := range spec.Units {
		for _, h := range u.Hooks {
			fmt.Fprintf(&b, "        # forge runs its deploy once you give it hooks, e.g. forge.OnExternal {%s}\n", h)
		}
		if u.Preset != "" {
			fmt.Fprintf(&b, "        # or the preset for its tool: runtime = %s\n", u.Preset)
		}
		fmt.Fprintf(&b, "        wl.%s | {runtime = forge.OnExternal {}}\n", u.Ident)
	}
	b.WriteString("    ]\n}\noutput = forge.render(_bundle)\n")
	return b.String()
}
