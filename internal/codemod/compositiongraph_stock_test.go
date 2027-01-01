package codemod

import (
	"strings"
	"testing"
)

// control-plane's two hidden commands: children its workers exec, not
// processes that call Serve.
const (
	sandboxCmd = `package workers

import (
	"os"

	"github.com/spf13/cobra"

	"example.com/app/cmd/app/cmd"
)

// NewScanSandboxCmd is the hidden exec wrapper the scanner runs through.
func NewScanSandboxCmd(cmd.Deps) *cobra.Command {
	return &cobra.Command{
		Use:                scan.SandboxCommand + " -- <program> [args…]",
		Short:              "Exec a program with no network",
		Hidden:             true,
		DisableFlagParsing: true,
		Run: func(_ *cobra.Command, args []string) {
			os.Exit(scan.RunSandbox(args))
		},
	}
}
`
	parseCmd = `package workers

import (
	"os"

	"github.com/spf13/cobra"

	"example.com/app/cmd/app/cmd"
)

// NewParseCmd is the hidden child a document is parsed in.
func NewParseCmd(cmd.Deps) *cobra.Command {
	return &cobra.Command{
		Use:    "parse",
		Short:  "Parse one document from stdin",
		Hidden: true,
		Run: func(*cobra.Command, []string) {
			os.Exit(parse.Run(os.Stdin, os.Stdout))
		},
	}
}
`
)

// planned runs the codemod as a dry run and returns what it refuses.
func planned(t *testing.T, dir string) (Report, string) {
	t.Helper()
	rep, err := runCompositionGraph(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return rep, strings.Join(rep.Blocked, "\n")
}

// A command forge did not scaffold is never retired: it is listed with its
// file:line, and nothing is written.
func TestCompositionGraph_RetiresOnlyForgesOwnCommands(t *testing.T) {
	const dirRel = "cmd/app/cmd/"
	for name, tc := range map[string]struct {
		change func(t *testing.T, dir string)
		want   string
	}{
		"hidden command, returned directly": {func(t *testing.T, dir string) {
			writeApp(t, dir, dirRel+"workers/scan_sandbox.go", sandboxCmd)
		}, dirRel + "workers/scan_sandbox.go:12: NewScanSandboxCmd is not the per-component subcommand forge scaffolded"},
		"hidden command with a literal name": {func(t *testing.T, dir string) {
			writeApp(t, dir, dirRel+"workers/parse.go", parseCmd)
		}, dirRel + "workers/parse.go:12: NewParseCmd is not the per-component subcommand forge scaffolded"},
		"a flag added": {func(t *testing.T, dir string) {
			editFile(t, dir, dirRel+"workers/ticker.go", "\tconfig.RegisterFlags(c)\n", "\tconfig.RegisterFlags(c)\n\tc.Flags().Bool(\"once\", false, \"tick once\")\n")
		}, "NewTickerCmd is not"},
		"hidden": {func(t *testing.T, dir string) {
			editFile(t, dir, dirRel+"workers/ticker.go", "\t\tUse:   \"ticker\",\n", "\t\tUse:   \"ticker\",\n\t\tHidden: true,\n")
		}, "NewTickerCmd is not"},
		"other help text": {func(t *testing.T, dir string) {
			editFile(t, dir, dirRel+"services/tasks.go", "Run only the tasks service\"", "Run the tasks API\"")
		}, "NewTasksCmd is not"},
		"a call before the return": {func(t *testing.T, dir string) {
			editFile(t, dir, dirRel+"workers/ticker.go", "\treturn c\n", "\treturn traced(c)\n")
		}, "NewTickerCmd is not"},
		"a call in its spec's list": {func(t *testing.T, dir string) {
			editFile(t, dir, dirRel+"workers/ticker.go", "{ return []serverkit.Worker{c.WorkerTicker()} }", "{ _ = warm(c); return []serverkit.Worker{c.WorkerTicker()} }")
		}, "is not a plain list of (*Components) accessors"},
		"another bag's worker in its spec": {func(t *testing.T, dir string) {
			editFile(t, dir, dirRel+"workers/ticker.go", "{c.WorkerTicker()}", "{other.WorkerTicker()}")
		}, "is not a plain list of (*Components) accessors"},
		"a helper beside a stock command": {func(t *testing.T, dir string) {
			editFile(t, dir, dirRel+"workers/ticker.go", "\tconfig.RegisterFlags(c)\n\treturn c\n}\n", "\tconfig.RegisterFlags(c)\n\treturn c\n}\n\nfunc init() { warm() }\n")
		}, "init: the per-component subcommands are retired"},
		"a side-effect import": {func(t *testing.T, dir string) {
			editFile(t, dir, dirRel+"workers/register.go", "package workers\n", "package workers\n\nimport _ \"example.com/app/internal/metrics\"\n")
		}, "example.com/app/internal/metrics is imported for its side effects"},
		"a flag on server": {func(t *testing.T, dir string) {
			editFile(t, dir, dirRel+"server.go", "\treturn cmd\n", "\tcmd.Flags().Bool(\"drain\", false, \"\")\n\treturn cmd\n")
		}, dirRel + "server.go:"},
		"a command of main.go's own": {func(t *testing.T, dir string) {
			editFile(t, dir, "cmd/app/main.go", "\t\tworkers.NewTickerCmd,\n", "\t\tworkers.NewTickerCmd,\n\t\tnewReportCmd,\n")
		}, "main.go hands cmd.Execute newReportCmd"},
		"a loop of root.go's own": {func(t *testing.T, dir string) {
			editFile(t, dir, dirRel+"root.go", "\tfor _, f := range groupCmds {\n", "\tfor _, f := range groupCmds {\n\t\taudit(f)\n")
		}, "this loop does more than add each group command"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := copyLegacy(t)
			tc.change(t, dir)
			before := snapshot(t, dir)
			rep, err := runCompositionGraph(dir, Options{Write: true})
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(rep.Blocked, "\n"); len(rep.Blocked) != 1 || !strings.Contains(got, tc.want) {
				t.Errorf("Blocked = %q, want one naming %q", got, tc.want)
			}
			after := snapshot(t, dir)
			for rel, b := range before {
				if after[rel] != b {
					t.Errorf("a refused conversion touched %s", rel)
				}
			}
		})
	}
}

// Every vintage of a command forge wrote is still forge's, however it is laid
// out or commented.
func TestCompositionGraph_RetiresEveryVintageOfAStockCommand(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, dir string){
		"as scaffolded": func(*testing.T, string) {},
		"the generated accessor": func(t *testing.T, dir string) {
			editFile(t, dir, "cmd/app/cmd/workers/ticker.go", "c.WorkerTicker()", "workerTicker(c)")
			writeGenerated(t, dir, "cmd/app/cmd/workers/ticker_accessor_gen.go", "package workers\n\nvar workerTicker = (*app.Components).WorkerTicker\n")
		},
		"the mount method": func(t *testing.T, dir string) {
			editFile(t, dir, "cmd/app/cmd/services/tasks.go", "mountTasks}", "(*app.Components).MountTasks}")
		},
		"a comment and another layout": func(t *testing.T, dir string) {
			editFile(t, dir, "cmd/app/cmd/workers/ticker.go", "\tconfig.RegisterFlags(c)\n", "\t// The config flags.\n\n\tconfig.RegisterFlags(\n\t\tc,\n\t)\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := copyLegacy(t)
			change(t, dir)
			rep, blocked := planned(t, dir)
			if blocked != "" {
				t.Fatalf("blocked:\n%s", blocked)
			}
			if got := strings.Join(rep.Rewrites, "\n"); !strings.Contains(got, "delete cmd/app/cmd/workers/ticker.go") || !strings.Contains(got, "delete cmd/app/cmd/services/tasks.go") {
				t.Errorf("the stock commands were not retired:\n%s", got)
			}
		})
	}
}

// The files the codemod deletes or re-scaffolds elsewhere are held to the same
// rule: an edit forge's text does not have is listed, not dropped.
func TestCompositionGraph_AnEditInARetiredFileIsListed(t *testing.T) {
	const app = "internal/app/"
	for name, tc := range map[string]struct {
		rel, old, new, want string
	}{
		"OpenInfra does more":         {app + "providers.go", "\treturn infra, nil\n", "\tregisterMetrics(db)\n\treturn infra, nil\n", "OpenInfra is not as forge scaffolded it"},
		"the HTTP client's timeout":   {app + "providers.go", "30 * time.Second", "5 * time.Second", "(Infra).DefaultClient is not as"},
		"the pool":                    {app + "providers.go", "\treturn serverkit.OpenDB(", "\tdsn = withRole(dsn)\n\treturn serverkit.OpenDB(", "openDatabase is not as"},
		"another driver":              {app + "providers.go", "\t_ \"github.com/jackc/pgx/v5/stdlib\"\n", "\t_ \"github.com/jackc/pgx/v5/stdlib\"\n\t_ \"modernc.org/sqlite\"\n", "modernc.org/sqlite is imported for its side effects"},
		"a type grouped with Infra":   {app + "providers.go", "type Infra struct {", "type (\n\tPool struct{}\n)\n\ntype Infra struct {", "type Pool"},
		"AllWorkers does more":        {app + "lifecycle.go", "\treturn []serverkit.Worker{\n", "\twarm(c)\n\treturn []serverkit.Worker{\n", "(Components).AllWorkers is supervision forge did not scaffold"},
		"another component's worker":  {app + "lifecycle.go", "WrapWorker(\"ticker\", c.Ticker)", "WrapWorker(\"ticker\", c.Slow)", "(Components).WorkerTicker is supervision"},
		"HasOperators":                {app + "lifecycle.go", "return len(c.AllOperators()) > 0", "return enabled && len(c.AllOperators()) > 0", "HasOperators is supervision"},
		"RunOperators does more":      {app + "lifecycle.go", "\tcontrollers := make(", "\tlogger.Info(\"operators\")\n\tcontrollers := make(", "RunOperators is supervision"},
		"a guard that does more":      {app + "compose.go", "\t\treturn nil, fmt.Errorf(\"construct Tasks: %w\", err)\n", "\t\treport(err)\n\t\treturn nil, fmt.Errorf(\"construct Tasks: %w\", err)\n", "NewComponents: `if err != nil {"},
		"a var that runs code":        {app + "compose.go", "var _ = slog.LevelInfo\n", "var _ = register()\n", "`var _ = register()` runs code"},
		"an edited generated file":    {app + "mounts_services_gen.go", "\npackage app\n", "\npackage app\n\nfunc mine() {}\n", "mounts_services_gen.go:1: the graph retires this path, and the file is not a forge render"},
		"an edited generated command": {"cmd/app/cmd/services/tasks_mount_gen.go", "\npackage services\n", "\npackage services\n\nfunc mine() {}\n", "tasks_mount_gen.go:1: the graph retires this path"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := copyLegacy(t)
			editFile(t, dir, tc.rel, tc.old, tc.new)
			if _, blocked := planned(t, dir); !strings.Contains(blocked, tc.want) {
				t.Errorf("Blocked lacks %q:\n%s", tc.want, blocked)
			}
		})
	}
}

// A type sharing a declaration with Infra is named with it, so it cannot go
// with it.
func TestCompositionGraph_GroupedDeclarationIsNotTakenForItsFirstName(t *testing.T) {
	dir := copyLegacy(t)
	editFile(t, dir, "internal/app/lifecycle.go", "type operatorMarker struct{ name string }\n", "type (\n\toperatorMarker struct{ name string }\n\tBudget         struct{ cents int }\n)\n")
	if _, blocked := planned(t, dir); !strings.Contains(blocked, "type operatorMarker, Budget is supervision") {
		t.Errorf("Budget would go with operatorMarker:\n%s", blocked)
	}
}

// A wrapper the author put around a component survives a compose.go whose Deps
// are all conventional.
func TestCompositionGraph_AWrapperIsCarriedOver(t *testing.T) {
	dir := copyLegacy(t)
	editFile(t, dir, "internal/app/compose.go", "\t\tDB:     infra.ORM,\n", "")
	editFile(t, dir, "internal/app/compose.go", "\tc.Tasks = tasksInst\n", "\tc.Tasks = tasks.NewMetered(tasksInst)\n")
	rep, err := runCompositionGraph(dir, Options{Write: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Blocked) > 0 {
		t.Fatalf("blocked:\n%s", strings.Join(rep.Blocked, "\n"))
	}
	if src := snapshot(t, dir)["internal/app/compose.go"]; !strings.Contains(src, "tasks.NewMetered(svc)") {
		t.Errorf("the wrapper is gone:\n%s", src)
	}
}
