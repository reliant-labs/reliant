package lint

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/generator"
)

// scaffoldedWorkloadsProject writes the workloads.k a fresh project is born
// with — through the scaffolder itself, so the test tracks what forge really
// emits — and returns the project dir. hasFrontend adds the idp-provision job.
func scaffoldedWorkloadsProject(t *testing.T, name string, hasFrontend bool) string {
	t.Helper()
	dir := t.TempDir()
	if err := generator.ScaffoldWorkloadsKCL(dir, "github.com/acme/"+name, name, nil, hasFrontend); err != nil {
		t.Fatalf("ScaffoldWorkloadsKCL: %v", err)
	}
	// A Go project: the orphan direction judges only a project with Go code
	// for its workloads to match.
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module github.com/acme/"+name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func orphanNames(findings []componentDriftFinding) []string {
	var out []string
	for _, f := range findings {
		if !f.Undeclared && !f.NoCommand {
			out = append(out, f.Name)
		}
	}
	sort.Strings(out)
	return out
}

// TestComponentDrift_ScaffoldedJobsAreNotOrphans: a freshly scaffolded
// project declares `migrate` (`db migrate up`) and, with a frontend,
// `idp-provision` (`auth idp-provision`). Both run built-in subcommands of
// the project binary, not components, so neither is drift. Before this, every
// `forge project new` linted with a warning about its own migrate job.
func TestComponentDrift_ScaffoldedJobsAreNotOrphans(t *testing.T) {
	for _, hasFrontend := range []bool{false, true} {
		dir := scaffoldedWorkloadsProject(t, "demo", hasFrontend)
		findings, err := collectComponentDrift(dir, &config.ProjectConfig{Name: "demo"})
		if err != nil {
			t.Fatal(err)
		}
		if len(findings) != 0 {
			t.Errorf("hasFrontend=%v: fresh scaffold drift findings = %+v, want none", hasFrontend, findings)
		}
	}
}

// TestComponentDrift_GenuineOrphansStillWarn: the exemption is judged by what
// a workload RUNS, not its name. A project-binary workload selecting a
// component subcommand that no longer exists is stale; a workload named
// `migrate` that runs something else is not exempted by its name; and a
// built-in subcommand of a DIFFERENT binary is not the project's own command.
func TestComponentDrift_GenuineOrphansStillWarn(t *testing.T) {
	dir := scaffoldedWorkloadsProject(t, "demo", false)
	path := filepath.Join(dir, codegen.WorkloadsKCLRelPath)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	extra := `
billing = fw.Workload {
    name = "billing"
    kind = "service"
    build = forge.GoBuild {cmd = "./cmd/demo", output_name = "demo"}
    args = ["billing"]
}

legacy_migrate = fw.Workload {
    name = "legacy-migrate"
    kind = "job"
    build = forge.GoBuild {cmd = "./cmd/demo", output_name = "demo"}
    args = ["migrate-legacy"]
}

other_db = fw.Workload {
    name = "other-db"
    kind = "job"
    build = forge.GoBuild {cmd = "./cmd/other", output_name = "other"}
    args = ["db", "migrate", "up"]
}

all_in_one = fw.Workload {
    name = "all-in-one"
    kind = "service"
    build = forge.GoBuild {cmd = "./cmd/demo", output_name = "demo"}
    args = ["server"]
}
`
	if err := os.WriteFile(path, append(raw, []byte(extra)...), 0o644); err != nil {
		t.Fatal(err)
	}
	findings, err := collectComponentDrift(dir, &config.ProjectConfig{Name: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(orphanNames(findings), ",")
	if want := "billing,legacy-migrate,other-db"; got != want {
		t.Errorf("orphan entries = %q, want %q (migrate and the all-in-one server run built-ins; the rest are drift)", got, want)
	}
}

// withLegacyComposition gives the project an internal/app on the legacy
// composition (an owned `type Infra struct`), whose binary has a subcommand
// per component — the shape the per-component workload tests model. Without
// it a fixture composes with the graph, which has none (RunByGraphRoot).
func withLegacyComposition(t *testing.T, dir string) {
	t.Helper()
	app := filepath.Join(dir, "internal", "app")
	if err := os.MkdirAll(app, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "compose.go"), []byte("package app\n\ntype Infra struct{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// withCmdTree writes a cmd/<bin>/cmd tree declaring the given top-level
// commands, as roots_gen.go and commands.go do.
func withCmdTree(t *testing.T, dir, bin string, uses ...string) {
	t.Helper()
	tree := filepath.Join(dir, "cmd", bin, "cmd")
	if err := os.MkdirAll(tree, 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString("package cmd\n\nimport \"github.com/spf13/cobra\"\n\nvar cmds = []*cobra.Command{\n")
	for _, u := range uses {
		b.WriteString("\t{\n\t\tUse:   \"" + u + "\",\n\t},\n")
	}
	b.WriteString("}\n\n// An example is not a command:\n//\tUse: \"orders\",\n")
	if err := os.WriteFile(filepath.Join(tree, "roots_gen.go"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestComponentDrift_GraphServicesNeedNoWorkload: on the composition graph
// the binary has no command per service or worker — `server` runs them all,
// as every env's `_api` — so none is undeclared, and a stale per-service
// workload (what `forge project new --service orders` used to scaffold,
// `args = ["orders"]`) is reported as running a command the binary does not
// have: its pod crash-loops on "unknown command orders". A user command
// (commands.go) and a root of the project's own are commands.
func TestComponentDrift_GraphServicesNeedNoWorkload(t *testing.T) {
	dir := scaffoldedWorkloadsProject(t, "demo", false)
	withWorkers(t, dir, "reaper")
	withCmdTree(t, dir, "demo", "server", "version", "db", "report <month>", "billing")
	appendWorkloads(t, dir, `
_demo_build = forge.GoBuild {cmd = "./cmd/demo", output_name = "demo"}

reaper = fw.Workload {
    name = "reaper"
    kind = "worker"
    build = _demo_build
    args = ["reaper"]
}

report = fw.Workload {
    name = "report"
    kind = "job"
    build = _demo_build
    args = ["report", "2026-10"]
}

billing = fw.Workload {
    name = "billing"
    kind = "service"
    build = _demo_build
    args = ["billing"]
}
`)
	rc := &lintRunCtx{cwd: dir, cfg: &config.ProjectConfig{Name: "demo"}}
	findings, err := collectComponentDrift(rc.cwd, rc.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := undeclaredNames(findings); len(got) != 0 {
		t.Errorf("undeclared = %v, want none (the server root runs every worker)", got)
	}
	var noCommand []string
	for _, f := range findings {
		if f.NoCommand {
			noCommand = append(noCommand, f.Name)
		}
	}
	if got := strings.Join(noCommand, ","); got != "reaper" {
		t.Errorf("no-such-command = %q, want only reaper (report and billing are commands of the binary)", got)
	}
	out, _, err := collectComponentDriftJSON(rc)
	if err != nil {
		t.Fatal(err)
	}
	var hit *lintJSONFinding
	for i := range out {
		if out[i].Rule == ruleComponentDriftNoCommand {
			hit = &out[i]
		}
	}
	if hit == nil || !strings.Contains(hit.Message, `no "reaper" command`) || !strings.Contains(hit.FixHint, "//forge:root reaper") {
		t.Errorf("no-such-command finding = %+v, want one naming the missing command and the root that would add it", hit)
	}
}

// TestComponentDrift_AHandWrittenCommandsWorkloadIsNotAnOrphan: ranger's
// `extproc` is a cobra command it wrote itself (cmd/ranger/cmd/extproc.go,
// listed in commands.go), deployed as `args = ["extproc"]` of the project
// binary. No Go component is named extproc, so the orphan direction reported
// it as matching none while the no-command check, reading the binary's
// commands, accepted it: the two checks of one lint contradicted each other.
// A workload whose first arg names no command still warns, on both
// compositions.
func TestComponentDrift_AHandWrittenCommandsWorkloadIsNotAnOrphan(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		dir := scaffoldedWorkloadsProject(t, "demo", false)
		if legacy {
			withLegacyComposition(t, dir)
		}
		withCmdTree(t, dir, "demo", "server", "version", "db")
		ext := filepath.Join(dir, "cmd", "demo", "cmd", "extproc.go")
		if err := os.WriteFile(ext, []byte("package cmd\n\nimport \"github.com/spf13/cobra\"\n\nfunc newExtprocCmd() *cobra.Command {\n\treturn &cobra.Command{\n\t\tUse:   \"extproc\",\n\t\tShort: \"Run the Envoy ext_proc server\",\n\t}\n}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		appendWorkloads(t, dir, `
_demo_build = forge.GoBuild {cmd = "./cmd/demo", output_name = "demo"}

extproc = fw.Workload {
    name = "extproc"
    kind = "service"
    build = _demo_build
    args = ["extproc"]
}

stale = fw.Workload {
    name = "stale"
    kind = "service"
    build = _demo_build
    args = ["gone"]
}
`)
		findings, err := collectComponentDrift(dir, &config.ProjectConfig{Name: "demo"})
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range findings {
			if f.Name == "extproc" {
				t.Errorf("legacy=%v: extproc runs a command of the binary, got %+v", legacy, f)
			}
		}
		if got := strings.Join(orphanNames(findings), ","); got != "stale" {
			t.Errorf("legacy=%v: orphans = %q, want only stale (its args name no command)", legacy, got)
		}
	}
}

// withWorkers adds one discoverable worker package per name — discovery
// counts any internal/workers/<name> holding a non-test Go file.
func withWorkers(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, n := range names {
		pkg := filepath.Join(dir, "internal", "workers", n)
		if err := os.MkdirAll(pkg, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pkg, "worker.go"), []byte("package "+n+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func appendWorkloads(t *testing.T, dir, extra string) {
	t.Helper()
	path := filepath.Join(dir, codegen.WorkloadsKCLRelPath)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(raw, []byte(extra)...), 0o644); err != nil {
		t.Fatal(err)
	}
}

func undeclaredNames(findings []componentDriftFinding) []string {
	var out []string
	for _, f := range findings {
		if f.Undeclared {
			out = append(out, f.Name)
		}
	}
	sort.Strings(out)
	return out
}

// TestComponentDrift_ServedComponentsAreDeclared: a component run by a
// workload that names it in `serves` — control-plane's in-binary admin
// services, served by `admin-api` — is deployed, so it is not reported
// undeclared, and the grouping workload is not an orphan just because its
// name is the process's rather than a component's. A component nothing
// serves still warns. Before `serves`, every one of these warned, with no way
// to say why that was fine.
func TestComponentDrift_ServedComponentsAreDeclared(t *testing.T) {
	dir := scaffoldedWorkloadsProject(t, "demo", false)
	withLegacyComposition(t, dir)
	withWorkers(t, dir, "reaper", "billing_sweep", "forgotten")
	appendWorkloads(t, dir, `
_demo_build = forge.GoBuild {cmd = "./cmd/demo", output_name = "demo"}

background = fw.Workload {
    name = "background"
    kind = "worker"
    build = _demo_build
    args = ["workers"]
    serves = [
        "reaper",
        "billing-sweep",  # kebab spelling of billing_sweep
    ]
}
`)
	findings, err := collectComponentDrift(dir, &config.ProjectConfig{Name: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(undeclaredNames(findings), ","); got != "forgotten" {
		t.Errorf("undeclared = %q, want only %q", got, "forgotten")
	}
	if got := orphanNames(findings); len(got) != 0 {
		t.Errorf("orphans = %v, want none (background serves live components)", got)
	}
}

// TestComponentDrift_AMultiWordComponentMatchesItsWorkload: a worker named
// like a Go package (`billing_sweep`) is declared the way scaffold declares
// it, as the DNS-1123 label `billing-sweep` (codegen.WorkloadName). The two
// spellings are one workload: neither undeclared nor an orphan.
func TestComponentDrift_AMultiWordComponentMatchesItsWorkload(t *testing.T) {
	dir := scaffoldedWorkloadsProject(t, "demo", false)
	withLegacyComposition(t, dir)
	withWorkers(t, dir, "billing_sweep")
	appendWorkloads(t, dir, codegen.WorkloadStanza("github.com/acme/demo", "demo",
		config.ComponentConfig{Name: "billing_sweep", Kind: config.ComponentKindWorker}))
	findings, err := collectComponentDrift(dir, &config.ProjectConfig{Name: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 0 {
		t.Errorf("findings = %+v, want none", findings)
	}
}

// TestComponentDrift_AllInOneServerDeclaresEverything: a project deploying
// its binary's `server` command runs every service, worker and operator in
// that one process, so no component of it is undeclared.
func TestComponentDrift_AllInOneServerDeclaresEverything(t *testing.T) {
	dir := scaffoldedWorkloadsProject(t, "demo", false)
	withWorkers(t, dir, "reaper", "billing_sweep")
	appendWorkloads(t, dir, `
app = fw.Workload {
    name = "app"
    build = forge.GoBuild {cmd = "./cmd/demo", output_name = "demo"}
    args = ["server"]
}
`)
	findings, err := collectComponentDrift(dir, &config.ProjectConfig{Name: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 0 {
		t.Errorf("findings = %+v, want none", findings)
	}
}

// TestComponentDrift_UndeclaredSaysHowToMarkServed: the warning names the
// `serves` alternative, because "add a workload" is the wrong fix for a
// component another process already runs.
func TestComponentDrift_UndeclaredSaysHowToMarkServed(t *testing.T) {
	dir := scaffoldedWorkloadsProject(t, "demo", false)
	withLegacyComposition(t, dir)
	withWorkers(t, dir, "reaper")
	rc := &lintRunCtx{cwd: dir, cfg: &config.ProjectConfig{Name: "demo"}}
	out, _, err := collectComponentDriftJSON(rc)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || !strings.Contains(out[0].Message, "`serves`") || !strings.Contains(out[0].Message, `"reaper"`) {
		t.Errorf("findings = %+v, want one naming the serves list for reaper", out)
	}
}

// TestComponentDrift_ComposedProcessesDeclareTheirKind: control-plane's
// shape. Its workers all run in `workers`, a process it composes itself, and
// its operator runs through its own subcommand under a process name. Neither
// is drift — `forge scaffold` reads the file the same way and declares no
// workload for them — and neither process is an orphan. A worker with a
// workload of its own, and a job on a subcommand of its own making, are
// judged as before.
func TestComponentDrift_ComposedProcessesDeclareTheirKind(t *testing.T) {
	dir := scaffoldedWorkloadsProject(t, "demo", false)
	withLegacyComposition(t, dir)
	withWorkers(t, dir, "reaper", "billing_sweep", "sweeper", "spend_snapshot")
	appendWorkloads(t, dir, `
_demo_build = forge.GoBuild {cmd = "./cmd/demo", output_name = "demo"}

background = fw.Workload {
    name = "demo-workers"
    kind = "worker"
    build = _demo_build
    args = ["workers"]
}

spend = fw.Workload {
    name = "spend-snapshotter"
    kind = "worker"
    build = _demo_build
    args = ["spend_snapshot"]
}

prune = fw.Workload {
    name = "prune"
    kind = "job"
    build = _demo_build
    args = ["cloudsql", "prune-backups"]
}
`)
	findings, err := collectComponentDrift(dir, &config.ProjectConfig{Name: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	if got := undeclaredNames(findings); len(got) != 0 {
		t.Errorf("undeclared = %v, want none (reaper, billing_sweep and sweeper run in demo-workers, spend_snapshot in its own subcommand)", got)
	}
	if got := strings.Join(orphanNames(findings), ","); got != "prune" {
		t.Errorf("orphans = %q, want only prune (demo-workers is the project's process, spend-snapshotter runs spend_snapshot)", got)
	}
}

// TestComponentDrift_RootsAndBuildsAreNotOrphans: reliant's workloads.k binds
// its processes to composition roots, two of them through a schema derived
// from fw.Workload, and declares what it only builds: images, a CLI with
// build variants, a desktop app. None is stale, a build variant is not a
// workload at all, and none is reported as running a missing command. A
// build of a Go command that is gone, and an unmatched workload, still warn.
func TestComponentDrift_RootsAndBuildsAreNotOrphans(t *testing.T) {
	dir := scaffoldedWorkloadsProject(t, "demo", false)
	withWorkers(t, dir, "billing")
	withCmdTree(t, dir, "demo", "server", "version", "db")
	appendWorkloads(t, dir, `
_demo_build = forge.GoBuild {cmd = "./cmd/demo", output_name = "demo"}

schema APIServerWorkload(fw.Workload):
    check:
        name, "no name"

api_server = APIServerWorkload {
    name = "demo-api-server"
    kind = "service"
    build = _demo_build
    serves = ["billing"]
} | _pod | config_gen.root_of("api")

temporal_worker = fw.Workload {
    name = "demo-temporal-worker"
    kind = "worker"
    build = _demo_build
} | _pod | config_gen.root_of("worker")

edge = APIServerWorkload {
    name = "demo-edge"
    build = _demo_build
    args = ["edge"]
}

image = fw.Workload {
    name = "demo-image"
    kind = "tool"
    runtime = forge.BuildOnly {}
    build = image_build({})
}

variants = lambda -> [forge.BuildVariant] {
    [forge.BuildVariant {
        name = "${p[0]}-${p[1]}"
        goos = p[0]
    } for p in _PLATFORMS]
}

cli = fw.Workload {
    name = "demo-cli"
    kind = "tool"
    runtime = forge.BuildOnly {build_variants = variants()}
    build = forge.GoBuild {cmd = "./cmd/demo"}
}

gone_cli = fw.Workload {
    name = "gone-cli"
    kind = "tool"
    runtime = forge.BuildOnly {}
    build = forge.GoBuild {cmd = "./cmd/gone"}
}
`)
	findings, err := collectComponentDrift(dir, &config.ProjectConfig{Name: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(orphanNames(findings), ","); got != "demo-edge,gone-cli" {
		t.Errorf("orphans = %q, want only demo-edge (nothing runs or matches it) and gone-cli (its command is gone)", got)
	}
	for _, f := range findings {
		if f.NoCommand || f.Undeclared {
			t.Errorf("unexpected finding %+v", f)
		}
	}
}

// TestComponentDrift_AOneLineCommandInALambda: control-plane declares a job
// inside a lambda that runs `dbrole`, a command written on one line. A
// commented-out command is still none.
func TestComponentDrift_AOneLineCommandInALambda(t *testing.T) {
	dir := scaffoldedWorkloadsProject(t, "demo", false)
	withCmdTree(t, dir, "demo", "server", "version", "db")
	src := "package cmd\n\nimport \"github.com/spf13/cobra\"\n\nfunc newDBRoleCmd() *cobra.Command {\n" +
		"\t// return &cobra.Command{Use: \"gone\"}\n\tparent := &cobra.Command{Use: \"dbrole\", Short: \"roles\"}\n\treturn parent\n}\n"
	if err := os.WriteFile(filepath.Join(dir, "cmd", "demo", "cmd", "dbrole.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	appendWorkloads(t, dir, `
_demo_build = forge.GoBuild {cmd = "./cmd/demo", output_name = "demo"}

eraser = lambda remove: bool -> fw.Workload {
    fw.Workload {
        name = "dbrole-eraser"
        kind = "job"
        build = _demo_build
        args = ["dbrole", "eraser"] + (["--remove"] if remove else [])
    }
}

stale = lambda -> fw.Workload {
    fw.Workload {
        name = "stale"
        kind = "job"
        build = _demo_build
        args = ["gone"]
    }
}
`)
	findings, err := collectComponentDrift(dir, &config.ProjectConfig{Name: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(orphanNames(findings), ","); got != "stale" {
		t.Errorf("orphans = %q, want only stale (dbrole is a command of the binary)", got)
	}
	for _, f := range findings {
		if f.NoCommand {
			t.Errorf("a workload inside a lambda is reported as running no command: %+v", f)
		}
	}
}

// TestComponentDrift_NoGoProjectHasNoOrphans: a project adopted in place with
// no Go (an Express app: forge.yaml, deploy/kcl/, no go.mod, no module_path)
// has no component for any workload to match, so none is drift (report
// e623e539). The same workloads.k in a Go project still reports them.
func TestComponentDrift_NoGoProjectHasNoOrphans(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, codegen.WorkloadsKCLRelPath)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`import forge
import forge.workloads as fw

api = fw.Workload {
    name = "api"
    kind = "service"
    image = "realworld"
    build = forge.DockerBuild {dockerfile = "Dockerfile"}
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &config.ProjectConfig{Name: "realworld"}
	findings, err := collectComponentDrift(dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 0 {
		t.Errorf("a project with no Go reported drift: %+v", findings)
	}
	cfg.ModulePath = "github.com/acme/realworld"
	if findings, _ := collectComponentDrift(dir, cfg); len(orphanNames(findings)) != 1 {
		t.Errorf("a Go project's unmatched workload is still an orphan, got %+v", findings)
	}
}
