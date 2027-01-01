package codemod

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/codegen"
)

const adoptedRoots = `package app

import "github.com/reliant-labs/forge/pkg/serverkit"

// Clock runs the clock.
//
//forge:root clock command=clock adopt migrate=none
type Clock struct {
	Pprof *serverkit.Pprof
}
`

func writeApp(t *testing.T, dir, rel, src string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeGenerated writes src as forge's own render of rel, stamped.
func writeGenerated(t *testing.T, dir, rel, src string) {
	t.Helper()
	stamped, ok := checksums.Stamp(rel, []byte(src))
	if !ok {
		t.Fatalf("%s cannot be stamped", rel)
	}
	writeApp(t, dir, rel, string(stamped))
}

// convert runs the codemod and fails if it refused.
func convert(t *testing.T, dir string) (Report, map[string]string) {
	t.Helper()
	rep, err := runCompositionGraph(dir, Options{Write: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Blocked) > 0 {
		t.Fatalf("blocked:\n%s", strings.Join(rep.Blocked, "\n"))
	}
	return rep, snapshot(t, dir)
}

// refused runs the codemod, which must refuse, naming want, and write nothing.
func refused(t *testing.T, dir string, want ...string) {
	t.Helper()
	before := snapshot(t, dir)
	rep, err := runCompositionGraph(dir, Options{Write: true})
	if err != nil {
		t.Fatal(err)
	}
	blocked := strings.Join(rep.Blocked, "\n")
	for _, w := range want {
		if !strings.Contains(blocked, w) {
			t.Errorf("Blocked lacks %q:\n%s", w, blocked)
		}
	}
	for rel, b := range snapshot(t, dir) {
		if before[rel] != b {
			t.Errorf("a refused conversion wrote %s", rel)
		}
	}
}

// rootFields are the fields of the //forge:root name struct, "" when absent.
func rootFields(files map[string]string, name string) string {
	_, rest, ok := strings.Cut(files["internal/app/roots.go"], "\n//forge:root "+name+"\n")
	if !ok {
		return ""
	}
	_, rest, _ = strings.Cut(rest, "struct {\n")
	body, _, _ := strings.Cut(rest, "\n}")
	return strings.Join(strings.Fields(body), " ")
}

// addReaper gives the fixture a second worker, with a command of its own, in
// the server's AllWorkers.
func addReaper(t *testing.T, dir string) {
	t.Helper()
	editFile(t, dir, "internal/app/compose.go", "\tTicker *ticker.Worker\n", "\tTicker *ticker.Worker\n\tReaper *reaper.Worker\n")
	editFile(t, dir, "internal/app/compose.go", "\treturn c, nil\n", "\tc.Reaper = reaper.New(reaper.Deps{\n\t\tLogger: infra.Log,\n\t})\n\treturn c, nil\n")
	editFile(t, dir, "internal/app/compose.go", "\tticker \"", "\treaper \"example.com/app/internal/workers/reaper\"\n\tticker \"")
	editFile(t, dir, "internal/app/lifecycle.go", "\t\tc.WorkerTicker(),\n", "\t\tc.WorkerTicker(),\n\t\tc.WorkerReaper(),\n")
	editFile(t, dir, "internal/app/lifecycle.go", "func (c *Components) AllOperators()", "func (c *Components) WorkerReaper() serverkit.Worker {\n\treturn lifecyclekit.WrapWorker(\"reaper\", c.Reaper)\n}\n\nfunc (c *Components) AllOperators()")
	src, err := os.ReadFile(filepath.Join(dir, "cmd/app/cmd/workers/ticker.go"))
	if err != nil {
		t.Fatal(err)
	}
	writeApp(t, dir, "cmd/app/cmd/workers/reaper.go", strings.NewReplacer("Ticker", "Reaper", "ticker", "reaper").Replace(string(src)))
}

// The generated default `server` goes once a project declares a root, so a
// project that adopted roots gets the server it had written out.
func TestCompositionGraph_AdoptedRootsKeepTheServer(t *testing.T) {
	dir := copyLegacy(t)
	writeApp(t, dir, "internal/app/roots.go", adoptedRoots)
	rep, files := convert(t, dir)
	if got := rootFields(files, "server"); got != "APIListener *APIListener Pprof *serverkit.Pprof Ticker *ticker.Worker" {
		t.Errorf("server root fields: %q\n%s", got, files["internal/app/roots.go"])
	}
	roots := files["internal/app/roots.go"]
	if strings.Contains(roots, "adopt") || !strings.Contains(roots, "//forge:root clock command=clock migrate=none\n") {
		t.Errorf("the declared root must lose adopt and nothing else:\n%s", roots)
	}
	if !strings.Contains(roots, `"example.com/app/internal/workers/ticker"`) {
		t.Errorf("roots.go does not import the worker:\n%s", roots)
	}
	next := strings.Join(rep.Next, "\n")
	if strings.Contains(next, "the generated default") || !strings.Contains(next, "internal/app/roots.go declares `server`") || !strings.Contains(next, "`app tasks`, `app ticker`") {
		t.Errorf("Next misreports the roots:\n%s", next)
	}
}

// With nothing declared and a server that ran everything, forge's own default
// is that server.
func TestCompositionGraph_WholeServerStaysTheGeneratedDefault(t *testing.T) {
	dir := copyLegacy(t)
	addReaper(t, dir)
	if _, files := convert(t, dir); files["internal/app/roots.go"] != "" {
		t.Errorf("roots.go written:\n%s", files["internal/app/roots.go"])
	}
}

// The default root runs every provider with a Run method, which the legacy
// server never did.
func TestCompositionGraph_OwnProviderIsKeptOffTheServer(t *testing.T) {
	dir := copyLegacy(t)
	writeApp(t, dir, "internal/app/probe.go", "package app\n\nimport \"context\"\n\ntype ProbeDeps struct{}\n\ntype Probe struct{}\n\nfunc NewProbe(ProbeDeps) (*Probe, error) { return &Probe{}, nil }\n\nfunc (*Probe) Run(context.Context) error { return nil }\n")
	_, files := convert(t, dir)
	if got := rootFields(files, "server"); got == "" || strings.Contains(got, "Probe") {
		t.Errorf("server root fields: %q", got)
	}
}

// A server that runs a subset of the workers keeps that subset, and a worker
// only its own command ran keeps its process.
func TestCompositionGraph_ServerRunsExactlyItsWorkers(t *testing.T) {
	dir := copyLegacy(t)
	addReaper(t, dir)
	editFile(t, dir, "cmd/app/cmd/server.go", "(*app.Components).AllWorkers", "func(c *app.Components) []serverkit.Worker { return []serverkit.Worker{c.WorkerTicker()} }")
	rep, files := convert(t, dir)
	if got := rootFields(files, "server"); !strings.Contains(got, "Ticker *ticker.Worker") || strings.Contains(got, "Reaper") {
		t.Errorf("server root fields: %q", got)
	}
	if got := rootFields(files, "reaper"); got != "Pprof *serverkit.Pprof Reaper *reaper.Worker" {
		t.Errorf("reaper root fields: %q\n%s", got, files["internal/app/roots.go"])
	}
	next := strings.Join(rep.Next, "\n")
	if strings.Contains(next, "`app reaper`") {
		t.Errorf("Next retires `app reaper`, which has a root:\n%s", next)
	}
	if !strings.Contains(next, "internal/app/roots.go declares `server`, `reaper`: each") {
		t.Errorf("Next does not name both roots:\n%s", next)
	}
}

// A worker neither the server nor a command of its own ran stays off.
func TestCompositionGraph_UnrunWorkerIsNotStarted(t *testing.T) {
	dir := copyLegacy(t)
	addReaper(t, dir)
	editFile(t, dir, "cmd/app/cmd/server.go", "(*app.Components).AllWorkers", "func(c *app.Components) []serverkit.Worker { return []serverkit.Worker{c.WorkerTicker()} }")
	if err := os.Remove(filepath.Join(dir, "cmd/app/cmd/workers/reaper.go")); err != nil {
		t.Fatal(err)
	}
	_, files := convert(t, dir)
	if roots := files["internal/app/roots.go"]; rootFields(files, "server") == "" || strings.Contains(roots, "Reaper") {
		t.Errorf("roots.go:\n%s", roots)
	}
}

// A spec the codemod cannot read is refused, never guessed.
func TestCompositionGraph_UnreadableServerSpecIsRefused(t *testing.T) {
	for name, tc := range map[string]struct{ old, new, want string }{
		"workers":   {"(*app.Components).AllWorkers", "pick(cfg)", "sets ServeSpec.Workers: pick(cfg)"},
		"filtered":  {"(*app.Components).AllWorkers", "func(c *app.Components) []serverkit.Worker { return only(c.AllWorkers()) }", "sets ServeSpec.Workers: func(c *app.Components)"},
		"mount":     {"(*app.Components).MountAll", "app.MountPublicAPI", "mounts app.MountPublicAPI"},
		"two specs": {"[]string) error {", "[]string) error {\n\t\t\tif len(args) > 0 {\n\t\t\t\treturn Serve(cmd.Context(), deps, ServeSpec{Mount: MountNone})\n\t\t\t}", "calls Serve 2 times"},
		"computed":  {"ServeSpec{\n\t\t\t\tMount:           (*app.Components).MountAll,\n\t\t\t\tWorkers:         (*app.Components).AllWorkers,\n\t\t\t\tOperators:       (*app.Components).AllOperators,\n\t\t\t\tRequireComplete: true,\n\t\t\t}", "serverSpec()", "is not a literal"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := copyLegacy(t)
			editFile(t, dir, "cmd/app/cmd/server.go", tc.old, tc.new)
			refused(t, dir, tc.want, "declare `//forge:root server`")
		})
	}
}

// dropServer takes the `server` command out of the fixture.
func dropServer(t *testing.T, dir string) {
	t.Helper()
	if err := os.Remove(filepath.Join(dir, "cmd/app/cmd/server.go")); err != nil {
		t.Fatal(err)
	}
	editFile(t, dir, "cmd/app/cmd/root.go", "\troot.AddCommand(newServerCmd(deps))\n", "")
}

// A project with no `server` command never gets a server root: neither one the
// codemod writes, nor, with no root at all, the one generate would add.
func TestCompositionGraph_NoServerCommandGetsNoServerRoot(t *testing.T) {
	t.Run("declared root", func(t *testing.T) {
		dir := copyLegacy(t)
		dropServer(t, dir)
		for _, g := range []string{"services", "workers"} {
			if err := os.RemoveAll(filepath.Join(dir, "cmd/app/cmd", g)); err != nil {
				t.Fatal(err)
			}
		}
		writeApp(t, dir, "cmd/app/main.go", "package main\n\nimport \"example.com/app/cmd/app/cmd\"\n\nfunc main() { cmd.Execute() }\n")
		writeApp(t, dir, "internal/app/roots.go", adoptedRoots)
		_, files := convert(t, dir)
		if roots := files["internal/app/roots.go"]; strings.Contains(roots, "forge:root server") || !strings.Contains(roots, "//forge:root clock") {
			t.Errorf("roots.go:\n%s", roots)
		}
		if root := files["cmd/app/cmd/root.go"]; strings.Count(root, "root.AddCommand(rootCommands(deps)...)") != 1 {
			t.Errorf("root.go does not add the roots' commands once:\n%s", root)
		}
	})
	t.Run("per-component commands", func(t *testing.T) {
		dir := copyLegacy(t)
		dropServer(t, dir)
		_, files := convert(t, dir)
		if strings.Contains(files["internal/app/roots.go"], "forge:root server") {
			t.Errorf("a server root appeared:\n%s", files["internal/app/roots.go"])
		}
		if tasks, ticker := rootFields(files, "tasks"), rootFields(files, "ticker"); !strings.HasPrefix(tasks, "APIListener ") || strings.Contains(tasks, "Ticker") || strings.Contains(ticker, "APIListener") || !strings.Contains(ticker, "Ticker") {
			t.Errorf("tasks: %q, ticker: %q", tasks, ticker)
		}
	})
	t.Run("no root", func(t *testing.T) {
		dir := copyLegacy(t)
		dropServer(t, dir)
		for _, g := range []string{"services", "workers"} {
			if err := os.RemoveAll(filepath.Join(dir, "cmd/app/cmd", g)); err != nil {
				t.Fatal(err)
			}
		}
		writeApp(t, dir, "cmd/app/main.go", "package main\n\nimport \"example.com/app/cmd/app/cmd\"\n\nfunc main() { cmd.Execute() }\n")
		refused(t, dir, "the project has no `server` command and declares no root")
	})
}

// addAdmin gives the fixture an operator-audience service.
func addAdmin(t *testing.T, dir string) {
	t.Helper()
	const mounts = "internal/app/mounts_services_gen.go"
	editFile(t, dir, mounts, "func (o MountOptions) MountAll(", "func (o MountOptions) MountAdmin(c *Components, mux *http.ServeMux, cfg *config.Config, logger *slog.Logger, opts ...connect.HandlerOption) []string {\n\tc.Admin.Register(mux, opts...)\n\treturn []string{adminv1connect.AdminServiceName}\n}\n\nfunc (c *Components) MountAdmin(mux *http.ServeMux, cfg *config.Config, logger *slog.Logger, opts ...connect.HandlerOption) []string {\n\treturn MountOptions{}.MountAdmin(c, mux, cfg, logger, opts...)\n}\n\nfunc (o MountOptions) MountAll(")
	editFile(t, dir, mounts, "\treturn mounted\n", "\tmounted = append(mounted, o.MountAdmin(c, mux, cfg, logger, opts...)...)\n\treturn mounted\n")
	writeGenerated(t, dir, mounts, snapshot(t, dir)[mounts])
	editFile(t, dir, "internal/app/compose.go", "\tTicker *ticker.Worker\n", "\tTicker *ticker.Worker\n\tAdmin  *admin.Service\n")
	desc, err := json.Marshal(codegen.ForgeDescriptor{Services: []codegen.ServiceDef{
		{Name: "TasksService", Package: "services.tasks.v1", PkgName: "tasksv1"},
		{Name: "AdminService", Package: "services.admin.v1", PkgName: "adminv1", Audience: "operator"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	writeApp(t, dir, codegen.DescriptorDir+"/services.json", string(desc))
}

// An operator service is never put on the server root's user listener: not
// when the server left it out, and not when it mounted everything.
func TestCompositionGraph_OperatorServicesStayOffTheServer(t *testing.T) {
	t.Run("served apart", func(t *testing.T) {
		dir := copyLegacy(t)
		addAdmin(t, dir)
		editFile(t, dir, "cmd/app/cmd/server.go", "(*app.Components).MountAll", "(*app.Components).MountTasks")
		writeApp(t, dir, "internal/app/roots.go", adoptedRoots)
		rep, files := convert(t, dir)
		if got := rootFields(files, "server"); !strings.HasPrefix(got, "APIListener *APIListener ") || strings.Contains(got, "Admin") {
			t.Errorf("server root fields: %q", got)
		}
		if next := strings.Join(rep.Next, "\n"); strings.Contains(next, "declares audience") {
			t.Errorf("Next warns about a service the server never served:\n%s", next)
		}
	})
	t.Run("mounted by the server", func(t *testing.T) {
		dir := copyLegacy(t)
		addAdmin(t, dir)
		rep, _ := convert(t, dir)
		if next := strings.Join(rep.Next, "\n"); !strings.Contains(next, "`app server` served Admin, whose proto declares audience \"operator\"") {
			t.Errorf("Next does not say the server stops serving Admin:\n%s", next)
		}
	})
	t.Run("own command", func(t *testing.T) {
		dir := copyLegacy(t)
		addAdmin(t, dir)
		src, err := os.ReadFile(filepath.Join(dir, "cmd/app/cmd/services/tasks.go"))
		if err != nil {
			t.Fatal(err)
		}
		writeApp(t, dir, "cmd/app/cmd/services/admin.go", strings.NewReplacer("Tasks", "Admin", "tasks", "admin").Replace(string(src)))
		writeGenerated(t, dir, "cmd/app/cmd/services/admin_mount_gen.go", "package services\n\nvar mountAdmin app.MountFunc = (*app.Components).MountAdmin\n")
		refused(t, dir, "`app admin` serves Admin, whose proto declares audience \"operator\"", "*OperatorRoutes")
	})
}

// A server that serves only some user services is refused: the generated
// listener would serve the rest too.
func TestCompositionGraph_ServerServingASubsetIsRefused(t *testing.T) {
	dir := copyLegacy(t)
	addAdmin(t, dir)
	if err := os.RemoveAll(filepath.Join(dir, codegen.DescriptorDir)); err != nil {
		t.Fatal(err)
	}
	editFile(t, dir, "cmd/app/cmd/server.go", "(*app.Components).MountAll", "(*app.Components).MountTasks")
	refused(t, dir, "`app server` serves only Tasks, and the generated API listener serves every user-audience service")
}

const adoptedCompose = `package app

import (
	"example.com/app/internal/audit"
	tasks "example.com/app/internal/handlers/tasks"
)

// newAudit constructs the audit log.
func (g *Graph) newAudit() (*audit.Log, error) {
	return audit.New(audit.Deps{Path: "/var/log/audit"}) // yours
}

func (g *Graph) newUserRoutes() (*UserRoutes, error) {
	return NewUserRoutes(UserRoutesDeps{Tasks: g.Tasks(), Logger: g.Log, Options: RouteOptions{}})
}

// newTasks constructs the tasks handler.
func (g *Graph) newTasks() (*tasks.Service, error) {
	return tasks.New(tasks.Deps{
		DB:     g.ORM(),
		Logger: g.Log,
		Config: g.Cfg,
	})
}
`

// graph_compose.go's methods, values and comments included, end up in
// compose.go; a node both files construct alike is declared once.
func TestCompositionGraph_MergesTheAdoptedRootsConstructors(t *testing.T) {
	const mixed = "internal/app/" + codegen.MixedComposeFile
	for name, conventional := range map[string]bool{"translated": false, "conventional": true} {
		t.Run(name, func(t *testing.T) {
			dir := copyLegacy(t)
			writeApp(t, dir, "internal/app/roots.go", adoptedRoots)
			src := adoptedCompose
			if conventional {
				editFile(t, dir, "internal/app/compose.go", "\t\tDB:     infra.ORM,\n", "")
				src = strings.Replace(src, "\t\tDB:     g.ORM(),\n", "", 1)
			}
			writeApp(t, dir, mixed, src)
			_, files := convert(t, dir)
			if files[mixed] != "" {
				t.Error("graph_compose.go survived")
			}
			compose := files["internal/app/compose.go"]
			for _, once := range []string{") newAudit()", ") newUserRoutes()", ") newTasks()", `audit.New(audit.Deps{Path: "/var/log/audit"}) // yours`, `"example.com/app/internal/audit"`, "Options: MountOptions{}"} {
				if strings.Count(compose, once) != 1 {
					t.Errorf("compose.go has %q %d times:\n%s", once, strings.Count(compose, once), compose)
				}
			}
			if strings.Contains(compose, "RouteOptions") {
				t.Errorf("compose.go names RouteOptions:\n%s", compose)
			}
			if got := strings.Contains(compose, ") newTicker()"); got == conventional {
				t.Errorf("newTicker in compose.go = %v:\n%s", got, compose)
			}
		})
	}
}

// Two different constructions of one node are the author's to settle.
func TestCompositionGraph_ConflictingConstructorsAreRefused(t *testing.T) {
	for name, tc := range map[string]struct{ old, new, want string }{
		"value":     {"g.ORM()", "g.Replica()", "DB: g.Replica(), against g.ORM() in NewComponents"},
		"missing":   {"\t\tDB:     g.ORM(),\n", "", "NewComponents sets DB: g.ORM()"},
		"extra":     {"\t\tDB: ", "\t\tClock: g.Clock(),\n\t\tDB: ", "only the method sets Clock"},
		"own logic": {"\treturn tasks.New(", "\tg.Log.Info(\"tasks\")\n\treturn tasks.New(", "statements of its own"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := copyLegacy(t)
			writeApp(t, dir, "internal/app/roots.go", adoptedRoots)
			if !strings.Contains(adoptedCompose, tc.old) {
				t.Fatalf("fixture lacks %q", tc.old)
			}
			writeApp(t, dir, "internal/app/"+codegen.MixedComposeFile, strings.Replace(adoptedCompose, tc.old, tc.new, 1))
			refused(t, dir, "construct Tasks differently", tc.want, "internal/app/"+codegen.MixedComposeFile+":", "internal/app/compose.go:")
		})
	}
	// A key NewComponents holds only forge's placeholder for is no conflict.
	dir := copyLegacy(t)
	editFile(t, dir, "internal/app/compose.go", "\t\tDB:     infra.ORM,\n", "\t\tDB:     infra.ORM,\n\t\tClock: nil, // optional — no provider\n")
	writeApp(t, dir, "internal/app/roots.go", adoptedRoots)
	writeApp(t, dir, "internal/app/"+codegen.MixedComposeFile, strings.Replace(adoptedCompose, "\t\tDB: ", "\t\tClock: g.Clock(),\n\t\tDB: ", 1))
	convert(t, dir)
}

// Equal Deps are not an equal construction: what the method returns, and what
// it does with an error, must be what NewComponents does.
func TestCompositionGraph_AdoptedMethodReturnsTheSameConstruction(t *testing.T) {
	const (
		tasksDeps  = "tasks.New(tasks.Deps{DB: g.ORM(), Logger: g.Log, Config: g.Cfg})"
		tickerDeps = "ticker.New(ticker.Deps{Logger: g.Log, Config: g.Cfg})"
		guard      = "\n\tif err != nil {\n\t\treturn nil, err\n\t}\n"
		// What generate writes for a decorated //forge:optional-component.
		tasksOrNil  = "svc, err := " + tasksDeps + "\n\tif err != nil || svc == nil {\n\t\treturn nil, err\n\t}\n\treturn tasks.NewMetered(svc), nil"
		tickerOrNil = "svc := " + tickerDeps + "\n\tif svc == nil {\n\t\treturn nil, nil\n\t}\n\treturn ticker.NewMetered(svc), nil"
		storeTasks  = "\tc.Tasks = tasksInst\n"
	)
	wrapTasks := [2]string{storeTasks, "\tc.Tasks = tasks.NewMetered(tasksInst)\n"}
	wrapTicker := [2]string{"\tc.Ticker = ticker.New(ticker.Deps{\n\t\tLogger: infra.Log,\n\t\tConfig: infra.Cfg,\n\t})\n", "\tc.Ticker = ticker.NewMetered(ticker.New(ticker.Deps{\n\t\tLogger: infra.Log,\n\t\tConfig: infra.Cfg,\n\t}))\n"}
	for name, tc := range map[string]struct {
		legacy     [2]string // an edit of compose.go
		node, body string
		optional   bool   // its package is //forge:optional-component
		want       string // "" when the two agree
	}{
		"only the method wraps, one statement":     {node: "Ticker", body: "return ticker.NewMetered(" + tickerDeps + "), nil", want: "only the method wraps it in ticker.NewMetered"},
		"only the method wraps, three statements":  {node: "Tasks", body: "svc, err := " + tasksDeps + guard + "\treturn tasks.NewMetered(svc), nil", want: "only the method wraps it in tasks.NewMetered"},
		"only NewComponents wraps":                 {legacy: wrapTasks, node: "Tasks", body: "return " + tasksDeps, want: "only NewComponents wraps it in tasks.NewMetered"},
		"different wrappers":                       {legacy: wrapTicker, node: "Ticker", body: "return ticker.NewTraced(" + tickerDeps + "), nil", want: "the method wraps it in ticker.NewTraced, NewComponents in ticker.NewMetered"},
		"another value returned":                   {node: "Tasks", body: "svc, err := " + tasksDeps + guard + "\treturn tasks.Default(svc, g.Log), nil", want: "or returns something else"},
		"another local returned":                   {node: "Tasks", body: "_, err := " + tasksDeps + guard + "\treturn fallback, nil", want: "or returns something else"},
		"the error is swallowed":                   {node: "Tasks", body: "svc, err := " + tasksDeps + "\n\tif err != nil {\n\t\treturn nil, nil\n\t}\n\treturn svc, nil", want: "or returns something else"},
		"the guard tests something else":           {node: "Tasks", body: "svc, err := " + tasksDeps + "\n\tif g.Cfg == nil {\n\t\treturn nil, err\n\t}\n\treturn svc, nil", want: "or returns something else"},
		"the guard does more":                      {node: "Tasks", body: "svc, err := " + tasksDeps + "\n\tif err != nil {\n\t\tg.Log.Error(\"tasks\")\n\t\treturn nil, err\n\t}\n\treturn svc, nil", want: "or returns something else"},
		"spelled out":                              {node: "Tasks", body: "svc, err := " + tasksDeps + guard + "\treturn svc, nil"},
		"spelled out, error named":                 {node: "Tasks", body: "svc, err := " + tasksDeps + "\n\tif err != nil {\n\t\treturn nil, fmt.Errorf(\"construct Tasks: %w\", err)\n\t}\n\treturn svc, nil"},
		"one statement":                            {node: "Ticker", body: "return " + tickerDeps + ", nil"},
		"both wrap, one statement":                 {legacy: wrapTicker, node: "Ticker", body: "return ticker.NewMetered(" + tickerDeps + "), nil"},
		"optional, fallible":                       {legacy: wrapTasks, node: "Tasks", body: tasksOrNil, optional: true},
		"optional, infallible":                     {legacy: wrapTicker, node: "Ticker", body: tickerOrNil, optional: true},
		"nil check without the marker, fallible":   {legacy: wrapTasks, node: "Tasks", body: tasksOrNil, want: "or returns something else"},
		"nil check without the marker, infallible": {legacy: wrapTicker, node: "Ticker", body: tickerOrNil, want: "or returns something else"},
		"optional, different wrappers, fallible":   {legacy: wrapTasks, node: "Tasks", body: strings.Replace(tasksOrNil, "NewMetered", "NewTraced", 1), optional: true, want: "the method wraps it in tasks.NewTraced, NewComponents in tasks.NewMetered"},
		"optional, different wrappers, infallible": {legacy: wrapTicker, node: "Ticker", body: strings.Replace(tickerOrNil, "NewMetered", "NewTraced", 1), optional: true, want: "the method wraps it in ticker.NewTraced, NewComponents in ticker.NewMetered"},
		"optional, a nil is wrapped, fallible":     {legacy: wrapTasks, node: "Tasks", body: "svc, err := " + tasksDeps + guard + "\treturn tasks.NewMetered(svc), nil", optional: true, want: "it wraps the nil of an absent tasks, which is //forge:optional-component: if you never edited newTasks, delete it and run `forge generate`"},
		"optional, a nil is wrapped, infallible":   {legacy: wrapTicker, node: "Ticker", body: "return ticker.NewMetered(" + tickerDeps + "), nil", optional: true, want: "it wraps the nil of an absent ticker, which is //forge:optional-component: if you never edited newTicker, delete it and run `forge generate`"},
		"both wrap, three statements":              {legacy: wrapTasks, node: "Tasks", body: "svc, err := " + tasksDeps + guard + "\treturn tasks.NewMetered(svc), nil"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := copyLegacy(t)
			if tc.legacy[0] != "" {
				editFile(t, dir, "internal/app/compose.go", tc.legacy[0], tc.legacy[1])
			}
			if tc.optional {
				markOptional(t, dir)
			}
			writeApp(t, dir, "internal/app/roots.go", adoptedRoots)
			typ := map[string]string{"Tasks": "*tasks.Service", "Ticker": "*ticker.Worker"}[tc.node]
			writeApp(t, dir, "internal/app/"+codegen.MixedComposeFile, "package app\n\nimport (\n\t\"fmt\"\n\n\ttasks \"example.com/app/internal/handlers/tasks\"\n\tticker \"example.com/app/internal/workers/ticker\"\n)\n\nfunc (g *Graph) new"+tc.node+"() ("+typ+", error) {\n\t"+tc.body+"\n}\n")
			if tc.want != "" {
				refused(t, dir, "construct "+tc.node+" differently", tc.want)
				return
			}
			_, files := convert(t, dir)
			compose := files["internal/app/compose.go"]
			if strings.Count(compose, ") new"+tc.node+"()") != 1 || !strings.Contains(compose, tc.body) {
				t.Errorf("compose.go must declare new%s once, as the method did:\n%s", tc.node, compose)
			}
		})
	}
}

// markOptional makes the fixture's two components //forge:optional-component.
func markOptional(t *testing.T, dir string) {
	t.Helper()
	for pkg, rel := range map[string]string{"tasks": "internal/handlers/tasks", "ticker": "internal/workers/ticker"} {
		writeApp(t, dir, rel+"/doc.go", "// Package "+pkg+" is not in every deployment.\n//\n//forge:optional-component: nil when it is off\npackage "+pkg+"\n")
	}
}

// A decorated //forge:optional-component is nil when it is off, as generate's
// own method makes it; any other decorated one is wrapped as before.
func TestCompositionGraph_OptionalComponentIsNilWhenAbsent(t *testing.T) {
	const (
		head      = ") (*%s, error) {\n"
		tasksLit  = "tasks.New(tasks.Deps{\n\t\tDB:     g.ORM(),\n\t\tLogger: g.Log,\n\t\tConfig: g.Cfg,\n\t})"
		tickerLit = "ticker.New(ticker.Deps{\n\t\tLogger: g.Log,\n\t\tConfig: g.Cfg,\n\t})"
	)
	for name, tc := range map[string]struct {
		optional      bool
		tasks, ticker string
	}{
		"marked": {
			optional: true,
			tasks:    "\tsvc, err := " + tasksLit + "\n\tif err != nil || svc == nil {\n\t\treturn nil, err\n\t}\n\treturn tasks.NewMetered(svc), nil\n}\n",
			ticker:   "\tsvc := " + tickerLit + "\n\tif svc == nil {\n\t\treturn nil, nil\n\t}\n\treturn ticker.NewMetered(svc), nil\n}\n",
		},
		"unmarked": {
			tasks:  "\tsvc, err := " + tasksLit + "\n\tif err != nil {\n\t\treturn nil, err\n\t}\n\treturn tasks.NewMetered(svc), nil\n}\n",
			ticker: "\treturn ticker.NewMetered(" + tickerLit + "), nil\n}\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := copyLegacy(t)
			editFile(t, dir, "internal/app/compose.go", "\tc.Tasks = tasksInst\n", "\tc.Tasks = tasks.NewMetered(tasksInst)\n")
			editFile(t, dir, "internal/app/compose.go", "\tc.Ticker = ticker.New(ticker.Deps{\n\t\tLogger: infra.Log,\n\t\tConfig: infra.Cfg,\n\t})\n", "\tc.Ticker = ticker.NewMetered(ticker.New(ticker.Deps{\n\t\tLogger: infra.Log,\n\t\tConfig: infra.Cfg,\n\t}))\n")
			if tc.optional {
				markOptional(t, dir)
			}
			_, files := convert(t, dir)
			compose := files["internal/app/compose.go"]
			for _, want := range []string{
				"\n// newTasks constructs Tasks.\nfunc (g *Graph) newTasks(" + fmt.Sprintf(head, "tasks.Service") + tc.tasks,
				"\n// newTicker constructs Ticker.\nfunc (g *Graph) newTicker(" + fmt.Sprintf(head, "ticker.Worker") + tc.ticker,
			} {
				if !strings.Contains(compose, want) {
					t.Errorf("compose.go lacks:\n%s\nin:\n%s", want, compose)
				}
			}
		})
	}
}

// The runRoot an adopted root runs through is the author's: it is kept, and
// serve.go is not re-scaffolded with a second one.
func TestCompositionGraph_KeepsTheAuthorsRunRoot(t *testing.T) {
	dir := copyLegacy(t)
	writeApp(t, dir, "internal/app/roots.go", adoptedRoots)
	const own = "package cmd\n\nimport \"context\"\n\nfunc runRoot(ctx context.Context, _ Deps, root rootSpec) error { return nil }\n"
	writeApp(t, dir, "cmd/app/cmd/run_root.go", own)
	editFile(t, dir, "cmd/app/cmd/root.go", "\troot.AddCommand(newServerCmd(deps))\n", "\troot.AddCommand(newServerCmd(deps))\n\troot.AddCommand(rootCommands(deps)...)\n")
	rep, files := convert(t, dir)
	if files["cmd/app/cmd/run_root.go"] != own {
		t.Error("run_root.go changed")
	}
	serve := files["cmd/app/cmd/serve.go"]
	if serve == "" || strings.Contains(serve, "ServeSpec") || strings.Contains(serve, "func ") {
		t.Errorf("serve.go must stay, without the legacy Serve:\n%s", serve)
	}
	if root := files["cmd/app/cmd/root.go"]; strings.Contains(root, "newServerCmd") || strings.Count(root, "rootCommands(deps)...") != 1 {
		t.Errorf("root.go must add the roots' commands once:\n%s", root)
	}
	if next := strings.Join(rep.Next, "\n"); !strings.Contains(next, "run_root.go: your runRoot is kept") || strings.Contains(next, "serve.go (runRoot)") {
		t.Errorf("Next does not name the kept runRoot:\n%s", next)
	}
}
